package application

import (
	"slices"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func validateCreditRequest(request *common.CreditRequest, product productSnapshotJSON, documents []model.ApplicationDocument, requireDocuments bool, invalid error) error {
	modes := product.FinancingModes
	if request == nil {
		if requireDocuments && len(modes) > 0 && !slices.Contains(modes, common.SINGLE) {
			return domain.InvalidFields(invalid, "Выберите режим финансирования для этого продукта.")
		}
		return nil
	}
	if len(modes) == 0 {
		modes = []common.FinancingMode{common.SINGLE}
	}
	if !slices.Contains(modes, request.FinancingMode) {
		return domain.InvalidFields(invalid, "Выбранный режим финансирования недоступен для этого продукта.")
	}
	for _, security := range request.Securities {
		if !slices.Contains(product.SecurityKinds, security.Kind) {
			return domain.InvalidFields(invalid, "Выбранный вид обеспечения недоступен для этого продукта.")
		}
		if requireDocuments && len(security.DocumentIds) == 0 {
			return domain.InvalidFields(invalid, "Приложите документ по каждому виду обеспечения.")
		}
		documentType := string(domain.SecurityDocumentType(security.Kind))
		for _, id := range security.DocumentIds {
			if !slices.ContainsFunc(documents, func(document model.ApplicationDocument) bool {
				return document.ID == id && document.DocumentType == documentType
			}) {
				return domain.InvalidFields(invalid, "Документы обеспечения должны относиться к этой заявке и соответствовать виду обеспечения.")
			}
		}
	}
	return nil
}

func creditRequestProto(request *common.CreditRequest) *commonpb.CreditRequest {
	if request == nil {
		return nil
	}
	result := &commonpb.CreditRequest{
		FinancingMode: commonpb.FinancingMode(commonpb.FinancingMode_value["FINANCING_MODE_"+string(request.FinancingMode)]),
		Securities:    make([]*commonpb.SecuritySubmission, 0, len(request.Securities)),
	}
	for _, security := range request.Securities {
		submission := &commonpb.SecuritySubmission{
			Kind:         commonpb.SecurityKind(commonpb.SecurityKind_value["SECURITY_KIND_"+string(security.Kind)]),
			ProviderName: security.ProviderName, ProviderInn: security.ProviderInn, Description: security.Description,
			DocumentIds: make([]string, 0, len(security.DocumentIds)),
		}
		if amount := security.CoverageAmount; amount != nil {
			submission.CoverageAmount = &commonpb.Money{AmountKopecks: amount.AmountKopecks, Currency: string(amount.Currency)}
		}
		for _, id := range security.DocumentIds {
			submission.DocumentIds = append(submission.DocumentIds, id.String())
		}
		result.Securities = append(result.Securities, submission)
	}
	return result
}
