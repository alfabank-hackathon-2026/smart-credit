package model

import (
	"time"

	"github.com/google/uuid"
)

const RefreshLifetime = 7 * 24 * time.Hour

type User struct {
	Principal
	PasswordHash string
	Active       bool
}

type LoginParams struct{ Email, Password string }

type RefreshSecret struct {
	Token string
	Hash  [32]byte
}

type RefreshSession struct {
	Hash                 [32]byte
	UserID               uuid.UUID
	CreatedAt, ExpiresAt time.Time
}

type SessionState struct {
	Principal
	Active               bool
	CreatedAt, ExpiresAt time.Time
	RevokedAt            *time.Time
}

type LoginResult struct {
	AccessToken      AccessToken
	RefreshToken     string
	RefreshExpiresAt time.Time
}

// HandoffIdentity is resolved from a server-verified protected application link.
type HandoffIdentity struct {
	UserID        uuid.UUID `json:"user_id"`
	OrgID         uuid.UUID `json:"org_id"`
	ApplicationID uuid.UUID `json:"application_id"`
}

type (
	HandoffParams struct{ Token, PreviousRefresh string }
	HandoffResult struct {
		LoginResult
		RedirectPath string
	}
)
