package me

import (
	"context"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type Repository interface {
	FetchCurrent(context.Context, uuid.UUID) (model.CurrentUser, error)
}
