package loanrepository_test

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	repository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	outbox "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/outbox"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

type fixture struct {
	db             *pgxpool.Pool
	r              *repository.Repository
	tx             *transaction.Manager
	u              *servicing.UseCase
	loan, app, org uuid.UUID
}

func setup(t *testing.T, mode string, amount int64, rate int, options ...func(*domain.Terms, time.Time)) *fixture {
	t.Helper()
	url := os.Getenv("BANK_DATABASE_URL")
	if url == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, e := pgxpool.New(ctx, url)
	if e != nil {
		t.Fatal(e)
	}
	schema := "servicing_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, e = admin.Exec(ctx, "CREATE SCHEMA "+schema); e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		_, err := admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE")
		if err != nil {
			t.Error(err)
		}
		admin.Close()
	})
	cfg, e := pgxpool.ParseConfig(url)
	if e != nil {
		t.Fatal(e)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, e := pgxpool.NewWithConfig(ctx, cfg)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(pool.Close)
	files, e := filepath.Glob("../../../migrations/*.sql")
	if e != nil || len(files) == 0 {
		t.Fatal("migrations not found", e)
	}
	for _, file := range files {
		b, err := os.ReadFile(file)
		if err != nil {
			t.Fatal(err)
		}
		up := strings.Split(string(b), "-- +goose Down")[0]
		if _, err = pool.Exec(ctx, up); err != nil {
			t.Fatalf("%s: %v", file, err)
		}
	}
	f := &fixture{db: pool, r: repository.New(pool), tx: transaction.New(pool), app: uuid.New(), org: uuid.New()}
	f.u = servicing.New(f.r, f.tx)
	product, decision, offer := uuid.New(), uuid.New(), uuid.New()
	_, e = pool.Exec(ctx, `INSERT INTO cases(id,org_id,client_user_id,product_id,product_version,product_name,company_inn,company_name,company_snapshot,application_snapshot,requested_amount_kopecks,requested_term_months,purpose_tag,status,client_event_version)
 VALUES($1,$2,$3,$4,1,'Loan','7707083893','Borrower','{}','{}',$5,12,'WORKING_CAPITAL','SIGNING',1)`, f.app, f.org, uuid.New(), product, amount)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO decisions(id,case_id,actor_type,outcome) VALUES($1,$2,'SYSTEM','APPROVE')`, decision, f.app)
	if e != nil {
		t.Fatal(e)
	}
	terms := domain.SingleTerms()
	now := time.Now().UTC()
	if mode != "SINGLE" {
		terms.Mode = mode
		d := domain.Day(now.AddDate(0, 6, 0))
		terms.Deadline = &d
	}
	for _, option := range options {
		option(&terms, now)
	}
	b, e := json.Marshal(terms)
	if e != nil {
		t.Fatal(e)
	}
	_, e = pool.Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,product_name,amount_kopecks,term_months,rate_bps,status,expires_at,credit_terms,signed_at) VALUES($1,$2,$3,'OFFER',$4,1,'Loan',$5,12,$6,'SIGNED',now()+interval '1 day',$7,now())`, offer, f.app, decision, product, amount, rate, b)
	if e != nil {
		t.Fatal(e)
	}
	e = f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		var err error
		f.loan, err = servicing.OpenSigned(ctx, f.r, f.app, now, f.app.String())
		return err
	})
	if e != nil {
		t.Fatal(e)
	}
	return f
}

func (f *fixture) state(t *testing.T) *domain.State {
	t.Helper()
	s, e := f.u.Get(context.Background(), f.loan)
	if e != nil {
		t.Fatal(e)
	}
	return s
}

func (f *fixture) request(t *testing.T, kind string, amount int64) uuid.UUID {
	t.Helper()
	id := uuid.New()
	s := f.state(t)
	e := f.tx.WithinTransaction(context.Background(), func(ctx context.Context) error {
		s, err := f.r.Load(ctx, f.loan, true)
		if err != nil {
			return err
		}
		now, err := f.r.Now(ctx)
		if err != nil {
			return err
		}
		if err = s.Request(id, amount, kind, s.Loan.Version, now); err != nil {
			return err
		}
		s.Loan.Version++
		return f.r.Save(ctx, s, "TEST_REQUEST", uuid.Nil, id.String())
	})
	if e != nil {
		t.Fatalf("request v%d: %v", s.Loan.Version, e)
	}
	return id
}

func (f *fixture) decide(t *testing.T, id uuid.UUID, op string) servicing.Decision {
	t.Helper()
	outcome := "APPROVE"
	if op == "REPAYMENT" {
		outcome = "CONFIRM"
	}
	in := servicing.Decision{LoanID: f.loan, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: f.state(t).Loan.Version, Operation: op, Outcome: outcome}
	if _, e := f.u.Decide(context.Background(), in); e != nil {
		t.Fatal(e)
	}
	return in
}

