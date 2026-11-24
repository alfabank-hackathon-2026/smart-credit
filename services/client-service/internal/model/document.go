package model

import "github.com/google/uuid"

type GetDocumentContentParams struct {
	ApplicationID uuid.UUID
	DocumentID    uuid.UUID
}

type DocumentContent struct {
	FileName string
	Content  []byte
}
