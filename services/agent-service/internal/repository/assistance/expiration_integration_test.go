package assistancerepository_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/expire"
)

func expirer(db *pgxpool.Pool) *expire.UseCase {
	return expire.New(transaction.New(db), assistancerepository.New(db), assignmentrepository.New(db), outboxrepository.New(db))
}

func overdueOffer(t *testing.T, db *pgxpool.Pool, id uuid.UUID) {
	t.Helper()
	exec(t, db, `UPDATE assignments SET offered_at=clock_timestamp()-interval '10 minutes',
  expires_at=clock_timestamp()-interval '1 minute' WHERE id=$1`, id)
}

func expireOnce(t *testing.T, uc *expire.UseCase, want bool) {
	t.Helper()
	worked, err := uc.RunOnce(t.Context())
	if err != nil || worked != want {
		t.Fatalf("worked=%v want=%v err=%v", worked, want, err)
	}
}

func TestExpirationBundleIntegration(t *testing.T) {
	db := database(t)
	cmd, _ := offeredCommand(t, db, domain.ActionAccept)
	overdueOffer(t, db, cmd.AssignmentID)
	ctx := propagation.TraceContext{}.Extract(t.Context(), propagation.MapCarrier{
		"traceparent": "00-11111111111111111111111111111111-2222222222222222-01",
		"tracestate":  "vendor=value",
	})
	if worked, err := expirer(db).RunOnce(ctx); err != nil || !worked {
		t.Fatalf("worked=%v err=%v", worked, err)
	}
	responseCounts(t, db, 0, 0, 2, 2, 0)

	var status, reason, actor, traceparent, tracestate string
	var actorID *uuid.UUID
	var version int64
	var updatedAt, occurredAt, expiresAt time.Time
	var payload []byte
	err := db.QueryRow(t.Context(), `SELECT a.status,a.reason,a.version,a.updated_at,a.expires_at,
  u.actor_type,u.actor_id,u.occurred_at,e.payload,e.headers->>'traceparent',e.headers->>'tracestate'
  FROM assignments a JOIN assignment_audit u ON u.assignment_id=a.id AND u.assignment_version=a.version
  JOIN outbox e ON e.aggregate_id=a.id AND e.aggregate_version=a.version WHERE a.id=$1`, cmd.AssignmentID).
		Scan(&status, &reason, &version, &updatedAt, &expiresAt, &actor, &actorID, &occurredAt, &payload, &traceparent, &tracestate)
	if err != nil {
		t.Fatal(err)
	}

	var envelope assistancepb.AssistanceEvent
	if err := proto.Unmarshal(payload, &envelope); err != nil {
		t.Fatal(err)
	}
	snapshot := envelope.GetAssignmentPublicStatePublished()
	if status != domain.StatusExpired || reason != domain.ReasonOfferTimeout || version != 2 ||
		actor != "SYSTEM" || actorID != nil || !updatedAt.Equal(occurredAt) || occurredAt.Before(expiresAt) ||
		envelope.AggregateId != cmd.AssignmentID.String() || envelope.AggregateVersion != 2 ||
		envelope.CorrelationId != cmd.AssignmentID.String() || !envelope.OccurredAt.AsTime().Equal(occurredAt) ||
		snapshot == nil || snapshot.Status != assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_EXPIRED ||
		snapshot.GetReason() != assistancepb.AssignmentReason_ASSIGNMENT_REASON_OFFER_TIMEOUT ||
		snapshot.GrantId != nil || snapshot.GrantVersion != nil ||
		traceparent != "00-11111111111111111111111111111111-2222222222222222-01" || tracestate != "vendor=value" {
		t.Fatalf("invalid expiration bundle: status=%s reason=%s version=%d event=%v", status, reason, version, &envelope)
	}

	// A fresh worker after a restart observes the committed terminal state.
	expireOnce(t, expirer(db), false)
	responseCounts(t, db, 0, 0, 2, 2, 0)
	otherAgent := availableAgent(t, db)
	dispatchOnce(t, dispatcher(db, 1), true)
	var nextID, nextAgent uuid.UUID
	if err := db.QueryRow(t.Context(), "SELECT id,agent_id FROM assignments WHERE slot_no IS NOT NULL").Scan(&nextID, &nextAgent); err != nil ||
		nextID == cmd.AssignmentID || nextAgent != otherAgent {
		t.Fatalf("next id=%s agent=%s err=%v", nextID, nextAgent, err)
	}
	expireOnce(t, expirer(db), false)
	responseCounts(t, db, 1, 0, 3, 3, 0)
}

func TestExpirationIgnoresOtherStatesIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusOffered, domain.StatusPendingActivation, "ACTIVE", domain.StatusDeclined, domain.StatusClosed} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionAccept)
			occupied, jobs, audits, keys := 1, 0, 1, 0
			switch status {
			case domain.StatusPendingActivation, "ACTIVE":
				if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
					t.Fatal(err)
				}
				jobs, audits, keys = 1, 2, 1
				if status == "ACTIVE" {
					exec(t, db, "UPDATE assignments SET status='ACTIVE',grant_id=$1,grant_version=1 WHERE id=$2", uuid.New(), cmd.AssignmentID)
				}
			case domain.StatusDeclined:
				cmd.Action = domain.ActionDecline
				if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
					t.Fatal(err)
				}
				occupied, audits, keys = 0, 2, 1
			case domain.StatusClosed:
				apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
				occupied, audits = 0, 2
			}
			if status != domain.StatusOffered {
				overdueOffer(t, db, cmd.AssignmentID)
			}
			expireOnce(t, expirer(db), false)
			responseCounts(t, db, occupied, jobs, audits, audits, keys)
			var actual string
			if err := db.QueryRow(t.Context(), "SELECT status FROM assignments WHERE id=$1", cmd.AssignmentID).Scan(&actual); err != nil || actual != status {
				t.Fatalf("status=%s want=%s err=%v", actual, status, err)
			}
		})
	}
}

func TestExpirationRollbackIntegration(t *testing.T) {
	for _, table := range []string{"assignment_audit", "outbox"} {
		t.Run(table, func(t *testing.T) {
			db := database(t)
			cmd, _ := offeredCommand(t, db, domain.ActionAccept)
			overdueOffer(t, db, cmd.AssignmentID)
			condition := "assignment_version < 2"
			if table == "outbox" {
				condition = "aggregate_version < 2"
			}
			exec(t, db, "ALTER TABLE "+table+" ADD CONSTRAINT fail_expiration CHECK ("+condition+")")
			if worked, err := expirer(db).RunOnce(t.Context()); err == nil || worked {
				t.Fatalf("worked=%v err=%v", worked, err)
			}
			responseCounts(t, db, 1, 0, 1, 1, 0)
			exec(t, db, "ALTER TABLE "+table+" DROP CONSTRAINT fail_expiration")
			expireOnce(t, expirer(db), true)
			expireOnce(t, expirer(db), false)
			responseCounts(t, db, 0, 0, 2, 2, 0)
		})
	}
}

func TestConcurrentExpirationIntegration(t *testing.T) {
	for _, action := range []string{"workers", domain.ActionAccept, domain.ActionDecline, "close"} {
		t.Run(action, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionAccept)
			closed := cancelled(t, event)
			overdueOffer(t, db, cmd.AssignmentID)
			const workers = 8
			start := make(chan struct{})
			failures := make(chan error, workers)
			var wg sync.WaitGroup
			for i := range workers {
				wg.Go(func() {
					<-start
					if i == 0 && action == "close" {
						_, err := receiver(db, nil).Execute(t.Context(), closed)
						failures <- err
						return
					}
					if i == 0 && (action == domain.ActionAccept || action == domain.ActionDecline) {
						input := cmd
						input.Action = action
						_, err := responder(db).Execute(t.Context(), input)
						if !errors.Is(err, domain.ErrOfferExpired) && !errors.Is(err, domain.ErrAssignmentVersionConflict) {
							if err == nil {
								err = errors.New("accepted an expired offer")
							}
							failures <- err
						} else {
							failures <- nil
						}
						return
					}
					_, err := expirer(db).RunOnce(t.Context())
					failures <- err
				})
			}
			close(start)
			wg.Wait()
			close(failures)
			for err := range failures {
				if err != nil {
					t.Fatal(err)
				}
			}
			// SKIP LOCKED may leave work for the next polling iteration.
			if _, err := expirer(db).RunOnce(t.Context()); err != nil {
				t.Fatal(err)
			}
			expireOnce(t, expirer(db), false)
			responseCounts(t, db, 0, 0, 2, 2, 0)
			var actual string
			if err := db.QueryRow(t.Context(), "SELECT status FROM assignments WHERE id=$1", cmd.AssignmentID).Scan(&actual); err != nil {
				t.Fatal(err)
			}
			if actual != domain.StatusExpired && (action != "close" || actual != domain.StatusClosed) {
				t.Fatalf("unexpected terminal status=%s", actual)
			}
		})
	}
}

func TestExpirationSkipsLockedAssistanceIntegration(t *testing.T) {
	db := database(t)
	availableAgent(t, db)
	var ids [2]uuid.UUID
	var requests [2]uuid.UUID
	for i := range ids {
		event := queuedRequest(t, db)
		requests[i] = event.Snapshot.ID
		dispatchOnce(t, dispatcher(db, 2), true)
		if err := db.QueryRow(t.Context(), "SELECT id FROM assignments WHERE assistance_id=$1", requests[i]).Scan(&ids[i]); err != nil {
			t.Fatal(err)
		}
		overdueOffer(t, db, ids[i])
	}
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM assistance_requests WHERE assistance_id=$1 FOR UPDATE", requests[0]); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if worked, err := expirer(db).RunOnce(ctx); err != nil || !worked {
		t.Fatalf("locked request blocked another expiration: worked=%v err=%v", worked, err)
	}
	responseCounts(t, db, 1, 0, 3, 3, 0)
	expireOnce(t, expirer(db), false)
	if err := tx.Commit(t.Context()); err != nil {
		t.Fatal(err)
	}
	expireOnce(t, expirer(db), true)
	expireOnce(t, expirer(db), false)
	responseCounts(t, db, 0, 0, 4, 4, 0)
}
