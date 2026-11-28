package settlement

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	partner "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerevents"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/jwt"
)

func testDB(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AGENT_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("AGENT_TEST_DATABASE_URL required")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal(err)
	}
	schema := "settlement_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = db.Exec(context.Background(), `DROP SCHEMA `+pgx.Identifier{schema}.Sanitize()+` CASCADE`)
		db.Close()
	})
	if _, err = db.Exec(t.Context(), `CREATE SCHEMA `+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	files, err := filepath.Glob("../../migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, p := range files {
		b, err := os.ReadFile(p)
		if err != nil {
			t.Fatal(err)
		}
		up, _, _ := strings.Cut(string(b), "-- +goose Down")
		if _, err = db.Exec(t.Context(), up); err != nil {
			t.Fatalf("%s: %v", p, err)
		}
	}
	return db
}

type fakeVerifier map[string]jwt.Principal

func (v fakeVerifier) Verify(_ context.Context, token string) (jwt.Principal, error) {
	p, ok := v[token]
	if !ok {
		return p, fmt.Errorf("invalid")
	}
	return p, nil
}

type fixture struct {
	db                                                                *pgxpool.Pool
	s                                                                 *Service
	handler                                                           http.Handler
	app, caseID, partner, origin, member, manager, other, admin, loan uuid.UUID
	at                                                                time.Time
}

func setup(t *testing.T, confirm bool) *fixture {
	t.Helper()
	db := testDB(t)
	f := &fixture{db: db, s: New(db), app: uuid.New(), caseID: uuid.New(), partner: uuid.New(), origin: uuid.New(), member: uuid.New(), manager: uuid.New(), other: uuid.New(), admin: uuid.New(), loan: uuid.New(), at: time.Date(2026, 10, 1, 8, 0, 0, 0, time.UTC)}
	f.s.Now = func() time.Time { return time.Date(2026, 11, 1, 10, 0, 0, 0, time.UTC) }
	exec(t, db, `INSERT INTO settlement_partners VALUES($1,'Agency')`, f.partner)
	for _, m := range []struct {
		id   uuid.UUID
		role string
	}{{f.origin, "MEMBER"}, {f.member, "MEMBER"}, {f.manager, "MANAGER"}} {
		exec(t, db, `INSERT INTO settlement_members VALUES($1,$2,$3,true)`, f.partner, m.id, m.role)
	}
	for i := 0; i < 5; i++ {
		exec(t, db, `INSERT INTO settlement_financed_companies VALUES($1,$2,'2026-09-02')`, f.partner, fmt.Sprint("previous-", i))
	}
	f.handler = NewHandler(f.s, fakeVerifier{"manager": {UserID: f.manager, Role: "AGENT"}, "origin": {UserID: f.origin, Role: "AGENT"}, "member": {UserID: f.member, Role: "AGENT"}, "other": {UserID: f.other, Role: "AGENT"}, "admin": {UserID: f.admin, Role: "ADMIN"}, "analyst": {UserID: f.admin, Role: "ANALYST"}}).Wrap(http.NotFoundHandler())
	if confirm {
		f.confirm(t)
	}
	return f
}

