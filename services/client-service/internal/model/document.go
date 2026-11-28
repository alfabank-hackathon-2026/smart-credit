package model

import "github.com/google/uuid"

type GetDocumentContentParams struct {
	OrgID              uuid.UUID
	ApplicationID      uuid.UUID
	DocumentID         uuid.UUID
	AllowPartnerIntake bool
}

type DocumentContent struct {
	FileName string
	Content  []byte
}
