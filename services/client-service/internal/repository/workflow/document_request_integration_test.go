package workflow

import (
	"bytes"
	"errors"
	"sync"
	"testing"

	"github.com/google/uuid"

	flow "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/workflow"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	worker "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentanalysis"
)

var requestedPDF = []byte("%PDF-1.4\n1 0 obj\n<< /Type /Catalog >>\nendobj\n%%EOF\n")

func (f fixture) documentRequest(t *testing.T, count int) model.DocumentRequest {
	t.Helper()
	read := f.agent
	read.Action = "read"
	w, err := f.repo.Execute(t.Context(), read)
	if err != nil {
		t.Fatal(err)
	}
	c := f.agent
	c.Action, c.Key, c.Version = "document-requests", uuid.New(), w.Assistance.RequestVersion
	c.DocumentRequest = &model.DocumentRequestInput{}
	for range count {
		c.DocumentRequest.Items = append(c.DocumentRequest.Items, model.DocumentRequirementInput{DocumentType: "BANK_STATEMENT", Description: "Выписка по расчётному счёту"})
	}
	w, err = f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	replay, err := f.repo.Execute(t.Context(), c)
	if err != nil || len(replay.DocumentRequests) != len(w.DocumentRequests) {
		t.Fatalf("request replay: %v", err)
	}
	return w.DocumentRequests[len(w.DocumentRequests)-1]
}

func (f fixture) requestedUpload(request model.DocumentRequest) model.WorkflowCommand {
	c := f.client
	c.Key, c.Version = uuid.New(), request.Version
	c.DocumentRequestID, c.DocumentItemID = request.ID, request.Items[0].ID
	return c
}

func (f fixture) reviewDocument(t *testing.T, request model.DocumentRequest, document uuid.UUID, decision string) model.DocumentRequest {
	t.Helper()
	c := f.agent
	c.Action, c.Key, c.Version = "document-review", uuid.New(), request.Version
	c.DocumentReview = &model.DocumentReview{RequestID: request.ID, ItemID: request.Items[0].ID, DocumentID: document, Decision: decision, Reason: "Нужен полный период"}
	w, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	return w.DocumentRequests[0]
}

