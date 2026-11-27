package assessment

import (
	"encoding/json"
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/creditcalc"
)

func purchaseSubmission(t *testing.T, need string) Submission {
	t.Helper()
	var s Submission
	if err := json.Unmarshal([]byte(`{"schema_version":1,"preferences":{"minimum_useful_amount_kopecks":100000000,"purchase_need":`+need+`}}`), &s); err != nil {
		t.Fatal(err)
	}
	return s
}

func TestPurchaseNeedRequiresExplicitOwnFundsAndConsistentStages(t *testing.T) {
	for _, need := range []string{
		`{"total_kopecks":500000000,"required_now_kopecks":280000000,"mode":"STAGED","confirmed":true}`,
		`{"total_kopecks":500000000,"required_now_kopecks":280000000,"own_funds_kopecks":0,"mode":"ALL_NOW","confirmed":true}`,
		`{"total_kopecks":500000000,"required_now_kopecks":600000000,"own_funds_kopecks":0,"mode":"STAGED","confirmed":true}`,
		`{"total_kopecks":500000000,"required_now_kopecks":280000000,"own_funds_kopecks":-1,"mode":"STAGED","confirmed":true}`,
		`{"total_kopecks":500000000,"required_now_kopecks":280000000,"own_funds_kopecks":0,"mode":"INVENTED","confirmed":true}`,
	} {
		t.Run(need, func(t *testing.T) {
			if err := ValidateSubmission(purchaseSubmission(t, need), 500000000); err == nil {
				t.Fatal("accepted unconfirmed or inconsistent purchase facts")
			}
		})
	}
}

func TestPurchaseNeedSurvivesJSONAndChangesSuitability(t *testing.T) {
	for _, tc := range []struct {
		name, need  string
		wantAllowed bool
	}{
		{"staged", `{"total_kopecks":500000000,"required_now_kopecks":280000000,"own_funds_kopecks":0,"mode":"STAGED","confirmed":true}`, true},
		{"all now", `{"total_kopecks":500000000,"required_now_kopecks":500000000,"own_funds_kopecks":0,"mode":"ALL_NOW","confirmed":true}`, false},
		{"own funds cover gap", `{"total_kopecks":500000000,"required_now_kopecks":500000000,"own_funds_kopecks":200000000,"mode":"ALL_NOW","confirmed":true}`, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			in := demoInput()
			in.RequestedAmount = 500000000
			in.RequestedTerm = 36
			in.Submission = purchaseSubmission(t, tc.need)
			encoded, err := json.Marshal(in.Submission)
			if err != nil {
				t.Fatal(err)
			}
			var decoded map[string]any
			if err = json.Unmarshal(encoded, &decoded); err != nil {
				t.Fatal(err)
			}
			if decoded["preferences"].(map[string]any)["purchase_need"] == nil {
				t.Fatal("purchase need lost on persistence/event JSON round trip")
			}
			if err = json.Unmarshal(encoded, &in.Submission); err != nil {
				t.Fatal(err)
			}
			_, err = CheckOffer(in, "demo-product", creditcalc.Terms{AmountKopecks: 300000000, TermMonths: 36, RateBPS: 1800})
			if (err == nil) != tc.wantAllowed {
				t.Fatalf("allowed=%v err=%v", tc.wantAllowed, err)
			}
			result := Evaluate(in)
			changed := in
			changed.Submission = purchaseSubmission(t, `{"total_kopecks":500000000,"required_now_kopecks":280000000,"own_funds_kopecks":0,"mode":"STAGED","confirmed":false}`)
			if IsCurrent(result, changed, in.AsOf) {
				t.Fatal("changed purchase need retained a current assessment")
			}
		})
	}
}
