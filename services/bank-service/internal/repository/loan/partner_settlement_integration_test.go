package loanrepository_test

import (
	"context"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
)

func TestPartnerSettlementUsesOnlyPostedDisbursements(t *testing.T) {
	ctx := context.Background()
	f := setup(t, "NON_REVOLVING_LINE", 100_000_000, 0)
	fixed := timestamppb.New(time.Now().UTC().Add(-time.Hour))
	record := func(app, org uuid.UUID, inn string) *partnerpb.Attribution {
		t.Helper()
		a := &partnerpb.Attribution{ApplicationId: app.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: fixed, Channel: partnerpb.Attribution_AGENT}
		for range 2 {
			err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
				return settlement.CaptureApplication(ctx, transaction.QueryerFromContext(ctx, f.db), app, org, a, inn)
			})
			if err != nil {
				t.Fatal(err)
			}
		}
		return a
	}
	record(f.app, f.org, "7707083893")
	other := record(uuid.New(), f.org, "7707083893")
	if _, err := f.db.Exec(ctx, `INSERT INTO bank_product_history(id,company_inn,product_kind,opened_at,closed_at) VALUES($1,'7810755500','ACCOUNT',$2::timestamptz - interval '2 days',$2::timestamptz - interval '1 day')`, uuid.New(), fixed.AsTime()); err != nil {
		t.Fatal(err)
	}
	existing := record(uuid.New(), uuid.New(), "7810755500")
	for _, amount := range []int64{30_000_000, 20_000_000} {
		cmd := f.decide(t, f.request(t, "TRANCHE", amount), "TRANCHE")
		if _, err := f.u.Decide(ctx, cmd); err != nil {
			t.Fatal(err)
		}
	}
	f.decide(t, f.request(t, "EARLY_PARTIAL", 10_000_000), "REPAYMENT")
	state := f.state(t)
	if state.Loan.Available.Amount != 50_000_000 || state.Loan.Principal.Amount != 40_000_000 {
		t.Fatalf("available=%d principal=%d", state.Loan.Available.Amount, state.Loan.Principal.Amount)
	}
	qualifications, postings := readSettlementEvents(t, f.db)
	q := qualifications[f.app.String()]
	if len(qualifications) != 3 || !q.GetEligibleForNewCustomerBonus() || qualifications[other.ApplicationId].GetEligibleForNewCustomerBonus() || qualifications[existing.ApplicationId].GetEligibleForNewCustomerBonus() {
		t.Fatal("incorrect new-customer qualification")
	}
	if q.GetBorrowerKey() == "" || q.GetBorrowerKey() == f.org.String() || q.GetBorrowerKey() != qualifications[other.ApplicationId].GetBorrowerKey() || q.GetBorrowerKey() == qualifications[existing.ApplicationId].GetBorrowerKey() {
		t.Fatal("incorrect opaque borrower key")
	}
	if len(postings) != 2 {
		t.Fatalf("expected two tranche events, got %d", len(postings))
	}
	for _, tx := range state.Transactions {
		p := postings[tx.ID.String()]
		if tx.Kind != "DISBURSEMENT" {
			if p != nil {
				t.Fatal("repayment produced a disbursement event")
			}
			continue
		}
		if p.GetApplicationId() != f.app.String() || p.GetLoanId() != f.loan.String() || p.GetAmount().GetAmountKopecks() != tx.Amount.Amount || p.GetAmount().GetCurrency() != tx.Amount.Currency || p.GetBusinessDate() != tx.Date {
			t.Fatal("disbursement diverges from loan ledger")
		}
	}
}

func readSettlementEvents(t *testing.T, db *pgxpool.Pool) (map[string]*partnerpb.AcquisitionQualified, map[string]*partnerpb.DisbursementPosted) {
	t.Helper()
	rows, err := db.Query(t.Context(), `SELECT payload FROM partner_event_outbox WHERE topic='partner.settlements.bank' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	qualifications := map[string]*partnerpb.AcquisitionQualified{}
	postings := map[string]*partnerpb.DisbursementPosted{}
	for rows.Next() {
		var raw []byte
		if err := rows.Scan(&raw); err != nil {
			t.Fatal(err)
		}
		var event partnerpb.PartnerEvent
		if err := proto.Unmarshal(raw, &event); err != nil {
			t.Fatal(err)
		}
		if q := event.GetAcquisitionQualified(); q != nil {
			if qualifications[q.ApplicationId] != nil {
				t.Fatal("duplicate qualification")
			}
			qualifications[q.ApplicationId] = q
		} else if p := event.GetDisbursementPosted(); p != nil {
			if postings[p.PostingId] != nil {
				t.Fatal("duplicate disbursement")
			}
			postings[p.PostingId] = p
		} else {
			t.Fatal("unexpected settlement event")
		}
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return qualifications, postings
}
