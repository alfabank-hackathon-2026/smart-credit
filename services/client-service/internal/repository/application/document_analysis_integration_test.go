package application

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/documentanalysis"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	worker "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentanalysis"
)

func (f applicationFixture) analysisUpload() model.AddApplicationDocumentParams {
	return model.AddApplicationDocumentParams{
		OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, IdempotencyKey: uuid.New(),
		DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("Unrecognized statement profile"),
	}
}

func requireAnalysisWork(t *testing.T, w *worker.Worker) {
	t.Helper()
	if processed, err := w.ProcessOne(t.Context()); err != nil || !processed {
		t.Fatalf("process analysis: processed=%t err=%v", processed, err)
	}
}

func TestDocumentAnalysisUploadReplayAndACLIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	ctx := t.Context()
	f.repo.WithDocumentAnalysis("on")
	upload := f.analysisUpload()
	doc, err := f.repo.AddDocument(ctx, upload)
	if err != nil {
		t.Fatal(err)
	}
	client := model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: doc.ID, OrgID: f.params.OrgID}
	for _, org := range []uuid.UUID{uuid.Nil, uuid.New()} {
		target := client
		target.OrgID = org
		if _, err := f.repo.GetDocumentAnalysis(ctx, target); !errors.Is(err, domain.ErrDocumentNotFound) {
			t.Fatalf("unauthorized read: %v", err)
		}
	}
	reader := New(Adapt(f.db)).WithDocumentAnalysis("on") // DB-only read path.
	queued, err := reader.GetDocumentAnalysis(ctx, client)
	if err != nil || queued.State != "queued" || queued.Revision <= 0 || queued.SHA256 != doc.Sha256 {
		t.Fatalf("queued=%+v err=%v", queued, err)
	}
	w := worker.New(f.db, f.repo.storage)
	requireAnalysisWork(t, w)
	finished, err := reader.GetDocumentAnalysis(ctx, client)
	if err != nil {
		t.Fatal(err)
	}
	requireFinishedAnalysis(t, finished, queued.Revision)
	if replay, err := f.repo.AddDocument(ctx, upload); err != nil || replay.ID != doc.ID {
		t.Fatalf("replay document=%+v err=%v", replay, err)
	}
	if more, err := w.ProcessOne(ctx); err != nil || more {
		t.Fatalf("duplicate work: %t %v", more, err)
	}
	replay, err := reader.GetDocumentAnalysis(ctx, client)
	if err != nil || replay.Revision != finished.Revision {
		t.Fatalf("replay analysis=%+v err=%v", replay, err)
	}
	for _, mode := range []string{"off", "shadow"} {
		result, err := reader.WithDocumentAnalysis(mode).GetDocumentAnalysis(ctx, client)
		if err != nil || result.State != "not_analyzed" || result.Report != nil {
			t.Fatalf("%s result: %+v %v", mode, result, err)
		}
	}
	reader.WithDocumentAnalysis("on")
	f.submit(t)
	bank := client
	bank.OrgID = uuid.Nil
	visible, err := reader.GetDocumentAnalysis(ctx, bank)
	if err != nil || visible.Revision != finished.Revision {
		t.Fatalf("bank result=%+v err=%v", visible, err)
	}
	if _, err := f.db.Exec(ctx, `UPDATE application_documents SET sha256=repeat('a',64) WHERE id=$1`, doc.ID); err != nil {
		t.Fatal(err)
	}
	stale, err := reader.GetDocumentAnalysis(ctx, client)
	if err != nil || stale.State != "not_analyzed" || stale.Report != nil {
		t.Fatalf("stale=%+v err=%v", stale, err)
	}
}

func requireFinishedAnalysis(t *testing.T, finished model.DocumentAnalysis, previousRevision int64) {
	t.Helper()
	if finished.State != "partial" || finished.CompletedAt == nil || finished.Revision <= previousRevision {
		t.Fatalf("unexpected completion: %+v", finished)
	}
	var report documentanalysis.Report
	if err := json.Unmarshal(finished.Report, &report); err != nil || report.State != finished.State || len(report.Checks) == 0 {
		t.Fatalf("unexpected report: %+v err=%v", report, err)
	}
}

type analysisGetHook struct {
	storage.Store
	get func(context.Context, string, string) (io.ReadCloser, error)
}

