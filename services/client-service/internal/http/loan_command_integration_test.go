package httpapi

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
)

const repaymentBody = `{"amount":{"amount_kopecks":100,"currency":"RUB"},"kind":"EARLY_PARTIAL"}`

func TestLoanCommandsPendingAndReplayIntegration(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	snapshot.Loan.Version = 8
	snapshot.Loan.Terms.FinancingMode = commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE
	deadline := time.Now().UTC().AddDate(0, 1, 0).Format(time.DateOnly)
	snapshot.Loan.Terms.DrawdownDeadline = &deadline
	snapshot.Loan.AvailableLimit = &commonpb.Money{Currency: "RUB", AmountKopecks: 200}
	f.project(t, snapshot, true)
	path := loansPath + "/" + snapshot.Loan.Id
	key := uuid.NewString()
	trancheBody := `{"amount":{"amount_kopecks":100,"currency":"RUB"}}`

	assertLoanStatus(t, f.post(path+"/repayments", repaymentBody, "other", key, `"8"`), 404)
	assertLoanStatus(t, f.post(path+"/repayments", repaymentBody, "client", key, ""), 400)
	assertLoanStatus(t, f.post(path+"/repayments", strings.Replace(repaymentBody, "100", "0", 1), "client", key, `"8"`), 422)
	assertLoanStatus(t, f.post(path+"/tranche-requests", strings.Replace(trancheBody, "100", "201", 1), "client", key, `"8"`), 422)
	assertLoanStatus(t, f.post(path+"/tranche-requests", trancheBody, "client", key, `"7"`), 409)

	trancheResponse := f.post(path+"/tranche-requests", trancheBody, "client", key, `"8"`)
	repaymentResponse := f.post(path+"/repayments", repaymentBody, "client", key, `"8"`)
	assertLoanStatus(t, trancheResponse, 202)
	assertLoanStatus(t, repaymentResponse, 202)
	if trancheResponse.Header().Get("ETag") != `"8"` || repaymentResponse.Header().Get("ETag") != `"8"` {
		t.Fatal("acceptance did not return the bank version")
	}
	tranche := loanJSON[common.TrancheRequest](t, trancheResponse)
	repayment := loanJSON[common.Repayment](t, repaymentResponse)
	if tranche.Id == uuid.Nil || repayment.Id == uuid.Nil || tranche.Id == repayment.Id ||
		tranche.Status != common.TrancheRequestStatusPENDING || repayment.Status != common.RepaymentStatusPENDING {
		t.Fatalf("invalid accepted requests: %+v %+v", tranche, repayment)
	}
	trancheEvent := f.commandEvent(t, snapshot.Loan.Id, 1)
	repaymentEvent := f.commandEvent(t, snapshot.Loan.Id, 2)
	if msg := trancheEvent.GetTrancheRequested(); msg.GetRequestId() != tranche.Id.String() ||
		msg.GetOrgId() != f.org.String() || msg.GetExpectedLoanVersion() != 8 || msg.GetAmount().GetAmountKopecks() != 100 ||
		trancheEvent.GetCorrelationId() != trancheResponse.Header().Get("X-Trace-ID") {
		t.Fatalf("invalid tranche event: %v", trancheEvent)
	}
	if msg := repaymentEvent.GetRepaymentRequested(); msg.GetRequestId() != repayment.Id.String() ||
		msg.GetExpectedLoanVersion() != 8 || msg.GetKind() != commonpb.RepaymentKind_REPAYMENT_KIND_EARLY_PARTIAL {
		t.Fatalf("invalid repayment event: %v", repaymentEvent)
	}
	card := loanJSON[common.Loan](t, f.get(t, path, "client", 200))
	if card.AvailableLimit.AmountKopecks != 200 || card.PrincipalOutstanding.AmountKopecks != snapshot.Loan.PrincipalOutstanding.AmountKopecks {
		t.Fatalf("acceptance changed bank financial state: %+v", card)
	}
	page := loanJSON[common.RepaymentPage](t, f.get(t, path+"/repayments", "client", 200))
	if len(page.Items) != 1 || page.Items[0].Id != repayment.Id {
		t.Fatalf("accepted request missing from loan history: %+v", page)
	}

	snapshot.Loan.Version = 9
	snapshot.Repayments = []*commonpb.Repayment{{
		Id: repayment.Id.String(), LoanId: snapshot.Loan.Id, RequestedAt: timestamppb.New(repayment.RequestedAt),
		Amount: repaymentEvent.GetRepaymentRequested().GetAmount(),
		Kind:   repaymentEvent.GetRepaymentRequested().GetKind(), Status: commonpb.RepaymentStatus_REPAYMENT_STATUS_POSTED,
	}}
	f.project(t, snapshot, true)
	replay := f.post(path+"/repayments", repaymentBody, "client", key, `"8"`)
	assertLoanStatus(t, replay, 202)
	if got := loanJSON[common.Repayment](t, replay); got.Id != repayment.Id || got.Status != common.RepaymentStatusPENDING ||
		replay.Header().Get("ETag") != `"8"` {
		t.Fatalf("idempotent response changed: %+v", got)
	}
	assertLoanStatus(t, f.post(path+"/repayments", strings.Replace(repaymentBody, "100", "0", 1), "client", key, `"8"`), 409)
	assertLoanStatus(t, f.post(path+"/repayments", repaymentBody, "client", uuid.NewString(), `"8"`), 409)
	page = loanJSON[common.RepaymentPage](t, f.get(t, path+"/repayments", "client", 200))
	if len(page.Items) != 1 || page.Items[0].Status != common.RepaymentStatusPOSTED {
		t.Fatalf("bank result missing: %+v", page)
	}
	f.assertCommandCounts(t, snapshot.Loan.Id, 2, 1)
}

