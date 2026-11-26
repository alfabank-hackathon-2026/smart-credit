package read

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestWorkQueueSkipsRevokedWithoutLeakingCursor(t *testing.T) {
	agentID := uuid.New()
	now := time.Now().UTC()
	makeAssignment := func(order int, application bool) domain.Assignment {
		item := domain.Assignment{
			ID: uuid.New(), AgentID: agentID, Status: "ACTIVE",
			OfferedAt: now.Add(time.Duration(order) * time.Second),
			Scope:     domain.Scope{NeedID: uuid.New()},
			GrantID:   ptr(uuid.New()), GrantVersion: ptr(int64(1)),
		}
		if application {
			item.Scope.ApplicationID = ptr(uuid.New())
		}

		return item
	}
	revoked1, revoked2 := makeAssignment(1, true), makeAssignment(2, true)
	need, draft := makeAssignment(3, false), makeAssignment(4, true)
	revoked3 := makeAssignment(5, true)
	items := []domain.Assignment{revoked1, revoked2, need, draft, revoked3}
	revoked := map[uuid.UUID]bool{revoked1.ID: true, revoked2.ID: true, revoked3.ID: true}
	repo := &AssignmentsMock{ListFunc: func(_ context.Context, filter model.AssignmentFilter) ([]domain.Assignment, error) {
		var batch []domain.Assignment
		for _, item := range items {
			if filter.After != nil && !item.OfferedAt.After(filter.After.OfferedAt) {
				continue
			}
			batch = append(batch, item)
			if len(batch) == filter.Limit+1 {
				break
			}
		}

		return batch, nil
	}}
	access := &AccessCheckerMock{CheckAccessFunc: func(_ context.Context, item domain.Assignment) (int64, error) {
		if revoked[item.ID] {
			return 0, domain.ErrAssignmentNotFound
		}

		return 2, nil
	}}
	useCase := New(repo, access, time.Second)
	input := Input{AgentID: agentID, SkipRevoked: true, Limit: ptr(1)}
	for _, expected := range []domain.Assignment{need, draft} {
		page, err := useCase.List(t.Context(), input)
		if err != nil || len(page.Items) != 1 || page.Items[0].ID != expected.ID || page.NextCursor == nil {
			t.Fatalf("expected %v: page=%+v err=%v", expected.ID, page, err)
		}
		if got := page.Items[0].GrantVersion; got == nil || *got != 2 {
			t.Fatalf("missing verified grant version: %v", got)
		}
		input.Cursor = page.NextCursor
		filter, err := parseFilter(input)
		if err != nil || filter.After == nil || filter.After.ID != expected.ID {
			t.Fatalf("cursor must refer to a returned assignment: filter=%+v err=%v", filter, err)
		}
	}

	page, err := useCase.List(t.Context(), input)
	if err != nil || page.Items == nil || len(page.Items) != 0 || page.NextCursor != nil {
		t.Fatalf("last page=%+v err=%v", page, err)
	}
}

func TestWorkQueueFailsClosed(t *testing.T) {
	agentID := uuid.New()
	offered := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: "OFFERED"}
	active := domain.Assignment{
		ID: uuid.New(), AgentID: agentID, Status: "ACTIVE",
		GrantID: ptr(uuid.New()), GrantVersion: ptr(int64(1)),
	}
	for _, test := range []struct {
		name string
		item domain.Assignment
		want error
	}{
		{"unavailable", active, domain.ErrAssignmentAccessUnavailable},
		{"foreign", domain.Assignment{ID: uuid.New(), AgentID: uuid.New()}, domain.ErrAssignmentNotFound},
	} {
		t.Run(test.name, func(t *testing.T) {
			repo := &AssignmentsMock{ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
				return []domain.Assignment{offered, test.item}, nil
			}}
			access := &AccessCheckerMock{CheckAccessFunc: func(context.Context, domain.Assignment) (int64, error) {
				return 0, errors.New("client unavailable")
			}}
			page, err := New(repo, access, time.Second).List(t.Context(), Input{AgentID: agentID, SkipRevoked: true})
			if !errors.Is(err, test.want) || len(page.Items) != 0 || page.NextCursor != nil {
				t.Fatalf("partial page=%+v err=%v", page, err)
			}
		})
	}
}
