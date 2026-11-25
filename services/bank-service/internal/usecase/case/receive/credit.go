package receive

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
)

func parseCreditRequest(p *commonpb.CreditRequest) (string, []domain.Security, error) {
	if p == nil {
		return "", nil, nil
	}
	mode := ""
	switch p.FinancingMode {
	case commonpb.FinancingMode_FINANCING_MODE_SINGLE:
		mode = "SINGLE"
	case commonpb.FinancingMode_FINANCING_MODE_NON_REVOLVING_LINE:
		mode = "NON_REVOLVING_LINE"
	default:
		return "", nil, ErrInvalidEvent
	}
	out := []domain.Security{}
	for _, s := range p.Securities {
		if s == nil || strings.TrimSpace(s.ProviderName) == "" || utf8.RuneCountInString(s.ProviderName) > 300 || strings.TrimSpace(s.Description) == "" || utf8.RuneCountInString(s.Description) > 1000 || s.ProviderInn != nil && !innPattern.MatchString(*s.ProviderInn) {
			return "", nil, ErrInvalidEvent
		}
		item := domain.Security{ProviderName: s.ProviderName, ProviderINN: s.ProviderInn, Description: s.Description, DocumentIDs: []uuid.UUID{}}
		switch s.Kind {
		case commonpb.SecurityKind_SECURITY_KIND_GUARANTEE:
			item.Kind = "GUARANTEE"
		case commonpb.SecurityKind_SECURITY_KIND_COLLATERAL:
			item.Kind = "COLLATERAL"
		default:
			return "", nil, ErrInvalidEvent
		}
		if s.CoverageAmount != nil {
			if s.CoverageAmount.Currency != "RUB" || s.CoverageAmount.AmountKopecks < 0 || s.CoverageAmount.AmountKopecks > domain.MaxMoney {
				return "", nil, ErrInvalidEvent
			}
			m := domain.RUB(s.CoverageAmount.AmountKopecks)
			item.Coverage = &m
		}
		seen := map[uuid.UUID]bool{}
		for _, raw := range s.DocumentIds {
			id, e := nonzeroUUID(raw)
			if e != nil || seen[id] {
				return "", nil, ErrInvalidEvent
			}
			seen[id] = true
			item.DocumentIDs = append(item.DocumentIDs, id)
		}
		out = append(out, item)
	}
	return mode, out, nil
}
