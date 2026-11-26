package testutil

import (
	"bytes"
	"context"
	"io"
	"os"
	"sync"
	"testing"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

// Documents uses the isolated S3 test endpoint when provided, otherwise memory.
// The in-memory adapter is test-only and is never wired into the service.
func Documents(t *testing.T) storage.Store {
	t.Helper()
	if endpoint := os.Getenv("CLIENT_TEST_S3_ENDPOINT"); endpoint != "" {
		store, err := storage.New(storage.Config{Endpoint: endpoint, Bucket: "client-test-documents", Region: "us-east-1", AccessKey: "client_check", SecretKey: "client_check_secret"})
		if err != nil {
			t.Fatal(err)
		}
		if err = store.EnsurePrivate(t.Context()); err != nil {
			t.Fatal(err)
		}
		return store
	}
	return &memoryDocuments{objects: make(map[string][]byte)}
}

type memoryDocuments struct {
	mu      sync.Mutex
	objects map[string][]byte
}

func (m *memoryDocuments) Bucket() string { return "test-documents" }
func (m *memoryDocuments) Put(_ context.Context, key string, r io.Reader, _ int64, _ string) error {
	content, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	m.objects[key] = content
	return nil
}

func (m *memoryDocuments) Get(_ context.Context, bucket, key string) (io.ReadCloser, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	content, ok := m.objects[key]
	if !ok || bucket != m.Bucket() {
		return nil, storage.ErrUnavailable
	}
	return io.NopCloser(bytes.NewReader(content)), nil
}

func (m *memoryDocuments) Delete(_ context.Context, bucket, key string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if bucket != m.Bucket() {
		return storage.ErrUnavailable
	}
	delete(m.objects, key)
	return nil
}