func exec(t *testing.T, db *pgxpool.Pool, q string, args ...any) {
	t.Helper()
	if _, err := db.Exec(t.Context(), q, args...); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) confirm(t *testing.T) {
	t.Helper()
	tx, err := f.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	if err = f.s.ConfirmAttribution(t.Context(), tx, &partnerpb.Attribution{ApplicationId: f.app.String(), CaseId: f.caseID.String(), PartnerId: f.partner.String(), OriginatingAgentId: f.origin.String(), FixedAt: timestamppb.New(f.at), Channel: partnerpb.Attribution_AGENT}); err != nil {
		t.Fatal(err)
	}
	if err = tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) event(payload any) *partnerpb.PartnerEvent {
	e := &partnerpb.PartnerEvent{EventId: uuid.NewString(), AggregateId: f.app.String(), AggregateVersion: 1, OccurredAt: timestamppb.New(f.at)}
	switch p := payload.(type) {
	case *partnerpb.DisbursementPosted:
		e.Payload = &partnerpb.PartnerEvent_DisbursementPosted{DisbursementPosted: p}
	case *partnerpb.DisbursementReversed:
		e.Payload = &partnerpb.PartnerEvent_DisbursementReversed{DisbursementReversed: p}
	case *partnerpb.AcquisitionQualified:
		e.Payload = &partnerpb.PartnerEvent_AcquisitionQualified{AcquisitionQualified: p}
	case *partnerpb.PartnerPayoutResult:
		e.Payload = &partnerpb.PartnerEvent_PayoutResult{PayoutResult: p}
	}
	return e
}

func (f *fixture) post(amount int64) *partnerpb.PartnerEvent {
	return f.event(&partnerpb.DisbursementPosted{ApplicationId: f.app.String(), LoanId: f.loan.String(), PostingId: uuid.NewString(), Amount: &commonpb.Money{AmountKopecks: amount, Currency: "RUB"}, BusinessDate: "2026-10-05"})
}

func (f *fixture) aq() *partnerpb.PartnerEvent {
	return f.event(&partnerpb.AcquisitionQualified{ApplicationId: f.app.String(), BorrowerKey: "new-company", EligibleForNewCustomerBonus: true, FixedAt: timestamppb.New(f.at)})
}

func (f *fixture) apply(t *testing.T, e *partnerpb.PartnerEvent) {
	t.Helper()
	if err := partnerevents.Receive(t.Context(), f.db, e, f.s.Apply); err != nil {
		t.Fatal(err)
	}
}

func (f *fixture) request(token, method, path, body, key, version string) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, strings.NewReader(body))
	r.Header.Set("Authorization", "Bearer "+token)
	if key != "" {
		r.Header.Set("Idempotency-Key", key)
	}
	if version != "" {
		r.Header.Set("If-Match", version)
	}
	w := httptest.NewRecorder()
	f.handler.ServeHTTP(w, r)
	return w
}

