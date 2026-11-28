package settlement

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	admin, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "bank_settlement_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	if _, err = admin.Exec(ctx, "CREATE SCHEMA "+schema); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = admin.Exec(context.Background(), "DROP SCHEMA "+schema+" CASCADE"); admin.Close() })
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(ctx, cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(pool.Close)
	files, _ := filepath.Glob("../../migrations/*.sql")
	if len(files) == 0 {
		t.Fatal("migrations missing")
	}
	for _, file := range files {
		b, e := os.ReadFile(file)
		if e != nil {
			t.Fatal(e)
		}
		if _, e = pool.Exec(ctx, strings.Split(string(b), "-- +goose Down")[0]); e != nil {
			t.Fatalf("%s: %v", file, e)
		}
	}
	return pool
}

func request(payout, attempt, partner, statement string) *partnerpb.PartnerEvent {
	return &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: payout, AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: "test", Payload: &partnerpb.PartnerEvent_PayoutRequested{PayoutRequested: &partnerpb.PartnerPayoutRequested{PayoutId: payout, AttemptId: attempt, StatementId: statement, PartnerId: partner, Amount: &commonpb.Money{AmountKopecks: 750000, Currency: "RUB"}}}}
}

func lookup(payout, attempt string) *partnerpb.PartnerEvent {
	return &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: payout, AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: "test", Payload: &partnerpb.PartnerEvent_PayoutLookupRequested{PayoutLookupRequested: &partnerpb.PartnerPayoutLookupRequested{PayoutId: payout, AttemptId: attempt}}}
}

func account(t *testing.T, db *pgxpool.Pool, partner, mode string) {
	t.Helper()
	_, err := db.Exec(context.Background(), `INSERT INTO bank_partner_accounts(partner_id,account_number,bic,recipient_name,mock_mode) VALUES($1,$2,'044525593','Test partner',$3)`, partner, uuid.NewString(), mode)
	if err != nil {
		t.Fatal(err)
	}
}

func receive(t *testing.T, db *pgxpool.Pool, e *partnerpb.PartnerEvent) {
	t.Helper()
	if err := partnerevents.Receive(context.Background(), db, e, New().Apply); err != nil {
		t.Fatal(err)
	}
}

func money(t *testing.T, db *pgxpool.Pool, transfers int, balance int64) {
	t.Helper()
	var count int
	var sum int64
	if err := db.QueryRow(context.Background(), `SELECT (SELECT count(*) FROM bank_money_transfers),COALESCE((SELECT sum(balance_kopecks) FROM bank_partner_accounts),0)`).Scan(&count, &sum); err != nil {
		t.Fatal(err)
	}
	if count != transfers || sum != balance {
		t.Fatalf("transfers=%d balance=%d want %d/%d", count, sum, transfers, balance)
	}
}

func TestConcurrentPayoutDeliveriesAndLookupsSettleOneTransfer(t *testing.T) {
	db := database(t)
	partner, payout, attempt, statement := uuid.NewString(), uuid.NewString(), uuid.NewString(), uuid.NewString()
	account(t, db, partner, "CONFIRM")
	first := request(payout, attempt, partner, statement)
	var wg sync.WaitGroup
	errs := make(chan error, 16)
	for i := 0; i < 16; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			e := first
			if i%2 == 0 {
				e = request(payout, uuid.NewString(), partner, statement)
			}
			errs <- partnerevents.Receive(context.Background(), db, e, New().Apply)
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	receive(t, db, lookup(payout, attempt))
	receive(t, db, lookup(uuid.NewString(), uuid.NewString()))
	money(t, db, 1, 750000)
	// Same transport identity with a changed payload must fail, without moving money.
	conflict := proto.Clone(first).(*partnerpb.PartnerEvent)
	conflict.GetPayoutRequested().Amount.AmountKopecks++
	if err := partnerevents.Receive(context.Background(), db, conflict, New().Apply); err == nil {
		t.Fatal("conflicting event identity accepted")
	}
	money(t, db, 1, 750000)
	rows, err := db.Query(context.Background(), `SELECT payload FROM partner_event_outbox WHERE aggregate_id=$1`, payout)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		e := new(partnerpb.PartnerEvent)
		if err = proto.Unmarshal(b, e); err != nil {
			t.Fatal(err)
		}
		if e.GetPayoutResult().GetPaid().GetMockTransferId() == "" {
			t.Fatalf("result not confirmed: %v", e)
		}
	}
}

