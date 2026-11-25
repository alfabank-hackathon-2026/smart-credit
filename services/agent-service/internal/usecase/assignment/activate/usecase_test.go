package activate

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func TestActivationOrchestration(t *testing.T) {
	for _, scenario := range []string{"success", "retry", "invalid grant", "refused", "unresolved", "lost lease", "closed", "outbox failure"} {
		t.Run(scenario, func(t *testing.T) {
			a := domain.Assignment{
				ID: uuid.New(), AssistanceID: uuid.New(), RequestID: uuid.New(), OrgID: uuid.New(), AgentID: uuid.New(),
				Scope: domain.Scope{NeedID: uuid.New()}, Version: 2, RequestVersion: 1, Status: domain.StatusPendingActivation,
			}
			request := domain.Assistance{ID: a.AssistanceID, RequestID: a.RequestID, OrgID: a.OrgID, Scope: a.Scope, RequestVersion: 1, Lifecycle: domain.StatusOpen}
			job := model.ActivationJob{Assignment: a, Key: uuid.New(), Attempts: 1}
			grant := domain.Grant{
				ID: uuid.New(), Version: 1, AssignmentID: a.ID, AssistanceID: a.AssistanceID, RequestID: a.RequestID,
				OrgID: a.OrgID, AgentID: a.AgentID, Scope: a.Scope, Status: domain.StatusActive, ActivatedAt: time.Now(),
			}
			inTx := false
			tx := &TransactionManagerMock{WithinTransactionFunc: func(ctx context.Context, fn func(context.Context) error) error {
				inTx = true
				defer func() { inTx = false }()
				return fn(ctx)
			}}
			jobs := &JobsMock{
				ClaimNextFunc: func(context.Context, time.Duration) (model.ActivationJob, bool, error) { return job, true, nil },
				CompleteFunc: func(context.Context, model.ActivationJob, string) (bool, error) {
					if !inTx {
						t.Error("completion outside transaction")
					}
					return scenario != "lost lease", nil
				},
				RetryFunc: func(_ context.Context, got model.ActivationJob, _ time.Duration, code string) error {
					if inTx || got.Key != job.Key || code == "" {
						t.Errorf("retry: %+v %s", got, code)
					}
					return nil
				},
				BlockFunc: func(_ context.Context, got model.ActivationJob, code string) error {
					if got.Key != job.Key || code != "VERSION_CONFLICT" {
						t.Errorf("block: %+v %s", got, code)
					}
					return nil
				},
			}
			requests := &RequestsMock{LockFunc: func(context.Context, uuid.UUID) (*domain.Assistance, error) {
				if scenario == "closed" {
					request.Lifecycle = domain.StatusClosed
				}
				return &request, nil
			}}
			assignments := &AssignmentsMock{
				GetFunc:       func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return a, nil },
				LockOwnedFunc: func(context.Context, uuid.UUID, uuid.UUID) (domain.Assignment, error) { return a, nil },
				SaveActivationFunc: func(_ context.Context, result domain.Assignment) (time.Time, error) {
					expected := domain.StatusActive
					if scenario == "refused" {
						expected = domain.StatusActivationRejected
					}
					if !inTx || result.Status != expected || result.Version != 3 {
						t.Errorf("save: %+v", result)
					}
					return time.Now(), nil
				},
			}
			client := &ClientMock{ActivateFunc: func(_ context.Context, got model.ActivationJob) (domain.Grant, error) {
				if inTx || got.Key != job.Key {
					t.Error("HTTP under transaction or changed key")
				}
				switch scenario {
				case "retry":
					return domain.Grant{}, domain.ErrActivationUnavailable
				case "invalid grant":
					grant.AssignmentID = uuid.New()
				case "refused":
					return domain.Grant{}, &model.ActivationRefusal{Code: "REQUEST_CLOSED", Reason: domain.ReasonRequestClosed}
				case "unresolved":
					return domain.Grant{}, &model.ActivationRefusal{Code: "VERSION_CONFLICT"}
				}
				return grant, nil
			}}
			events := &EventsMock{AssignmentActivationFinishedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error {
				if !inTx {
					t.Error("outbox outside transaction")
				}
				if scenario == "outbox failure" {
					return errors.New("outbox failed")
				}
				return nil
			}}
			uc := New(tx, jobs, requests, assignments, client, events, time.Minute, time.Second)
			worked, err := uc.RunOnce(t.Context())
			assertActivationScenario(t, scenario, jobs, assignments, worked, err)
		})
	}
}

func TestNoActivationJob(t *testing.T) {
	jobs := &JobsMock{ClaimNextFunc: func(context.Context, time.Duration) (model.ActivationJob, bool, error) {
		return model.ActivationJob{}, false, nil
	}}
	uc := New(nil, jobs, nil, nil, nil, nil, time.Minute, time.Second)
	if worked, err := uc.RunOnce(t.Context()); worked || err != nil {
		t.Fatalf("%v %v", worked, err)
	}
}

func assertActivationScenario(t *testing.T, scenario string, jobs *JobsMock, assignments *AssignmentsMock, worked bool, err error) {
	t.Helper()
	if !worked {
		t.Fatal("no work")
	}
	if (err == nil) != (scenario == "success" || scenario == "refused") {
		t.Fatalf("err=%v", err)
	}
	switch scenario {
	case "retry", "invalid grant":
		if len(jobs.RetryCalls()) != 1 || len(assignments.SaveActivationCalls()) != 0 {
			t.Fatal("retry changed assignment")
		}
	case "unresolved":
		if len(jobs.BlockCalls()) != 1 || len(assignments.SaveActivationCalls()) != 0 {
			t.Fatal("unresolved error changed assignment")
		}
	case "lost lease", "closed":
		if !errors.Is(err, domain.ErrActivationLeaseLost) || len(assignments.SaveActivationCalls()) != 0 {
			t.Fatal(err)
		}
	}
}