func decode[T any](t *testing.T, w *httptest.ResponseRecorder, status int) T {
	t.Helper()
	if w.Code != status {
		t.Fatalf("status %d expected %d body=%s", w.Code, status, w.Body.String())
	}
	var v T
	if err := json.Unmarshal(w.Body.Bytes(), &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func wallet(t *testing.T, f *fixture) partner.WalletSummary {
	t.Helper()
	return decode[partner.WalletSummary](t, f.request("manager", "GET", "/agent/wallet", "", "", ""), 200)
}

func TestSettlementV2DurableReplayApprovalAndConfirmedPayment(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.aq())
	first := f.post(30000000)
	second := f.post(20000000)
	f.apply(t, first)
	f.apply(t, second)
	f.apply(t, first)
	first.EventId = uuid.NewString()
	f.apply(t, first)
	v := wallet(t, f)
	if v.Unsettled.AmountKopecks != 750000 || v.Paid.AmountKopecks != 0 {
		t.Fatalf("wallet %+v", v)
	}
	receipt := decode[partner.CaseCommission](t, f.request("origin", "GET", "/agent/wallet/cases/"+f.caseID.String(), "", "", ""), 200)
	if receipt.Tariff.RateBps != 110 || receipt.Earned.AmountKopecks != 750000 {
		t.Fatalf("receipt %+v", receipt)
	}
	closePath := "/backoffice/partner-settlements/statements"
	body := fmt.Sprintf(`{"partner_id":%q,"period":"2026-10"}`, f.partner)
	key := uuid.NewString()
	w := f.request("admin", "POST", closePath, body, key, "")
	s := decode[partner.Statement](t, w, 201)
	if s.Total.AmountKopecks != 750000 || s.Status != "REVIEW" {
		t.Fatalf("statement %+v", s)
	}
	replay := decode[partner.Statement](t, f.request("admin", "POST", closePath, body, key, ""), 201)
	if replay.Id != s.Id {
		t.Fatal("close replay changed id")
	}
	s = decode[partner.Statement](t, f.request("manager", "POST", "/agent/wallet/statements/"+s.Id.String()+"/approve", "", uuid.NewString(), etag(s.Version)), 200)
	if v := wallet(t, f); v.Payable.AmountKopecks != 750000 || v.Paid.AmountKopecks != 0 {
		t.Fatalf("approved %+v", v)
	}
	payoutPath := closePath + "/" + s.Id.String() + "/payout"
	p := decode[partner.Payout](t, f.request("admin", "POST", payoutPath, "", uuid.NewString(), etag(s.Version)), 202)
	if v := wallet(t, f); v.InTransfer.AmountKopecks != 750000 || v.Payable.AmountKopecks != 0 || v.Paid.AmountKopecks != 0 {
		t.Fatalf("pending %+v", v)
	}
	var outbox int
	exec(t, f.db, `SELECT 1`)
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM partner_event_outbox`).Scan(&outbox); err != nil || outbox != 1 {
		t.Fatalf("outbox %d %v", outbox, err)
	}
	paid := f.event(&partnerpb.PartnerPayoutResult{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String(), Result: &partnerpb.PartnerPayoutResult_Paid{Paid: &partnerpb.ConfirmedTransfer{MockTransferId: uuid.NewString(), ConfirmedAt: timestamppb.Now()}}})
	f.apply(t, paid)
	f.apply(t, paid)
	f.apply(t, f.event(&partnerpb.PartnerPayoutResult{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String(), Result: &partnerpb.PartnerPayoutResult_FailureReason{FailureReason: "late failure"}}))
	if v := wallet(t, f); v.Paid.AmountKopecks != 750000 || v.Payable.AmountKopecks != 0 || v.InTransfer.AmountKopecks != 0 || v.Unsettled.AmountKopecks != 0 {
		t.Fatalf("paid %+v", v)
	}
}

func TestPendingQualificationPostingAndHalfUpCumulativeRounding(t *testing.T) {
	f := setup(t, false)
	first := f.post(30000000)
	f.apply(t, first)
	f.apply(t, f.aq())
	var entries int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM settlement_entries`).Scan(&entries); err != nil || entries != 0 {
		t.Fatalf("premature entries %d %v", entries, err)
	}
	f.confirm(t)
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 530000 {
		t.Fatalf("after attribution %+v", v)
	}
	f.confirm(t)
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 530000 {
		t.Fatal(v)
	}
	// 50 kopecks at 110 bps => 0.55 rounds to one kopeck; cumulative
	// rounding keeps 100 kopecks at 1.10 equal to one kopeck.
	f.apply(t, f.post(50))
	f.apply(t, f.post(50))
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 530001 {
		t.Fatalf("rounding %+v", v)
	}
}

func TestQualificationArrivesAfterPostedCash(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(30000000))
	f.apply(t, f.post(20000000))
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 550000 {
		t.Fatal(v)
	}
	aq := f.aq()
	f.apply(t, aq)
	aq.EventId = uuid.NewString()
	f.apply(t, aq)
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 750000 {
		t.Fatal(v)
	}
}

