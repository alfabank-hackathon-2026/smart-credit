package scoringrepository

import "testing"

func TestScoringAuditReason(t *testing.T) {
	for _, tc := range []struct {
		status     string
		errorCode  string
		wantReason string
	}{
		{"ASSESSED", "", ""},
		{"INSUFFICIENT_DATA", "", "BASELINE_INSUFFICIENT_DATA"},
		{"UNSUPPORTED_INPUT", "", "BASELINE_UNSUPPORTED_INPUT"},
		{"TECHNICAL_ERROR", "SCORING_UNAVAILABLE", "SCORING_UNAVAILABLE"},
	} {
		t.Run(tc.status+tc.errorCode, func(t *testing.T) {
			status, errorCode := tc.status, tc.errorCode
			gotReason := scoringAuditReason(&status, &errorCode, "")
			if gotReason != tc.wantReason {
				t.Fatalf("audit reason = %q, want %q", gotReason, tc.wantReason)
			}
		})
	}
}
