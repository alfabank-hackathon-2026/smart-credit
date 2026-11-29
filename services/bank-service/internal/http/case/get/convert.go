package gethandler

import (
	"fmt"

	openapitypes "github.com/oapi-codegen/runtime/types"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	getcase "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/get"
)

func toResponse(output getcase.Output) generated.GetCase200JSONResponse {
	etag := fmt.Sprintf("\"%d\"", output.Case.Version)

	return generated.GetCase200JSONResponse{
		Body:    ToBankCase(output),
		Headers: generated.GetCase200ResponseHeaders{ETag: &etag},
	}
}

func ToBankCase(output getcase.Output) generated.BankCase {
	caseItem := output.Case
	actions := make([]generated.BankCaseAllowedActions, len(output.AllowedActions))
	for index, action := range output.AllowedActions {
		actions[index] = generated.BankCaseAllowedActions(action)
	}
	documentTypes := make([]common.DocumentType, len(caseItem.Application.DocumentTypes))
	for index, documentType := range caseItem.Application.DocumentTypes {
		documentTypes[index] = common.DocumentType(documentType)
	}
	documents := make([]common.DocumentMetadata, 0, len(caseItem.Documents))
	for _, document := range caseItem.Documents {
		converted := common.DocumentMetadata{
			Id: document.ID, DocumentType: common.DocumentType(document.DocumentType),
			FileName: document.FileName, Sha256: document.SHA256, ContentType: document.ContentType, SizeBytes: document.SizeBytes,
			UploadedAt: document.UploadedAt, IsMock: document.IsMock,
		}
		if document.RequirementID != "" {
			converted.RequirementId = &document.RequirementID
		}
		converted.CoveragePeriod = toDatePeriod(document.CoveragePeriod)
		documents = append(documents, converted)
	}
	triggeredRules := append([]string{}, caseItem.TriggeredRules...)

	result := generated.BankCase{
		SubmissionChannel: (*generated.BankCaseSubmissionChannel)(caseItem.SubmissionChannel),
		Id:                caseItem.ID,
		LoanId:            caseItem.LoanID,
		Status:            common.BankStatus(caseItem.Status),
		ProductId:         caseItem.ProductID,
		ProductName:       caseItem.ProductName,
		ProductVersion:    caseItem.ProductVersion,
		Company:           toCompany(caseItem.Company),
		Application: generated.SubmittedApplication{
			Amount:             rub(caseItem.Application.AmountKopecks),
			TermMonths:         caseItem.Application.TermMonths,
			Purpose:            common.PurposeTag(caseItem.Application.Purpose),
			PurposeDescription: &caseItem.Application.PurposeDescription,
			DocumentTypes:      documentTypes,
		},
		Documents:      documents,
		TriggeredRules: &triggeredRules,
		AssigneeId:     caseItem.AssigneeID,
		PublicReason:   caseItem.PublicReason,
		AllowedActions: actions,
		AuditVersion:   caseItem.AuditVersion,
		CreatedAt:      caseItem.CreatedAt,
		UpdatedAt:      caseItem.UpdatedAt,
		Version:        caseItem.Version,
	}
	result.Application.CreditRequest = toCreditRequest(caseItem.CreditRequest)
	securities := make([]common.SecurityItem, 0, len(caseItem.Securities))
	for _, item := range caseItem.Securities {
		securities = append(securities, toSecurity(item))
	}
	result.Securities = &securities
	if caseItem.CompanyV2 != nil {
		result.Company = toCompanyV2(caseItem.CompanyV2)
	}
	if caseItem.RequirementsPlan != nil {
		result.RequirementsPlan = toRequirementsPlan(caseItem.RequirementsPlan)
	}

	if caseItem.Checks != nil {
		result.Checks = toChecks(*caseItem.Checks)
	}
	if caseItem.Score != nil {
		result.Score = toScore(*caseItem.Score)
	}
	if caseItem.Recommendation != nil {
		value := generated.BankCaseRecommendation(*caseItem.Recommendation)
		result.Recommendation = &value
	}
	if caseItem.InfoRequest != nil {
		result.InfoRequest = toInfoRequest(*caseItem.InfoRequest)
	}
	if caseItem.Offer != nil {
		result.Offer = toOffer(*caseItem.Offer)
	}

	return result
}

func toCompany(company model.Company) common.CompanyProfile {
	return common.CompanyProfile{
		Inn:          company.INN,
		Name:         company.Name,
		Okved:        company.OKVED,
		RegisteredAt: openapitypes.Date{Time: company.RegisteredAt},
		Revenue12m:   moneyPointer(rub(company.Revenue12MKopecks)),
		Profit12m: &common.SignedMoney{
			AmountKopecks: company.Profit12MKopecks,
			Currency:      common.SignedMoneyCurrencyRUB,
		},
		Obligations: moneyPointer(rub(company.ObligationsKopecks)),
	}
}

