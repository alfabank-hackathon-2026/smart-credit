package origination

import (
	"encoding/json"
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
)

func TestFinancialCollectionPreservesOtherPrivateFacts(t *testing.T) {
	secret := int64(125)
	preference := int64(900)
	s := assessment.Submission{SchemaVersion: 1, Financials: &assessment.FinancialInput{Currency: "RUB", InitialCashKopecks: &secret}, Preferences: assessment.Preferences{MaxPaymentKopecks: &preference}}
	if err := mergeFinancialAnswer(&s, "financials.months.2026-10.operating_receipts_kopecks", json.RawMessage(`1000`)); err != nil {
		t.Fatal(err)
	}
	if *s.Financials.InitialCashKopecks != secret || *s.Preferences.MaxPaymentKopecks != preference || *s.Financials.Months[0].Receipts != 1000 {
		t.Fatal("unrelated state overwritten")
	}
	for _, path := range []string{"financials.months.2026-10.provenance", "financials.months.invalid.taxes_kopecks", "financials.unknown", "company.revenue_12m"} {
		if mergeFinancialAnswer(&s, path, json.RawMessage(`1`)) == nil {
			t.Fatalf("accepted %s", path)
		}
	}
	if mergeFinancialAnswer(&s, "financials.initial_cash_kopecks", json.RawMessage(`-1`)) == nil {
		t.Fatal("negative cash accepted")
	}
}
