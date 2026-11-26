package application

import (
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentcleanup"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/documentmigration"
)

type failingDocuments struct {
	storage.Store
	put, remove bool
}

func (s failingDocuments) Put(ctx context.Context, key string, r io.Reader, size int64, mime string) error {
	if s.put {
		return storage.ErrUnavailable
	}
	return s.Store.Put(ctx, key, r, size, mime)
}

func (s failingDocuments) Delete(ctx context.Context, bucket, key string) error {
	if s.remove {
		return storage.ErrUnavailable
	}
	return s.Store.Delete(ctx, bucket, key)
}

func uploadParams(f applicationFixture) model.AddApplicationDocumentParams {
	return model.AddApplicationDocumentParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, IdempotencyKey: uuid.New(), DocumentType: "BANK_STATEMENT", FileName: "statement.txt", Content: []byte("statement")}
}

func TestDocumentS3FailureCompensationAndOrphanCleanupIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	store := f.repo.storage
	params := uploadParams(f)
	// A failed PUT cannot publish metadata or consume an idempotency key.
	f.repo.storage = failingDocuments{Store: store, put: true}
	if _, err := f.repo.AddDocument(t.Context(), params); !errors.Is(err, storage.ErrUnavailable) {
		t.Fatalf("PUT failure: %v", err)
	}
	var count int
	if err := f.db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM application_documents)+(SELECT count(*) FROM idempotency_keys WHERE route LIKE '%/documents')`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("published failed upload: %d %v", count, err)
	}
	// Force DB failure after PUT and fail compensation; the durable orphan record
	// allows a restarted worker to remove the object later.
	_, err := f.db.Exec(t.Context(), `CREATE FUNCTION reject_document() RETURNS trigger LANGUAGE plpgsql AS $$ BEGIN RAISE EXCEPTION 'injected metadata failure'; END $$; CREATE TRIGGER reject_document BEFORE INSERT ON application_documents FOR EACH ROW EXECUTE FUNCTION reject_document()`)
	if err != nil {
		t.Fatal(err)
	}
	f.repo.storage = failingDocuments{Store: store, remove: true}
	if _, err := f.repo.AddDocument(t.Context(), params); err == nil {
		t.Fatal("expected metadata rollback")
	}
	if _, err := f.db.Exec(t.Context(), `DROP TRIGGER reject_document ON application_documents; UPDATE document_objects SET created_at=now()-interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	cleaner := documentcleanup.New(f.db, store)
	for i := 0; i < 2; i++ {
		if done, err := cleaner.CleanOne(t.Context()); err != nil || !done {
			t.Fatalf("orphan cleanup: %v %v", done, err)
		}
	}
	if done, err := cleaner.CleanOne(t.Context()); err != nil || done {
		t.Fatalf("extra cleanup: %v %v", done, err)
	}
	f.repo.storage = store
	doc, err := f.repo.AddDocument(t.Context(), params)
	if err != nil {
		t.Fatal(err)
	}
	// An aged, referenced object is never an orphan.
	if _, err := f.db.Exec(t.Context(), `UPDATE document_objects SET created_at=now()-interval '2 hours'`); err != nil {
		t.Fatal(err)
	}
	if done, err := cleaner.CleanOne(t.Context()); err != nil || done {
		t.Fatalf("referenced object cleaned: %v %v", done, err)
	}
	reader, err := store.Get(t.Context(), store.Bucket(), doc.StorageKey)
	if err != nil {
		t.Fatal(err)
	}
	_ = reader.Close()
}

func TestDocumentMigrationVerifiesAndRetainsOriginalIntegration(t *testing.T) {
	f := newApplicationFixture(t)
	doc, err := f.repo.AddDocument(t.Context(), uploadParams(f))
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	key := f.draft.ID.String() + "/" + doc.ID.String()
	content := []byte("statement")
	if err := os.MkdirAll(filepath.Join(directory, f.draft.ID.String()), 0o700); err != nil {
		t.Fatal(err)
	}
	original := filepath.Join(directory, key)
	if err := os.WriteFile(original, []byte("corrupted"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE application_documents SET storage_bucket='',storage_key=$1 WHERE id=$2;`, key, doc.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := f.db.Exec(t.Context(), `UPDATE document_objects SET bucket='',object_key=$1 WHERE bucket=$2 AND object_key=$3`, key, f.repo.storage.Bucket(), doc.StorageKey); err != nil {
		t.Fatal(err)
	}
	if _, err := documentmigration.One(t.Context(), f.db, f.repo.storage, directory); err == nil {
		t.Fatal("corrupted original migrated")
	}
	if err := os.WriteFile(original, content, 0o600); err != nil {
		t.Fatal(err)
	}
	if done, err := documentmigration.One(t.Context(), f.db, f.repo.storage, directory); err != nil || !done {
		t.Fatalf("migration: %v %v", done, err)
	}
	if done, err := documentmigration.One(t.Context(), f.db, f.repo.storage, directory); err != nil || done {
		t.Fatalf("migration replay: %v %v", done, err)
	}
	retained, err := os.ReadFile(original)
	if err != nil || !bytes.Equal(retained, content) {
		t.Fatalf("original removed or modified: %v", err)
	}
	var bucket, target string
	if err := f.db.QueryRow(t.Context(), `SELECT storage_bucket,storage_key FROM application_documents WHERE id=$1`, doc.ID).Scan(&bucket, &target); err != nil {
		t.Fatal(err)
	}
	reader, err := f.repo.storage.Get(t.Context(), bucket, target)
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	remote, err := io.ReadAll(reader)
	if err != nil || !bytes.Equal(remote, content) {
		t.Fatalf("migrated bytes mismatch: %v", err)
	}
}
