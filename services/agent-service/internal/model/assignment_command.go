package model

import "github.com/google/uuid"

type AssignmentCommand struct {
	AgentID      uuid.UUID
	AssignmentID uuid.UUID
	Key          uuid.UUID
	Version      int64
	Action       string
	Metadata     EventMetadata
}
