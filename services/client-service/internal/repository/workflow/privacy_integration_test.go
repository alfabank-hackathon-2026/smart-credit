package workflow

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func bindPrivacyAuthority(t *testing.T, f *fixture) {
	t.Helper()
	partner, representation := uuid.New(), uuid.New()
	org, user := f.client.Actor.OrgID, f.client.Actor.UserID
	if _, err := f.db.Exec(t.Context(), `INSERT INTO borrower_mandates(org_id,user_id,verified_inn) VALUES($1,$2,'7707083893')`, org, user); err != nil {
		t.Fatal(err)
	}
	pdf := []byte("%PDF-1.4\nverified synthetic authority\n%%EOF")
	sum := sha256.Sum256(pdf)
	if _, err := f.db.Exec(t.Context(), `INSERT INTO agent_representations(id,org_id,representative_user_id,partner_id,evidence_pdf,evidence_sha256,evidence_reference,allowed_items,verified_by,expires_at)
 VALUES($1,$2,$3,$4,$5,$6,'signed fixture',ARRAY['company.revenue_12m','company.profit_12m','form.amount','form.term_months','form.purpose','BANK_STATEMENT'], $3, now()+interval '1 day')`, representation, org, user, partner, pdf, hex.EncodeToString(sum[:])); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE client_assistances SET representation_id=$2 WHERE id=$1`, f.agent.AssistanceID, representation); err != nil {
		t.Fatal(err)
	}
	f.agent.PartnerID = partner
}

func TestWorkspaceReplayRechecksCurrentPrivacyIntegration(t *testing.T) {
	f := newFixture(t)
	// Establish an ordinary assistance application before registering its signed authority.
	first := f.recommend(t)
	app := f.confirm(t, first.Recommendation)
	bindPrivacyAuthority(t, &f)
	c := f.agent
	c.Action, c.Key, c.Version = "recommendations", uuid.New(), 1
	c.Recommendation = &flow.RecommendationInput{NeedVersion: 1, ProfileVersion: 1, Kind: "PRODUCTS", Options: []flow.ProductChoice{{ProductId: f.product, ProductVersion: 1}}, SelectedProductId: &f.product, Reason: "Подходит"}
	before, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if before.Profile.Revenue12m == nil {
		t.Fatal("delegated company fact should be visible before privacy change")
	}
	selector := api.CollectionItemSpec{RequirementId: "private-revenue", Kind: "FIELD"}
	path := "company.revenue_12m"
	selector.FieldPath = &path
	if _, err := f.db.Exec(t.Context(), `INSERT INTO partner_collection_tasks(application_id,requirement_id,selector,revision,version,privacy_revoked) VALUES($1,'private-revenue',$2,1,1,true)`, app.Application.Id, selector); err != nil {
		t.Fatal(err)
	}
	replay, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	if replay.Profile.Revenue12m != nil || replay.Application.Company.Revenue12m != nil {
		t.Fatal("cached command response disclosed a newly private fact")
	}
	read := f.client
	read.Action = "read"
	own, err := f.repo.Execute(t.Context(), read)
	if err != nil {
		t.Fatal(err)
	}
	if own.Profile.Revenue12m == nil || own.Application.Company.Revenue12m == nil {
		t.Fatal("privacy redaction changed the client's own data")
	}
}

func TestPrivateDocumentRevokesContentAndUploadReplayIntegration(t *testing.T) {
	f := newFixture(t)
	w := f.confirm(t, f.recommend(t).Recommendation)
	bindPrivacyAuthority(t, &f)
	upload := f.agent
	upload.Key = uuid.New()
	params := model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("original private statement")}
	doc, err := f.repo.StageDocument(t.Context(), upload, params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.ReadDocument(t.Context(), f.agent, doc.Id); err != nil {
		t.Fatal(err)
	}
	kind := common.DocumentType("BANK_STATEMENT")
	selector := api.CollectionItemSpec{RequirementId: "private-statement", Kind: "DOCUMENT", DocumentType: &kind}
	if _, err = f.db.Exec(t.Context(), `INSERT INTO partner_collection_tasks(application_id,requirement_id,selector,revision,version,privacy_revoked) VALUES($1,'private-statement',$2,1,1,true)`, w.Application.Id, selector); err != nil {
		t.Fatal(err)
	}
	if _, err = f.repo.ReadDocument(t.Context(), f.agent, doc.Id); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("private original remains available: %v", err)
	}
	if _, err = f.repo.StageDocument(t.Context(), upload, params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("upload replay disclosed private metadata: %v", err)
	}
	if _, err = f.repo.ReadDocument(t.Context(), f.client, doc.Id); err != nil {
		t.Fatalf("client lost own private original: %v", err)
	}
	var count int
	if err = f.db.QueryRow(t.Context(), `SELECT count(*) FROM assistance_prepared_documents`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("private replay duplicated documents: %d %v", count, err)
	}
}

func TestAgentCannotPatchPrivateFormFieldsIntegration(t *testing.T) {
	f := newFixture(t)
	w := f.confirm(t, f.recommend(t).Recommendation)
	bindPrivacyAuthority(t, &f)
	// Scope deliberately permits amount but excludes private purpose text.
	description := "agent must not replace client's private description"
	c := f.agent
	c.Action, c.Key, c.Version = "packages", uuid.New(), w.Application.Version
	c.Package = &flow.PackageInput{BaseApplicationVersion: w.Application.Version, Context: "SUBMISSION", DocumentIds: []uuid.UUID{}, Patch: &common.ApplicationFormPatch{PurposeDescription: &description}}
	if _, err := f.repo.Execute(t.Context(), c); err == nil {
		t.Fatal("agent package overwrote a non-delegated form field")
	} else {
		var conflict *domain.WorkflowError
		if !errors.As(err, &conflict) || conflict.Code != "PRIVATE_APPLICATION_FIELDS" {
			t.Fatalf("unexpected rejection: %v", err)
		}
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM assistance_change_sets`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("private patch produced a change set: %d %v", count, err)
	}
}

