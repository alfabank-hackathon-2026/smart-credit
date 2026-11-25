package read

import (
	"encoding/base64"
	"encoding/json"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func parseFilter(input Input) (model.AssignmentFilter, error) {
	filter := model.AssignmentFilter{AgentID: input.AgentID, Status: input.Status, Limit: 20}
	if input.Limit != nil {
		filter.Limit = *input.Limit
	}

	if filter.AgentID == uuid.Nil || filter.Limit < 1 || filter.Limit > 100 {
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	switch filter.Status {
	case "", "OFFERED", "PENDING_ACTIVATION", "ACTIVE", "DECLINED", "EXPIRED", "ACTIVATION_REJECTED", domain.StatusClosed:
	default:
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	if input.Cursor == nil {
		return filter, nil
	}

	if len(*input.Cursor) == 0 || len(*input.Cursor) > 1024 {
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	payload, err := base64.RawURLEncoding.Strict().DecodeString(*input.Cursor)
	if err != nil {
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	var cursor model.AssignmentCursor
	if err := json.Unmarshal(payload, &cursor); err != nil {
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	if cursor.OfferedAt.IsZero() || cursor.ID == uuid.Nil ||
		cursor.AgentID != input.AgentID || cursor.Status != input.Status {
		return model.AssignmentFilter{}, domain.ErrInvalidAssignmentQuery
	}

	filter.After = &cursor

	return filter, nil
}

func encodeCursor(assignment domain.Assignment, input Input) (string, error) {
	payload, err := json.Marshal(model.AssignmentCursor{
		OfferedAt: assignment.OfferedAt, ID: assignment.ID,
		AgentID: input.AgentID, Status: input.Status,
	})
	if err != nil {
		return "", err
	}

	return base64.RawURLEncoding.EncodeToString(payload), nil
}
