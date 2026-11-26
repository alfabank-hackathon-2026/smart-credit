package respond

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestResponseUseCase(t *testing.T) {
	for _, scenario := range []string{"accept", "decline", "replay", "foreign", "not found", "request missing", "reserve failure", "save failure", "event failure", "complete failure", "commit failure"} {
		t.Run(scenario, func(t *testing.T) {
			now := time.Now().UTC()
			cmd := model.AssignmentCommand{AgentID: uuid.New(), AssignmentID: uuid.New(), Key: uuid.New(), Version: 1, Action: domain.ActionAccept}
			if scenario == "decline" {
				cmd.Action = domain.ActionDecline
			}
			request := domain.Assistance{
				ID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(),
				Scope: domain.Scope{NeedID: uuid.New()}, RequestVersion: 1, Lifecycle: domain.StatusOpen,
			}
			offered := domain.Assignment{
				ID: cmd.AssignmentID, AgentID: cmd.AgentID, AssistanceID: request.ID,
				RequestID: request.RequestID, OrgID: request.OrgID, Scope: request.Scope, RequestVersion: 1,
				Status: domain.StatusOffered, Version: 1, ExpiresAt: now.Add(time.Minute),
			}
			failure := errors.New("storage unavailable")
			tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, run func(context.Context) error) error {
				if err := run(ctx); err != nil {
					return err
				}
				if scenario == "commit failure" {
					return failure
				}
				return nil
			}}
			repo := &AssignmentsMock{
				GetFunc: func(_ context.Context, agentID, id uuid.UUID) (domain.Assignment, error) {
					if agentID != cmd.AgentID || id != cmd.AssignmentID {
						t.Fatal("wrong owner or assignment")
					}
					result := offered
					if scenario == "foreign" {
						result.AgentID = uuid.New()
					}
					if scenario == "not found" {
						return domain.Assignment{}, domain.ErrAssignmentNotFound
					}
					return result, nil
				},
				LockOwnedFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return offered, nil },
				NowFunc:       func(context.Context) (time.Time, error) { return now, nil },
				SaveResponseFunc: func(_ context.Context, result domain.Assignment, _ model.EventMetadata) (time.Time, error) {
					if result.Version != 2 || result.ID != cmd.AssignmentID {
						t.Fatalf("wrong result: %+v", result)
					}
					if scenario == "save failure" {
						return time.Time{}, failure
					}
					return now, nil
				},
			}
			requests := &RequestsMock{LockFunc: func(context.Context, uuid.UUID) (*domain.Assistance, error) {
				if scenario == "request missing" {
					return nil, nil
				}
				return &request, nil
			}}
			idem := &IdempotencyMock{
				ReserveFunc: func(context.Context, model.AssignmentCommand) (*domain.Assignment, error) {
					if scenario == "reserve failure" {
						return nil, failure
					}
					if scenario == "replay" {
						saved := offered
						saved.Version, saved.Status = 2, domain.StatusPendingActivation
						return &saved, nil
					}
					return nil, nil
				},
				CompleteFunc: func(context.Context, model.AssignmentCommand, domain.Assignment) error {
					if scenario == "complete failure" {
						return failure
					}
					return nil
				},
			}
			events := &EventsMock{AssignmentRespondedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error {
				if scenario == "event failure" {
					return failure
				}
				return nil
			}}
			result, err := New(tx, requests, repo, idem, events).Execute(t.Context(), cmd)
			assertResponseOutcome(t, scenario, result, err, failure)
			if scenario == "replay" && (len(requests.LockCalls()) != 0 || len(repo.LockOwnedCalls()) != 0 ||
				len(repo.SaveResponseCalls()) != 0 || len(events.AssignmentRespondedCalls()) != 0 || len(idem.CompleteCalls()) != 0) {
				t.Fatal("replay produced side effects")
			}
			if (scenario == "foreign" || scenario == "not found") && len(idem.ReserveCalls()) != 0 {
				t.Fatal("foreign assignment reserved idempotency key")
			}
		})
	}
}

func TestResponseRejectsInvalidCommand(t *testing.T) {
	valid := model.AssignmentCommand{AgentID: uuid.New(), AssignmentID: uuid.New(), Key: uuid.New(), Version: 1, Action: domain.ActionAccept}
	for _, change := range []func(*model.AssignmentCommand){
		func(c *model.AssignmentCommand) { c.AgentID = uuid.Nil },
		func(c *model.AssignmentCommand) { c.AssignmentID = uuid.Nil },
		func(c *model.AssignmentCommand) { c.Key = uuid.Nil },
		func(c *model.AssignmentCommand) { c.Version = 0 },
		func(c *model.AssignmentCommand) { c.Action = "other" },
	} {
		cmd := valid
		change(&cmd)
		if _, err := New(nil, nil, nil, nil, nil).Execute(t.Context(), cmd); !errors.Is(err, domain.ErrInvalidAssignmentCommand) {
			t.Fatalf("err=%v", err)
		}
	}
}

func assertResponseOutcome(t *testing.T, scenario string, result domain.Assignment, err, failure error) {
	t.Helper()
	switch scenario {
	case "accept", "decline", "replay":
		want := domain.StatusPendingActivation
		if scenario == "decline" {
			want = domain.StatusDeclined
		}
		if err != nil || result.Status != want || result.Version != 2 {
			t.Fatalf("result=%+v err=%v", result, err)
		}
	case "foreign", "not found", "request missing":
		if !errors.Is(err, domain.ErrAssignmentNotFound) {
			t.Fatalf("err=%v", err)
		}
	default:
		if !errors.Is(err, domain.ErrAssignmentCommandUnavailable) || !errors.Is(err, failure) || result.ID != uuid.Nil {
			t.Fatalf("partial result=%+v err=%v", result, err)
		}
	}
}
