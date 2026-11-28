package loanrepository_test

import (
	"context"
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	servicing "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/loan"
)

func TestLoanLimitGuardRejectsUnsignedAndFundedChanges(t *testing.T) {
	for _, funded := range []bool{false, true} {
		name := "unfunded"
		if funded {
			name = "funded"
		}
		t.Run(name, func(t *testing.T) {
			f := setup(t, domain.ModeSingle, 100_000_000, 0)
			ctx := context.Background()
			if funded {
				if err := f.u.Tick(ctx, f.loan); err != nil {
					t.Fatal(err)
				}
			}
			before := f.state(t)
			err := f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
				s, e := f.r.Load(ctx, f.loan, true)
				if e != nil {
					return e
				}
				s.Loan.Limit = domain.RUB(120_000_000)
				s.Loan.Version++
				return f.r.Save(ctx, s, "UNAUTHORISED_LIMIT_CHANGE", uuid.New(), "guard-test")
			})
			if err == nil {
				t.Fatal("limit changed without an eligible signed replacement")
			}
			if after := f.state(t); !reflect.DeepEqual(before, after) {
				t.Fatal("rejected update changed loan state")
			}
			var limit int64
			if err = f.db.QueryRow(ctx, `SELECT limit_amount FROM loans WHERE id=$1`, f.loan).Scan(&limit); err != nil || limit != 100_000_000 {
				t.Fatalf("persisted limit=%d err=%v", limit, err)
			}
		})
	}
}

func TestSignedReplacementOutboxFailureRollsBackLimitScheduleAndOffer(t *testing.T) {
	f := setup(t, domain.ModeSingle, 100_000_000, 1800, func(terms *domain.Terms, now time.Time) {
		schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}, now)
		if err != nil {
			t.Fatal(err)
		}
		terms.ScheduleDate, terms.PaymentSchedule = schedule.ScheduleDate, schedule.Payments
	})
	ctx := context.Background()
	before := f.state(t)
	now := time.Now().UTC()
	schedule, err := creditcalc.BuildSchedule(creditcalc.Terms{AmountKopecks: 80_000_000, TermMonths: 12, RateBPS: 1800}, now)
	if err != nil {
		t.Fatal(err)
	}
	terms := domain.SingleTerms()
	terms.ScheduleDate, terms.PaymentSchedule = schedule.ScheduleDate, schedule.Payments
	raw, err := json.Marshal(terms)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.db.Exec(ctx, `CREATE FUNCTION reject_replacement_outbox() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'forced outbox failure'; END $$; CREATE TRIGGER fail_replacement_outbox BEFORE INSERT ON loan_outbox FOR EACH ROW EXECUTE FUNCTION reject_replacement_outbox()`); err != nil {
		t.Fatal(err)
	}
	err = f.tx.WithinTransaction(ctx, func(ctx context.Context) error {
		q := transaction.QueryerFromContext(ctx, f.db)
		if _, e := q.Exec(ctx, `UPDATE offers SET status='EXPIRED' WHERE case_id=$1 AND status='SIGNED'`, f.app); e != nil {
			return e
		}
		if _, e := q.Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,product_name,amount_kopecks,term_months,rate_bps,status,expires_at,credit_terms,signed_at)
   SELECT $2,case_id,decision_id,kind,product_id,product_version,product_name,80000000,12,1800,'SIGNED',now()+interval '1 day',$3,now() FROM offers WHERE case_id=$1 LIMIT 1`, f.app, uuid.New(), raw); e != nil {
			return e
		}
		_, e := servicing.OpenSigned(ctx, f.r, f.app, now, "replacement-rollback")
		return e
	})
	if err == nil {
		t.Fatal("injected outbox failure did not abort replacement")
	}
	if after := f.state(t); !reflect.DeepEqual(before, after) {
		t.Fatal("partial replacement survived rollback")
	}
	var limit int64
	var scheduleRows, requests, offers, audits int
	err = f.db.QueryRow(ctx, `SELECT limit_amount,(SELECT count(*) FROM loan_schedule WHERE loan_id=$1),(SELECT count(*) FROM loan_requests WHERE loan_id=$1),(SELECT count(*) FROM offers WHERE case_id=$2),(SELECT count(*) FROM loan_audit WHERE loan_id=$1) FROM loans WHERE id=$1`, f.loan, f.app).Scan(&limit, &scheduleRows, &requests, &offers, &audits)
	if err != nil || limit != 100_000_000 || scheduleRows != 12 || requests != 1 || offers != 1 || audits != 1 {
		t.Fatalf("partial replacement limit=%d schedule=%d requests=%d offers=%d audits=%d err=%v", limit, scheduleRows, requests, offers, audits, err)
	}
}
