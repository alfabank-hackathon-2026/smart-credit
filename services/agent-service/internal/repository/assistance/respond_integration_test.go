package assistancerepository_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	idempotencyrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/idempotency"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/respond"
)

func responder(db *pgxpool.Pool) *respond.UseCase {
	return respond.New(transaction.New(db), assistancerepository.New(db), assignmentrepository.New(db),
		idempotencyrepository.New(db), outboxrepository.New(db))
}

func offeredCommand(t *testing.T, db *pgxpool.Pool, action string) (model.AssignmentCommand, model.AssistanceEvent) {
	t.Helper()
	agentID := availableAgent(t, db)
	event := queuedRequest(t, db)
	dispatchOnce(t, dispatcher(db, 1), true)
	var id uuid.UUID
	if err := db.QueryRow(t.Context(), "SELECT id FROM assignments WHERE assistance_id=$1", event.Snapshot.ID).Scan(&id); err != nil {
		t.Fatal(err)
	}
	return model.AssignmentCommand{
		AgentID: agentID, AssignmentID: id, Key: uuid.New(), Version: 1,
		Action: action, Metadata: event.Metadata,
	}, event
}

func responseCounts(t *testing.T, db *pgxpool.Pool, occupied, jobs, audits, events, keys int) {
	t.Helper()
	var got [5]int
	err := db.QueryRow(t.Context(), `SELECT
  (SELECT count(*) FROM assignments WHERE slot_no IS NOT NULL),
  (SELECT count(*) FROM activation_jobs), (SELECT count(*) FROM assignment_audit),
  (SELECT count(*) FROM outbox), (SELECT count(*) FROM idempotency_keys)`).
		Scan(&got[0], &got[1], &got[2], &got[3], &got[4])
	if want := [5]int{occupied, jobs, audits, events, keys}; err != nil || got != want {
		t.Fatalf("counts=%v want=%v err=%v", got, want, err)
	}
}

func TestAssignmentResponseBundleIntegration(t *testing.T) {
	for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
		t.Run(action, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, action)
			uc := responder(db)
			result, err := uc.Execute(t.Context(), cmd)
			if err != nil {
				t.Fatal(err)
			}
			occupied, jobs, status := 1, 1, domain.StatusPendingActivation
			if action == domain.ActionDecline {
				occupied, jobs, status = 0, 0, domain.StatusDeclined
			}
			if result.Status != status || result.Version != 2 || result.GrantID != nil || result.GrantVersion != nil {
				t.Fatalf("result=%+v", result)
			}
			responseCounts(t, db, occupied, jobs, 2, 2, 1)

			assertResponseBundle(t, db, cmd, result, event)

			// A delayed retry returns the original routing-only result after closure.
			apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
			replay, err := uc.Execute(t.Context(), cmd)
			if err != nil || replay.Status != result.Status || replay.Version != result.Version || replay.ID != result.ID {
				t.Fatalf("replay=%+v err=%v", replay, err)
			}
			audits := 2
			if action == domain.ActionAccept {
				audits = 3
			}
			responseCounts(t, db, 0, jobs, audits, audits, 1)

			changed := cmd
			changed.Version++
			if _, err := uc.Execute(t.Context(), changed); !errors.Is(err, domain.ErrIdempotencyConflict) {
				t.Fatalf("changed command err=%v", err)
			}
			foreign := cmd
			foreign.AgentID = uuid.New()
			if _, err := uc.Execute(t.Context(), foreign); !errors.Is(err, domain.ErrAssignmentNotFound) {
				t.Fatalf("foreign replay err=%v", err)
			}
		})
	}
}

func TestAssignmentResponseRejectionsIntegration(t *testing.T) {
	for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
		for _, scenario := range []string{"expired", "foreign", "missing", "version", "closed", "scope", "state"} {
			t.Run(action+"/"+scenario, func(t *testing.T) {
				db := database(t)
				cmd, event := offeredCommand(t, db, action)
				want := domain.ErrOfferExpired
				occupied, jobs, audits := 1, 0, 1
				switch scenario {
				case "expired":
					exec(t, db, "UPDATE assignments SET offered_at=clock_timestamp()-interval '10 minutes', expires_at=clock_timestamp()-interval '1 minute'")
				case "foreign":
					cmd.AgentID = uuid.New()
					want = domain.ErrAssignmentNotFound
				case "missing":
					cmd.AssignmentID = uuid.New()
					want = domain.ErrAssignmentNotFound
				case "version":
					cmd.Version++
					want = domain.ErrAssignmentVersionConflict
				case "closed":
					apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
					occupied, audits, want = 0, 2, domain.ErrRequestClosed
				case "scope":
					exec(t, db, "UPDATE assistance_requests SET request_version=request_version+1, application_id=$1", uuid.New())
					want = domain.ErrScopeChanged
				case "state":
					if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
						t.Fatal(err)
					}
					cmd.Key = uuid.New()
					cmd.Version = 2
					want, audits = domain.ErrAssignmentStateConflict, 2
					if action == domain.ActionAccept {
						jobs = 1
					} else {
						occupied = 0
					}
				}
				if _, err := responder(db).Execute(t.Context(), cmd); !errors.Is(err, want) {
					t.Fatalf("err=%v want=%v", err, want)
				}
				keys := 0
				if scenario == "state" {
					keys = 1
				}
				responseCounts(t, db, occupied, jobs, audits, audits, keys)
			})
		}
	}
}

