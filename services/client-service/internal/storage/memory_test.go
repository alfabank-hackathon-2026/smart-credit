package storage_test

import (
	"context"
	"errors"
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage/storagetest"
)

func TestMemoryStoreContract(t *testing.T) {
	ctx := context.Background()
	store := storagetest.New()
	ref := storage.Ref{Bucket: "bucket", Key: "org/x/applications/y/documents/z"}
	content := []byte("statement")
	sum := "0f343b0931126a20f133d67c2b018a3b"

	if _, _, err := store.Open(ctx, ref); !errors.Is(err, storage.ErrNotFound) {
		t.Fatalf("missing object must be not found, got %v", err)
	}
	if err := store.Put(ctx, storage.Object{Ref: ref, Content: content, ContentType: "text/plain", SHA256Hex: sum}); err != nil {
		t.Fatal(err)
	}
	body, info, err := store.Open(ctx, ref)
	if err != nil {
		t.Fatal(err)
	}
	if info.Size != int64(len(content)) || info.ContentType != "text/plain" {
		t.Fatalf("info=%+v", info)
	}
	read := make([]byte, len(content))
	if _, err := body.Read(read); err != nil {
		t.Fatal(err)
	}
	if string(read) != string(content) {
		t.Fatalf("content=%q", read)
	}
	_ = body.Close()

	if err := store.Delete(ctx, ref); err != nil {
		t.Fatal(err)
	}
	if store.Has(ref) {
		t.Fatal("object must be deleted")
	}
	if err := store.Delete(ctx, ref); err != nil {
		t.Fatalf("repeated delete must stay idempotent: %v", err)
	}
}
