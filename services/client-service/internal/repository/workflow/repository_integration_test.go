package workflow

import (
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentcleanup"
)

type fixture struct {
	db            *pgxpool.Pool
	repo          *Repository
	client, agent model.WorkflowCommand
	product       uuid.UUID
}

func newFixture(t *testing.T) fixture {
	t.Helper()
	db := testutil.Postgres(t)
	org, user, agent, product := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(t.Context(), `INSERT INTO companies(org_id,inn,name,okved,registered_at,revenue_12m_kopecks,profit_12m_kopecks,obligations_kopecks) VALUES($1,'7707083893','Демо','62.01','2020-01-02',100000000,10000000,0)`, org); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO products(id,version,code,name,purpose_tags,min_amount_kopecks,max_amount_kopecks,min_term_months,max_term_months,required_document_types) VALUES($1,1,'DEMO','Демо',ARRAY['WORKING_CAPITAL'],100,100000000,1,36,ARRAY['BANK_STATEMENT'])`, product); err != nil {
		t.Fatal(err)
	}
	store := assistance.New(db)
	cmd := model.AssistanceCommand{Actor: model.Principal{UserID: user, OrgID: org, Role: "CLIENT", CanSubmit: true}, Key: uuid.New()}
	purpose := common.PurposeTagWORKINGCAPITAL
	amount := int64(10000)
	term := 12
	need, err := store.CreateNeed(t.Context(), cmd, api.CreateNeed{Purpose: &purpose, RequestedAmountKopecks: &amount, RequestedTermMonths: &term})
	if err != nil {
		t.Fatal(err)
	}
	cmd.Key = uuid.New()
	a, err := store.Request(t.Context(), cmd, model.AssistanceRequest{NeedID: &need.NeedId, ExpectedNeedVersion: &need.NeedVersion, ConsentVersion: 1})
	if err != nil {
		t.Fatal(err)
	}
	grant, err := store.Activate(t.Context(), a.AssistanceId, uuid.New(), api.ActivationCommand{AgentId: agent, AssignmentId: uuid.New(), AssistanceRequestId: a.AssistanceRequestId, OrgId: org, Scope: a.Scope, RequestVersion: a.RequestVersion})
	if err != nil {
		t.Fatal(err)
	}
	return fixture{db: db, repo: New(db, testutil.Documents(t)), product: product, client: model.WorkflowCommand{Actor: cmd.Actor, AssistanceID: a.AssistanceId}, agent: model.WorkflowCommand{Actor: model.Principal{UserID: agent, Role: "AGENT"}, Agent: true, AssistanceID: a.AssistanceId, AssignmentID: grant.AssignmentId, GrantID: grant.GrantId}}
}

func (f fixture) recommend(t *testing.T) model.WorkflowWorkspace {
	t.Helper()
	c := f.agent
	c.Action = "recommendations"
	c.Version = 1
	c.Key = uuid.New()
	c.Recommendation = &flow.RecommendationInput{NeedVersion: 1, ProfileVersion: 1, Kind: "PRODUCTS", Options: []flow.ProductChoice{{ProductId: f.product, ProductVersion: 1}}, SelectedProductId: &f.product, Reason: "Подходит по сумме, сроку и цели"}
	result, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func (f fixture) confirm(t *testing.T, rec *model.WorkflowRecommendation) model.WorkflowWorkspace {
	t.Helper()
	c := f.client
	c.Action = "recommendation-review"
	c.Key = uuid.New()
	c.Version = rec.Version
	c.RecommendationReview = &flow.RecommendationReview{RecommendationId: rec.Id, RecommendationVersion: rec.Version, NeedVersion: rec.Input.NeedVersion, ProductId: &f.product}
	result, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return result
}

func TestRecommendationAtomicConfirmationReplayAndAccessIntegration(t *testing.T) {
	f := newFixture(t)
	rec := f.recommend(t).Recommendation
	c := f.client
	c.Action = "recommendation-review"
	c.Key = uuid.New()
	c.Version = rec.Version
	c.RecommendationReview = &flow.RecommendationReview{RecommendationId: rec.Id, RecommendationVersion: rec.Version, NeedVersion: 1, ProductId: &f.product}
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 2)
	for range 2 {
		wg.Go(func() {
			result, err := f.repo.Execute(t.Context(), c)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- result.Application.Id
		})
	}
	wg.Wait()
	close(ids)
	var first uuid.UUID
	for id := range ids {
		if first == uuid.Nil {
			first = id
		}
		if id != first {
			t.Fatal("duplicate draft")
		}
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM applications`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("drafts=%d %v", count, err)
	}
	read := f.agent
	read.Action = "read"
	workspace, err := f.repo.Execute(t.Context(), read)
	if err != nil || workspace.Application == nil || workspace.Application.Id != first {
		t.Fatalf("rebound scope: %+v %v", workspace.Application, err)
	}
	read.GrantID = uuid.New()
	if _, err := f.repo.Execute(t.Context(), read); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("wrong grant: %v", err)
	}
	repo := apprepo.New(apprepo.Adapt(f.db), f.repo.store)
	if err := repo.Delete(t.Context(), model.DeleteApplicationParams{OrgID: f.client.Actor.OrgID, ApplicationID: first, ExpectedVersion: workspace.Application.Version}); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.Execute(t.Context(), c); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("late confirmation resurrected draft: %v", err)
	}
}