func TestAssignmentConcurrentResponsesIntegration(t *testing.T) {
	for _, scenario := range []string{"same key", "new keys", "accept decline", "close accept", "close decline"} {
		t.Run(scenario, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionAccept)
			uc := responder(db)
			closed := cancelled(t, event)
			const workers = 8
			start := make(chan struct{})
			errorsCh := make(chan error, workers)
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					<-start
					input := cmd
					if scenario != "same key" {
						input.Key = uuid.New()
					}
					if scenario == "accept decline" && i%2 == 1 || scenario == "close decline" {
						input.Action = domain.ActionDecline
					}
					if (scenario == "close accept" || scenario == "close decline") && i == 0 {
						_, err := receiver(db, nil).Execute(t.Context(), closed)
						errorsCh <- err
						return
					}
					_, err := uc.Execute(t.Context(), input)
					errorsCh <- err
				})
			}
			close(start)
			wg.Wait()
			close(errorsCh)
			successes := 0
			for err := range errorsCh {
				if err == nil {
					successes++
					continue
				}
				if !errors.Is(err, domain.ErrAssignmentVersionConflict) && !errors.Is(err, domain.ErrRequestClosed) {
					t.Fatalf("unexpected concurrent error: %v", err)
				}
			}
			if scenario == "same key" && successes != workers ||
				scenario == "new keys" && successes != 1 || scenario == "accept decline" && successes != 1 {
				t.Fatalf("successes=%d", successes)
			}
			assertConcurrentResponse(t, db, cmd, scenario, successes)
		})
	}
}

func TestAssignmentResponseRollbackIntegration(t *testing.T) {
	for _, action := range []string{domain.ActionAccept, domain.ActionDecline} {
		for _, table := range []string{"assignment_audit", "outbox", "idempotency_keys", "activation_jobs"} {
			if action == domain.ActionDecline && table == "activation_jobs" {
				continue
			}
			t.Run(action+"/"+table, func(t *testing.T) {
				db := database(t)
				cmd, _ := offeredCommand(t, db, action)
				condition := "false"
				switch table {
				case "assignment_audit":
					condition = "assignment_version < 2"
				case "outbox":
					condition = "aggregate_version < 2"
				case "idempotency_keys":
					condition = "assignment_id IS NULL"
				}
				exec(t, db, "ALTER TABLE "+table+" ADD CONSTRAINT fail_response CHECK ("+condition+")")
				if _, err := responder(db).Execute(t.Context(), cmd); !errors.Is(err, domain.ErrAssignmentCommandUnavailable) {
					t.Fatalf("expected temporary failure: %v", err)
				}
				responseCounts(t, db, 1, 0, 1, 1, 0)
				exec(t, db, "ALTER TABLE "+table+" DROP CONSTRAINT fail_response")
				if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
					t.Fatalf("retry: %v", err)
				}
			})
		}
	}
}

func TestDeclineRequeuesWithNewAssignmentIntegration(t *testing.T) {
	db := database(t)
	cmd, _ := offeredCommand(t, db, domain.ActionDecline)
	otherAgent := availableAgent(t, db)
	if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	dispatchOnce(t, dispatcher(db, 1), true)
	var id, agent uuid.UUID
	if err := db.QueryRow(t.Context(), "SELECT id,agent_id FROM assignments WHERE slot_no IS NOT NULL").Scan(&id, &agent); err != nil ||
		id == cmd.AssignmentID || agent != otherAgent {
		t.Fatalf("redispatched id=%s agent=%s err=%v", id, agent, err)
	}
	if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
		t.Fatal(err)
	}
	responseCounts(t, db, 1, 0, 3, 3, 1)
	cmd.Key = uuid.New()
	cmd.Version = 2
	if _, err := responder(db).Execute(t.Context(), cmd); !errors.Is(err, domain.ErrAssignmentStateConflict) {
		t.Fatalf("repeat with new key: %v", err)
	}
	responseCounts(t, db, 1, 0, 3, 3, 1)
}