func TestLoanCommandConcurrentRetriesAndRollbackIntegration(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	f.project(t, snapshot, true)
	path := loansPath + "/" + snapshot.Loan.Id + "/repayments"
	key := uuid.NewString()
	var requests sync.WaitGroup
	var responses [2]*httptest.ResponseRecorder
	for i := range responses {
		requests.Go(func() {
			responses[i] = f.post(path, repaymentBody, "client", key, `"1"`)
		})
	}
	requests.Wait()
	assertLoanStatus(t, responses[0], 202)
	assertLoanStatus(t, responses[1], 202)
	first, second := loanJSON[common.Repayment](t, responses[0]), loanJSON[common.Repayment](t, responses[1])
	if first.Id != second.Id {
		t.Fatalf("concurrent retries produced two request IDs: %v %v", first.Id, second.Id)
	}
	if _, err := f.db.Exec(t.Context(), `ALTER TABLE outbox ADD CONSTRAINT reject_test_repayment CHECK (event_type <> 'RepaymentRequested') NOT VALID`); err != nil {
		t.Fatal(err)
	}
	assertLoanStatus(t, f.post(path, repaymentBody, "client", uuid.NewString(), `"1"`), 500)
	f.assertCommandCounts(t, snapshot.Loan.Id, 1, 1)
}

func (f loanFixture) post(path, body, token, key, version string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, path, strings.NewReader(body))
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Idempotency-Key", key)
	if version != "" {
		req.Header.Set("If-Match", version)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	return w
}

func assertLoanStatus(t *testing.T, response *httptest.ResponseRecorder, want int) {
	t.Helper()
	if response.Code != want {
		t.Fatalf("got status %d, want %d: %s", response.Code, want, response.Body)
	}
}

func (f loanFixture) commandEvent(t *testing.T, loanID string, sequence int64) *eventspb.Event {
	t.Helper()
	var payload []byte
	if err := f.db.QueryRow(t.Context(), `
		SELECT payload FROM outbox WHERE aggregate_type = 'Loan' AND aggregate_id = $1 AND aggregate_version = $2`,
		loanID, sequence).Scan(&payload); err != nil {
		t.Fatal(err)
	}
	var event eventspb.Event
	if err := proto.Unmarshal(payload, &event); err != nil {
		t.Fatal(err)
	}
	if event.AggregateType != "Loan" || event.AggregateId != loanID || event.AggregateVersion != sequence {
		t.Fatalf("invalid loan event envelope: %v", &event)
	}
	return &event
}

func (f loanFixture) assertCommandCounts(t *testing.T, id string, commands, pending int) {
	t.Helper()
	var sequence, accepted, events, requests int
	if err := f.db.QueryRow(t.Context(), `
		SELECT command_version,
		  (SELECT count(*) FROM client_loan_commands WHERE loan_id = $1),
		  (SELECT count(*) FROM outbox WHERE loan_id = $1),
		  (SELECT count(*) FROM client_loan_pending_requests WHERE loan_id = $1)
		FROM client_loans WHERE id = $1`, id).Scan(&sequence, &accepted, &events, &requests); err != nil {
		t.Fatal(err)
	}
	if sequence != commands || accepted != commands || events != commands || requests != pending {
		t.Fatalf("loan command counts: sequence=%d accepted=%d events=%d pending=%d", sequence, accepted, events, requests)
	}
}

func TestLoanStrictCommandBodiesIntegration(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	snapshot.Loan.Version = 1
	f.project(t, snapshot, true)
	base := loansPath + "/" + snapshot.Loan.Id
	for _, body := range []string{`null`, `{}`, `{"amount":{"amount_kopecks":100,"currency":"RUB"},"unknown":true}`, `{"amount":{"amount_kopecks":100,"currency":"RUB"}} {}`, `{"amount":{"amount_kopecks":100,"currency":"RUB"},"kind":"EARLY_FULL"}`} {
		response := f.post(base+"/tranche-requests", body, "client", uuid.NewString(), `"1"`)
		expected := 400
		if body == `{}` {
			expected = 422
		}
		if response.Code != expected {
			t.Fatalf("tranche body %s: %d %s", body, response.Code, response.Body.String())
		}
	}
}
