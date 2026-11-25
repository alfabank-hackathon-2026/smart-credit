package loanstate

import (
	"encoding/json"
	"fmt"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func prefix(m map[string]any, key, p string) {
	if v, ok := m[key].(string); ok {
		m[key] = p + v
	}
}

func terms(m map[string]any) {
	prefix(m, "financing_mode", "FINANCING_MODE_")
	prefix(m, "repayment_method", "REPAYMENT_METHOD_")
	prefix(m, "interest_day_count", "INTEREST_DAY_COUNT_")
	if rows, ok := m["security_requirements"].([]any); ok {
		for _, r := range rows {
			prefix(r.(map[string]any), "kind", "SECURITY_KIND_")
		}
	}
}

func securities(rows []any) {
	for _, r := range rows {
		m := r.(map[string]any)
		prefix(m, "kind", "SECURITY_KIND_")
		prefix(m, "status", "SECURITY_STATUS_")
	}
}

func convert(value any, target proto.Message, adjust func(map[string]any)) error {
	b, e := json.Marshal(value)
	if e != nil {
		return e
	}
	m := map[string]any{}
	if e = json.Unmarshal(b, &m); e != nil {
		return e
	}
	adjust(m)
	b, e = json.Marshal(m)
	if e != nil {
		return e
	}
	return protojson.Unmarshal(b, target)
}

func Terms(t domain.Terms) (*commonpb.CreditTerms, error) {
	p := new(commonpb.CreditTerms)
	e := convert(t, p, terms)
	return p, e
}

func Security(s domain.Security) (*commonpb.SecurityItem, error) {
	p := new(commonpb.SecurityItem)
	e := convert(s, p, func(m map[string]any) { prefix(m, "kind", "SECURITY_KIND_"); prefix(m, "status", "SECURITY_STATUS_") })
	return p, e
}

func Encode(id uuid.UUID, s *domain.State, correlation string, now time.Time) ([]byte, error) {
	p := new(eventspb.LoanPublicStatePublished)
	public := struct {
		OrgID        uuid.UUID         `json:"org_id"`
		Loan         domain.Loan       `json:"loan"`
		Schedule     []domain.Schedule `json:"schedule"`
		Tranches     []domain.Request  `json:"tranche_requests"`
		Repayments   []domain.Request  `json:"repayments"`
		Transactions []domain.Posting  `json:"transactions"`
	}{s.Loan.OrgID, s.Loan, s.Schedule, s.Tranches, s.Repayments, s.Transactions}
	e := convert(public, p, func(m map[string]any) {
		l := m["loan"].(map[string]any)
		prefix(l, "status", "LOAN_STATUS_")
		terms(l["terms"].(map[string]any))
		securities(l["securities"].([]any))
		if next, ok := l["next_payment"].(map[string]any); ok {
			prefix(next, "status", "SCHEDULE_STATUS_")
		}
		for _, spec := range []struct{ key, p string }{{"schedule", "SCHEDULE_STATUS_"}, {"tranche_requests", "TRANCHE_STATUS_"}, {"repayments", "REPAYMENT_STATUS_"}, {"transactions", ""}} {
			for _, v := range m[spec.key].([]any) {
				r := v.(map[string]any)
				if spec.p != "" {
					prefix(r, "status", spec.p)
				}
				if spec.key == "repayments" {
					prefix(r, "kind", "REPAYMENT_KIND_")
				}
				if spec.key == "transactions" {
					prefix(r, "kind", "LOAN_TRANSACTION_KIND_")
				}
			}
		}
	})
	if e != nil {
		return nil, fmt.Errorf("encode public loan snapshot: %w", e)
	}
	b, e := proto.Marshal(&eventspb.Event{EventId: id.String(), AggregateType: "Loan", AggregateId: s.Loan.ID.String(), AggregateVersion: s.Loan.Version, OccurredAt: timestamppb.New(now), CorrelationId: correlation, Payload: &eventspb.Event_LoanPublicStatePublished{LoanPublicStatePublished: p}})
	if e == nil && len(b) > 1048576 {
		e = domain.Invalid("EVENT_TOO_LARGE", "Публичный снимок превышает 1 MiB")
	}
	return b, e
}