func toChecks(checks model.Checks) *generated.Checks {
	result := &generated.Checks{
		CompanyStatus:   generated.ChecksCompanyStatus(checks.CompanyStatus),
		Okved:           checks.OKVED,
		TotalDebt:       rub(checks.TotalDebtKopecks),
		OverdueCount12m: checks.OverdueCount12M,
		MaxOverdueDays:  checks.MaxOverdueDays,
		BureauError:     checks.BureauError,
	}
	if checks.RegisteredAt != nil {
		result.RegisteredAt = &openapitypes.Date{Time: *checks.RegisteredAt}
	}

	return result
}

func toScore(score model.ScoreResult) *generated.ScoreResult {
	reasons := make([]generated.ScoreReason, len(score.Reasons))
	for index, reason := range score.Reasons {
		reasons[index] = generated.ScoreReason{
			Code:         generated.ScoreReasonCode(reason.Code),
			Description:  reason.Description,
			Direction:    generated.ScoreReasonDirection(reason.Direction),
			Contribution: reason.Contribution,
		}
	}

	issues := make([]generated.ScoreDataIssue, len(score.DataIssues))
	for index, issue := range score.DataIssues {
		issues[index] = generated.ScoreDataIssue{
			Code: generated.ScoreDataIssueCode(issue.Code), FieldPath: issue.FieldPath,
		}
	}

	factors := make([]generated.ScoreFactorContribution, len(score.FactorContributions))
	for index, factor := range score.FactorContributions {
		factors[index] = generated.ScoreFactorContribution{
			FactorName:  generated.ScoreFactorContributionFactorName(factor.FactorName),
			Points:      factor.Points,
			Description: factor.Description,
		}
	}

	result := &generated.ScoreResult{
		AssessmentStatus:     generated.ScoreResultAssessmentStatus(score.AssessmentStatus),
		Score:                score.Score,
		Grade:                generated.ScoreResultGrade(score.Grade),
		Reasons:              reasons,
		ModelVersion:         score.ModelVersion,
		FeatureSchemaVersion: score.FeatureSchemaVersion,
		DataIssues:           issues,
		BaselineScore:        score.BaselineScore,
		ConfigChecksum:       score.ConfigChecksum,
		AttemptId:            score.AttemptID,
		InputRevision:        score.InputRevision,
	}

	if score.AsOfDate != nil {
		result.AsOfDate = &openapitypes.Date{Time: *score.AsOfDate}
	}
	if score.FactorContributions != nil {
		result.FactorContributions = &factors
	}

	return result
}

func toInfoRequest(infoRequest model.InfoRequest) *common.InfoRequest {
	fields := make([]common.InfoField, len(infoRequest.RequiredFields))
	for index, field := range infoRequest.RequiredFields {
		fields[index] = common.InfoField(field)
	}
	documentTypes := make([]common.DocumentType, len(infoRequest.RequiredDocumentTypes))
	for index, documentType := range infoRequest.RequiredDocumentTypes {
		documentTypes[index] = common.DocumentType(documentType)
	}

	result := &common.InfoRequest{
		Id:                    infoRequest.ID,
		Message:               infoRequest.Message,
		RequiredFields:        fields,
		RequiredDocumentTypes: documentTypes,
		CreatedAt:             infoRequest.CreatedAt,
	}
	if len(infoRequest.Requirements) > 0 {
		items := toRequirements(infoRequest.Requirements)
		result.Requirements = &items
	}
	return result
}

func toOffer(offer model.Offer) *common.Offer {
	var source *common.CounterofferSource
	if offer.SourceNegotiationID != nil && offer.SourceProposalVersion != nil && offer.SourceDecisionID != nil {
		source = &common.CounterofferSource{NegotiationId: *offer.SourceNegotiationID, ProposalVersion: *offer.SourceProposalVersion, DecisionId: *offer.SourceDecisionID}
	}
	return &common.Offer{
		SourceCounteroffer: source,
		Id:                 offer.ID,
		CreditTerms:        toCreditTerms(offer.CreditTerms),
		Kind:               common.OfferKind(offer.Kind),
		ProductId:          offer.ProductID,
		ProductVersion:     offer.ProductVersion,
		ProductName:        offer.ProductName,
		Amount:             rub(offer.AmountKopecks),
		TermMonths:         offer.TermMonths,
		RateBps:            offer.RateBPS,
		ExpiresAt:          offer.ExpiresAt,
		Explanation:        offer.Explanation,
	}
}

func rub(amountKopecks int64) common.Money {
	return common.Money{
		AmountKopecks: amountKopecks,
		Currency:      common.MoneyCurrencyRUB,
	}
}

func moneyPointer(value common.Money) *common.Money { return &value }
