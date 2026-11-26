package read

import (
	"context"
	"encoding/base64"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestListPaginationAndValidation(t *testing.T) {
	agentID := uuid.New()
	first := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: "OFFERED", OfferedAt: time.Now().UTC()}
	second := first
	second.ID = uuid.New()
	limit := 1
	calls := 0
	repo := &AssignmentsMock{ListFunc: func(_ context.Context, filter model.AssignmentFilter) ([]domain.Assignment, error) {
		calls++
		if filter.AgentID != agentID || filter.Status != "OFFERED" || filter.Limit != 1 {
			t.Fatalf("filter=%+v", filter)
		}

		if calls == 1 {
			return []domain.Assignment{first, second}, nil
		}

		if filter.After == nil || filter.After.ID != first.ID || !filter.After.OfferedAt.Equal(first.OfferedAt) {
			t.Fatalf("after=%+v", filter.After)
		}

		return []domain.Assignment{second}, nil
	}}
	uc := New(repo, nil, time.Second)
	input := Input{AgentID: agentID, Status: "OFFERED", Limit: &limit}
	page, err := uc.List(t.Context(), input)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != first.ID || page.NextCursor == nil {
		t.Fatalf("page=%+v err=%v", page, err)
	}

	input.Cursor = page.NextCursor
	page, err = uc.List(t.Context(), input)
	if err != nil || len(page.Items) != 1 || page.Items[0].ID != second.ID || page.NextCursor != nil {
		t.Fatalf("last page=%+v err=%v", page, err)
	}

	invalid := []Input{
		{AgentID: uuid.Nil},
		{AgentID: agentID, Status: "UNKNOWN"},
		{AgentID: agentID, Limit: ptr(0)},
		{AgentID: agentID, Limit: ptr(101)},
		{AgentID: agentID, Cursor: ptr("")},
		{AgentID: agentID, Cursor: ptr("!")},
		{AgentID: agentID, Cursor: ptr(base64.RawURLEncoding.EncodeToString([]byte(`{}`)))},
		{AgentID: uuid.New(), Cursor: input.Cursor, Status: input.Status},
		{AgentID: agentID, Cursor: input.Cursor, Status: "ACTIVE"},
	}
	for _, input := range invalid {
		if _, err := uc.List(t.Context(), input); !errors.Is(err, domain.ErrInvalidAssignmentQuery) {
			t.Fatalf("input=%+v err=%v", input, err)
		}
	}

	if calls != 2 {
		t.Fatalf("invalid input reached repository: calls=%d", calls)
	}
}

func TestReadProjectionStatesAndOwnership(t *testing.T) {
	agentID, id := uuid.New(), uuid.New()
	for _, status := range []string{"OFFERED", "PENDING_ACTIVATION", "ACTIVE", "DECLINED", "EXPIRED", "ACTIVATION_REJECTED", "CLOSED"} {
		t.Run(status, func(t *testing.T) {
			assignment := domain.Assignment{ID: id, AgentID: agentID, Status: status}
			repo := &AssignmentsMock{
				GetFunc: func(_ context.Context, agent, assignmentID uuid.UUID) (domain.Assignment, error) {
					if agent != agentID || assignmentID != id {
						t.Fatal("identity not forwarded")
					}

					return assignment, nil
				},
				ListFunc: func(_ context.Context, filter model.AssignmentFilter) ([]domain.Assignment, error) {
					if filter.Limit != 20 {
						t.Fatalf("default limit=%d", filter.Limit)
					}

					return []domain.Assignment{assignment}, nil
				},
			}
			uc := New(repo, nil, time.Second)
			item, getErr := uc.Get(t.Context(), agentID, id)
			page, listErr := uc.List(t.Context(), Input{AgentID: agentID})
			if status == "ACTIVE" {
				if !errors.Is(getErr, domain.ErrAssignmentAccessUnavailable) ||
					!errors.Is(listErr, domain.ErrAssignmentAccessUnavailable) || item.ID != uuid.Nil || len(page.Items) != 0 {
					t.Fatalf("ACTIVE leaked: item=%+v page=%+v errors=%v,%v", item, page, getErr, listErr)
				}
			} else if getErr != nil || listErr != nil || item.ID != id || len(page.Items) != 1 {
				t.Fatalf("item=%+v page=%+v errors=%v,%v", item, page, getErr, listErr)
			}
		})
	}

	repo := &AssignmentsMock{GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) {
		return domain.Assignment{}, domain.ErrAssignmentNotFound
	}}
	if _, err := New(repo, nil, time.Second).Get(t.Context(), agentID, id); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Fatal(err)
	}

	if _, err := New(repo, nil, time.Second).Get(t.Context(), agentID, uuid.Nil); !errors.Is(err, domain.ErrInvalidAssignmentQuery) {
		t.Fatal(err)
	}
}

func TestListReturnsNoPartialDataAndIgnoresLookaheadProjection(t *testing.T) {
	agentID := uuid.New()
	offered := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: "OFFERED", OfferedAt: time.Now()}
	active := offered
	active.ID, active.Status = uuid.New(), "ACTIVE"
	repo := &AssignmentsMock{ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
		return []domain.Assignment{offered, active}, nil
	}}
	uc := New(repo, nil, time.Second)
	page, err := uc.List(t.Context(), Input{AgentID: agentID})
	if !errors.Is(err, domain.ErrAssignmentAccessUnavailable) || len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatalf("partial result: page=%+v err=%v", page, err)
	}

	page, err = uc.List(t.Context(), Input{AgentID: agentID, Limit: ptr(1)})
	if err != nil || len(page.Items) != 1 || page.NextCursor == nil {
		t.Fatalf("lookahead blocked page: page=%+v err=%v", page, err)
	}
}

func TestReadRepositoryFailuresAndEmptyPage(t *testing.T) {
	failure := errors.New("database failure")
	agentID := uuid.New()
	repo := &AssignmentsMock{
		GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) {
			return domain.Assignment{}, failure
		},
		ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
			return nil, failure
		},
	}
	uc := New(repo, nil, time.Second)
	if _, err := uc.Get(t.Context(), agentID, uuid.New()); !errors.Is(err, failure) {
		t.Fatal(err)
	}

	if _, err := uc.List(t.Context(), Input{AgentID: agentID}); !errors.Is(err, failure) {
		t.Fatal(err)
	}

	repo.ListFunc = func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) { return nil, nil }
	page, err := uc.List(t.Context(), Input{AgentID: agentID})
	if err != nil || page.Items == nil || page.NextCursor != nil {
		t.Fatalf("page=%+v err=%v", page, err)
	}
}

func ptr[T any](value T) *T { return &value }
