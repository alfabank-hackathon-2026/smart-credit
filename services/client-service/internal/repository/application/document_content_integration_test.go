package application

import (
	"bytes"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	getdocumentcontent "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/usecase/application/document/content"
)

func TestDocumentContentRequiresSubmittedApplicationIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	original := []byte("Демо-выписка\r\nОстаток: 1000.00\r\n")
	document, err := f.repo.AddDocument(t.Context(), model.AddApplicationDocumentParams{
		OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID,
		IdempotencyKey: uuid.New(), DocumentType: "BANK_STATEMENT", FileName: "Выписка.txt", Content: original,
	})
	if err != nil {
		t.Fatal(err)
	}
	params := model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: document.ID}
	if _, err := f.repo.GetDocumentContent(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("draft document is accessible: err=%v", err)
	}
	if _, err := f.db.Exec(t.Context(), "UPDATE applications SET submitted_at = $2 WHERE id = $1", f.draft.ID, time.Now()); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.GetDocumentContent(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("draft with timestamp is accessible: err=%v", err)
	}
	f.submit(t)
	usecase := getdocumentcontent.New(f.repo)
	got, err := usecase.Execute(t.Context(), params)
	if err != nil || !bytes.Equal(got.Content, original) || got.FileName != document.FileName {
		t.Fatalf("stored content=%+v, err=%v", got, err)
	}
	otherParams := f.params
	otherParams.IdempotencyID = uuid.New()
	other, err := f.repo.Create(t.Context(), otherParams)
	if err != nil {
		t.Fatal(err)
	}
	otherFixture := applicationFixture{db: f.db, repo: f.repo, params: otherParams, draft: other}
	otherFixture.submit(t)
	for _, target := range []model.GetDocumentContentParams{
		{ApplicationID: other.ID, DocumentID: document.ID},
		{ApplicationID: uuid.New(), DocumentID: document.ID},
		{ApplicationID: f.draft.ID, DocumentID: uuid.New()},
	} {
		if _, err := usecase.Execute(t.Context(), target); !errors.Is(err, domain.ErrDocumentNotFound) {
			t.Fatalf("missing or mismatched document accepted: params=%+v, err=%v", target, err)
		}
	}
	if _, err := f.db.Exec(t.Context(), "UPDATE applications SET status = 'CLOSED' WHERE id = $1", f.draft.ID); err != nil {
		t.Fatal(err)
	}
	if got, err := usecase.Execute(t.Context(), params); err != nil || !bytes.Equal(got.Content, original) {
		t.Fatalf("closed submitted application lost document: err=%v", err)
	}
}

func TestDocumentContentStorageFailuresIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	card, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || len(card.Documents) == 0 {
		t.Fatalf("submitted documents=%v, err=%v", card.Documents, err)
	}
	documentID := card.Documents[0].ID
	params := model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: documentID}
	ref := storage.Ref{Bucket: "test-bucket", Key: documentObjectKey(f.params.OrgID, f.draft.ID, documentID)}
	if _, ok := f.store.Content(ref); !ok {
		t.Fatal("fixture document is missing from the store")
	}
	reset := func(t *testing.T) {
		t.Helper()
		if _, err := f.db.Exec(t.Context(), "UPDATE application_documents SET bucket=$2, storage_key=$3 WHERE id=$1", documentID, ref.Bucket, ref.Key); err != nil {
			t.Fatal(err)
		}
	}
	for _, tc := range []struct {
		name string
		set  func(*testing.T)
	}{
		{"missing object", func(t *testing.T) {
			t.Helper()
			if err := f.store.Delete(t.Context(), ref); err != nil {
				t.Fatal(err)
			}
		}},
		{"unsafe storage key", func(t *testing.T) {
			t.Helper()
			if _, err := f.db.Exec(t.Context(), "UPDATE application_documents SET storage_key='../private.txt' WHERE id=$1", documentID); err != nil {
				t.Fatal(err)
			}
		}},
		{"foreign application key", func(t *testing.T) {
			t.Helper()
			foreign := storage.Ref{Bucket: "test-bucket", Key: "org/other/applications/" + uuid.NewString() + "/documents/" + uuid.NewString()}
			if err := f.store.Put(t.Context(), storage.Object{Ref: foreign, Content: []byte("private"), ContentType: "text/plain"}); err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec(t.Context(), "UPDATE application_documents SET storage_key=$2 WHERE id=$1", documentID, foreign.Key); err != nil {
				t.Fatal(err)
			}
		}},
		{"legacy row without bucket", func(t *testing.T) {
			t.Helper()
			if _, err := f.db.Exec(t.Context(), "UPDATE application_documents SET bucket=NULL WHERE id=$1", documentID); err != nil {
				t.Fatal(err)
			}
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			reset(t)
			if err := f.store.Put(t.Context(), storage.Object{Ref: ref, Content: []byte("statement"), ContentType: "text/plain"}); err != nil {
				t.Fatal(err)
			}
			tc.set(t)
			if got, err := f.repo.GetDocumentContent(t.Context(), params); !errors.Is(err, domain.ErrDocumentNotFound) || len(got.Content) != 0 {
				t.Fatalf("unsafe or missing object was served: content=%+v, err=%v", got, err)
			}
		})
	}
}

func TestDocumentContentDetectsTruncatedObjectIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	card, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || len(card.Documents) == 0 {
		t.Fatalf("documents=%v, err=%v", card.Documents, err)
	}
	documentID := card.Documents[0].ID
	f.store.OpenHook(func(_ storage.Ref, content []byte) []byte {
		if len(content) > 1 {
			return content[:1]
		}
		return content
	})
	if _, err := f.repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: documentID}); err == nil || errors.Is(err, domain.ErrDocumentNotFound) {
		t.Fatalf("truncated content did not produce a storage error: err=%v", err)
	}
}

func TestDocumentContentReportsUnavailableStorageIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	card, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || len(card.Documents) == 0 {
		t.Fatalf("documents=%v, err=%v", card.Documents, err)
	}
	f.store.FailOpen(storage.ErrUnavailable)
	if _, err := f.repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: card.Documents[0].ID}); !errors.Is(err, domain.ErrStorageUnavailable) {
		t.Fatalf("storage outage must map to ErrStorageUnavailable, got %v", err)
	}
}

func TestDocumentUploadCompensatesFailedMetadataIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	store := f.store
	if _, err := f.db.Exec(t.Context(), `ALTER TABLE application_documents ADD CONSTRAINT test_reject_document CHECK (false) NOT VALID`); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_, _ = f.db.Exec(t.Context(), `ALTER TABLE application_documents DROP CONSTRAINT IF EXISTS test_reject_document`)
	})
	_, err := f.repo.AddDocument(t.Context(), model.AddApplicationDocumentParams{
		OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID,
		IdempotencyKey: uuid.New(), DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("statement"),
	})
	if err == nil {
		t.Fatal("metadata insert should fail")
	}
	if keys := store.Keys(); len(keys) != 0 {
		t.Fatalf("failed upload left an object behind: %v", keys)
	}
}
