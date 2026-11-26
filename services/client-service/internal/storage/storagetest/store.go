// Package storagetest provides an in-memory Store for tests. It is never
// wired into the running service.
package storagetest

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"sort"
	"sync"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

type object struct {
	content     []byte
	contentType string
}

// Store is a thread-safe in-memory storage.Store with fault injection.
type Store struct {
	mu       sync.Mutex
	objects  map[string]object
	putErr   error
	openErr  error
	delErr   error
	openHook func(storage.Ref, []byte) []byte
}

// New returns an empty store.
func New() *Store { return &Store{objects: map[string]object{}} }

func key(ref storage.Ref) string { return ref.Bucket + "\x00" + ref.Key }

// FailPut makes the next Put calls fail with err until cleared.
func (s *Store) FailPut(err error) { s.mu.Lock(); s.putErr = err; s.mu.Unlock() }

// FailOpen makes the next Open calls fail with err until cleared.
func (s *Store) FailOpen(err error) { s.mu.Lock(); s.openErr = err; s.mu.Unlock() }

// FailDelete makes the next Delete calls fail with err until cleared.
func (s *Store) FailDelete(err error) { s.mu.Lock(); s.delErr = err; s.mu.Unlock() }

// OpenHook rewrites the bytes returned by Open (used to simulate truncation).
func (s *Store) OpenHook(hook func(storage.Ref, []byte) []byte) {
	s.mu.Lock()
	s.openHook = hook
	s.mu.Unlock()
}

func (s *Store) Put(_ context.Context, input storage.Object) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.putErr != nil {
		return s.putErr
	}
	s.objects[key(input.Ref)] = object{content: append([]byte(nil), input.Content...), contentType: input.ContentType}
	return nil
}

func (s *Store) Open(_ context.Context, ref storage.Ref) (io.ReadCloser, storage.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.openErr != nil {
		return nil, storage.Info{}, s.openErr
	}
	item, ok := s.objects[key(ref)]
	if !ok {
		return nil, storage.Info{}, fmt.Errorf("%w: %s", storage.ErrNotFound, ref.Key)
	}
	content := append([]byte(nil), item.content...)
	if s.openHook != nil {
		content = s.openHook(ref, content)
	}
	return io.NopCloser(bytes.NewReader(content)), storage.Info{Size: int64(len(content)), ContentType: item.contentType}, nil
}

func (s *Store) Stat(_ context.Context, ref storage.Ref) (storage.Info, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.objects[key(ref)]
	if !ok {
		return storage.Info{}, fmt.Errorf("%w: %s", storage.ErrNotFound, ref.Key)
	}
	return storage.Info{Size: int64(len(item.content)), ContentType: item.contentType}, nil
}

func (s *Store) Delete(_ context.Context, ref storage.Ref) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.delErr != nil {
		return s.delErr
	}
	delete(s.objects, key(ref))
	return nil
}

// Keys returns the stored object keys in sorted order.
func (s *Store) Keys() []string {
	s.mu.Lock()
	defer s.mu.Unlock()
	keys := make([]string, 0, len(s.objects))
	for raw := range s.objects {
		for index := range raw {
			if raw[index] == 0 {
				keys = append(keys, raw[index+1:])
				break
			}
		}
	}
	sort.Strings(keys)
	return keys
}

// Content returns a copy of the stored bytes for ref.
func (s *Store) Content(ref storage.Ref) ([]byte, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	item, ok := s.objects[key(ref)]
	return append([]byte(nil), item.content...), ok
}

// Has reports whether the object exists.
func (s *Store) Has(ref storage.Ref) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	_, ok := s.objects[key(ref)]
	return ok
}