func TestLinkedAgentUsesPartnerDossierInsteadOfLegacyWorkspaceIntegration(t *testing.T) {
	f := newFixture(t)
	app := f.confirm(t, f.recommend(t).Recommendation)
	bindPrivacyAuthority(t, &f)
	if _, err := f.db.Exec(t.Context(), `INSERT INTO partner_applications(application_id,case_id,invitation_id,org_id,partner_id,originator_id,fixed_at,dossier_version,assistance_id,direct_items,allowed_items,representation_id)
 SELECT application_id,$2,$3,org_id,$4,$5,now(),1,id,'{}','{}',representation_id FROM client_assistances WHERE id=$1`, f.agent.AssistanceID, uuid.New(), uuid.New(), f.agent.PartnerID, f.agent.Actor.UserID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE client_assistances SET representation_id=NULL WHERE id=$1`, f.agent.AssistanceID); err != nil {
		t.Fatal(err)
	}
	path := "company.revenue_12m"
	selector := api.CollectionItemSpec{RequirementId: "private-revenue", Kind: "FIELD", FieldPath: &path}
	if _, err := f.db.Exec(t.Context(), `INSERT INTO partner_collection_tasks(application_id,requirement_id,selector,revision,version,privacy_revoked) VALUES($1,'private-revenue',$2,1,1,true)`, app.Application.Id, selector); err != nil {
		t.Fatal(err)
	}
	command := f.agent
	command.Action = "read"
	if _, err := f.repo.Execute(t.Context(), command); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("linked agent should use the partner dossier: %v", err)
	}
	command = f.client
	command.Action = "read"
	result, err := f.repo.Execute(t.Context(), command)
	if err != nil {
		t.Fatal(err)
	}
	if result.Application == nil || result.Application.Id != app.Application.Id || result.Profile.Revenue12m == nil {
		t.Fatal("client lost access to their application or financial profile")
	}
}
