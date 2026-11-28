package loanrepository_test

import (
	"context"
	"testing"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

func attribute(t *testing.T, f *fixture) {
	t.Helper()
	ctx := context.Background()
	a := &partnerpb.Attribution{ApplicationId: f.app.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: timestamppb.Now(), Channel: partnerpb.Attribution_AGENT}
	if err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		return settlement.Capture(ctx, transaction.QueryerFromContext(ctx, f.db), a, "7707083893")
	}); err != nil {
		t.Fatal(err)
	}
}

func partnerPostings(t *testing.T, f *fixture) []*partnerpb.DisbursementPosted {
	t.Helper()
	rows, err := f.db.Query(context.Background(), `SELECT payload FROM partner_event_outbox WHERE aggregate_id=$1 ORDER BY id`, f.loan.String())
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	out := []*partnerpb.DisbursementPosted{}
	for rows.Next() {
		var b []byte
		if err = rows.Scan(&b); err != nil {
			t.Fatal(err)
		}
		e := new(partnerpb.PartnerEvent)
		if err = proto.Unmarshal(b, e); err != nil {
			t.Fatal(err)
		}
		p := e.GetDisbursementPosted()
		if p == nil {
			t.Fatalf("non-posting data sent to agent for loan: %v", e)
		}
		out = append(out, p)
	}
	if err = rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestPartnerEventsFollowPersistedLinePostingsOnly(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	attribute(t, f)
	if len(partnerPostings(t, f)) != 0 {
		t.Fatal("empty line earned commission")
	}
	for _, amount := range []int64{30000000, 20000000} {
		id := f.request(t, "TRANCHE", amount)
		before := len(partnerPostings(t, f))
		f.decide(t, id, "TRANCHE")
		if len(partnerPostings(t, f)) != before+1 {
			t.Fatal("confirmed tranche did not produce exactly one event")
		}
	}
	postings := partnerPostings(t, f)
	if postings[0].Amount.AmountKopecks != 30000000 || postings[1].Amount.AmountKopecks != 20000000 || postings[0].PostingId == postings[1].PostingId {
		t.Fatalf("bad tranche postings: %v", postings)
	}
	id := f.request(t, "EARLY_PARTIAL", 10000000)
	f.decide(t, id, "REPAYMENT")
	if len(partnerPostings(t, f)) != 2 {
		t.Fatal("repayment earned commission")
	}
	ctx := context.Background()
	if err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		s, err := f.r.Load(ctx, f.loan, true)
		if err != nil {
			return err
		}
		s.Loan.Version++
		return f.r.Save(ctx, s, "REPLAY_STATE", uuid.Nil, "replay")
	}); err != nil {
		t.Fatal(err)
	}
	if len(partnerPostings(t, f)) != 2 {
		t.Fatal("resaving history duplicated settlement posting")
	}
	if f.state(t).Loan.Principal.Amount != 40000000 {
		t.Fatal("servicing balance changed")
	}
}

func TestPartnerSingleDisbursementAndDirectLoan(t *testing.T) {
	for _, attributed := range []bool{true, false} {
		t.Run(map[bool]string{true: "partner", false: "direct"}[attributed], func(t *testing.T) {
			f := setup(t, "SINGLE", 30000000, 0)
			if attributed {
				attribute(t, f)
			}
			if err := f.u.Tick(context.Background(), f.loan); err != nil {
				t.Fatal(err)
			}
			if err := f.u.Tick(context.Background(), f.loan); err != nil {
				t.Fatal(err)
			}
			want := 0
			if attributed {
				want = 1
			}
			if got := len(partnerPostings(t, f)); got != want {
				t.Fatalf("got %d postings want %d", got, want)
			}
		})
	}
}

func TestPartnerPostingOutboxFailureRollsBackLoanAndJournal(t *testing.T) {
	f := setup(t, "NON_REVOLVING_LINE", 100000000, 0)
	attribute(t, f)
	id := f.request(t, "TRANCHE", 30000000)
	if _, err := f.db.Exec(context.Background(), `ALTER TABLE partner_event_outbox ADD CONSTRAINT reject_postings CHECK(aggregate_id<>'`+f.loan.String()+`')`); err != nil {
		t.Fatal(err)
	}
	// A use-case failure leaves the request pending and no immutable posting behind.
	in := f.state(t)
	_, err := f.u.Decide(context.Background(), servicing.Decision{LoanID: f.loan, RequestID: id, ActorID: uuid.New(), Key: uuid.New(), Expected: in.Loan.Version, Operation: "TRANCHE", Outcome: "APPROVE"})
	if err == nil {
		t.Fatal("injected failure ignored")
	}
	after := f.state(t)
	if after.Loan.TotalDisbursed.Amount != 0 || len(after.Transactions) != 0 || after.Loan.Version != in.Loan.Version {
		t.Fatal("posting or loan survived outbox rollback")
	}
}
