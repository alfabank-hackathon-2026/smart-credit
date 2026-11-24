package model

import "github.com/google/uuid"

type AssistanceCommand struct {
	Actor Principal
	Key   uuid.UUID
}

type AssistanceRequest struct {
	ApplicationID              *uuid.UUID `json:"application_id,omitempty"`
	ConsentVersion             int64      `json:"consent_version"`
	ExpectedApplicationVersion *int64     `json:"expected_application_version,omitempty"`
	ExpectedNeedVersion        *int64     `json:"expected_need_version,omitempty"`
	NeedID                     *uuid.UUID `json:"need_id,omitempty"`
}
