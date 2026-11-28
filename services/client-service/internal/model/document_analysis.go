package model

import (
	"encoding/json"
	"time"

	"github.com/google/uuid"
)

// DocumentAnalysis describes a technical review of one authorized file revision.
type DocumentAnalysis struct {
	ReplyToDocumentIDs []uuid.UUID     `json:"reply_to_document_ids,omitempty"`
	DocumentID         uuid.UUID       `json:"document_id"`
	SHA256             string          `json:"sha256"`
	ProfileVersion     string          `json:"profile_version"`
	State              string          `json:"state"`
	Revision           int64           `json:"revision"`
	CompletedAt        *time.Time      `json:"completed_at,omitempty"`
	ErrorCode          string          `json:"error_code,omitempty"`
	Report             json.RawMessage `json:"report,omitempty"`
}
