package model

import "github.com/google/uuid"

type GetDocumentContentParams struct {
	OrgID         uuid.UUID
	ApplicationID uuid.UUID
	DocumentID    uuid.UUID
}

type DocumentContent struct {
	FileName string
	Content  []byte
}