func TestSettlementAuthAndStaleCommands(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(30000000))
	for _, token := range []string{"member", "origin", "other", "admin"} {
		if w := f.request(token, "GET", "/agent/wallet", "", "", ""); w.Code != 403 {
			t.Fatalf("wallet %s: %d", token, w.Code)
		}
	}
	for _, token := range []string{"member", "other"} {
		if w := f.request(token, "GET", "/agent/wallet/cases/"+f.caseID.String(), "", "", ""); w.Code != 404 && w.Code != 403 {
			t.Fatalf("receipt %s %d", token, w.Code)
		}
	}
	if w := f.request("analyst", "GET", "/backoffice/partner-settlements/statements", "", "", ""); w.Code != 403 {
		t.Fatal(w.Code)
	}
	body := fmt.Sprintf(`{"partner_id":%q,"period":"2026-10"}`, f.partner)
	key := uuid.NewString()
	s := decode[partner.Statement](t, f.request("admin", "POST", "/backoffice/partner-settlements/statements", body, key, ""), 201)
	if w := f.request("admin", "POST", "/backoffice/partner-settlements/statements", strings.Replace(body, "2026-10", "2026-09", 1), key, ""); w.Code != 409 {
		t.Fatal(w.Body.String())
	}
	if w := f.request("manager", "POST", "/agent/wallet/statements/"+s.Id.String()+"/approve", "", uuid.NewString(), `"999"`); w.Code != 409 {
		t.Fatal(w.Body.String())
	}
	// Removing a manager's current membership revokes replay access, too.
	approveKey := uuid.NewString()
	decode[partner.Statement](t, f.request("manager", "POST", "/agent/wallet/statements/"+s.Id.String()+"/approve", "", approveKey, etag(s.Version)), 200)
	exec(t, f.db, `UPDATE settlement_members SET active=false WHERE agent_id=$1`, f.manager)
	if w := f.request("manager", "POST", "/agent/wallet/statements/"+s.Id.String()+"/approve", "", approveKey, etag(s.Version)); w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestConcurrentDeliveryAndPeriodClose(t *testing.T) {
	f := setup(t, true)
	e := f.post(30000000)
	var wg sync.WaitGroup
	errs := make(chan error, 12)
	for i := 0; i < 12; i++ {
		wg.Add(1)
		go func() { defer wg.Done(); errs <- partnerevents.Receive(context.Background(), f.db, e, f.s.Apply) }()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		if err != nil {
			t.Fatal(err)
		}
	}
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 330000 {
		t.Fatal(v)
	}
	body := fmt.Sprintf(`{"partner_id":%q,"period":"2026-10"}`, f.partner)
	results := make(chan int, 2)
	for i := 0; i < 2; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			results <- f.request("admin", "POST", "/backoffice/partner-settlements/statements", body, uuid.NewString(), "").Code
		}()
	}
	wg.Wait()
	close(results)
	counts := map[int]int{}
	for code := range results {
		counts[code]++
	}
	if counts[201] != 1 || counts[409] != 1 {
		t.Fatal(counts)
	}
}

func TestTechnicalReversalBonusThresholdAndAtomicOverdraw(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.aq())
	e := f.post(10000000)
	f.apply(t, e)
	reverse := func(n int64) *partnerpb.PartnerEvent {
		return f.event(&partnerpb.DisbursementReversed{ApplicationId: f.app.String(), LoanId: f.loan.String(), PostingId: uuid.NewString(), OriginalPostingId: e.GetDisbursementPosted().PostingId, Amount: &commonpb.Money{AmountKopecks: n, Currency: "RUB"}, BusinessDate: "2026-10-06", Reason: "technical correction"})
	}
	f.apply(t, reverse(1))
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 110000 {
		t.Fatal(v)
	}
	f.apply(t, f.post(1))
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 310000 {
		t.Fatal(v)
	}
	bad := reverse(10000000)
	if err := partnerevents.Receive(t.Context(), f.db, bad, f.s.Apply); err == nil {
		t.Fatal("over-reversed original")
	}
	var accepted bool
	if err := f.db.QueryRow(t.Context(), `SELECT EXISTS(SELECT FROM partner_event_inbox WHERE event_id=$1)`, bad.EventId).Scan(&accepted); err != nil || accepted {
		t.Fatalf("failed event accepted %v %v", accepted, err)
	}
	if v := wallet(t, f); v.Unsettled.AmountKopecks != 310000 {
		t.Fatal(v)
	}
}
