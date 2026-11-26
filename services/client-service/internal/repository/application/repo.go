package application

import (
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/storage"
)

// Repository persists applications and keeps document originals in object
// storage. There is no local filesystem fallback: a storage outage surfaces
// as domain.ErrStorageUnavailable and maps to 503.
type Repository struct {
	db     DB
	store  storage.Store
	bucket string
}

// New builds the repository. The bucket is part of the S3 configuration and
// is recorded next to every object key.
func New(db DB, store storage.Store, bucket string) *Repository {
	return &Repository{db: db, store: store, bucket: bucket}
}
