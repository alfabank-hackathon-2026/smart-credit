package model

import "github.com/google/uuid"

type Principal struct {
	Expires   int64
	UserID    uuid.UUID
	OrgID     uuid.UUID
	Role      string
	CanSubmit bool
}
