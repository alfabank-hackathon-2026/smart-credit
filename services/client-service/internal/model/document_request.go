package model

import (
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
)

// A request belongs to one assistance and grant, never to the whole organization.
type DocumentRequestInput struct {
	BankRequestID *uuid.UUID                 `json:"bank_request_id,omitempty"`
	Items         []DocumentRequirementInput `json:"items"`
}

type DocumentRequirementInput struct {
	DocumentType   common.DocumentType `json:"document_type"`
	Description    string              `json:"description"`
	RequirementID  *string             `json:"requirement_id,omitempty"`
	CoveragePeriod *common.DatePeriod  `json:"coverage_period,omitempty"`
}

type DocumentRequest struct {
	ID            uuid.UUID             `json:"id"`
	AssistanceID  uuid.UUID             `json:"assistance_id"`
	GrantID       uuid.UUID             `json:"grant_id"`
	Version       int64                 `json:"version"`
	CreatedAt     time.Time             `json:"created_at"`
	BankRequestID *uuid.UUID            `json:"bank_request_id,omitempty"`
	Items         []DocumentRequirement `json:"items"`
}

type DocumentRequirement struct {
	DocumentRequirementInput
	ID        uuid.UUID                 `json:"id"`
	Status    string                    `json:"status"`
	Reason    string                    `json:"reason,omitempty"`
	Documents []common.DocumentMetadata `json:"documents"`
}

type DocumentReview struct {
	RequestID  uuid.UUID `json:"request_id"`
	ItemID     uuid.UUID `json:"item_id"`
	DocumentID uuid.UUID `json:"document_id"`
	Decision   string    `json:"decision"`
	Reason     string    `json:"reason,omitempty"`
}

// A package may bind an existing original to requirements learned after product
// selection. This changes package metadata, never the stored bytes or source.
type DocumentBinding struct {
	DocumentID     uuid.UUID          `json:"document_id"`
	RequirementID  string             `json:"requirement_id"`
	CoveragePeriod *common.DatePeriod `json:"coverage_period,omitempty"`
}
