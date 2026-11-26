package loanhandler

import (
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/domainerror"
)

func TestCursorSnapshotChangePrecedesOffsetBounds(t *testing.T) {
	limit := 2
	p, e := page([]int{1, 2, 3}, "test", 1, nil, &limit)
	if e != nil {
		t.Fatal(e)
	}
	cursor := p["next_cursor"].(string)
	_, e = page([]int{1}, "test", 2, &cursor, &limit)
	rule, ok := e.(*domainerror.Error)
	if !ok || rule.Status != 409 {
		t.Fatal("stale cursor must return 409", e)
	}
}
