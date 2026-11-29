package settlement

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"math"
	"net/http/httptest"
	"reflect"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	partner "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentdelivery"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	api "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated/settlements"
)

func approvedDocumentStatement(t *testing.T, f *fixture, period string) partner.Statement {
	t.Helper()
	body := fmt.Sprintf(`{"partner_id":%q,"period":%q}`, f.partner, period)
	st := decode[partner.Statement](t, f.request("admin", "POST", "/backoffice/partner-settlements/statements", body, uuid.NewString(), ""), 201)
	return decode[partner.Statement](t, f.request("manager", "POST", "/agent/wallet/statements/"+st.Id.String()+"/approve", "", uuid.NewString(), etag(st.Version)), 200)
}

func startDocumentPayout(f *fixture, st partner.Statement, key string) *httptest.ResponseRecorder {
	return f.request("admin", "POST", "/backoffice/partner-settlements/statements/"+st.Id.String()+"/payout", "", key, etag(st.Version))
}

func documentPage(t *testing.T, f *fixture, p uuid.UUID) api.PayoutDocumentPage {
	t.Helper()
	return decode[api.PayoutDocumentPage](t, f.request("manager", "GET", "/agent/wallet/documents?payout_id="+p.String(), "", "", ""), 200)
}

func documentContent(f *fixture, id uuid.UUID) *httptest.ResponseRecorder {
	return f.request("manager", "GET", "/agent/wallet/documents/"+id.String()+"/content", "", "", "")
}

