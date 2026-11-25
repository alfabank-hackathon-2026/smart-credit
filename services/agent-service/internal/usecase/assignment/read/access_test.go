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

func TestActiveReadsCheckEveryProjectionAndRespectRevocation(t *testing.T) {
	agentID, grantID := uuid.New(), uuid.New()
	version := int64(1)
	item := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: "ACTIVE", GrantID: &grantID, GrantVersion: &version}
	repo := &AssignmentsMock{
		GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return item, nil },
		ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
			return []domain.Assignment{item, item}, nil
		},
	}
	checker := &AccessCheckerMock{CheckAccessFunc: func(_ context.Context, got domain.Assignment) (int64, error) {
		if got.ID != item.ID || got.AgentID != agentID || got.GrantID == nil || *got.GrantID != grantID {
			t.Fatal("wrong access scope")
		}
		return 2, nil
	}}
	uc := New(repo, checker, time.Second)
	result, err := uc.Get(t.Context(), agentID, item.ID)
	if err != nil || result.GrantVersion == nil || *result.GrantVersion != 2 {
		t.Fatalf("result=%+v err=%v", result, err)
	}
	page, err := uc.List(t.Context(), Input{AgentID: agentID})
	if err != nil || len(page.Items) != 2 || len(checker.CheckAccessCalls()) != 3 {
		t.Fatalf("page=%+v err=%v calls=%d", page, err, len(checker.CheckAccessCalls()))
	}
	checker.CheckAccessFunc = func(context.Context, domain.Assignment) (int64, error) { return 0, domain.ErrAssignmentNotFound }
	if result, err := uc.Get(t.Context(), agentID, item.ID); !errors.Is(err, domain.ErrAssignmentNotFound) || result.ID != uuid.Nil {
		t.Fatalf("denied result=%+v err=%v", result, err)
	}
	if page, err := uc.List(t.Context(), Input{AgentID: agentID}); !errors.Is(err, domain.ErrAssignmentNotFound) || len(page.Items) != 0 {
		t.Fatalf("denied page=%+v err=%v", page, err)
	}
}

func TestAccessFailureDoesNotReturnPartialPage(t *testing.T) {
	agentID, grantID := uuid.New(), uuid.New()
	version := int64(1)
	offered := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: "OFFERED"}
	active := offered
	active.ID, active.Status, active.GrantID, active.GrantVersion = uuid.New(), "ACTIVE", &grantID, &version
	for _, failure := range []error{domain.ErrAssignmentNotFound, errors.New("connection reset")} {
		repo := &AssignmentsMock{ListFunc: func(context.Context, model.AssignmentFilter) ([]domain.Assignment, error) {
			return []domain.Assignment{offered, active}, nil
		}}
		checker := &AccessCheckerMock{CheckAccessFunc: func(context.Context, domain.Assignment) (int64, error) { return 0, failure }}
		page, err := New(repo, checker, time.Second).List(t.Context(), Input{AgentID: agentID})
		want := domain.ErrAssignmentAccessUnavailable
		if errors.Is(failure, domain.ErrAssignmentNotFound) {
			want = domain.ErrAssignmentNotFound
		}
		if !errors.Is(err, want) || len(page.Items) != 0 || page.NextCursor != nil {
			t.Fatalf("page=%+v err=%v", page, err)
		}
	}
}

func TestAccessNotCheckedBeforeActivationOrForForeignAssignment(t *testing.T) {
	agentID := uuid.New()
	checker := &AccessCheckerMock{CheckAccessFunc: func(context.Context, domain.Assignment) (int64, error) {
		t.Fatal("unexpected access check")
		return 0, nil
	}}
	for _, status := range []string{"OFFERED", "PENDING_ACTIVATION", "CLOSED"} {
		item := domain.Assignment{ID: uuid.New(), AgentID: agentID, Status: status}
		repo := &AssignmentsMock{GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return item, nil }}
		if _, err := New(repo, checker, time.Second).Get(t.Context(), agentID, item.ID); err != nil {
			t.Fatal(err)
		}
	}
	item := domain.Assignment{ID: uuid.New(), AgentID: uuid.New(), Status: "ACTIVE"}
	repo := &AssignmentsMock{GetFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return item, nil }}
	if _, err := New(repo, checker, time.Second).Get(t.Context(), agentID, item.ID); !errors.Is(err, domain.ErrAssignmentNotFound) {
		t.Fatal(err)
	}
}
