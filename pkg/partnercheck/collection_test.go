package partnercheck

import (
	"testing"
	"time"
)

func TestDocumentedScopeMatchesChecklistSelectors(t *testing.T) {
	for _, option := range Options(time.Date(2026, 11, 29, 0, 0, 0, 0, time.UTC)) {
		item := option.Item
		broad := ""
		if item.DocumentType != nil {
			broad = string(*item.DocumentType)
		}
		if item.FieldPath != nil {
			broad = *item.FieldPath
		}
		for _, scope := range [][]string{{item.RequirementId}, {broad}} {
			if !Allowed(scope, item) {
				t.Fatalf("scope %v did not authorize %s", scope, item.RequirementId)
			}
		}
		if Allowed(nil, item) || Allowed([]string{"unrelated"}, item) {
			t.Fatalf("unrelated scope authorized %s", item.RequirementId)
		}
	}
}
