package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/bankevents"
	loanhandler "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/loan"
	loanrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
	loanusecase "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/loan"
)

const loansPath = "/client/loans"

type loanFixture struct {
	db         *pgxpool.Pool
	projection *bankevents.Projection
	handler    http.Handler
	org        uuid.UUID
}

func newLoanFixture(t *testing.T) loanFixture {
	t.Helper()
	db := testutil.Postgres(t)
	org := uuid.New()
	repository := loanrepo.New(db)
	return loanFixture{
		db: db, projection: bankevents.NewProjection(db), org: org,
		handler: New(Params{
			Loans:    loanhandler.New(loanusecase.New(repository), loanusecase.NewWriter(repository)),
			Verifier: assistanceVerifier{org: org, otherOrg: uuid.New(), actor: uuid.New()},
		}),
	}
}

func TestLoanReadsAndVersionedPagination(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	id := snapshot.Loan.Id
	path := loansPath + "/" + id
	f.project(t, snapshot, true)
	other := bankLoanSnapshot(f.org)
	other.Loan.OpenedAt = timestamppb.New(snapshot.Loan.OpenedAt.AsTime().Add(time.Second))
	f.project(t, other, true)

	response := f.get(t, path, "client", 200)
	loan := loanJSON[common.Loan](t, response)
	if response.Header().Get("ETag") != `"1"` || loan.Id.String() != id || loan.ApplicationId.String() != snapshot.Loan.ApplicationId ||
		loan.Terms.FinancingMode != common.SINGLE || loan.Securities == nil || loan.NextPayment == nil {
		t.Fatalf("wrong loan card: %s", response.Body.String())
	}
	f.get(t, path, "", 401)
	f.get(t, path, "agent", 403)
	for _, suffix := range []string{"", "/schedule", "/repayments", "/tranche-requests", "/transactions"} {
		f.get(t, path+suffix, "other", 404)
	}
	f.get(t, loansPath+"?limit=101", "client", 400)
	f.get(t, loansPath+"?status=UNKNOWN", "client", 400)
	empty := loanJSON[common.LoanPage](t, f.get(t, loansPath, "other", 200))
	if empty.Items == nil || len(empty.Items) != 0 {
		t.Fatalf("expected empty loan list: %+v", empty)
	}

	first := loanJSON[common.LoanPage](t, f.get(t, loansPath+"?status=ACTIVE&limit=1", "client", 200))
	if len(first.Items) != 1 || first.Items[0].Id.String() != id || first.NextCursor == nil {
		t.Fatalf("first loan page: %+v", first)
	}
	next := loansPath + "?status=ACTIVE&limit=1&cursor=" + url.QueryEscape(*first.NextCursor)
	second := loanJSON[common.LoanPage](t, f.get(t, next, "client", 200))
	if len(second.Items) != 1 || second.Items[0].Id.String() != other.Loan.Id || second.NextCursor != nil {
		t.Fatalf("second loan page: %+v", second)
	}
	schedule := loanJSON[common.SchedulePage](t, f.get(t, path+"/schedule?limit=1", "client", 200))
	if len(schedule.Items) != 1 || schedule.Items[0].Id.String() != snapshot.Schedule[1].Id || schedule.NextCursor == nil {
		t.Fatalf("schedule is not sorted by date: %+v", schedule)
	}
	transactions := loanJSON[common.LoanTransactionPage](t, f.get(t, path+"/transactions", "client", 200))
	if len(transactions.Items) != 1 || transactions.Items[0].Id.String() != snapshot.Transactions[0].Id {
		t.Fatalf("wrong loan transactions: %+v", transactions)
	}

	snapshot.Loan.Version = 3
	snapshot.Loan.Status = commonpb.LoanStatus_LOAN_STATUS_OVERDUE
	f.project(t, snapshot, true)
	f.get(t, next, "client", 409)
	f.get(t, path+"/schedule?cursor="+url.QueryEscape(*schedule.NextCursor), "client", 409)
	snapshot.Loan.Version = 2
	snapshot.Loan.Status = commonpb.LoanStatus_LOAN_STATUS_ACTIVE
	f.project(t, snapshot, false)
	got := loanJSON[common.Loan](t, f.get(t, path, "client", 200))
	if got.Version != 3 || got.Status != common.LoanStatusOVERDUE {
		t.Fatalf("older snapshot changed loan: %+v", got)
	}
}

