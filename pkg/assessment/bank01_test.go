package assessment

import (
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

func bank01Input() (Input, FinancialSnapshot, RiskResult) {
	in := demoInput()
	in.AsOf = time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	in.RequestedTerm = 12
	in.Submission.Preferences.MaxPaymentKopecks = ptr(int64(9_300_000))
	p := &in.Products[0]
	p.RateABPS = 1800
	p.MinTerm = 12
	f := FinancialSnapshot{InitialCashKopecks: 1_000_000_000}
	for i := 0; i < 36; i++ {
		m := CashMonth{Period: in.AsOf.AddDate(0, i+1, 0).Format("2006-01"), CFADSKopecks: 100_000_000}
		f.Base = append(f.Base, m)
		f.Stress = append(f.Stress, m)
	}
	return in, f, RiskResult{Status: statusAssessed, Grade: "A"}
}

func TestBANK01LimitAndScenarios(t *testing.T) {
	in, f, risk := bank01Input()
	terms := creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}
	if _, err := checkTerms(in, f, risk, in.RequestedProductID, terms); err == nil || err.Error() != "PREFERRED_PAYMENT_EXCEEDED" {
		t.Fatalf("BANK-01 accepted: %v", err)
	}
	for _, limit := range []*int64{nil, ptr(int64(9_862_098)), ptr(int64(9_862_097))} {
		in.Submission.Preferences.MaxPaymentKopecks = limit
		c, err := checkTerms(in, f, risk, in.RequestedProductID, terms)
		if limit != nil && *limit == 9_862_097 {
			if err == nil {
				t.Fatal("one kopeck above cap accepted")
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		for i, p := range c.Schedule.Payments {
			if c.Base[i].NewDebtKopecks != p.PaymentKopecks || c.Stress[i].NewDebtKopecks != p.PaymentKopecks {
				t.Fatal("scenario diverges", i)
			}
		}
	}
}

func TestBANK01AlternativesAndUnknownLine(t *testing.T) {
	in, f, risk := bank01Input()
	candidates := Generate(in, f, risk)
	if len(candidates) == 0 {
		t.Fatal("expected affordable alternative")
	}
	for _, c := range candidates {
		for _, p := range c.Schedule.Payments {
			if p.PaymentKopecks > 9_300_000 {
				t.Fatalf("alternative bypassed ceiling: %+v", c)
			}
		}
	}
	in.FinancingMode = "NON_REVOLVING_LINE"
	if len(Generate(in, f, risk)) != 0 {
		t.Fatal("unknown line drawdowns received a fabricated schedule")
	}
	if _, err := checkTerms(in, f, risk, in.RequestedProductID, creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800}); err == nil || err.Error() != "LINE_SCHEDULE_UNDEFINED" {
		t.Fatal(err)
	}
}

func TestBANK01OldFinancialPolicyCannotBeConfirmed(t *testing.T) {
	in := demoInput()
	old := Evaluate(in)
	old.PolicyVersion = "sme-cashflow-policy-v2"
	if IsCurrent(old, in, in.AsOf) {
		t.Fatal("old annuity policy accepted as current")
	}
}

func TestBANK01CashScenariosRejectFirstPeriodGap(t *testing.T) {
	for _, scenario := range []string{"BASE", "STRESS"} {
		in, f, risk := bank01Input()
		in.Submission.Preferences.MaxPaymentKopecks = nil
		f.InitialCashKopecks = 0
		if scenario == "BASE" {
			f.Base[0].CFADSKopecks = 9_300_000
		} else {
			f.Stress[0].CFADSKopecks = 9_300_000
		}
		_, err := checkTerms(in, f, risk, in.RequestedProductID, creditcalc.Terms{AmountKopecks: 100_000_000, TermMonths: 12, RateBPS: 1800})
		if err == nil || err.Error() != scenario+"_CASH_GAP" {
			t.Fatal(scenario, err)
		}
	}
}

func TestBANK01RoundingTailIsAlsoLimited(t *testing.T) {
	in, f, risk := bank01Input()
	in.RequestedAmount = 10_001
	in.Products[0].MinAmount = 1
	in.Products[0].RateABPS = 0
	// 12 payments: 11*833 + 838. The first payment alone fits this cap.
	in.Submission.Preferences.MaxPaymentKopecks = ptr(int64(833))
	if _, err := checkTerms(in, f, risk, in.RequestedProductID, creditcalc.Terms{AmountKopecks: 10_001, TermMonths: 12, RateBPS: 0}); err == nil || err.Error() != "PREFERRED_PAYMENT_EXCEEDED" {
		t.Fatal(err)
	}
}
