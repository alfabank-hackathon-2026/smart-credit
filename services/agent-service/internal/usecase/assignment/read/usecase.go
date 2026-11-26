package read

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type UseCase struct {
	assignments Assignments
	access      AccessChecker
	timeout     time.Duration
}

func New(assignments Assignments, access AccessChecker, timeout time.Duration) *UseCase {
	return &UseCase{assignments: assignments, access: access, timeout: timeout}
}

func (uc *UseCase) Get(ctx context.Context, agentID, assignmentID uuid.UUID) (domain.Assignment, error) {
	if agentID == uuid.Nil || assignmentID == uuid.Nil {
		return domain.Assignment{}, domain.ErrInvalidAssignmentQuery
	}

	ctx, cancel := context.WithTimeout(ctx, uc.timeout)
	defer cancel()

	assignment, err := uc.assignments.Get(ctx, agentID, assignmentID)
	if err != nil {
		return domain.Assignment{}, fmt.Errorf("get agent assignment: %w", err)
	}

	if assignment.AgentID != agentID {
		return domain.Assignment{}, domain.ErrAssignmentNotFound
	}

	if err := uc.checkProjection(ctx, &assignment); err != nil {
		return domain.Assignment{}, err
	}

	return assignment, nil
}

func (uc *UseCase) List(ctx context.Context, input Input) (model.AssignmentPage, error) {
	filter, err := parseFilter(input)
	if err != nil {
		return model.AssignmentPage{}, err
	}

	ctx, cancel := context.WithTimeout(ctx, uc.timeout)
	defer cancel()

	page := model.AssignmentPage{Items: make([]domain.Assignment, 0, filter.Limit)}
	for {
		assignments, err := uc.assignments.List(ctx, filter)
		if err != nil {
			return model.AssignmentPage{}, fmt.Errorf("list agent assignments: %w", err)
		}

		for index, assignment := range assignments {
			if len(page.Items) == filter.Limit {
				cursor, err := encodeCursor(page.Items[len(page.Items)-1], input)
				if err != nil {
					return model.AssignmentPage{}, err
				}
				page.NextCursor = &cursor

				return page, nil
			}

			if index == filter.Limit {
				// The repository returns one lookahead row. If revocations left
				// room on the page, continue scanning from the last scanned row.
				// Keep this cursor internal: it may point at a revoked assignment.
				last := assignments[index-1]
				filter.After = &model.AssignmentCursor{OfferedAt: last.OfferedAt, ID: last.ID}

				break
			}

			if assignment.AgentID != input.AgentID {
				return model.AssignmentPage{}, domain.ErrAssignmentNotFound
			}
			if err := uc.checkProjection(ctx, &assignment); err != nil {
				if input.SkipRevoked && errors.Is(err, domain.ErrAssignmentNotFound) {
					continue
				}

				return model.AssignmentPage{}, err
			}

			page.Items = append(page.Items, assignment)
		}

		if len(assignments) <= filter.Limit {
			return page, nil
		}
	}
}

func (uc *UseCase) checkProjection(ctx context.Context, assignment *domain.Assignment) error {
	switch assignment.Status {
	case "OFFERED", "PENDING_ACTIVATION", "DECLINED", "EXPIRED", "ACTIVATION_REJECTED", domain.StatusClosed:
		return nil
	case "ACTIVE":
		if uc.access == nil || assignment.GrantID == nil || *assignment.GrantID == uuid.Nil ||
			assignment.GrantVersion == nil || *assignment.GrantVersion < 1 {
			return domain.ErrAssignmentAccessUnavailable
		}

		version, err := uc.access.CheckAccess(ctx, *assignment)
		if errors.Is(err, domain.ErrAssignmentNotFound) {
			return domain.ErrAssignmentNotFound
		}

		if err != nil || version < *assignment.GrantVersion {
			return domain.ErrAssignmentAccessUnavailable
		}

		assignment.GrantVersion = &version

		return nil
	default:
		return domain.ErrAssignmentAccessUnavailable
	}
}