func (s analysisGetHook) Get(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
	return s.get(ctx, bucket, key)
}

func TestDocumentAnalysisLeaseFencesStaleResultIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	f.repo.WithDocumentAnalysis("on")
	doc, err := f.repo.AddDocument(t.Context(), f.analysisUpload())
	if err != nil {
		t.Fatal(err)
	}
	store := analysisGetHook{Store: f.repo.storage, get: func(ctx context.Context, bucket, key string) (io.ReadCloser, error) {
		if _, err := f.db.Exec(ctx, `UPDATE document_analysis_jobs SET lease_until=now()-interval '1 second' WHERE document_id=$1`, doc.ID); err != nil {
			t.Fatal(err)
		}
		requireAnalysisWork(t, worker.New(f.db, f.repo.storage))
		return io.NopCloser(bytes.NewBufferString("corrupted")), nil
	}}
	requireAnalysisWork(t, worker.New(f.db, store))
	var state string
	var attempts int
	if err := f.db.QueryRow(t.Context(), `SELECT state,attempts FROM document_analysis_jobs WHERE document_id=$1`, doc.ID).Scan(&state, &attempts); err != nil || state != "partial" || attempts != 2 {
		t.Fatalf("late worker overwrote result: %s %d %v", state, attempts, err)
	}
}

func TestDocumentAnalysisRetryAndRollbackIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	ctx := t.Context()
	f.repo.WithDocumentAnalysis("on")
	upload := f.analysisUpload()
	if _, err := f.db.Exec(ctx, `ALTER TABLE document_analysis_jobs ADD CONSTRAINT reject_jobs CHECK(false)`); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.AddDocument(ctx, upload); err == nil {
		t.Fatal("expected enqueue failure")
	}
	var count int
	if err := f.db.QueryRow(ctx, `SELECT count(*) FROM application_documents WHERE application_id=$1`, f.draft.ID).Scan(&count); err != nil || count != 0 {
		t.Fatalf("upload committed without job: %d %v", count, err)
	}
	if _, err := f.db.Exec(ctx, `ALTER TABLE document_analysis_jobs DROP CONSTRAINT reject_jobs`); err != nil {
		t.Fatal(err)
	}
	doc, err := f.repo.AddDocument(ctx, upload)
	if err != nil {
		t.Fatal(err)
	}
	w := worker.New(f.db, nil)
	for range 3 {
		requireAnalysisWork(t, w)
		if _, err := f.db.Exec(ctx, `UPDATE document_analysis_jobs SET available_at=now() WHERE document_id=$1`, doc.ID); err != nil {
			t.Fatal(err)
		}
	}
	p := model.GetDocumentContentParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, DocumentID: doc.ID}
	result, err := f.repo.GetDocumentAnalysis(ctx, p)
	if err != nil || result.State != "failed" || result.ErrorCode != "STORAGE_UNAVAILABLE" || result.Report != nil {
		t.Fatalf("failure=%+v err=%v", result, err)
	}
	if more, err := w.ProcessOne(ctx); err != nil || more {
		t.Fatalf("retry after exhaustion: %t %v", more, err)
	}
}

func TestDocumentAnalysisHistoricalAndShadowIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	ctx := t.Context()
	legacy, err := f.repo.AddDocument(ctx, f.analysisUpload())
	if err != nil {
		t.Fatal(err)
	}
	reader := New(Adapt(f.db)).WithDocumentAnalysis("on")
	target := model.GetDocumentContentParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, DocumentID: legacy.ID}
	if old, err := reader.GetDocumentAnalysis(ctx, target); err != nil || old.State != "not_analyzed" || old.Revision != 0 {
		t.Fatalf("legacy analysis: %+v %v", old, err)
	}
	f.repo.WithDocumentAnalysis("shadow")
	shadow, err := f.repo.AddDocument(ctx, f.analysisUpload())
	if err != nil {
		t.Fatal(err)
	}
	target.DocumentID = shadow.ID
	if err := f.repo.storage.Put(ctx, shadow.StorageKey, bytes.NewReader([]byte("wrong")), 5, "text/plain"); err != nil {
		t.Fatal(err)
	}
	requireAnalysisWork(t, worker.New(f.db, f.repo.storage))
	if hidden, err := f.repo.GetDocumentAnalysis(ctx, target); err != nil || hidden.State != "not_analyzed" || hidden.Report != nil {
		t.Fatalf("shadow visible: %+v %v", hidden, err)
	}
	if failed, err := reader.GetDocumentAnalysis(ctx, target); err != nil || failed.State != "failed" || failed.ErrorCode != "ORIGINAL_INTEGRITY" || failed.Report != nil {
		t.Fatalf("integrity result: %+v %v", failed, err)
	}
}

func TestWorkerRecoversHistoricalStatementIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	ctx := t.Context()
	upload := f.analysisUpload()
	data, err := os.ReadFile("../../../../../demo/jury-documents/03_llc_liquidation/bank_statement.txt")
	if err != nil {
		t.Fatal(err)
	}
	upload.Content = data
	doc, err := f.repo.AddDocument(ctx, upload) // Uploaded before the analysis worker was enabled.
	if err != nil {
		t.Fatal(err)
	}
	upload.IdempotencyKey = uuid.New()
	missing, err := f.repo.AddDocument(ctx, upload)
	if err != nil {
		t.Fatal(err)
	}
	// The cursor must pass the missing original before it reaches the eligible one.
	if bytes.Compare(missing.ID[:], doc.ID[:]) > 0 {
		missing, doc = doc, missing
	}
	if _, err := f.db.Exec(ctx, `UPDATE document_objects SET deleted_at=now() WHERE object_key=$1`, missing.StorageKey); err != nil {
		t.Fatal(err)
	}
	target := model.GetDocumentContentParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, DocumentID: doc.ID}
	reader := f.repo.WithDocumentAnalysis("on")
	before, err := reader.Get(ctx, f.params.OrgID, f.draft.ID)
	if err != nil {
		t.Fatal(err)
	}
	workers, cancel := context.WithCancel(ctx)
	done := make(chan struct{}, 2)
	defer func() { cancel(); <-done; <-done }()
	for range 2 {
		go func() {
			worker.New(f.db, f.repo.storage).Run(workers, slog.New(slog.NewTextHandler(io.Discard, nil)))
			done <- struct{}{}
		}()
	}
	deadline := time.Now().Add(6 * time.Second)
	var saved model.DocumentAnalysis
	for {
		saved, err = reader.GetDocumentAnalysis(ctx, target)
		if err != nil {
			t.Fatal(err)
		}
		if saved.CompletedAt != nil {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("historical document remained %s", saved.State)
		}
		time.Sleep(20 * time.Millisecond)
	}
	var report documentanalysis.Report
	if err := json.Unmarshal(saved.Report, &report); err != nil {
		t.Fatal(err)
	}
	if saved.State != "partial" || report.PaymentEvidence == nil || !report.PaymentEvidence.Complete || report.PaymentEvidence.Count != 180 || len(report.PaymentEvidence.Rows) != 180 {
		t.Fatalf("historical statement lacks payment evidence, state=%s", saved.State)
	}
	if !slices.ContainsFunc(report.Checks, func(check documentanalysis.Check) bool {
		return check.Code == "totals" && check.Status == "passed" && check.Source == "Строка 18"
	}) {
		t.Fatalf("statement totals were not verified: %+v", report.Checks)
	}
	var count, attempts int
	if err := f.db.QueryRow(ctx, `SELECT count(*),sum(attempts) FROM document_analysis_jobs`).Scan(&count, &attempts); err != nil || count != 1 || attempts != 1 {
		t.Fatalf("persisted jobs=%d attempts=%d err=%v", count, attempts, err)
	}
	if after, err := reader.Get(ctx, f.params.OrgID, f.draft.ID); err != nil || after.Version != before.Version || after.Status != before.Status {
		t.Fatalf("recovery changed the application: %v", err)
	}
	target.OrgID = uuid.Nil
	if _, err := reader.GetDocumentAnalysis(ctx, target); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("bank can read an unsubmitted document: %v", err)
	}
}

func TestDocumentAnalysisProfileUpgradeIntegration(t *testing.T) {
	for _, tc := range []struct {
		name, migration, previous, current string
		pdf                                bool
	}{
		{"statement", "00025_payment_evidence.sql", "statement-checks-v1", "statement-checks-v2", false},
		{"document fields", "00028_document_fields.sql", "business-plan-ocr-v1", "document-fields-qwen-v1", true},
		{"full document", "00029_full_document_fields.sql", "document-fields-qwen-v1", "document-fields-qwen-v2", true},
		{"streamed document", "00030_stream_document_fields.sql", "document-fields-qwen-v2", documentanalysis.ProfileVersion, true},
		{"business plan scan", "00027_scan_codes.sql", "statement-checks-v2", "business-plan-ocr-v1", true},
	} {
		t.Run(tc.name, func(t *testing.T) { testAnalysisProfileUpgrade(t, tc.migration, tc.previous, tc.current, tc.pdf) })
	}
}

