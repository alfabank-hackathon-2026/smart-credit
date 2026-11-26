package agentidentity

import (
	"context"

	"github.com/google/uuid"
)

type contextKey struct{}

type identity struct {
	subject uuid.UUID
	token   string
}

func WithVerifiedToken(ctx context.Context, subject uuid.UUID, token string) context.Context {
	return context.WithValue(ctx, contextKey{}, identity{subject: subject, token: token})
}

func Subject(ctx context.Context) (uuid.UUID, bool) {
	value, ok := ctx.Value(contextKey{}).(identity)

	return value.subject, ok && value.subject != uuid.Nil
}

func Token(ctx context.Context, subject uuid.UUID) (string, bool) {
	value, ok := ctx.Value(contextKey{}).(identity)

	return value.token, ok && subject != uuid.Nil && value.subject == subject && value.token != ""
}