func TestSinglePersistenceReplayAndImmutableLedger(t *testing.T) {
	f := setup(t, "SINGLE", 365000, 1000)
	ctx := context.Background()
	if e := f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	if e := f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	s := f.state(t)
	if s.Loan.TotalDisbursed.Amount != 365000 || len(s.Transactions) != 1 {
		t.Fatalf("%+v", s)
	}
	e := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		id, err := servicing.OpenSigned(ctx, f.r, f.app, time.Now(), "retry")
		if id != f.loan {
			t.Error("second loan")
		}
		return err
	})
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec(ctx, "UPDATE loan_transactions SET amount=amount WHERE loan_id=$1", f.loan); e == nil {
		t.Fatal("ledger mutable")
	}
	if _, e = f.db.Exec(ctx, "DELETE FROM loan_transactions WHERE loan_id=$1", f.loan); e == nil {
		t.Fatal("ledger deletable")
	}
	var loans, postings int
	if e = f.db.QueryRow(ctx, "SELECT (SELECT count(*) FROM loans),(SELECT count(*) FROM loan_transactions)").Scan(&loans, &postings); e != nil || loans != 1 || postings != 1 {
		t.Fatal(loans, postings, e)
	}
}

func TestLineLimitReplayAndConcurrentReserves(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	for _, a := range []int64{30000000, 20000000} {
		id := f.request(t, "TRANCHE", a)
		in := f.decide(t, id, "TRANCHE")
		in.Expected = 1
		if _, e := f.u.Decide(context.Background(), in); e != nil {
			t.Fatal("stale replay", e)
		}
		in.Outcome = "REJECT"
		in.Reason = "Отказ"
		if _, e := f.u.Decide(context.Background(), in); e == nil {
			t.Fatal("different body replay")
		}
	}
	id := f.request(t, "EARLY_PARTIAL", 10000000)
	f.decide(t, id, "REPAYMENT")
	s := f.state(t)
	if s.Loan.Available.Amount != 50000000 || s.Loan.Principal.Amount != 40000000 {
		t.Fatalf("%+v", s.Loan)
	}
	version := s.Loan.Version
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for n := 0; n < 2; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			event, id := uuid.New(), uuid.New()
			fingerprint := sha256.Sum256([]byte(id.String()))
			_, e := f.u.Receive(context.Background(), servicing.Command{EventID: event, LoanID: f.loan, OrgID: f.org, RequestID: id, CommandVersion: int64(n + 1), Expected: version, Amount: 40000000, Kind: "TRANCHE", Correlation: id.String(), Fingerprint: fingerprint[:]})
			errs <- e
		}(n)
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		if e != nil {
			t.Fatal(e)
		}
	}
	s = f.state(t)
	if s.Reserved() != 40000000 || s.Loan.Available.Amount != 10000000 {
		t.Fatalf("%+v", s)
	}
}

func TestAuditAndOutboxFailureRollback(t *testing.T) {
	for _, table := range []string{"loan_audit", "loan_outbox"} {
		t.Run(table, func(t *testing.T) {
			f := setup(t, "SINGLE", 365000, 1000)
			ctx := context.Background()
			_, e := f.db.Exec(ctx, fmt.Sprintf(`CREATE FUNCTION reject_write() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced write failure'; END $$; CREATE TRIGGER fail_write BEFORE INSERT ON %s FOR EACH ROW EXECUTE FUNCTION reject_write()`, table))
			if e != nil {
				t.Fatal(e)
			}
			if e = f.u.Tick(ctx, f.loan); e == nil {
				t.Fatal("failure did not abort")
			}
			s := f.state(t)
			if s.Loan.Principal.Amount != 0 || s.Tranches[0].Status != "PENDING" || s.Loan.Version != 1 {
				t.Fatalf("partial state %+v", s)
			}
			var count int
			if e = f.db.QueryRow(ctx, "SELECT count(*) FROM loan_transactions").Scan(&count); e != nil || count != 0 {
				t.Fatal(count, e)
			}
		})
	}
}

func TestConcurrentPaymentsNeverOverpay(t *testing.T) {
	f := setup(t, "SINGLE", 365000, 0)
	ctx := context.Background()
	if e := f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	ids := []uuid.UUID{f.request(t, "EARLY_FULL", 365000), f.request(t, "EARLY_FULL", 365000)}
	v := f.state(t).Loan.Version
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, id := range ids {
		wg.Add(1)
		go func(id uuid.UUID) {
			defer wg.Done()
			_, e := f.u.Decide(ctx, servicing.Decision{LoanID: f.loan, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: v, Operation: "REPAYMENT", Outcome: "CONFIRM"})
			errs <- e
		}(id)
	}
	wg.Wait()
	close(errs)
	var failures int
	for e := range errs {
		if e != nil {
			failures++
		}
	}
	s := f.state(t)
	if failures != 1 || s.Loan.Principal.Amount != 0 || len(s.Transactions) != 2 {
		t.Fatalf("failures=%d %+v", failures, s)
	}
}

