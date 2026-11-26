package assessmenthandler

import (
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
)

func TestAssessmentFreshness(t *testing.T) {
	now := time.Date(2026, time.November, 26, 9, 0, 0, 0, time.UTC)
	for _, tt := range []struct {
		name, status, want string
		result             *assessment.Result
	}{
		{name: "manual review without assessment", status: "MANUAL_REVIEW", want: "NOT_RUN"},
		{name: "waiting for information", status: "NEEDS_INFO", want: "NOT_RUN"},
		{name: "scoring in progress", status: "SCORING", want: "PENDING"},
		{name: "recheck in progress", status: "VALIDATION", want: "PENDING"},
		{name: "manual review with result", status: "MANUAL_REVIEW", want: "CURRENT", result: &assessment.Result{ValidUntil: now.Add(time.Hour)}},
		{name: "expired result", status: "MANUAL_REVIEW", want: "STALE", result: &assessment.Result{ValidUntil: now}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if got := assessmentFreshness(tt.status, tt.result, now); got != tt.want {
				t.Fatalf("freshness = %q, want %q", got, tt.want)
			}
		})
	}
}