func testAnalysisProfileUpgrade(t *testing.T, filename, previous, current string, pdf bool) {
	t.Helper()
	f := newApplicationFixture(t)
	ctx := t.Context()
	migration, err := os.ReadFile("../../../migrations/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	up, down, ok := strings.Cut(string(migration), "-- +goose Down")
	if !ok {
		t.Fatal("missing rollback")
	}
	exec := func(sql string, params ...any) {
		t.Helper()
		if _, err := f.db.Exec(ctx, sql, params...); err != nil {
			t.Fatal(err)
		}
	}
	const register = `INSERT INTO document_analysis_jobs (document_id,application_document_id,org_id,sha256,profile_version,
		company_inn,document_type,content_type,period_from,period_to)
		SELECT document_id,application_document_id,org_id,sha256,$2,company_inn,document_type,content_type,period_from,period_to
		FROM document_analysis_sources WHERE document_id=$1`
	upload := func() uuid.UUID {
		t.Helper()
		params := f.analysisUpload()
		if pdf {
			params.DocumentType, params.FileName, params.Content = "BUSINESS_PLAN", "plan.pdf", []byte("%PDF-1.7 synthetic scan")
		}
		doc, err := f.repo.AddDocument(ctx, params)
		if err != nil {
			t.Fatal(err)
		}
		return doc.ID
	}
	assertState := func(id uuid.UUID, profile, want string) {
		t.Helper()
		var state string
		err := f.db.QueryRow(ctx, `SELECT state FROM current_document_analysis_jobs WHERE document_id=$1 AND profile_version=$2`, id, profile).Scan(&state)
		if err != nil || state != want {
			t.Fatalf("profile %s expected %s got %s: %v", profile, want, state, err)
		}
	}
	exec(down)
	existing := upload()
	exec(register, existing, previous)
	exec(`UPDATE document_analysis_jobs SET state='needs_review',report='{"state":"needs_review","checks":[{"code":"limit","status":"unknown"}]}' WHERE document_id=$1`, existing)
	exec(up)
	assertState(existing, previous, "needs_review")
	assertState(existing, current, "queued")

	rolling := upload()
	exec(register, rolling, previous)
	assertState(rolling, current, "queued")
	currentOnly := upload()
	exec(register, currentOnly, current)
	exec(down)
	assertState(currentOnly, previous, "queued")
	assertState(existing, previous, "needs_review")
}

func TestUnavailableDocumentModelRetainsOriginalTextIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	ctx := t.Context()
	f.repo.WithDocumentAnalysis("on")
	upload := f.analysisUpload()
	upload.DocumentType = "BUSINESS_PLAN"
	upload.Content = []byte("Просим предоставить 810000 RUB.")
	doc, err := f.repo.AddDocument(ctx, upload)
	if err != nil {
		t.Fatal(err)
	}
	w := worker.New(f.db, f.repo.storage).WithAssistant("unix:/tmp/" + uuid.NewString() + ".sock")
	for range 3 {
		requireAnalysisWork(t, w)
		if _, err := f.db.Exec(ctx, "UPDATE document_analysis_jobs SET available_at=now() WHERE document_id=$1 AND state='queued'", doc.ID); err != nil {
			t.Fatal(err)
		}
	}
	saved, err := f.repo.GetDocumentAnalysis(ctx, model.GetDocumentContentParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, DocumentID: doc.ID})
	if err != nil {
		t.Fatal(err)
	}
	var report documentanalysis.Report
	if err := json.Unmarshal(saved.Report, &report); err != nil {
		t.Fatal(err)
	}
	if report.ExtractedText != string(upload.Content) || len(report.Fields) != 0 || !slices.ContainsFunc(report.Checks, func(c documentanalysis.Check) bool {
		return c.Code == "document_model_unavailable" && c.Status == "unknown"
	}) {
		t.Fatalf("unexpected fallback report: %+v", report)
	}
}
