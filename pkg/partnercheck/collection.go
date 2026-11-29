// Package partnercheck describes the small, versioned intake checklist used in the demo.
package partnercheck

import (
	"errors"
	"fmt"
	"slices"
	"time"

	types "github.com/oapi-codegen/runtime/types"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
)

var ErrSelector = errors.New("позиция не соответствует типу, полю или периоду чек-листа")

func monthStart(at time.Time) time.Time {
	at = at.UTC()
	return time.Date(at.Year(), at.Month(), 1, 0, 0, 0, 0, time.UTC)
}

func Options(at time.Time) []partner.CollectionOption {
	end := monthStart(at)
	from := end.AddDate(0, -1, 0)
	period := &common.DatePeriod{From: types.Date{Time: from}, To: types.Date{Time: end.AddDate(0, 0, -1)}}
	statement, report := common.BANKSTATEMENT, common.MANAGEMENTREPORT
	field := "form.purpose_description"
	return []partner.CollectionOption{
		{Item: documentItem(statement, period), Label: "Банковская выписка"},
		{Item: documentItem(report, period), Label: "Управленческий отчёт"},
		{Item: partner.CollectionItemSpec{Kind: partner.FIELD, RequirementId: "form_purpose_description", FieldPath: &field}, Label: "Назначение кредита"},
	}
}

func documentItem(kind common.DocumentType, period *common.DatePeriod) partner.CollectionItemSpec {
	code := "cash_flow"
	if kind == common.MANAGEMENTREPORT {
		code = "management_report"
	}
	id := fmt.Sprintf("%s:%s:%s:all", code, period.From.String(), period.To.String())
	return partner.CollectionItemSpec{Kind: partner.DOCUMENT, RequirementId: id, DocumentType: &kind, Period: period}
}

// Validate checks the complete canonical selector, including both ends of a report month.
// Callers additionally bind the choice to the frozen dossier/product version.
func Validate(item partner.CollectionItemSpec) error {
	if item.Kind == partner.FIELD && item.RequirementId == "form_purpose_description" && item.FieldPath != nil && *item.FieldPath == "form.purpose_description" && item.DocumentType == nil && item.Period == nil {
		return nil
	}
	if item.Kind != partner.DOCUMENT || item.FieldPath != nil || item.Period == nil || item.DocumentType == nil {
		return ErrSelector
	}
	if *item.DocumentType != common.BANKSTATEMENT && *item.DocumentType != common.MANAGEMENTREPORT {
		return ErrSelector
	}
	from, to := item.Period.From, item.Period.To
	if from.IsZero() || from.Day() != 1 || to.String() != from.AddDate(0, 1, -1).Format(time.DateOnly) || item.RequirementId != documentItem(*item.DocumentType, item.Period).RequirementId {
		return ErrSelector
	}
	return nil
}

func ToProto(item partner.CollectionItemSpec) (*partnerpb.CollectionSelector, error) {
	if err := Validate(item); err != nil {
		return nil, err
	}
	s := &partnerpb.CollectionSelector{RequirementId: item.RequirementId}
	if item.FieldPath != nil {
		s.Kind = &partnerpb.CollectionSelector_FieldPath{FieldPath: *item.FieldPath}
		return s, nil
	}
	s.Kind = &partnerpb.CollectionSelector_DocumentType{DocumentType: commonpb.DocumentType(commonpb.DocumentType_value["DOCUMENT_TYPE_"+string(*item.DocumentType)])}
	s.Period = &commonpb.DatePeriod{From: item.Period.From.String(), To: item.Period.To.String()}
	return s, nil
}

func FromProto(s *partnerpb.CollectionSelector) (partner.CollectionItemSpec, error) {
	item := partner.CollectionItemSpec{RequirementId: s.GetRequirementId()}
	switch k := s.GetKind().(type) {
	case *partnerpb.CollectionSelector_FieldPath:
		item.Kind = partner.FIELD
		item.FieldPath = &k.FieldPath
	case *partnerpb.CollectionSelector_DocumentType:
		item.Kind = partner.DOCUMENT
		var typ common.DocumentType
		switch k.DocumentType {
		case commonpb.DocumentType_DOCUMENT_TYPE_BANK_STATEMENT:
			typ = common.BANKSTATEMENT
		case commonpb.DocumentType_DOCUMENT_TYPE_MANAGEMENT_REPORT:
			typ = common.MANAGEMENTREPORT
		default:
			return item, ErrSelector
		}
		item.DocumentType = &typ
	default:
		return item, ErrSelector
	}
	if p := s.GetPeriod(); p != nil {
		from, e := time.Parse(time.DateOnly, p.From)
		if e != nil {
			return item, ErrSelector
		}
		to, e := time.Parse(time.DateOnly, p.To)
		if e != nil {
			return item, ErrSelector
		}
		item.Period = &common.DatePeriod{From: types.Date{Time: from}, To: types.Date{Time: to}}
	}
	return item, Validate(item)
}

// Allowed accepts the exact checklist key or a documented field/document scope.
// Explicit client privacy choices must be checked by the caller first.
func Allowed(scope []string, item partner.CollectionItemSpec) bool {
	return slices.Contains(scope, item.RequirementId) ||
		item.DocumentType != nil && slices.Contains(scope, string(*item.DocumentType)) ||
		item.FieldPath != nil && slices.Contains(scope, *item.FieldPath)
}
