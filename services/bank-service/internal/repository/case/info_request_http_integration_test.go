package caserepository

import (
	"context"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	decidehandler "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/case/decide"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/outbox"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/decide"
	outboxworker "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/worker/outbox"
)

type decisionHTTPServer struct {
	generated.StrictServerInterface
	handler *decidehandler.Handler
}

func (s decisionHTTPServer) DecideCase(ctx context.Context, in generated.DecideCaseRequestObject) (generated.DecideCaseResponseObject, error) {
	return s.handler.Handle(ctx, in)
}

// Uses the generated HTTP decoder/router, real handler, use case, transaction
// manager and PostgreSQL repository. The outer transaction isolates fixtures;
// each HTTP request commits or rolls back its own savepoint.
func TestInfoRequestHTTPPostgres(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, tt := range []struct {
		name, info   string
		status       int
		fields, docs int
	}{
		{"business_plan", `"required_fields":[],"required_document_types":["BUSINESS_PLAN"]`, 200, 0, 1},
		{"bank_statement", `"required_fields":[],"required_document_types":["BANK_STATEMENT"]`, 200, 0, 1},
		{"field_only", `"required_fields":["COMPANY_REVENUE_12M"],"required_document_types":[]`, 200, 1, 0},
		{"field_and_document", `"required_fields":["COMPANY_REVENUE_12M"],"required_document_types":["BUSINESS_PLAN"]`, 200, 1, 1},
		{"empty", `"required_fields":[],"required_document_types":[]`, 422, 0, 0},
		{"mixed_v2", `"requirement_ids":["unknown"],"required_document_types":["BUSINESS_PLAN"]`, 422, 0, 0},
		{"v2_unknown", `"requirement_ids":["unknown"]`, 422, 0, 0},
		{"write_failure_retry", `"required_fields":[],"required_document_types":["BUSINESS_PLAN"]`, 200, 0, 1},
	} {
		t.Run(tt.name, func(t *testing.T) {
			ctx := t.Context()
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			productID, caseID, analystID, key := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			if _, err = tx.Exec(ctx, testDecisionProduct, productID, "INFO-HTTP-"+productID.String()); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, testDecisionRules, productID); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, testDecisionCase, caseID, uuid.New(), uuid.New(), productID, `{"inn":"7707083893","name":"Synthetic","okved":"10.71","registered_at":"2019-04-15","revenue_12m":{"amount_kopecks":840000000,"currency":"RUB"},"profit_12m":{"amount_kopecks":96000000,"currency":"RUB"},"obligations":{"amount_kopecks":120000000,"currency":"RUB"}}`, `[]`, analystID); err != nil {
				t.Fatal(err)
			}
			h := decidehandler.New(decide.New(New(tx), transaction.New(tx), nil), slog.New(slog.DiscardHandler))
			server := generated.Handler(generated.NewStrictHandlerWithOptions(decisionHTTPServer{handler: h}, nil, generated.StrictHTTPServerOptions{ResponseErrorHandlerFunc: func(w http.ResponseWriter, r *http.Request, err error) {
				t.Logf("synthetic request error: %v", err)
				domainerror.Write(w, r, err)
			}}))
			body := `{"outcome":"REQUEST_INFO","comment":"Synthetic regression","info_request":{"message":"Добавьте данные",` + tt.info + `}}`
			send := func() *httptest.ResponseRecorder {
				req := httptest.NewRequest(http.MethodPost, "/backoffice/applications/"+caseID.String()+"/decision", strings.NewReader(body))
				req.Header.Set("Content-Type", "application/json")
				req.Header.Set("Idempotency-Key", key.String())
				req.Header.Set("If-Match", `"1"`)
				req = req.WithContext(authmiddleware.WithAnalystID(req.Context(), analystID))
				rec := httptest.NewRecorder()
				server.ServeHTTP(rec, req)
				return rec
			}
			assertCounts := func(want int) { assertInfoDecisionCounts(t, tx, caseID, key, want) }
			if tt.name == "write_failure_retry" {
				assertInfoDecisionRollback(t, tx, caseID, send, assertCounts)
			}
			rec := send()
			if rec.Code != tt.status {
				t.Fatalf("status=%d want=%d body=%s", rec.Code, tt.status, rec.Body.String())
			}
			if tt.status != 200 {
				assertCounts(0)
				return
			}
			assertCounts(1)
			replay := send()
			if replay.Code != 200 || replay.Body.String() != rec.Body.String() {
				t.Fatalf("replay status=%d body=%s", replay.Code, replay.Body.String())
			}
			assertCounts(1)
			var fields, docs []string
			if err = tx.QueryRow(ctx, `SELECT required_fields,required_document_types FROM info_requests WHERE case_id=$1`, caseID).Scan(&fields, &docs); err != nil || fields == nil || docs == nil || len(fields) != tt.fields || len(docs) != tt.docs {
				t.Fatalf("stored arrays=%v/%v err=%v", fields, docs, err)
			}
			var payload []byte
			if err = tx.QueryRow(ctx, testDecisionPayload, caseID.String()).Scan(&payload); err != nil {
				t.Fatal(err)
			}
			event := new(eventspb.Event)
			if err = proto.Unmarshal(payload, event); err != nil {
				t.Fatal(err)
			}
			request := event.GetApplicationPublicStatePublished().GetActiveInfoRequest()
			if request == nil || len(request.RequiredFields) != tt.fields || len(request.RequiredDocumentTypes) != tt.docs {
				t.Fatalf("event request=%v", request)
			}
			if tt.docs == 1 && !strings.Contains(tt.info, strings.TrimPrefix(request.RequiredDocumentTypes[0].String(), "DOCUMENT_TYPE_")) {
				t.Fatalf("wrong document %v", request)
			}
			if brokers := os.Getenv("INFO_REQUEST_E2E_BROKERS"); brokers != "" {
				assertInfoRequestDelivery(t, tx, event, payload, send, rec.Body.String(), brokers)
			}
		})
	}
}

