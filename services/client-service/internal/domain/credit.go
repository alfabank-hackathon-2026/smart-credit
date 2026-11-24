package domain

import (
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
)

func SecurityDocumentType(kind common.SecurityKind) common.DocumentType {
	switch kind {
	case common.GUARANTEE:
		return common.GUARANTEEAGREEMENT
	case common.COLLATERAL:
		return common.COLLATERALDOCUMENT
	default:
		return ""
	}
}

func validCreditRequest(request *common.CreditRequest) bool {
	if request == nil {
		return true
	}
	if !request.FinancingMode.Valid() || request.Securities == nil {
		return false
	}
	for _, security := range request.Securities {
		if !security.Kind.Valid() || !validSecurityText(security.ProviderName, 300) ||
			!validSecurityText(security.Description, 1000) || security.DocumentIds == nil {
			return false
		}
		if inn := security.ProviderInn; inn != nil && ((len(*inn) != 10 && len(*inn) != 12) || strings.Trim(*inn, "0123456789") != "") {
			return false
		}
		if amount := security.CoverageAmount; amount != nil && (amount.Currency != common.MoneyCurrencyRUB || amount.AmountKopecks < 0 || amount.AmountKopecks > maxSafeInteger) {
			return false
		}
		seen := make(map[uuid.UUID]struct{}, len(security.DocumentIds))
		for _, id := range security.DocumentIds {
			if _, duplicate := seen[id]; id == uuid.Nil || duplicate {
				return false
			}
			seen[id] = struct{}{}
		}
	}
	return true
}

func validSecurityText(value string, limit int) bool {
	return strings.TrimSpace(value) != "" && utf8.RuneCountInString(value) <= limit && !strings.ContainsRune(value, 0)
}
