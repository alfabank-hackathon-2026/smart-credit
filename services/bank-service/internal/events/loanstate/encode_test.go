package loanstate

import (
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func TestFullSnapshotAndSizeLimit(t *testing.T) {
	now := time.Now().UTC()
	s, e := domain.New(uuid.New(), uuid.New(), "Borrower", 365000, 12, 1000, domain.SingleTerms(), now)
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Disburse(s.Tranches[0].ID, now); e != nil {
		t.Fatal(e)
	}
	b, e := Encode(uuid.New(), s, "correlation", now)
	if e != nil {
		t.Fatal(e)
	}
	var event eventspb.Event
	if e = proto.Unmarshal(b, &event); e != nil {
		t.Fatal(e)
	}
	if event.AggregateType != "Loan" || event.AggregateVersion != 1 || event.GetLoanPublicStatePublished().GetLoan().GetPrincipalOutstanding().GetAmountKopecks() != 365000 {
		t.Fatal(&event)
	}
	s.Loan.BorrowerName = strings.Repeat("x", 1048577)
	if _, e = Encode(uuid.New(), s, "correlation", now); e == nil {
		t.Fatal("oversize snapshot accepted")
	}
}