func assertInfoRequestDelivery(t *testing.T, tx pgx.Tx, event *eventspb.Event, payload []byte, send func() *httptest.ResponseRecorder, expectedResponse, brokers string) {
	t.Helper()
	logger := slog.New(slog.DiscardHandler)
	store := outboxrepository.New(tx)
	offline, err := outboxworker.NewKafkaPublisher([]string{"127.0.0.1:1"}, logger)
	if err != nil {
		t.Fatal(err)
	}
	bounded, cancel := context.WithTimeout(t.Context(), 250*time.Millisecond)
	worked, deliveryErr := outboxworker.New(store, offline).RunOnce(bounded)
	cancel()
	offline.Close()
	if !worked || deliveryErr == nil {
		t.Fatalf("expected queued delivery failure: %v", deliveryErr)
	}
	var pending int
	if err = tx.QueryRow(t.Context(), `SELECT count(*) FROM outbox WHERE aggregate_id=$1 AND published_at IS NULL AND lease_until IS NULL`, event.AggregateId).Scan(&pending); err != nil || pending != 1 {
		t.Fatalf("lost event pending=%d err=%v", pending, err)
	}
	// HTTP success and its idempotent response survive Kafka failure.
	if after := send(); after.Code != 200 || after.Body.String() != expectedResponse {
		t.Fatalf("committed decision lost: %s", after.Body.String())
	}
	publisher, err := outboxworker.NewKafkaPublisher(strings.Split(brokers, ","), logger)
	if err != nil {
		t.Fatal(err)
	}
	defer publisher.Close()
	deliveryCtx, cancel := context.WithTimeout(t.Context(), 15*time.Second)
	defer cancel()
	if worked, err = outboxworker.New(store, publisher).RunOnce(deliveryCtx); err != nil || !worked {
		t.Fatalf("recover public outbox worked=%v err=%v", worked, err)
	}
	// Deliberately redeliver the same envelope to exercise client inbox.
	id, err := uuid.Parse(event.EventId)
	if err != nil {
		t.Fatal(err)
	}
	if err = publisher.Publish(deliveryCtx, outboxrepository.Event{ID: id, Topic: "bank.events", AggregateID: event.AggregateId, Payload: payload}); err != nil {
		t.Fatal(err)
	}
}

func assertInfoDecisionCounts(t *testing.T, tx pgx.Tx, caseID, key uuid.UUID, want int) {
	t.Helper()
	var decisions, requests, audits, outbox, keys int
	err := tx.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM decisions WHERE case_id=$1),(SELECT count(*) FROM info_requests WHERE case_id=$1),(SELECT count(*) FROM audit_log WHERE case_id=$1),(SELECT count(*) FROM outbox WHERE aggregate_id=$2),(SELECT count(*) FROM idempotency_keys WHERE idempotency_key=$3)`, caseID, caseID.String(), key).Scan(&decisions, &requests, &audits, &outbox, &keys)
	if err != nil {
		t.Fatal(err)
	}
	if decisions != want || requests != want || audits != want || outbox != want || keys != want {
		t.Fatalf("partial/duplicate rows: %d/%d/%d/%d/%d want %d", decisions, requests, audits, outbox, keys, want)
	}
}

func assertInfoDecisionRollback(t *testing.T, tx pgx.Tx, caseID uuid.UUID, send func() *httptest.ResponseRecorder, assertCounts func(int)) {
	t.Helper()
	var err error
	if _, err = tx.Exec(t.Context(), `ALTER TABLE info_requests ADD CONSTRAINT regression_failure CHECK (message <> 'Добавьте данные') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	rec := send()
	if rec.Code != 500 {
		t.Fatalf("injected failure status=%d body=%s", rec.Code, rec.Body.String())
	}
	assertCounts(0)
	var version int
	var status string
	if err = tx.QueryRow(t.Context(), `SELECT version,status FROM cases WHERE id=$1`, caseID).Scan(&version, &status); err != nil || version != 1 || status != "MANUAL_REVIEW" {
		t.Fatalf("rollback version=%d status=%s err=%v", version, status, err)
	}
	if _, err = tx.Exec(t.Context(), `ALTER TABLE info_requests DROP CONSTRAINT regression_failure`); err != nil {
		t.Fatal(err)
	}
}
