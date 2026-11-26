package httpapi

import (
	"context"
	"errors"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/generated"
	authmiddleware "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type CoinReader interface {
	List(context.Context, uuid.UUID, *uuid.UUID, int) (model.CoinPage, error)
}

func (s *server) ListAgentCoins(ctx context.Context, request generated.ListAgentCoinsRequestObject) (generated.ListAgentCoinsResponseObject, error) {
	agent, ok := authmiddleware.AgentID(ctx)
	if !ok || s.coins == nil {
		return nil, domain.ErrAssignmentCommandUnavailable
	}
	limit := 20
	if request.Params.Limit != nil {
		limit = *request.Params.Limit
	}
	if limit < 1 || limit > 100 {
		return nil, domain.ErrInvalidAssignmentQuery
	}
	var cursor *uuid.UUID
	if request.Params.Cursor != nil {
		id, err := uuid.Parse(*request.Params.Cursor)
		if err != nil || id == uuid.Nil {
			return nil, domain.ErrInvalidAssignmentQuery
		}
		cursor = &id
	}
	page, err := s.coins.List(ctx, agent, cursor, limit)
	if err != nil {
		if errors.Is(err, domain.ErrInvalidAssignmentQuery) {
			return nil, err
		}
		return nil, errors.Join(domain.ErrAssignmentCommandUnavailable, err)
	}

	response := generated.ListAgentCoins200JSONResponse{
		Body: generated.CoinPage{Balance: page.Balance, NextCursor: page.Next, Items: make([]generated.CoinEntry, 0, len(page.Entries))},
	}
	noStore := "no-store"
	response.Headers.CacheControl = &noStore
	for _, entry := range page.Entries {
		response.Body.Items = append(response.Body.Items, generated.CoinEntry{
			Id: entry.ID, AssistanceId: entry.AssistanceID, ApplicationId: entry.ApplicationID,
			Stage: generated.CoinEntryStage(entry.Stage), Reason: generated.CoinEntryReason(entry.Reason),
			Amount: entry.Amount, RuleVersion: entry.RuleVersion, OccurredAt: entry.OccurredAt,
		})
	}
	return response, nil
}