func TestRecommendationStalenessAndProfileRollbackIntegration(t *testing.T) {
	f := newFixture(t)
	rec := f.recommend(t).Recommendation
	if _, err := f.db.Exec(t.Context(), `UPDATE companies SET version=version+1`); err != nil {
		t.Fatal(err)
	}
	c := f.client
	c.Action = "recommendation-review"
	c.Key = uuid.New()
	c.Version = 1
	c.RecommendationReview = &flow.RecommendationReview{RecommendationId: rec.Id, RecommendationVersion: 1, NeedVersion: 1, ProductId: &f.product}
	var stale *domain.WorkflowError
	if _, err := f.repo.Execute(t.Context(), c); !errors.As(err, &stale) || stale.Code != "STALE_RECOMMENDATION" {
		t.Fatalf("profile change accepted: %v", err)
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM applications`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("partial confirmation: %d %v", count, err)
	}
}

func TestRecommendationPublicationUsesCurrentCatalogAndPersistsNoMatchIntegration(t *testing.T) {
	f := newFixture(t)
	publish := f.agent
	publish.Action, publish.Key, publish.Version = "recommendations", uuid.New(), 1
	publish.Recommendation = &flow.RecommendationInput{
		Kind: flow.NOMATCH, NeedVersion: 1, ProfileVersion: 1, Reason: "Проверены условия каталога", Options: []flow.ProductChoice{},
	}
	var failure *domain.WorkflowError
	if _, err := f.repo.Execute(t.Context(), publish); !errors.As(err, &failure) || failure.Code != "NO_MATCH_NOT_ALLOWED" {
		t.Fatalf("false NO_MATCH: %v", err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE products SET version=2, min_term_months=18 WHERE id=$1`, f.product); err != nil {
		t.Fatal(err)
	}
	publish.Recommendation.Kind = flow.PRODUCTS
	publish.Recommendation.Options = []flow.ProductChoice{{ProductId: f.product, ProductVersion: 2}}
	publish.Recommendation.SelectedProductId = &f.product
	if _, err := f.repo.Execute(t.Context(), publish); !errors.As(err, &failure) || failure.Code != "PRODUCT_INCOMPATIBLE" {
		t.Fatalf("incompatible PRODUCT: %v", err)
	}
	read := f.client
	read.Action = "read"
	before, err := f.repo.Execute(t.Context(), read)
	if err != nil || before.Recommendation != nil {
		t.Fatalf("failed publication changed the workspace: %+v %v", before.Recommendation, err)
	}
	publish.Recommendation.Kind = flow.NOMATCH
	publish.Recommendation.Options = []flow.ProductChoice{}
	publish.Recommendation.SelectedProductId = nil
	if _, err := f.repo.Execute(t.Context(), publish); err != nil {
		t.Fatal(err)
	}
	workspace, err := f.repo.Execute(t.Context(), read)
	if err != nil || workspace.Recommendation == nil || workspace.Recommendation.NoMatchProducts == nil {
		t.Fatalf("missing NO_MATCH snapshot: %+v %v", workspace.Recommendation, err)
	}
	matches := *workspace.Recommendation.NoMatchProducts
	if len(matches) != 1 || matches[0].ProductID != f.product || len(matches[0].Limitations) != 1 || matches[0].Limitations[0].Code != termBelowMin || matches[0].Limitations[0].Limit == nil || *matches[0].Limitations[0].Limit != 18 {
		t.Fatalf("unexpected saved product restrictions: %+v", matches)
	}
}