func TestLoanPendingRequestsSurviveUntilBankResult(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	f.project(t, snapshot, true)
	loanID := uuid.MustParse(snapshot.Loan.Id)
	path := loansPath + "/" + loanID.String()
	trancheID, repaymentID := uuid.New(), uuid.New()
	at := snapshot.Loan.OpenedAt.AsTime()
	amount := common.Money{Currency: common.MoneyCurrencyRUB, AmountKopecks: 100}
	for _, pending := range []struct {
		kind string
		id   uuid.UUID
		body any
	}{
		{"TRANCHE", trancheID, common.TrancheRequest{Id: trancheID, LoanId: loanID, Status: common.TrancheRequestStatusPENDING, Amount: amount, RequestedAt: at}},
		{"REPAYMENT", repaymentID, common.Repayment{Id: repaymentID, LoanId: loanID, Status: common.RepaymentStatusPENDING, Amount: amount, RequestedAt: at, Kind: common.RepaymentKindSCHEDULED}},
	} {
		if _, err := f.db.Exec(t.Context(), `INSERT INTO client_loan_pending_requests (loan_id, request_id, kind, payload) VALUES ($1,$2,$3,$4)`,
			loanID, pending.id, pending.kind, pending.body); err != nil {
			t.Fatal(err)
		}
	}
	bankTranche := &commonpb.TrancheRequest{
		Id: trancheID.String(), LoanId: loanID.String(), RequestedAt: timestamppb.New(at),
		Amount: &commonpb.Money{Currency: "RUB", AmountKopecks: 100}, Status: commonpb.TrancheStatus_TRANCHE_STATUS_PENDING,
	}
	snapshot.Loan.Version = 2
	snapshot.TrancheRequests = []*commonpb.TrancheRequest{bankTranche}
	f.project(t, snapshot, true)
	tranches := loanJSON[common.TrancheRequestPage](t, f.get(t, path+"/tranche-requests", "client", 200))
	if len(tranches.Items) != 1 || tranches.Items[0].Status != common.TrancheRequestStatusPENDING {
		t.Fatalf("bank PENDING should be shown once: %+v", tranches)
	}
	snapshot.Loan.Version = 3
	snapshot.TrancheRequests = nil
	f.project(t, snapshot, true)
	tranches = loanJSON[common.TrancheRequestPage](t, f.get(t, path+"/tranche-requests", "client", 200))
	repayments := loanJSON[common.RepaymentPage](t, f.get(t, path+"/repayments", "client", 200))
	if len(tranches.Items) != 1 || tranches.Items[0].Id != trancheID || len(repayments.Items) != 1 || repayments.Items[0].Id != repaymentID {
		t.Fatalf("snapshot lost local PENDING: %+v %+v", tranches, repayments)
	}

	bankTranche.Status = commonpb.TrancheStatus_TRANCHE_STATUS_DISBURSED
	snapshot.TrancheRequests = []*commonpb.TrancheRequest{bankTranche}
	snapshot.Repayments = []*commonpb.Repayment{{
		Id: repaymentID.String(), LoanId: loanID.String(), RequestedAt: timestamppb.New(at), Amount: bankTranche.Amount,
		Kind: commonpb.RepaymentKind_REPAYMENT_KIND_SCHEDULED, Status: commonpb.RepaymentStatus_REPAYMENT_STATUS_POSTED,
	}}
	snapshot.Loan.Version = 4
	f.project(t, snapshot, true)
	tranches = loanJSON[common.TrancheRequestPage](t, f.get(t, path+"/tranche-requests", "client", 200))
	repayments = loanJSON[common.RepaymentPage](t, f.get(t, path+"/repayments", "client", 200))
	var pendingCount int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM client_loan_pending_requests WHERE loan_id = $1`, loanID).Scan(&pendingCount); err != nil {
		t.Fatal(err)
	}
	if pendingCount != 0 || len(tranches.Items) != 1 || tranches.Items[0].Status != common.TrancheRequestStatusDISBURSED ||
		len(repayments.Items) != 1 || repayments.Items[0].Status != common.RepaymentStatusPOSTED {
		t.Fatalf("wrong reconciled requests: %+v %+v, pending: %d", tranches, repayments, pendingCount)
	}
}

func bankLoanSnapshot(org uuid.UUID) *eventspb.LoanPublicStatePublished {
	opened := timestamppb.New(time.Date(2026, 11, 24, 12, 0, 0, 123456789, time.UTC))
	amount := &commonpb.Money{Currency: "RUB", AmountKopecks: 1000}
	zero := &commonpb.Money{Currency: "RUB"}
	makeSchedule := func(date string) *commonpb.ScheduleEntry {
		return &commonpb.ScheduleEntry{
			Id: uuid.NewString(), DueDate: date, Status: commonpb.ScheduleStatus_SCHEDULE_STATUS_PLANNED,
			PrincipalDue: amount, InterestDue: zero, PrincipalPaid: zero, InterestPaid: zero,
		}
	}
	payment := makeSchedule("2026-12-24")
	id := uuid.NewString()
	return &eventspb.LoanPublicStatePublished{
		OrgId: org.String(),
		Loan: &commonpb.Loan{
			Id: id, ApplicationId: uuid.NewString(), OrgId: org.String(), BorrowerName: "Тестовая компания", Version: 1,
			Status: commonpb.LoanStatus_LOAN_STATUS_ACTIVE, OpenedAt: opened, MaturityDate: "2027-11-24", AsOfDate: "2026-11-24",
			Terms: &commonpb.CreditTerms{
				FinancingMode:    commonpb.FinancingMode_FINANCING_MODE_SINGLE,
				RepaymentMethod:  commonpb.RepaymentMethod_REPAYMENT_METHOD_DIFFERENTIATED,
				InterestDayCount: commonpb.InterestDayCount_INTEREST_DAY_COUNT_ACT_365_FIXED,
			},
			LimitAmount: amount, AvailableLimit: zero, TotalDisbursed: amount, PrincipalOutstanding: amount,
			AccruedInterest: zero, OverdueInterest: zero, OverduePrincipal: zero, NextPayment: payment,
		},
		Schedule: []*commonpb.ScheduleEntry{makeSchedule("2027-01-24"), payment},
		Transactions: []*commonpb.LoanTransaction{{
			Id: uuid.NewString(), LoanId: id, Amount: amount, PrincipalComponent: amount, InterestComponent: zero,
			Kind: commonpb.LoanTransactionKind_LOAN_TRANSACTION_KIND_DISBURSEMENT, BusinessDate: "2026-11-24", PostedAt: opened,
		}},
	}
}

func (f loanFixture) project(t *testing.T, snapshot *eventspb.LoanPublicStatePublished, want bool) {
	t.Helper()
	event := &eventspb.Event{
		EventId: uuid.NewString(), CorrelationId: uuid.NewString(), OccurredAt: timestamppb.Now(),
		AggregateType: "Loan", AggregateId: snapshot.Loan.Id, AggregateVersion: snapshot.Loan.Version,
		Payload: &eventspb.Event_LoanPublicStatePublished{LoanPublicStatePublished: snapshot},
	}
	got, err := f.projection.Execute(t.Context(), event)
	if err != nil || got != want {
		t.Fatalf("project loan snapshot: got %v, want %v: %v", got, want, err)
	}
}

func (f loanFixture) get(t *testing.T, path, token string, status int) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, path, nil)
	if token != "" {
		req.Header.Set("Authorization", "Bearer "+token)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, req)
	if w.Code != status {
		t.Fatalf("%s: got %d, want %d: %s", path, w.Code, status, w.Body.String())
	}
	return w
}

func loanJSON[T any](t *testing.T, w *httptest.ResponseRecorder) T {
	t.Helper()
	var response T
	if err := json.Unmarshal(w.Body.Bytes(), &response); err != nil {
		t.Fatal(err)
	}
	return response
}

func TestLoanScheduleSameDateKeepsStableIDsIntegration(t *testing.T) {
	f := newLoanFixture(t)
	snapshot := bankLoanSnapshot(f.org)
	snapshot.Schedule[1].DueDate = snapshot.Schedule[0].DueDate
	f.project(t, snapshot, true)
	path := loansPath + "/" + snapshot.Loan.Id + "/schedule?limit=1"
	first := loanJSON[common.SchedulePage](t, f.get(t, path, "client", 200))
	if len(first.Items) != 1 || first.NextCursor == nil {
		t.Fatalf("first page: %+v", first)
	}
	next := loanJSON[common.SchedulePage](t, f.get(t, path+"&cursor="+*first.NextCursor, "client", 200))
	if len(next.Items) != 1 || first.Items[0].Id == next.Items[0].Id || !first.Items[0].DueDate.Equal(next.Items[0].DueDate.Time) {
		t.Fatalf("same-date entries collapsed: %+v %+v", first.Items, next.Items)
	}
}