func countDocumentState(t *testing.T, f *fixture, payouts, documents, outbox int) {
	t.Helper()
	var p, d, o int
	if err := f.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM settlement_payouts),(SELECT count(*) FROM settlement_payout_documents),(SELECT count(*) FROM partner_event_outbox)`).Scan(&p, &d, &o); err != nil {
		t.Fatal(err)
	}
	if p != payouts || d != documents || o != outbox {
		t.Fatalf("payouts/documents/outbox=%d/%d/%d want %d/%d/%d", p, d, o, payouts, documents, outbox)
	}
}

func TestPayoutRequestDocumentSnapshotReplayAndTechnicalRetry(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(227272727)) // 110 bps, cumulative half-up => 25,000.00 RUB.
	empty := decode[api.PayoutDocumentPage](t, f.request("manager", "GET", "/agent/wallet/documents", "", "", ""), 200)
	if len(empty.Items) != 0 {
		t.Fatal("accrual produced a document")
	}
	st := approvedDocumentStatement(t, f, "2026-10")
	key := uuid.NewString()
	w := startDocumentPayout(f, st, key)
	p := decode[partner.Payout](t, w, 202)
	if p.Amount.AmountKopecks != 2500000 {
		t.Fatal(p.Amount)
	}
	replay := startDocumentPayout(f, st, key)
	if replay.Code != 202 || !reflect.DeepEqual(decode[partner.Payout](t, replay, 202), p) {
		t.Fatal("replay changed response")
	}
	if w := startDocumentPayout(f, st, uuid.NewString()); w.Code != 409 {
		t.Fatal(w.Body.String())
	}
	page := documentPage(t, f, p.Id)
	if len(page.Items) != 1 {
		t.Fatal(page)
	}
	d := page.Items[0]
	if d.Status != api.READY || d.Snapshot.Amount.AmountKopecks != 2500000 || d.PayoutId != p.Id || d.Snapshot.RecipientLegalName != "Agency" || d.Number != "PR-"+p.Id.String() {
		t.Fatalf("document %+v", d)
	}
	if len(d.Snapshot.Statements) != 1 || d.Snapshot.Statements[0].EntryNet.AmountKopecks != 2500000 || d.Snapshot.Statements[0].EntryCount != 1 {
		t.Fatal(d.Snapshot.Statements)
	}
	pdf := documentContent(f, d.Id)
	if pdf.Code != 200 || !documentdelivery.ValidPDFUpload(pdf.Body.Bytes()) || pdf.Header().Get("Content-Type") != "application/pdf" {
		t.Fatalf("PDF %d %s", pdf.Code, pdf.Body.String())
	}
	hash := sha256.Sum256(pdf.Body.Bytes())
	if d.Sha256 == nil || *d.Sha256 != hex.EncodeToString(hash[:]) || pdf.Header().Get("ETag") != `"`+*d.Sha256+`"` {
		t.Fatal("digest mismatch")
	}
	exec(t, f.db, `UPDATE settlement_partners SET legal_name='Changed agency' WHERE id=$1`, f.partner)
	f.apply(t, f.post(1000000))
	f.apply(t, f.event(&partnerpb.PartnerPayoutResult{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String(), Result: &partnerpb.PartnerPayoutResult_FailureReason{FailureReason: "test failure"}}))
	failed := decode[partner.Payout](t, f.request("manager", "GET", "/agent/wallet/payouts/"+p.Id.String(), "", "", ""), 200)
	retry := decode[partner.Payout](t, f.request("admin", "POST", "/backoffice/partner-settlements/payouts/"+p.Id.String()+"/retry", "", uuid.NewString(), etag(failed.Version)), 202)
	if retry.Id != p.Id || retry.AttemptId == p.AttemptId {
		t.Fatal(retry)
	}
	countDocumentState(t, f, 1, 1, 2)
	after := documentContent(f, d.Id)
	if after.Code != 200 || !bytes.Equal(after.Body.Bytes(), pdf.Body.Bytes()) {
		t.Fatal("document changed after profile change, accrual or retry")
	}
	if got := documentPage(t, f, p.Id).Items[0]; got.Snapshot.RecipientLegalName != "Agency" || !got.CreatedAt.Equal(d.CreatedAt) {
		t.Fatal(got)
	}
	// Reconciliation and duplicate bank outcomes must never create request documents.
	unknown := f.event(&partnerpb.PartnerPayoutResult{PayoutId: p.Id.String(), AttemptId: retry.AttemptId.String(), Result: &partnerpb.PartnerPayoutResult_UnknownReason{UnknownReason: "test unknown"}})
	f.apply(t, unknown)
	f.apply(t, unknown)
	unresolved := decode[partner.Payout](t, f.request("manager", "GET", "/agent/wallet/payouts/"+p.Id.String(), "", "", ""), 200)
	decode[partner.Payout](t, f.request("admin", "POST", "/backoffice/partner-settlements/payouts/"+p.Id.String()+"/reconcile", "", uuid.NewString(), etag(unresolved.Version)), 202)
	countDocumentState(t, f, 1, 1, 3)
}

func TestPayoutDocumentGenerationFailureRecovery(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(10000000))
	st := approvedDocumentStatement(t, f, "2026-10")
	f.s.RenderPayoutDocument = func(api.PayoutDocument) ([]byte, error) { return nil, errors.New("renderer unavailable") }
	key := uuid.NewString()
	p := decode[partner.Payout](t, startDocumentPayout(f, st, key), 202)
	d := documentPage(t, f, p.Id).Items[0]
	if d.Status != api.FAILED || d.Sha256 != nil {
		t.Fatal(d)
	}
	for i := 0; i < 2; i++ {
		if w := documentContent(f, d.Id); w.Code != 503 || !bytes.Contains(w.Body.Bytes(), []byte("DOCUMENT_GENERATION_FAILED")) {
			t.Fatal(w.Code, w.Body.String())
		}
	}
	decode[partner.Payout](t, startDocumentPayout(f, st, key), 202)
	countDocumentState(t, f, 1, 1, 1)
	exec(t, f.db, `UPDATE settlement_partners SET legal_name='Renamed after failure' WHERE id=$1`, f.partner)
	f.s.RenderPayoutDocument = nil
	first := documentContent(f, d.Id)
	if first.Code != 200 {
		t.Fatal(first.Code, first.Body.String())
	}
	recovered := documentPage(t, f, p.Id).Items[0]
	if recovered.Status != api.READY || recovered.Number != d.Number || recovered.Id != d.Id || recovered.Snapshot.RecipientLegalName != "Agency" {
		t.Fatal(recovered)
	}
	countDocumentState(t, f, 1, 1, 1)
	// READY files are served as stored even if the renderer subsequently breaks.
	f.s.RenderPayoutDocument = func(api.PayoutDocument) ([]byte, error) {
		t.Error("READY PDF was regenerated")
		return nil, errors.New("failed")
	}
	if w := documentContent(f, d.Id); w.Code != 200 || !bytes.Equal(w.Body.Bytes(), first.Body.Bytes()) {
		t.Fatal("repeat download changed bytes")
	}
	for _, q := range []string{`UPDATE settlement_payout_documents SET snapshot='{}' WHERE id=$1`, `UPDATE settlement_payout_documents SET content='broken'::bytea WHERE id=$1`, `UPDATE settlement_payout_documents SET number='different' WHERE id=$1`} {
		if _, err := f.db.Exec(t.Context(), q, d.Id); err == nil {
			t.Fatal("immutable document update accepted")
		}
	}
}

func TestPayoutDocumentConcurrentRequestsAndDownloads(t *testing.T) {
	for _, sameKey := range []bool{true, false} {
		t.Run(fmt.Sprint("sameKey=", sameKey), func(t *testing.T) {
			f := setup(t, true)
			f.apply(t, f.post(10000000))
			st := approvedDocumentStatement(t, f, "2026-10")
			key := uuid.NewString()
			var wg sync.WaitGroup
			responses := make(chan *httptest.ResponseRecorder, 8)
			for i := 0; i < 8; i++ {
				k := key
				if !sameKey {
					k = uuid.NewString()
				}
				wg.Go(func() { responses <- startDocumentPayout(f, st, k) })
			}
			wg.Wait()
			close(responses)
			accepted := 0
			var p partner.Payout
			for w := range responses {
				if w.Code == 202 {
					got := decode[partner.Payout](t, w, 202)
					if p.Id != uuid.Nil && p.Id != got.Id {
						t.Fatal("duplicate payout")
					}
					p = got
					accepted++
				} else if w.Code != 409 {
					t.Fatal(w.Code, w.Body.String())
				}
			}
			want := 1
			if sameKey {
				want = 8
			}
			if accepted != want {
				t.Fatal(accepted)
			}
			countDocumentState(t, f, 1, 1, 1)
			d := documentPage(t, f, p.Id).Items[0]
			content := make(chan *httptest.ResponseRecorder, 8)
			for i := 0; i < 8; i++ {
				wg.Go(func() { content <- documentContent(f, d.Id) })
			}
			wg.Wait()
			close(content)
			var first []byte
			for w := range content {
				if w.Code != 200 {
					t.Fatal(w.Code)
				}
				if first == nil {
					first = w.Body.Bytes()
				} else if !bytes.Equal(first, w.Body.Bytes()) {
					t.Fatal("download bytes differ")
				}
			}
		})
	}
}

func TestPayoutDocumentsAuthorizationAndRevocation(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(10000000))
	st := approvedDocumentStatement(t, f, "2026-10")
	p := decode[partner.Payout](t, startDocumentPayout(f, st, uuid.NewString()), 202)
	d := documentPage(t, f, p.Id).Items[0]
	foreign := uuid.New()
	exec(t, f.db, `INSERT INTO settlement_partners VALUES($1,'Foreign agency')`, foreign)
	exec(t, f.db, `INSERT INTO settlement_members VALUES($1,$2,'MANAGER',true)`, foreign, f.other)
	for _, token := range []string{"member", "origin", "other", "admin", "analyst", ""} {
		for _, path := range []string{"/agent/wallet/documents/" + d.Id.String() + "/content", "/agent/wallet/documents?payout_id=" + p.Id.String()} {
			w := f.request(token, "GET", path, "", "", "")
			want := 403
			if token == "other" {
				want = 404
			}
			if token == "" {
				want = 401
			}
			if w.Code != want {
				t.Fatalf("%s %s: %d %s", token, path, w.Code, w.Body.String())
			}
		}
	}
	foreignPage := decode[api.PayoutDocumentPage](t, f.request("other", "GET", "/agent/wallet/documents", "", "", ""), 200)
	if len(foreignPage.Items) != 0 {
		t.Fatal("foreign history leaked")
	}
	if w := documentContent(f, uuid.New()); w.Code != 404 {
		t.Fatal(w.Code)
	}
	adminPDF := f.request("admin", "GET", "/backoffice/partner-settlements/documents/"+d.Id.String()+"/content", "", "", "")
	if adminPDF.Code != 200 {
		t.Fatal(adminPDF.Code)
	}
	exec(t, f.db, `UPDATE settlement_members SET active=false WHERE agent_id=$1`, f.manager)
	if w := documentContent(f, d.Id); w.Code != 403 {
		t.Fatal(w.Code)
	}
}

func TestNewPayoutGetsNewDocumentAndHistory(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(10000000))
	st := approvedDocumentStatement(t, f, "2026-10")
	p := decode[partner.Payout](t, startDocumentPayout(f, st, uuid.NewString()), 202)
	first := documentPage(t, f, p.Id).Items[0]
	confirmed := f.event(&partnerpb.PartnerPayoutResult{PayoutId: p.Id.String(), AttemptId: p.AttemptId.String(), Result: &partnerpb.PartnerPayoutResult_Paid{Paid: &partnerpb.ConfirmedTransfer{MockTransferId: uuid.NewString(), ConfirmedAt: timestamppb.New(f.s.now())}}})
	f.apply(t, confirmed)
	f.apply(t, confirmed)
	f.s.Now = func() time.Time { return time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC) }
	event := f.post(20000000)
	event.GetDisbursementPosted().BusinessDate = "2026-11-05"
	f.apply(t, event)
	st2 := approvedDocumentStatement(t, f, "2026-11")
	p2 := decode[partner.Payout](t, startDocumentPayout(f, st2, uuid.NewString()), 202)
	second := documentPage(t, f, p2.Id).Items[0]
	if first.Id == second.Id || first.Number == second.Number || first.PayoutId == second.PayoutId || first.Snapshot.Amount.AmountKopecks != 110000 || second.Snapshot.Amount.AmountKopecks != 220000 {
		t.Fatal(first, second)
	}
	all := decode[api.PayoutDocumentPage](t, f.request("manager", "GET", "/agent/wallet/documents", "", "", ""), 200)
	if len(all.Items) != 2 {
		t.Fatal(all)
	}
	page := decode[api.PayoutDocumentPage](t, f.request("manager", "GET", "/agent/wallet/documents?limit=1", "", "", ""), 200)
	if len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatal(page)
	}
	next := decode[api.PayoutDocumentPage](t, f.request("manager", "GET", "/agent/wallet/documents?limit=1&cursor="+*page.NextCursor, "", "", ""), 200)
	if len(next.Items) != 1 || next.Items[0].Id == page.Items[0].Id || next.NextCursor != nil {
		t.Fatal(next)
	}
	if w := documentContent(f, first.Id); w.Code != 200 {
		t.Fatal(w.Code)
	}
	countDocumentState(t, f, 2, 2, 2) // No separate receipt document, even after PAID.
}

func TestPayoutDocumentCarryBasis(t *testing.T) {
	f := setup(t, true)
	f.apply(t, f.post(10000000))
	previous := partner.Statement{Id: uuid.New(), PartnerId: f.partner, Period: "2026-09", Status: statusCarriedForward, Version: 1, OpeningCarry: signed(0), Total: signed(-1000), OpenedAt: f.at}
	exec(t, f.db, `INSERT INTO settlement_statements VALUES($1,$2,$3,$4)`, previous.Id, f.partner, previous.Period, encode(previous))
	exec(t, f.db, `INSERT INTO settlement_entries(id,partner_id,application_id,case_id,component,amount,business_date,statement_id,payload) VALUES($1,$2,$3,$4,'ADJUSTMENT',-1000,'2026-09-01',$5,'{}')`, uuid.New(), f.partner, f.app, f.caseID, previous.Id)
	st := approvedDocumentStatement(t, f, "2026-10")
	p := decode[partner.Payout](t, startDocumentPayout(f, st, uuid.NewString()), 202)
	d := documentPage(t, f, p.Id).Items[0]
	if d.Snapshot.Amount.AmountKopecks != 109000 || len(d.Snapshot.Statements) != 2 || d.Snapshot.Statements[0].OpeningCarry.AmountKopecks != -1000 || d.Snapshot.Statements[1].Id != previous.Id {
		t.Fatal(d)
	}
}

func TestPayoutPDFAndExactRubles(t *testing.T) {
	for n, want := range map[int64]string{2500000: "25000,00 руб.", 1: "0,01 руб.", -1: "-0,01 руб.", -101: "-1,01 руб.", math.MaxInt64: "92233720368547758,07 руб.", math.MinInt64: "-92233720368547758,08 руб."} {
		if got := rubles(n); got != want {
			t.Fatalf("%d => %s", n, got)
		}
	}
	d := api.PayoutDocument{Id: uuid.New(), PayoutId: uuid.New(), Number: "PR-00000000-0000-0000-0000-000000000001", CreatedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC), Snapshot: api.PayoutDocumentSnapshot{Amount: money(2500000), RecipientLegalName: `ООО «Тестовое агентство»`, RecipientPartnerId: uuid.New(), BankName: "Демонстрационный банк Smart Credit", Basis: "Выплата партнёрского вознаграждения", RequisitesNote: "Реквизиты счёта не подтверждаются", RequestedAt: time.Date(2026, 11, 29, 12, 0, 0, 0, time.UTC), Statements: []api.PayoutDocumentStatement{{Id: uuid.New(), Period: "2026-10", EntryCount: 2, EntryNet: signed(2500000), OpeningCarry: signed(0), Total: signed(2500000)}}}}
	data, err := renderPayoutDocument(d)
	if err != nil || !documentdelivery.ValidPDFUpload(data) {
		t.Fatal(err)
	}
	again, err := renderPayoutDocument(d)
	if err != nil || !bytes.Equal(data, again) {
		t.Fatal("PDF generation is nondeterministic", err)
	}
}