func TestRequestedDocumentsBeforeApplicationApplyWithoutReuploadIntegration(t *testing.T) {
	f := newFixture(t)
	f.repo.SetDocumentAnalysisMode("on")
	wkr := worker.New(f.db, f.repo.store)
	request := f.documentRequest(t, 2)
	upload := f.requestedUpload(request)
	params := model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "Выписка.pdf", Content: requestedPDF}
	doc, err := f.repo.StageDocument(t.Context(), upload, params)
	if err != nil {
		t.Fatal(err)
	}
	request.Version++
	if content, err := f.repo.ReadDocument(t.Context(), f.agent, doc.Id); err != nil || !bytes.Equal(content.Content, requestedPDF) {
		t.Fatalf("agent read: %v", err)
	}
	other := f.agent
	other.Actor.UserID = uuid.New()
	if _, err := f.repo.ReadDocument(t.Context(), other, doc.Id); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("foreign agent: %v", err)
	}
	other.Action, other.Key, other.Version, other.DocumentRequest = "document-requests", uuid.New(), 1, &model.DocumentRequestInput{Items: []model.DocumentRequirementInput{{DocumentType: "BANK_STATEMENT", Description: "Чужой запрос"}}}
	if _, err := f.repo.Execute(t.Context(), other); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("foreign request: %v", err)
	}
	request = f.reviewDocument(t, request, doc.Id, "REJECTED")
	replacement := f.requestedUpload(request)
	params.Content = append(bytes.Clone(requestedPDF[:len(requestedPDF)-6]), []byte("\n%%EOF\n")...)
	newDoc, err := f.repo.StageDocument(t.Context(), replacement, params)
	if err != nil || newDoc.Id == doc.Id {
		t.Fatalf("replacement: %v", err)
	}
	request.Version++
	stagedRev := f.requireReplacementAnalysis(t, wkr, doc.Id, newDoc.Id)
	request = f.reviewDocument(t, request, newDoc.Id, "ACCEPTED")
	w := f.confirm(t, f.recommend(t).Recommendation)
	if len(w.PreparedDocuments) != 2 {
		t.Fatalf("pre-application originals lost: %d", len(w.PreparedDocuments))
	}
	c := f.agent
	c.Action, c.Key, c.Version = "packages", uuid.New(), w.Application.Version
	c.Package = &flow.PackageInput{BaseApplicationVersion: c.Version, Context: "SUBMISSION", DocumentIds: []uuid.UUID{newDoc.Id}}
	w, err = f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	// A replacement cannot mutate a version already presented to the client.
	replacement = f.requestedUpload(request)
	if _, err := f.repo.StageDocument(t.Context(), replacement, params); err == nil {
		t.Fatal("accepted package attachment replaced")
	}
	if _, err := apprepo.New(apprepo.Adapt(f.db), f.repo.store).GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: w.Application.Id, DocumentID: newDoc.Id}); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("bank read before confirmation: %v", err)
	}
	review := f.client
	review.Action, review.Key, review.Version = "package-review", uuid.New(), w.ChangeSet.Version
	review.PackageReview = &flow.PackageReview{ChangeSetId: w.ChangeSet.Id, ChangeSetVersion: w.ChangeSet.Version, ApplicationVersion: w.Application.Version, Action: "APPLY"}
	w, err = f.repo.Execute(t.Context(), review)
	if err != nil || len(w.Application.Documents) != 1 || w.Application.Documents[0].Id != newDoc.Id {
		t.Fatalf("apply original: %v", err)
	}
	var objectCount int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM document_objects`).Scan(&objectCount); err != nil || objectCount != 2 {
		t.Fatalf("reuploaded during apply: %d %v", objectCount, err)
	}
	// A submitted application alone does not authorize an untransmitted file.
	if _, err := f.db.Exec(t.Context(), `UPDATE applications SET submitted_at=now(),status='NEEDS_INFO',client_event_version=1 WHERE id=$1`, w.Application.Id); err != nil {
		t.Fatal(err)
	}
	repo := apprepo.New(apprepo.Adapt(f.db), f.repo.store).WithDocumentAnalysis("on")
	bankRead := model.GetDocumentContentParams{ApplicationID: w.Application.Id, DocumentID: newDoc.Id}
	if _, err := repo.GetDocumentAnalysis(t.Context(), bankRead); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("untransmitted analysis visible to bank: %v", err)
	}
	clientRead := bankRead
	clientRead.OrgID = f.client.Actor.OrgID
	owned, err := repo.GetDocumentAnalysis(t.Context(), clientRead)
	if err != nil || owned.Revision != stagedRev || owned.State != "needs_review" {
		t.Fatalf("prepared result was not transferred: %+v %v", owned, err)
	}
	if more, err := wkr.ProcessOne(t.Context()); err != nil || more {
		t.Fatalf("duplicate job after transfer: %t %v", more, err)
	}

	if _, err := repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: w.Application.Id, DocumentID: newDoc.Id}); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("bank read before transmission: %v", err)
	}
	if _, err := repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{OrgID: f.client.Actor.OrgID, ApplicationID: w.Application.Id, DocumentID: newDoc.Id}); err != nil {
		t.Fatalf("owner read: %v", err)
	}
}

func (f fixture) requireReplacementAnalysis(t *testing.T, wkr *worker.Worker, oldID, newID uuid.UUID) int64 {
	t.Helper()
	for range 2 {
		if processed, err := wkr.ProcessOne(t.Context()); err != nil || !processed {
			t.Fatalf("prepared analysis: %t %v", processed, err)
		}
	}
	var revision int64
	if err := f.db.QueryRow(t.Context(), `SELECT revision FROM current_document_analysis_jobs WHERE prepared_document_id=$1 AND state='needs_review'`, newID).Scan(&revision); err != nil {
		t.Fatalf("need-scoped analysis: %v", err)
	}
	var state string
	if err := f.db.QueryRow(t.Context(), `SELECT state FROM document_analysis_jobs WHERE document_id=$1`, oldID).Scan(&state); err != nil || state != "cancelled" {
		t.Fatalf("superseded analysis: %s %v", state, err)
	}
	return revision
}

func TestRequestedDocumentSubmissionRecordsTransferIntegration(t *testing.T) {
	f := newFixture(t)
	f.repo.SetDocumentAnalysisMode("on")
	request := f.documentRequest(t, 1)
	doc, err := f.repo.StageDocument(t.Context(), f.requestedUpload(request), model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "original.pdf", Content: requestedPDF})
	if err != nil {
		t.Fatal(err)
	}
	request.Version++
	w := f.confirm(t, f.recommend(t).Recommendation)
	c := f.agent
	c.Action, c.Key, c.Version = "packages", uuid.New(), w.Application.Version
	c.Package = &flow.PackageInput{BaseApplicationVersion: c.Version, Context: "SUBMISSION", DocumentIds: []uuid.UUID{doc.Id}}
	if _, err := f.repo.Execute(t.Context(), c); err == nil {
		t.Fatal("unreviewed file included in package")
	}
	f.reviewDocument(t, request, doc.Id, "ACCEPTED")
	w, err = f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	review := f.client
	review.Action, review.Key, review.Version = "package-review", uuid.New(), w.ChangeSet.Version
	review.PackageReview = &flow.PackageReview{ChangeSetId: w.ChangeSet.Id, ChangeSetVersion: w.ChangeSet.Version, ApplicationVersion: w.Application.Version, Action: "SUBMIT"}
	w, err = f.repo.Execute(t.Context(), review)
	if err != nil {
		t.Fatal(err)
	}
	var sent bool
	if err := f.db.QueryRow(t.Context(), `SELECT bank_transferred_at IS NOT NULL FROM assistance_prepared_documents WHERE id=$1`, doc.Id).Scan(&sent); err != nil || !sent {
		t.Fatalf("transfer not atomic with submission: %v", err)
	}
	repo := apprepo.New(apprepo.Adapt(f.db), f.repo.store)
	if visible, err := repo.WithDocumentAnalysis("on").GetDocumentAnalysis(t.Context(), model.GetDocumentContentParams{ApplicationID: w.Application.Id, DocumentID: doc.Id}); err != nil || visible.State != "queued" {
		t.Fatalf("submitted analysis: %+v %v", visible, err)
	}
	content, err := repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: w.Application.Id, DocumentID: doc.Id})
	if err != nil || !bytes.Equal(content.Content, requestedPDF) {
		t.Fatalf("submitted original: %v", err)
	}
}

func TestRequestedUploadConcurrentReplayFormatAndRevocationIntegration(t *testing.T) {
	f := newFixture(t)
	request := f.documentRequest(t, 1)
	c := f.requestedUpload(request)
	params := model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "file.pdf", Content: requestedPDF}
	foreign := c
	foreign.Actor.OrgID = uuid.New()
	if _, err := f.repo.StageDocument(t.Context(), foreign, params); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("foreign client upload: %v", err)
	}
	for _, content := range [][]byte{nil, []byte("not PDF"), bytes.Repeat([]byte("x"), 5*1024*1024+1)} {
		bad := params
		bad.Content = content
		if _, err := f.repo.StageDocument(t.Context(), c, bad); err == nil {
			t.Fatal("invalid file accepted")
		}
	}
	var wg sync.WaitGroup
	ids := make(chan uuid.UUID, 2)
	for range 2 {
		wg.Go(func() {
			d, err := f.repo.StageDocument(t.Context(), c, params)
			if err != nil {
				t.Error(err)
				return
			}
			ids <- d.Id
		})
	}
	wg.Wait()
	close(ids)
	var first uuid.UUID
	for id := range ids {
		if first == uuid.Nil {
			first = id
		}
		if first != id {
			t.Fatal("duplicate concurrent upload")
		}
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT count(*) FROM assistance_prepared_documents`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("duplicates: %d %v", count, err)
	}
	read := f.client
	read.Action = "read"
	w, err := f.repo.Execute(t.Context(), read)
	if err != nil {
		t.Fatal(err)
	}
	_, err = assistance.New(f.db).Cancel(t.Context(), model.AssistanceCommand{Actor: f.client.Actor, Key: uuid.New()}, f.client.AssistanceID, w.Assistance.RequestVersion)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.ReadDocument(t.Context(), f.agent, first); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("revoked access: %v", err)
	}
	if _, err := f.repo.StageDocument(t.Context(), c, params); !errors.Is(err, domain.ErrAssistanceNotFound) {
		t.Fatalf("revoked replay: %v", err)
	}
}

