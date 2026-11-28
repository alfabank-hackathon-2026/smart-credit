package assessmenthandler

import (
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestDraftGuidanceUsesPartialFieldsAndOnlySubmitRequirements(t *testing.T) {
	app := model.Application{Status: "DRAFT", DraftFields: &common.ApplicationFormPatch{Amount: &common.Money{AmountKopecks: 100000000}}}
	fields, blocker := draftGuidance(app)
	if fields[0].Value != "1000000,00 руб." || blocker == nil || blocker.Target != "field:term" {
		t.Fatalf("partial form: %v %v", fields, blocker)
	}
	term := 7
	purpose := common.PurposeTag("WORKING_CAPITAL")
	app.DraftFields.TermMonths = &term
	app.DraftFields.Purpose = &purpose
	app.RequirementsPlan = &commonpb.RequirementsPlan{CanSubmit: true, Items: []*commonpb.Requirement{{Id: "bank-statement", Label: "Выписка", RequiredAt: commonpb.RequirementStage_REQUIREMENT_STAGE_ASSESSMENT, Status: commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING}}}
	_, blocker = draftGuidance(app)
	if blocker != nil {
		t.Fatalf("asked for an assessment-stage document: %v", blocker)
	}
	app.RequirementsPlan.CanSubmit = false
	app.RequirementsPlan.Items = append(app.RequirementsPlan.Items, &commonpb.Requirement{Id: "company_profit", FieldPath: "company.profit_12m", Label: "Прибыль", Kind: commonpb.RequirementKind_REQUIREMENT_KIND_FIELD, RequiredAt: commonpb.RequirementStage_REQUIREMENT_STAGE_SUBMIT, Status: commonpb.RequirementStatus_REQUIREMENT_STATUS_MISSING})
	_, blocker = draftGuidance(app)
	if blocker == nil || blocker.Target != "field:company" {
		t.Fatalf("missing mandatory field: %v", blocker)
	}
}