func TestPackageApplyAndSubmitPermissionsIntegration(t *testing.T) {
	f := newFixture(t)
	workspace := f.confirm(t, f.recommend(t).Recommendation)
	c := f.agent
	c.Action = "packages"
	c.Key = uuid.New()
	c.Version = workspace.Application.Version
	c.Package = &flow.PackageInput{BaseApplicationVersion: c.Version, Context: "SUBMISSION", DocumentIds: []uuid.UUID{}, Patch: &common.ApplicationFormPatch{Amount: &common.Money{Currency: "RUB", AmountKopecks: 20000}}}
	workspace, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	review := f.client
	review.Actor.CanSubmit = false
	review.Action = "package-review"
	review.Key = uuid.New()
	review.Version = workspace.ChangeSet.Version
	review.PackageReview = &flow.PackageReview{ChangeSetId: workspace.ChangeSet.Id, ChangeSetVersion: workspace.ChangeSet.Version, ApplicationVersion: workspace.Application.Version, Action: "SUBMIT"}
	var forbidden *domain.WorkflowError
	if _, err := f.repo.Execute(t.Context(), review); !errors.As(err, &forbidden) || forbidden.Code != "SUBMIT_NOT_ALLOWED" {
		t.Fatalf("forbidden submit: %v", err)
	}
	var amount, events int64
	if err := f.db.QueryRow(t.Context(), `SELECT requested_amount_kopecks,(SELECT count(*) FROM outbox) FROM applications`).Scan(&amount, &events); err != nil || amount != 10000 || events != 0 {
		t.Fatalf("partial forbidden submit: %d %d %v", amount, events, err)
	}
	review.Key = uuid.New()
	review.PackageReview.Action = "APPLY"
	applied, err := f.repo.Execute(t.Context(), review)
	if err != nil {
		t.Fatal(err)
	}
	if applied.Application.Status != "DRAFT" || applied.Application.Form.Amount.AmountKopecks != 20000 || applied.ChangeSet.Status != "APPLIED" {
		t.Fatalf("apply: %+v", applied)
	}
	replay, err := f.repo.Execute(t.Context(), review)
	if err != nil || replay.Application.Version != applied.Application.Version {
		t.Fatalf("apply replay: %v", err)
	}
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM outbox`).Scan(&events); err != nil || events != 0 {
		t.Fatalf("apply sent event: %d %v", events, err)
	}
	tx, err := f.db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	association, err := assistance.CurrentContext(t.Context(), tx, applied.Application.Id, nil)
	if err != nil || association.GetChangeSetId() != applied.ChangeSet.Id.String() || association.GetEventChangeSetId() != "" {
		t.Fatalf("previously applied package was attributed to a separate action: %+v, %v", association, err)
	}
}

func TestPreparedDocumentsApplyAndExpireIntegration(t *testing.T) {
	f := newFixture(t)
	w := f.confirm(t, f.recommend(t).Recommendation)
	upload := f.agent
	upload.Key = uuid.New()
	params := model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("original statement")}
	doc, err := f.repo.StageDocument(t.Context(), upload, params)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.repo.StageDocument(t.Context(), upload, params)
	if err != nil || replay.Id != doc.Id {
		t.Fatalf("upload replay: %+v %v", replay, err)
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM application_documents`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("unconfirmed file published: %d %v", count, err)
	}
	if content, err := f.repo.ReadDocument(t.Context(), f.client, doc.Id); err != nil || string(content.Content) != "original statement" {
		t.Fatalf("prepared download: %v", err)
	}
	c := f.agent
	c.Action = "packages"
	c.Key = uuid.New()
	c.Version = w.Application.Version
	c.Package = &flow.PackageInput{BaseApplicationVersion: c.Version, Context: "SUBMISSION", DocumentIds: []uuid.UUID{doc.Id}, Patch: &common.ApplicationFormPatch{Amount: &common.Money{Currency: "RUB", AmountKopecks: 10000}}}
	w, err = f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	review := f.client
	review.Action = "package-review"
	review.Key = uuid.New()
	review.Version = w.ChangeSet.Version
	review.PackageReview = &flow.PackageReview{ChangeSetId: w.ChangeSet.Id, ChangeSetVersion: w.ChangeSet.Version, ApplicationVersion: w.Application.Version, Action: "APPLY"}
	applied, err := f.repo.Execute(t.Context(), review)
	if err != nil {
		t.Fatal(err)
	}
	if len(applied.Application.Documents) != 1 || applied.Application.Documents[0].Id != doc.Id {
		t.Fatalf("document not applied: %+v", applied.Application.Documents)
	}
	upload.Key = uuid.New()
	params.FileName = "expires.txt"
	expired, err := f.repo.StageDocument(t.Context(), upload, params)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE assistance_prepared_documents SET expires_at=now()-interval '1 second' WHERE id=$1`, expired.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := documentcleanup.New(f.db, f.repo.store).CleanOne(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.ReadDocument(t.Context(), f.client, expired.Id); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("expired document accessible: %v", err)
	}
	if _, err := f.repo.ReadDocument(t.Context(), f.client, doc.Id); err != nil {
		t.Fatalf("applied document expired: %v", err)
	}
}