func TestLoanOutboxOrderingAndLeaseFencing(t *testing.T) {
	f := setup(t, "SINGLE", 365000, 0)
	ctx := context.Background()
	if e := f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	r := outbox.NewLoan(f.db)
	first, ok, e := r.ClaimNext(ctx)
	if e != nil || !ok || first.AggregateVersion != 1 {
		t.Fatal(first, ok, e)
	}
	if _, ok, e = r.ClaimNext(ctx); e != nil || ok {
		t.Fatal("later version overtook leased version", ok, e)
	}
	if _, e = f.db.Exec(ctx, "UPDATE loan_outbox SET lease_until=now()-interval '1 second' WHERE event_id=$1", first.ID); e != nil {
		t.Fatal(e)
	}
	replacement, ok, e := r.ClaimNext(ctx)
	if e != nil || !ok {
		t.Fatal(e)
	}
	if ok, e = r.MarkPublished(ctx, first); e != nil || ok {
		t.Fatal("stale lease published", ok, e)
	}
	if ok, e = r.MarkPublished(ctx, replacement); e != nil || !ok {
		t.Fatal(ok, e)
	}
	second, ok, e := r.ClaimNext(ctx)
	if e != nil || !ok || second.AggregateVersion != 2 {
		t.Fatal(second, ok, e)
	}
}

func TestSecurityBlocksSingleAndReviewBelongsToCase(t *testing.T) {
	f := setup(t, "SINGLE", 365000, 0)
	ctx := context.Background()
	security, document := uuid.New(), uuid.New()
	s := f.state(t)
	s.Loan.Terms.SecurityRequirements = []domain.SecurityRequirement{{Kind: "GUARANTEE", Description: "Договор"}}
	raw, e := json.Marshal(s)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec(ctx, "UPDATE loans SET state=$2 WHERE id=$1", f.loan, raw); e != nil {
		t.Fatal(e)
	}
	item := domain.Security{Kind: "GUARANTEE", ProviderName: "Поручитель", Description: "Договор", DocumentIDs: []uuid.UUID{document}}
	raw, e = json.Marshal(item)
	if e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec(ctx, "INSERT INTO application_securities(id,application_id,position,kind,submission,status) VALUES($1,$2,0,'GUARANTEE',$3,'PENDING')", security, f.app, raw); e != nil {
		t.Fatal(e)
	}
	if _, e = f.db.Exec(ctx, `UPDATE cases SET documents_snapshot=jsonb_build_array(jsonb_build_object('document_id',$2::text,'document_type','GUARANTEE_AGREEMENT')) WHERE id=$1`, f.app, document); e != nil {
		t.Fatal(e)
	}
	if e = f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	if f.state(t).Loan.Principal.Amount != 0 {
		t.Fatal("unverified disbursement")
	}
	var v int64
	if e = f.db.QueryRow(ctx, "SELECT version FROM cases WHERE id=$1", f.app).Scan(&v); e != nil {
		t.Fatal(e)
	}
	in := servicing.SecurityReview{ApplicationID: f.app, SecurityID: uuid.New(), ActorID: uuid.New(), Key: uuid.New(), Expected: v, Status: "VERIFIED"}
	if _, e = f.u.Review(ctx, in); e == nil {
		t.Fatal("foreign security accepted")
	}
	in.SecurityID = security
	result, e := f.u.Review(ctx, in)
	if e != nil {
		t.Fatal(e)
	}
	if result.Version != v+1 {
		t.Fatal(result)
	}
	in.Expected = 1
	if _, e = f.u.Review(ctx, in); e != nil {
		t.Fatal("review replay", e)
	}
	if e = f.u.Tick(ctx, f.loan); e != nil {
		t.Fatal(e)
	}
	if f.state(t).Loan.Principal.Amount != 365000 {
		t.Fatal("verified disbursement missing")
	}
}

