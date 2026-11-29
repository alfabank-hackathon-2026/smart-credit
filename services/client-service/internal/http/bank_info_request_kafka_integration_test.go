package httpapi

import (
	"context"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/bankevents"
	applicationget "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/application/get"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
	getusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/get"
)

type countedBankProjection struct {
	projection *bankevents.Projection
	handled    atomic.Int64
}

func (p *countedBankProjection) Execute(ctx context.Context, e *eventspb.Event) (bool, error) {
	applied, err := p.projection.Execute(ctx, e)
	if err == nil {
		p.handled.Add(1)
	}
	return applied, err
}

// Run after TestInfoRequestHTTPPostgres on an empty, isolated Kafka broker with
// INFO_REQUEST_E2E_BROKERS set for both tests. The bank publishes five real HTTP
// decisions twice; this test consumes them using the production client consumer
// and projection, then verifies the authenticated client HTTP representation.
func TestBankInfoRequestKafkaToClientHTTP(t *testing.T) {
	brokers := os.Getenv("INFO_REQUEST_E2E_BROKERS")
	if brokers == "" {
		t.Skip("INFO_REQUEST_E2E_BROKERS is not set")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	bootstrap, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...), kgo.ConsumeTopics("bank.events"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer bootstrap.Close()
	events := map[string]*eventspb.Event{}
	records := 0
	for records < 10 && ctx.Err() == nil {
		fetched := bootstrap.PollRecords(ctx, 10-records)
		if err = fetched.Err(); err != nil {
			t.Fatal(err)
		}
		for _, record := range fetched.Records() {
			event := new(eventspb.Event)
			if err = proto.Unmarshal(record.Value, event); err != nil {
				t.Fatal(err)
			}
			if event.GetApplicationPublicStatePublished().GetActiveInfoRequest() == nil {
				t.Fatal("unexpected event: use an empty isolated broker")
			}
			events[event.AggregateId] = event
			records++
		}
	}
	if len(events) != 5 {
		t.Fatalf("unique requests=%d records=%d: run bank HTTP regression first on an empty isolated broker", len(events), records)
	}
	db := testutil.Postgres(t)
	org, actor := uuid.New(), uuid.New()
	if _, err = db.Exec(ctx, `INSERT INTO companies(org_id,inn,name,okved,registered_at) VALUES($1,'7707083893','Synthetic','62.01','2020-01-01')`, org); err != nil {
		t.Fatal(err)
	}
	for id := range events {
		if _, err = db.Exec(ctx, `INSERT INTO applications(id,org_id,client_user_id,product_id,product_version,company_snapshot,product_snapshot,requested_amount_kopecks,requested_term_months,purpose_tag,status,submitted_at,client_event_version) VALUES($1,$2,$3,$4,1,'{"inn":"7707083893","name":"Synthetic","okved":"62.01","registered_at":"2020-01-01"}','{"name":"Synthetic"}',100000000,18,'WORKING_CAPITAL','UNDER_REVIEW',now(),1)`, id, org, actor, uuid.New()); err != nil {
			t.Fatal(err)
		}
	}
	receiver := &countedBankProjection{projection: bankevents.NewProjection(db)}
	consumer, err := bankevents.New(strings.Split(brokers, ","), "info-regression-"+uuid.NewString(), receiver)
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() { defer close(done); consumer.Run(ctx, slog.New(slog.DiscardHandler)) }()
	defer func() { cancel(); <-done; consumer.Close() }()
	for ctx.Err() == nil {
		var count int
		if err = db.QueryRow(ctx, `SELECT count(*) FROM applications WHERE status='NEEDS_INFO'`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 5 && receiver.handled.Load() == 10 {
			break
		}
		select {
		case <-ctx.Done():
			t.Fatal("client did not receive all requests")
		case <-time.After(25 * time.Millisecond):
		}
	}
	repository := apprepo.New(apprepo.Adapt(db), testutil.Documents(t))
	handler := New(Params{ApplicationGet: applicationget.New(getusecase.New(repository)), Verifier: assistanceVerifier{org: org, otherOrg: uuid.New(), actor: actor}})
	for id, event := range events {
		assertClientInfoRequest(t, handler, id, event)
	}
	var requests, processed int
	if err = db.QueryRow(ctx, `SELECT (SELECT count(*) FROM info_requests),(SELECT count(*) FROM processed_events WHERE topic='bank.events')`).Scan(&requests, &processed); err != nil || requests != 5 || processed != 5 {
		t.Fatalf("duplicate requests/events: %d/%d err=%v", requests, processed, err)
	}
}

func assertClientInfoRequest(t *testing.T, handler http.Handler, id string, event *eventspb.Event) {
	t.Helper()
	response := callAssistance(t, handler, http.MethodGet, "/client/applications/"+id, "", "client", uuid.Nil, "", 200)
	var actual struct {
		Status      string `json:"status"`
		InfoRequest struct {
			ID                    string   `json:"id"`
			RequiredFields        []string `json:"required_fields"`
			RequiredDocumentTypes []string `json:"required_document_types"`
		} `json:"info_request"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &actual); err != nil {
		t.Fatal(err)
	}
	expected := event.GetApplicationPublicStatePublished().GetActiveInfoRequest()
	if actual.Status != "NEEDS_INFO" || actual.InfoRequest.ID != expected.RequestId || len(actual.InfoRequest.RequiredFields) != len(expected.RequiredFields) || len(actual.InfoRequest.RequiredDocumentTypes) != len(expected.RequiredDocumentTypes) {
		t.Fatalf("wrong client representation: %s", response.Body.String())
	}
	for i, document := range expected.RequiredDocumentTypes {
		if actual.InfoRequest.RequiredDocumentTypes[i] != strings.TrimPrefix(document.String(), "DOCUMENT_TYPE_") {
			t.Fatalf("wrong client document: %s", response.Body.String())
		}
	}
}
