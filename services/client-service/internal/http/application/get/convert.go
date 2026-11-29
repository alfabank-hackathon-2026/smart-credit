package get

import (
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated"
	producthttp "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/product"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
)

func ToResponse(value model.Application) generated.ClientApplication {
	response := generated.ClientApplication{
		Id:                 value.ID,
		DraftFields:        value.DraftFields,
		ProductId:          value.ProductID,
		ProductVersion:     value.ProductVersion,
		Company:            companyProfile(value.Company),
		RequirementsPlan:   profile.PlanHTTP(value.RequirementsPlan),
		Status:             common.ClientStatus(value.Status),
		StageLabel:         value.StageLabel,
		NextAction:         value.NextAction,
		AllowedActions:     allowedActions(value.AllowedActions),
		Documents:          documents(value.Documents),
		CreatedAt:          value.CreatedAt,
		UpdatedAt:          value.UpdatedAt,
		Version:            value.Version,
		PurposeDescription: &value.PurposeDescription,
		LoanId:             value.LoanID,
	}
	if value.ProductSnapshot != nil {
		product := producthttp.ToAPI(*value.ProductSnapshot)
		response.ProductSnapshot = &product
	}
	if len(value.Securities) > 0 {
		response.Securities = &value.Securities
	}
	if value.Form != nil {
		response.Form = &generated.ApplicationForm{
			Amount:             common.Money{AmountKopecks: value.Form.AmountKopecks, Currency: common.MoneyCurrencyRUB},
			TermMonths:         value.Form.TermMonths,
			Purpose:            common.PurposeTag(value.Form.Purpose),
			PurposeDescription: &value.Form.PurposeDescription,
			CreditRequest:      value.Form.CreditRequest,
		}
	}
	if value.PendingAction != nil {
		pending := common.ClientApplicationPendingAction(*value.PendingAction)
		response.PendingAction = &pending
	}
	if value.PublicReason != nil {
		response.PublicReason = value.PublicReason
	}
	if value.InfoRequest != nil {
		response.InfoRequest = infoRequest(value.InfoRequest)
	}
	if value.Offer != nil {
		response.Offer = offer(value.Offer)
	}
	return response
}

func companyProfile(v model.Company) common.CompanyProfile { return profile.ToHTTP(v) }

func allowedActions(values []string) []common.ClientApplicationAllowedActions {
	result := make([]common.ClientApplicationAllowedActions, len(values))
	for i, value := range values {
		result[i] = common.ClientApplicationAllowedActions(value)
	}
	return result
}

func documents(values []model.ApplicationDocument) []common.DocumentMetadata {
	result := make([]common.DocumentMetadata, len(values))
	for i, value := range values {
		result[i] = common.DocumentMetadata{
			Id:           value.ID,
			DocumentType: common.DocumentType(value.DocumentType),
			FileName:     value.FileName,
			Sha256:       value.Sha256,
			IsMock:       value.IsMock,
			UploadedAt:   value.UploadedAt, ContentType: &value.ContentType, SizeBytes: &value.SizeBytes,
			RequirementId: value.RequirementID, CoveragePeriod: profile.CoverageHTTP(value.CoverageFrom, value.CoverageTo),
		}
	}
	return result
}

func infoRequest(value *model.ApplicationInfoRequest) *common.InfoRequest {
	fields := make([]common.InfoField, len(value.RequiredFields))
	for i, field := range value.RequiredFields {
		fields[i] = common.InfoField(field)
	}
	documentTypes := make([]common.DocumentType, len(value.RequiredDocumentTypes))
	for i, documentType := range value.RequiredDocumentTypes {
		documentTypes[i] = common.DocumentType(documentType)
	}
	return &common.InfoRequest{
		Id:                    value.ID,
		Message:               value.Message,
		RequiredFields:        fields,
		RequiredDocumentTypes: documentTypes,
		CreatedAt:             value.CreatedAt,
		Requirements:          profile.RequirementsHTTP(value.Requirements),
	}
}

func offer(value *model.ApplicationOffer) *common.Offer {
	return &common.Offer{
		Id:                 value.ID,
		Kind:               common.OfferKind(value.Kind),
		ProductId:          value.ProductID,
		ProductVersion:     value.ProductVersion,
		ProductName:        value.ProductName,
		Amount:             common.Money{AmountKopecks: value.AmountKopecks, Currency: common.MoneyCurrencyRUB},
		TermMonths:         value.TermMonths,
		RateBps:            value.RateBps,
		Explanation:        value.Explanation,
		ExpiresAt:          value.ExpiresAt,
		CreditTerms:        value.CreditTerms,
		SourceCounteroffer: value.SourceCounteroffer,
	}
}