func TestRequestedDocumentBankRequestBindingAndMissingFileIntegration(t *testing.T) {
	f := newFixture(t)
	w := f.confirm(t, f.recommend(t).Recommendation)
	bankID := uuid.New()
	if _, err := f.db.Exec(t.Context(), `UPDATE applications SET status='NEEDS_INFO',submitted_at=now(),client_event_version=1 WHERE id=$1`, w.Application.Id); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `INSERT INTO info_requests(id,application_id,message,required_document_types,created_at) VALUES($1,$2,'Выписка',ARRAY['BANK_STATEMENT'],now())`, bankID, w.Application.Id); err != nil {
		t.Fatal(err)
	}
	c := f.agent
	c.Action, c.Key, c.Version = "document-requests", uuid.New(), w.Assistance.RequestVersion
	c.DocumentRequest = &model.DocumentRequestInput{BankRequestID: &bankID, Items: []model.DocumentRequirementInput{{DocumentType: "BANK_STATEMENT", Description: "Ответ на запрос банка"}}}
	w, err := f.repo.Execute(t.Context(), c)
	if err != nil {
		t.Fatal(err)
	}
	request := w.DocumentRequests[0]
	params := model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "bank.pdf", Content: requestedPDF}
	doc, err := f.repo.StageDocument(t.Context(), f.requestedUpload(request), params)
	if err != nil {
		t.Fatal(err)
	}
	var bucket, key string
	if err := f.db.QueryRow(t.Context(), `SELECT storage_bucket,storage_key FROM assistance_prepared_documents WHERE id=$1`, doc.Id).Scan(&bucket, &key); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.store.Delete(t.Context(), bucket, key); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.ReadDocument(t.Context(), f.agent, doc.Id); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("missing original: %v", err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE info_requests SET is_active=false WHERE id=$1`, bankID); err != nil {
		t.Fatal(err)
	}
	request.Version++
	retry := f.requestedUpload(request)
	if _, err := f.repo.StageDocument(t.Context(), retry, params); err == nil {
		t.Fatal("obsolete bank request accepted upload")
	}
	read := f.client
	read.Action = "read"
	w, err = f.repo.Execute(t.Context(), read)
	if err != nil || w.DocumentRequests[0].Items[0].Status != "STALE" {
		t.Fatalf("obsolete bank request state: %v", err)
	}
}

func TestPreparedDocumentAnalysisRevokedBeforeReadIntegration(t *testing.T) {
	f := newFixture(t)
	ctx := t.Context()
	f.repo.SetDocumentAnalysisMode("on")
	request := f.documentRequest(t, 1)
	doc, err := f.repo.StageDocument(ctx, f.requestedUpload(request), model.AddApplicationDocumentParams{DocumentType: "BANK_STATEMENT", FileName: "original.pdf", Content: requestedPDF})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE client_assistance_grants SET revoked_at=GREATEST(clock_timestamp(),activated_at) WHERE id=$1`, f.agent.GrantID); err != nil {
		t.Fatal(err)
	}
	if processed, err := worker.New(f.db, nil).ProcessOne(ctx); err != nil || !processed {
		t.Fatalf("cancel revoked job: %t %v", processed, err)
	}
	var state, code string
	if err := f.db.QueryRow(ctx, `SELECT state,error_code FROM document_analysis_jobs WHERE document_id=$1`, doc.Id).Scan(&state, &code); err != nil || state != "cancelled" || code != "SOURCE_CHANGED" {
		t.Fatalf("revoked before storage read: %s %s %v", state, code, err)
	}
}
