package workflow

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func TestExplicitPrivateRequirementOverridesBroadDocumentGrant(t *testing.T) {
	private, public := "private-position", "delegated-position"
	scope := []string{"BANK_STATEMENT", private, "private:requirement:" + private}
	if permittedDocument(common.DocumentMetadata{DocumentType: "BANK_STATEMENT", RequirementId: &private}, scope) {
		t.Fatal("private requirement escaped through a document-type grant")
	}
	if !permittedDocument(common.DocumentMetadata{DocumentType: "BANK_STATEMENT", RequirementId: &public}, scope) {
		t.Fatal("other delegated position of the same type must remain accessible")
	}
}

func TestWorkspaceRedactsEveryCopyOfPrivateFacts(t *testing.T) {
	privateFact := "PRIVATE-FACT-NEVER-RETURN"
	requirement := "private-position"
	doc := common.DocumentMetadata{Id: uuid.New(), DocumentType: "BANK_STATEMENT", RequirementId: &requirement, FileName: privateFact}
	company := common.CompanyProfile{Revenue12m: &common.Money{AmountKopecks: 987654321}}
	patch := &common.ApplicationFormPatch{Company: &company, PurposeDescription: &privateFact}
	app := common.ClientApplication{Company: company, DraftFields: patch, Documents: []common.DocumentMetadata{doc}, PurposeDescription: &privateFact, PublicReason: &privateFact, NextAction: privateFact, Securities: &[]common.SecurityItem{{Description: privateFact}}}
	w := model.WorkflowWorkspace{Workspace: flow.Workspace{Profile: company, Application: &app, PreparedDocuments: []common.DocumentMetadata{doc}, ChangeSet: &flow.ChangeSet{Before: app, Documents: []common.DocumentMetadata{doc}, Input: flow.PackageInput{Patch: patch, DocumentIds: []uuid.UUID{doc.Id}, DocumentBindings: &[]flow.DocumentBinding{{DocumentId: doc.Id, RequirementId: requirement}}}, Comment: &privateFact}}}
	w.Need.PurposeDescription = &privateFact
	w.DocumentRequests = []model.DocumentRequest{{Items: []model.DocumentRequirement{{DocumentRequirementInput: model.DocumentRequirementInput{DocumentType: "BANK_STATEMENT", RequirementID: &requirement, Description: privateFact}, Documents: []common.DocumentMetadata{doc}}}}}
	out := redactWorkspace(w, []string{"BANK_STATEMENT", "private:requirement:" + requirement})
	raw, err := json.Marshal(out)
	if err != nil {
		t.Fatal(err)
	}
	if strings.Contains(string(raw), privateFact) || strings.Contains(string(raw), "987654321") || strings.Contains(string(raw), doc.Id.String()) {
		t.Fatalf("private value or document reference remains: %s", raw)
	}
}

func TestWorkspaceSubmittedFormBecomesScopedPartialFields(t *testing.T) {
	amount := common.Money{AmountKopecks: 1000}
	privateFact := "private-purpose"
	app := common.ClientApplication{Form: &common.ApplicationForm{Amount: amount, TermMonths: 12, Purpose: "WORKING_CAPITAL", PurposeDescription: &privateFact}}
	w := model.WorkflowWorkspace{Workspace: flow.Workspace{Application: &app}}
	out := redactWorkspace(w, []string{"form.amount", "form.term_months", "form.purpose"})
	if out.Application.Form != nil || out.Application.DraftFields == nil || out.Application.DraftFields.Amount == nil || out.Application.DraftFields.Amount.AmountKopecks != 1000 || out.Application.DraftFields.PurposeDescription != nil {
		t.Fatalf("submitted form did not preserve only delegated fields: %+v", out.Application)
	}
}
