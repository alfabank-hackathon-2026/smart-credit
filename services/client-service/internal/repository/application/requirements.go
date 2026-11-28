package application

import (
	"context"
	"math"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
)

func referenceDateString(d *time.Time) string {
	if d == nil {
		return ""
	}
	return d.UTC().Format(time.DateOnly)
}

func coverageProto(from, to *time.Time) *commonpb.DatePeriod {
	if from == nil || to == nil {
		return nil
	}
	return &commonpb.DatePeriod{From: referenceDateString(from), To: referenceDateString(to)}
}

func draftPlanForm(amount *int64, termMonths *int, purpose *string, purposeDescription string, creditRequest *common.CreditRequest) *model.ApplicationForm {
	if amount == nil && termMonths == nil && purpose == nil && purposeDescription == "" && creditRequest == nil {
		return nil
	}
	form := &model.ApplicationForm{
		PurposeDescription: purposeDescription,
		CreditRequest:      creditRequest,
	}
	if amount != nil {
		form.AmountKopecks = *amount
	}
	if termMonths != nil {
		form.TermMonths = *termMonths
	}
	if purpose != nil {
		form.Purpose = *purpose
	}
	return form
}

func buildPlan(c model.Company, p productSnapshotJSON, f *model.ApplicationForm, docs []model.ApplicationDocument, ref *time.Time) (*commonpb.RequirementsPlan, error) {
	if p.RequirementsPolicyVersion == nil {
		return nil, nil
	}
	if ref == nil || c.ProfileSchemaVersion == nil || *c.ProfileSchemaVersion != 2 || !requirements.SupportedPolicy(*p.RequirementsPolicyVersion) {
		return nil, &requirements.RuleError{Code: requirements.InvalidProfile, Issues: []requirements.Issue{{Path: "profile", Code: requirements.InvalidProfile, Message: "Неизвестная политика, версия профиля или дата требований"}}}
	}
	if err := domain.ValidateCompanyAt(c, *ref); err != nil {
		return nil, err
	}
	minTerm, maxTerm := p.MinTermMonths, p.MaxTermMonths
	if minTerm < math.MinInt32 || minTerm > math.MaxInt32 || maxTerm < math.MinInt32 || maxTerm > math.MaxInt32 {
		return nil, &requirements.RuleError{Code: requirements.InvalidProfile, Issues: []requirements.Issue{{Path: "product", Code: requirements.InvalidProfile, Message: "Некорректный срок кредита"}}}
	}
	product := &commonpb.Product{ProductId: p.ID.String(), Version: p.Version, RequirementsPolicyVersion: *p.RequirementsPolicyVersion, MinAmount: moneyProto(p.MinAmount), MaxAmount: moneyProto(p.MaxAmount), MinTermMonths: int32(minTerm), MaxTermMonths: int32(maxTerm)}
	for _, t := range p.PurposeTags {
		product.PurposeTags = append(product.PurposeTags, commonpb.PurposeTag(commonpb.PurposeTag_value["PURPOSE_TAG_"+t]))
	}
	var form *commonpb.ApplicationForm
	if f != nil {
		form = formProto(*f)
		if f.AmountKopecks == 0 {
			form.Amount = nil
		}
	}
	return requirements.Build(requirements.Input{Company: profile.ToProto(c), Product: product, Form: form, Documents: documentMetadataProto(docs), ReferenceDate: *ref})
}

// Check sealed requirements even before the bank-to-client request event arrives.
func collectionReadiness(ctx context.Context, db interface {
	QueryRow(context.Context, string, ...any) pgx.Row
}, app uuid.UUID,
) (linked, pending bool, err error) {
	err = db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE application_id=$1),
	 EXISTS(SELECT 1 FROM partner_collection_tasks WHERE application_id=$1 AND NOT answered)
	 OR EXISTS(SELECT 1 FROM partner_applications p CROSS JOIN LATERAL unnest(p.direct_items) AS item(id)
	      WHERE p.application_id=$1 AND NOT EXISTS(SELECT 1 FROM partner_collection_tasks t
	        WHERE t.application_id=p.application_id AND t.requirement_id=item.id AND t.answered))`, app).Scan(&linked, &pending)
	return linked, pending, err
}