func TestForeignOrganizationAndOversizeSnapshotRollback(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	ctx := context.Background()
	_, e := f.u.Receive(ctx, servicing.Command{EventID: uuid.New(), LoanID: f.loan, OrgID: uuid.New(), RequestID: uuid.New(), CommandVersion: 1, Expected: 1, Amount: 1, Kind: "TRANCHE", Correlation: "foreign", Fingerprint: make([]byte, 32)})
	if e == nil {
		t.Fatal("foreign command accepted")
	}
	if f.state(t).Loan.Version != 1 {
		t.Fatal("foreign command mutated loan")
	}
	e = f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := f.r.Load(ctx, f.loan, true)
		if err != nil {
			return err
		}
		s.Loan.BorrowerName = strings.Repeat("x", 1048577)
		s.Loan.Version++
		return f.r.Save(ctx, s, "TEST_OVERSIZE", uuid.Nil, "oversize")
	})
	if e == nil {
		t.Fatal("oversize event persisted")
	}
	if f.state(t).Loan.Version != 1 {
		t.Fatal("oversize snapshot mutated loan")
	}
	var count int
	if e = f.db.QueryRow(ctx, "SELECT count(*) FROM loan_processed_events").Scan(&count); e != nil || count != 0 {
		t.Fatal(count, e)
	}
}

func TestBANK01SignedReplacementOfUnfundedLoan(t *testing.T) {
	f := setup(t, domain.ModeSingle, 100_000_000, 1800, func(terms *domain.Terms, now time.Time) {
		schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, now)
		if err != nil {
			t.Fatal(err)
		}
		terms.ScheduleDate = schedule.ScheduleDate
		terms.PaymentSchedule = schedule.Payments
	})
	old := f.state(t)
	now := time.Now().UTC()
	schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 80_000_000, TermMonths: 12, RateBPS: 1800}, now)
	if err != nil {
		t.Fatal(err)
	}
	cap := int64(9_300_000)
	terms := domain.SingleTerms()
	terms.ScheduleDate = schedule.ScheduleDate
	terms.PaymentSchedule = schedule.Payments
	terms.PaymentLimit = &cap
	raw, err := json.Marshal(terms)
	if err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	assertLimitLocked := func(amount int64) {
		t.Helper()
		_, err := f.db.Exec(ctx, "UPDATE loans SET limit_amount=$2,version=version+1 WHERE id=$1", f.loan, amount)
		var pgErr *pgconn.PgError
		if !errors.As(err, &pgErr) || pgErr.Code != "P0001" || pgErr.Message != "loan limit change requires an unfunded signed replacement" {
			t.Fatalf("expected protected limit, got %v", err)
		}
	}
	assertLimitLocked(110_000_000)
	err = f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		if _, err := transaction.QueryerFromContext(ctx, f.db).Exec(ctx, `UPDATE offers SET status='EXPIRED' WHERE case_id=$1 AND status='SIGNED'`, f.app); err != nil {
			return err
		}
		if _, err := transaction.QueryerFromContext(ctx, f.db).Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,product_name,amount_kopecks,term_months,rate_bps,status,expires_at,credit_terms,signed_at)
 SELECT $2,case_id,decision_id,kind,product_id,product_version,product_name,80000000,12,1800,'SIGNED',now()+interval '1 day',$3,now() FROM offers WHERE case_id=$1 LIMIT 1`, f.app, uuid.New(), raw); err != nil {
			return err
		}
		_, err := servicing.OpenSigned(ctx, f.r, f.app, now, "replacement-signed-by-client")
		return err
	})
	if err != nil {
		t.Fatal(err)
	}
	next := f.state(t)
	if next.Loan.ID != old.Loan.ID || next.Loan.Limit.Amount != 80_000_000 || len(next.Tranches) != 2 || next.Tranches[0].Status != domain.StatusRejected || next.Tranches[1].Status != domain.StatusPending {
		t.Fatalf("replacement lost audit state or did not update terms: %+v", next)
	}
	if err = f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		_, err := servicing.OpenSigned(ctx, f.r, f.app, now, "replacement-signed-by-client")
		return err
	}); err != nil {
		t.Fatal(err)
	}
	if replay := f.state(t); replay.Loan.Version != next.Loan.Version || len(replay.Tranches) != len(next.Tranches) {
		t.Fatal("replayed signature changed the loan")
	}
	if err = f.u.Tick(ctx, f.loan); err != nil {
		t.Fatal(err)
	}
	funded := f.state(t)
	if funded.Loan.TotalDisbursed.Amount != 80_000_000 {
		t.Fatal("replacement did not reach disbursement")
	}
	for _, p := range funded.Schedule {
		if p.PrincipalDue.Amount+p.InterestDue.Amount > cap {
			t.Fatal(p)
		}
	}
	assertLimitLocked(100_000_000)
	// Once money was disbursed this path cannot rewrite the financial agreement.
	if _, err = f.r.ReopenUnfunded(ctx, f.app, servicing.SignedOffer{LoanID: &f.loan, OrgID: f.org, Amount: 50_000_000, Months: 12, Rate: 1800, Terms: terms}, now, "must-not-rewrite-funded-loan"); err != nil {
		t.Fatal(err)
	}
	if got := f.state(t); got.Loan.Limit.Amount != 80_000_000 || got.Loan.TotalDisbursed.Amount != 80_000_000 {
		t.Fatal("funded loan changed")
	}
}
