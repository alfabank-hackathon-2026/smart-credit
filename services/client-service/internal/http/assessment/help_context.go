package assessmenthandler

import (
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"strings"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

type applicationLoader func(context.Context, uuid.UUID, uuid.UUID, bool, bool) (model.Application, error)

func (h *Handler) authority(ctx context.Context, id, org uuid.UUID, version int64, raw []byte, v *assistanthelp.View) error {
	if h.loadApplication == nil {
		return nil
	}
	app, err := h.loadApplication(ctx, org, id, true, true)
	if err != nil {
		return err
	}
	return applyApplication(ctx, app, version, raw, v)
}

func applyApplication(ctx context.Context, app model.Application, version int64, raw []byte, v *assistanthelp.View) error {
	if app.Version != version {
		return assistanthelp.ErrExpired
	}
	var input assessment.Submission
	if len(raw) > 0 {
		if err := json.Unmarshal(raw, &input); err != nil {
			return err
		}
	}
	v.RequirementsPlan = app.RequirementsPlan
	if r := app.InfoRequest; r != nil && len(r.Requirements) == 0 {
		v.LegacyRequiredTypes = append([]string{}, r.RequiredDocumentTypes...)
	} else if app.InfoRequest == nil && app.RequirementsPlan == nil && app.ProductSnapshot != nil {
		v.LegacyRequiredTypes = append([]string{}, app.ProductSnapshot.RequiredDocumentTypes...)
	}
	v.Preferences = &input.Preferences
	fields, blocker := draftGuidance(app)
	v.DraftBlocker = blocker
	allowed := app.AllowedActions
	if principal, ok := middleware.Client(ctx); ok && !principal.CanSubmit {
		allowed = slices.DeleteFunc(slices.Clone(allowed), func(action string) bool { return action == "SUBMIT" })
	}
	v.Interface = assistanthelp.CommandContext("APPLICATION_DETAILS", fields, allowed, app.PendingAction != nil)
	if app.InfoRequest != nil {
		v.ActiveRequestIDs = []string{app.InfoRequest.ID.String()}
	}
	var uploaded []*commonpb.DocumentMetadata
	for _, d := range app.Documents {
		doc := &pb.DocumentContext{Id: d.ID.String(), DocumentType: d.DocumentType, UploadedAt: timestamppb.New(d.UploadedAt), SourceRef: "document:" + d.ID.String(), IsMock: d.IsMock, State: "PROVIDED"}
		if d.RequirementID != nil {
			doc.RequirementId = *d.RequirementID
		}
		if d.CoverageFrom != nil {
			doc.PeriodFrom = d.CoverageFrom.Format("2006-01-02")
		}
		if d.CoverageTo != nil {
			doc.PeriodTo = d.CoverageTo.Format("2006-01-02")
		}
		uploaded = append(uploaded, &commonpb.DocumentMetadata{
			DocumentId: doc.Id, RequirementId: doc.RequirementId, Sha256: d.Sha256, UploadedAt: doc.UploadedAt,
			DocumentType:   commonpb.DocumentType(commonpb.DocumentType_value["DOCUMENT_TYPE_"+doc.DocumentType]),
			CoveragePeriod: &commonpb.DatePeriod{From: doc.PeriodFrom, To: doc.PeriodTo},
		})
		v.Documents = append(v.Documents, doc)
	}
	if app.InfoRequest != nil {
		for _, q := range app.InfoRequest.Requirements {
			// A requested field needs an explicit reply, even if the original application contained a value.
			ids := requirements.MatchDocuments(q, uploaded)
			provided := len(ids) > 0 && requirements.DocumentReplyProvided(q, &commonpb.Requirement{Status: commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED, DocumentIds: ids}, uploaded...)
			v.Requirements = append(v.Requirements, assistanthelp.Requirement{ID: q.GetId(), Label: q.GetLabel(), Reason: q.GetReason(), Provided: provided, IsDocument: q.GetKind() == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT, NavigationTarget: requestTarget(q)})
		}
	}
	if o := app.Offer; o != nil {
		if o.TermMonths < 1 || o.TermMonths > 120 || o.RateBps < 0 || o.RateBps > 10000 {
			return assistanthelp.ErrExpired
		}
		mode := "SINGLE" // Existing offers without credit_terms are legacy single-disbursement loans.
		if o.CreditTerms != nil {
			mode = string(o.CreditTerms.FinancingMode)
		}
		v.Offer = &pb.OfferContext{Id: o.ID.String(), ProductName: o.ProductName, AmountKopecks: o.AmountKopecks, TermMonths: int32(o.TermMonths), RateBps: int32(o.RateBps), ExpiresAt: timestamppb.New(o.ExpiresAt), FinancingMode: mode}
	}
	return nil
}

func requestTarget(q *commonpb.Requirement) string {
	if q.GetKind() == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT {
		return "requirement:" + q.GetId()
	}
	if q.GetId() == "assessment_input" || strings.HasPrefix(q.GetId(), assessment.FinancialReplyPrefix) {
		return "info-financials"
	}
	switch q.GetFieldPath() {
	case "company.revenue_12m", "company.profit_12m", "company.obligations":
		return "info-" + strings.ToUpper(strings.ReplaceAll(q.FieldPath, ".", "_"))
	case "form.amount", "form.term_months", "form.purpose":
		return "info-APPLICATION_" + strings.ToUpper(strings.TrimPrefix(q.FieldPath, "form."))
	case "company.legal_form", "company.tax_periods", "company.financial_period", "company.financial_basis", "company.obligations_as_of":
		return "info-company-profile"
	default:
		return "requirements"
	}
}

func savedDraftForm(app model.Application) model.ApplicationForm {
	if app.Form != nil {
		return *app.Form
	}
	var form model.ApplicationForm
	if d := app.DraftFields; d != nil {
		if d.Amount != nil {
			form.AmountKopecks = d.Amount.AmountKopecks
		}
		if d.TermMonths != nil {
			form.TermMonths = *d.TermMonths
		}
		if d.Purpose != nil {
			form.Purpose = string(*d.Purpose)
		}
		if d.PurposeDescription != nil {
			form.PurposeDescription = *d.PurposeDescription
		}
	}
	return form
}

func draftGuidance(app model.Application) ([]*pb.ScreenField, *assistanthelp.DraftBlocker) {
	form := savedDraftForm(app)
	fields := []*pb.ScreenField{{Id: "amount", Label: "Сумма кредита"}, {Id: "term", Label: "Срок кредита"}, {Id: "purpose", Label: "Цель кредита", Value: form.Purpose}, {Id: "description", Label: "На что пойдут деньги", Value: form.PurposeDescription}}
	if form.AmountKopecks > 0 {
		fields[0].Value = fmt.Sprintf("%d,%02d руб.", form.AmountKopecks/100, form.AmountKopecks%100)
	}
	if form.TermMonths > 0 {
		fields[1].Value = fmt.Sprintf("%d мес.", form.TermMonths)
	}
	if app.Status != "DRAFT" {
		return fields, nil
	}
	blocked := func(target, label, text string) ([]*pb.ScreenField, *assistanthelp.DraftBlocker) {
		return fields, &assistanthelp.DraftBlocker{Target: target, Label: label, Text: text}
	}
	product := app.ProductSnapshot
	switch {
	case form.AmountKopecks <= 0:
		return blocked("field:amount", fields[0].Label, "Укажите сумму, которую хотите получить по кредиту.")
	case product != nil && (form.AmountKopecks < product.MinAmountKopecks || form.AmountKopecks > product.MaxAmountKopecks):
		return blocked("field:amount", fields[0].Label, "Проверьте сумму кредита. Она выходит за пределы диапазона выбранного продукта.")
	case form.TermMonths <= 0:
		return blocked("field:term", fields[1].Label, "Укажите срок кредита в месяцах.")
	case product != nil && (form.TermMonths < product.MinTermMonths || form.TermMonths > product.MaxTermMonths):
		return blocked("field:term", fields[1].Label, "Проверьте срок кредита. Он выходит за пределы диапазона выбранного продукта.")
	case form.Purpose == "" || product != nil && !slices.Contains(product.PurposeTags, form.Purpose):
		return blocked("field:purpose", fields[2].Label, "Выберите цель кредита, доступную для этого продукта.")
	case form.Purpose == "OTHER" && strings.TrimSpace(form.PurposeDescription) == "":
		return blocked("field:description", fields[3].Label, "Для выбранной цели опишите, на что пойдут деньги.")
	}
	if plan := app.RequirementsPlan; plan != nil {
		for _, item := range plan.Items {
			if item.GetRequiredAt() != commonpb.RequirementStage_REQUIREMENT_STAGE_SUBMIT || item.GetStatus() != commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING {
				continue
			}
			if item.Kind == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT {
				return blocked("requirement:"+item.Id, item.Label, "Для отправки заявки приложите документ «"+item.Label+"».")
			}
			if strings.HasPrefix(item.FieldPath, "company.") {
				return blocked("field:company", item.Label, "Уточните поле «"+item.Label+"» в профиле компании, затем обновите данные в черновике.")
			}
			return blocked("requirements", item.Label, "Для отправки заявки проверьте требование «"+item.Label+"».")
		}
		if !plan.CanSubmit {
			return blocked("requirements", "Требования к заявке", "Откройте требования к подаче заявки и проверьте отмеченные несоответствия.")
		}
		return fields, nil
	}
	if app.Company.RegisteredAt.IsZero() {
		return blocked("field:company", "Дата регистрации компании", "Укажите дату регистрации компании для подачи заявки.")
	}
	if product != nil {
		for _, required := range product.RequiredDocumentTypes {
			if !slices.ContainsFunc(app.Documents, func(d model.ApplicationDocument) bool { return required == d.DocumentType }) {
				return blocked("document-type:"+required, "Документы по продукту", "В требованиях выбранного продукта остался обязательный документ. Откройте перечень и приложите файл.")
			}
		}
	}
	return fields, nil
}