func TestAssignmentExpiryUsesClockAfterLockIntegration(t *testing.T) {
	db := database(t)
	cmd, event := offeredCommand(t, db, domain.ActionAccept)
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM assistance_requests WHERE assistance_id=$1 FOR UPDATE", event.Snapshot.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(t.Context(), "UPDATE assignments SET expires_at=clock_timestamp()+interval '200 milliseconds' WHERE id=$1", cmd.AssignmentID); err != nil {
		t.Fatal(err)
	}
	done := make(chan error, 1)
	go func() {
		_, err := responder(db).Execute(t.Context(), cmd)
		done <- err
	}()
	time.Sleep(250 * time.Millisecond)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := <-done; !errors.Is(err, domain.ErrOfferExpired) {
		t.Fatalf("err=%v", err)
	}
	responseCounts(t, db, 1, 0, 1, 1, 0)
}

func assertResponseBundle(t *testing.T, db *pgxpool.Pool, cmd model.AssignmentCommand, result domain.Assignment, event model.AssistanceEvent) {
	t.Helper()
	action := cmd.Action
	var actorType, traceparent string
	var actorID uuid.UUID
	var payload []byte
	err := db.QueryRow(t.Context(), `SELECT u.actor_type,u.actor_id,e.payload,e.headers->>'traceparent'
    FROM assignment_audit u JOIN outbox e ON e.aggregate_id=u.assignment_id AND e.aggregate_version=u.assignment_version
    WHERE u.assignment_id=$1 AND u.assignment_version=2`, cmd.AssignmentID).
		Scan(&actorType, &actorID, &payload, &traceparent)
	if err != nil {
		t.Fatal(err)
	}
	var envelope assistancepb.AssistanceEvent
	if err := proto.Unmarshal(payload, &envelope); err != nil {
		t.Fatal(err)
	}
	snapshot := envelope.GetAssignmentPublicStatePublished()
	if actorType != "AGENT" || actorID != cmd.AgentID || traceparent != event.Metadata.Traceparent ||
		snapshot == nil || snapshot.AssignmentVersion != 2 || snapshot.GrantId != nil || snapshot.GrantVersion != nil {
		t.Fatalf("invalid response bundle: actor=%s id=%s event=%v", actorType, actorID, &envelope)
	}
	if action == domain.ActionAccept {
		var key uuid.UUID
		var jobTrace string
		if err := db.QueryRow(t.Context(), "SELECT idempotency_key,traceparent FROM activation_jobs WHERE assignment_id=$1", cmd.AssignmentID).
			Scan(&key, &jobTrace); err != nil || key == uuid.Nil || key == cmd.Key || jobTrace != traceparent {
			t.Fatalf("activation job key=%s trace=%s err=%v", key, jobTrace, err)
		}
	} else if result.Reason != domain.ReasonAgentDeclined || snapshot.GetReason() != assistancepb.AssignmentReason_ASSIGNMENT_REASON_AGENT_DECLINED {
		t.Fatalf("decline reason missing: %+v", result)
	}
}

func assertConcurrentResponse(t *testing.T, db *pgxpool.Pool, cmd model.AssignmentCommand, scenario string, successes int) {
	t.Helper()
	var version int
	var status string
	if err := db.QueryRow(t.Context(), "SELECT version,status FROM assignments WHERE id=$1", cmd.AssignmentID).Scan(&version, &status); err != nil {
		t.Fatal(err)
	}
	jobs, occupied := 0, 0
	if scenario == "same key" || scenario == "new keys" {
		jobs, occupied = 1, 1
	}
	if scenario == "accept decline" && status == domain.StatusPendingActivation {
		jobs, occupied = 1, 1
	}
	if scenario == "close accept" {
		if err := db.QueryRow(t.Context(), "SELECT count(*) FROM activation_jobs").Scan(&jobs); err != nil {
			t.Fatal(err)
		}
	}
	keys := 1
	if scenario == "close accept" || scenario == "close decline" {
		keys = successes - 1
		if status != domain.StatusClosed && status != domain.StatusDeclined {
			t.Fatalf("status=%s", status)
		}
	}
	responseCounts(t, db, occupied, jobs, version, version, keys)
}