func TestFailedRetryUnknownLookupAndMissingAccount(t *testing.T) {
	db := database(t)
	partner, payout, statement := uuid.NewString(), uuid.NewString(), uuid.NewString()
	attempt := uuid.NewString()
	receive(t, db, request(payout, attempt, partner, statement))
	money(t, db, 0, 0)
	account(t, db, partner, "FAIL")
	receive(t, db, request(payout, uuid.NewString(), partner, statement))
	money(t, db, 0, 0)
	if _, err := db.Exec(context.Background(), `UPDATE bank_partner_accounts SET mock_mode='CONFIRM' WHERE partner_id=$1`, partner); err != nil {
		t.Fatal(err)
	}
	// Replay of failed attempt cannot turn it into another transfer.
	receive(t, db, request(payout, attempt, partner, statement))
	money(t, db, 0, 0)
	receive(t, db, request(payout, uuid.NewString(), partner, statement))
	money(t, db, 1, 750000)
	unknownPartner, unknownPayout := uuid.NewString(), uuid.NewString()
	account(t, db, unknownPartner, "UNKNOWN")
	unknownAttempt := uuid.NewString()
	receive(t, db, request(unknownPayout, unknownAttempt, unknownPartner, uuid.NewString()))
	receive(t, db, lookup(unknownPayout, unknownAttempt))
	money(t, db, 1, 750000)
	if _, err := db.Exec(context.Background(), `UPDATE bank_partner_accounts SET mock_mode='CONFIRM' WHERE partner_id=$1`, unknownPartner); err != nil {
		t.Fatal(err)
	}
	var unknownStatement string
	if err := db.QueryRow(context.Background(), `SELECT statement_id FROM bank_partner_transfers WHERE payout_id=$1`, unknownPayout).Scan(&unknownStatement); err != nil {
		t.Fatal(err)
	}
	receive(t, db, request(unknownPayout, uuid.NewString(), unknownPartner, unknownStatement))
	money(t, db, 1, 750000)
}

func TestTransferAndConfirmationOutboxRollBackTogether(t *testing.T) {
	db := database(t)
	partner := uuid.NewString()
	account(t, db, partner, "CONFIRM")
	if _, err := db.Exec(context.Background(), `ALTER TABLE partner_event_outbox ADD CONSTRAINT fail_publish CHECK(false)`); err != nil {
		t.Fatal(err)
	}
	e := request(uuid.NewString(), uuid.NewString(), partner, uuid.NewString())
	if err := partnerevents.Receive(context.Background(), db, e, New().Apply); err == nil {
		t.Fatal("injected outbox failure ignored")
	}
	money(t, db, 0, 0)
	var count int
	if err := db.QueryRow(context.Background(), `SELECT count(*) FROM partner_event_inbox`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("inbox persisted after rollback: %d %v", count, err)
	}
}

func TestQualificationReservesOneCompanyAcrossAgenciesAndIncludesClosedProducts(t *testing.T) {
	db := database(t)
	ctx := context.Background()
	fixed := time.Now().UTC().Add(-time.Minute)
	seed := func(inn string) *partnerpb.Attribution {
		a := &partnerpb.Attribution{ApplicationId: uuid.NewString(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: timestamppb.New(fixed), Channel: partnerpb.Attribution_AGENT}
		_, err := db.Exec(ctx, `INSERT INTO cases(id,org_id,client_user_id,product_id,product_version,product_name,company_inn,company_name,company_snapshot,application_snapshot,requested_amount_kopecks,requested_term_months,purpose_tag,status,client_event_version) VALUES($1,$2,$3,$4,1,'Test',$5,'Borrower','{}','{}',10000000,12,'WORKING_CAPITAL','SIGNING',1)`, a.ApplicationId, uuid.New(), uuid.New(), uuid.New(), inn)
		if err != nil {
			t.Fatal(err)
		}
		return a
	}
	a, b := seed("7701234560"), seed("7701234560")
	var wg sync.WaitGroup
	errs := make(chan error, 2)
	for _, a := range []*partnerpb.Attribution{a, b} {
		wg.Add(1)
		go func(a *partnerpb.Attribution) {
			defer wg.Done()
			errs <- pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return Capture(ctx, tx, a, "7701234560") })
		}(a)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	var eligible int
	if err := db.QueryRow(ctx, `SELECT count(*) FROM bank_partner_attributions WHERE eligible`).Scan(&eligible); err != nil || eligible != 1 {
		t.Fatalf("eligible=%d err=%v", eligible, err)
	}
	c := seed("7701234561")
	if _, err := db.Exec(ctx, `INSERT INTO bank_product_history(id,company_inn,product_kind,opened_at,closed_at) VALUES($1,'7701234561','ACCOUNT',$2,$3)`, uuid.New(), fixed.AddDate(-2, 0, 0), fixed.AddDate(-1, 0, 0)); err != nil {
		t.Fatal(err)
	}
	if err := pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { return Capture(ctx, tx, c, "7701234561") }); err != nil {
		t.Fatal(err)
	}
	var isEligible bool
	if err := db.QueryRow(ctx, `SELECT eligible FROM bank_partner_attributions WHERE application_id=$1`, c.ApplicationId).Scan(&isEligible); err != nil || isEligible {
		t.Fatalf("closed product qualified: %v %v", isEligible, err)
	}
	if len(BorrowerKey("7701234560")) != 64 || strings.Contains(BorrowerKey("7701234560"), "7701234560") {
		t.Fatal("borrower key exposed INN")
	}
}
