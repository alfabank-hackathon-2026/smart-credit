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
		t.Fatalf("documents=%v err=%v", card.Documents, err)
	}
	id := card.Documents[0].ID
	params := model.GetDocumentContentParams{OrgID: f.params.OrgID, ApplicationID: f.draft.ID, DocumentID: id}
	var bucket, key string
	if err := f.db.QueryRow(t.Context(), `SELECT storage_bucket,storage_key FROM application_documents WHERE id=$1`, id).Scan(&bucket, &key); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ name, query string }{
		{"foreign bucket", `UPDATE application_documents SET storage_bucket='foreign-bucket' WHERE id=$1`},
		{"unmigrated legacy object", `UPDATE application_documents SET storage_bucket='' WHERE id=$1`},
		{"unknown key", `UPDATE application_documents SET storage_key='../private.txt' WHERE id=$1`},
		{"wrong checksum", `UPDATE application_documents SET sha256=repeat('0',64) WHERE id=$1`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := f.db.Exec(t.Context(), `UPDATE application_documents SET storage_bucket=$2,storage_key=$3,sha256=$4 WHERE id=$1`, id, bucket, key, card.Documents[0].Sha256)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := f.db.Exec(t.Context(), tc.query, id); err != nil {
				t.Fatal(err)
			}
			if got, err := f.repo.GetDocumentContent(t.Context(), params); !errors.Is(err, storage.ErrUnavailable) || len(got.Content) != 0 {
				t.Fatalf("invalid storage content served: %+v %v", got, err)
			}
		})
	}
}

func TestDocumentContentDetectsTruncatedFileIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	var id uuid.UUID
	var key string
	if err := f.db.QueryRow(t.Context(), `SELECT id,storage_key FROM application_documents WHERE application_id=$1 LIMIT 1`, f.draft.ID).Scan(&id, &key); err != nil {
		t.Fatal(err)
	}
	if err := f.repo.storage.Put(t.Context(), key, bytes.NewReader([]byte("x")), 1, "text/plain"); err != nil {
		t.Fatal(err)
	}
	if _, err := f.repo.GetDocumentContent(t.Context(), model.GetDocumentContentParams{ApplicationID: f.draft.ID, DocumentID: id}); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("truncated content err=%v", err)
	}
}
