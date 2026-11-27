package assistancerepository_test

import (
	"context"
	"fmt"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	agentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/agent"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/dispatch"
)

func dispatcher(db *pgxpool.Pool, capacity int) *dispatch.UseCase {
	return dispatch.New(transaction.New(db), assistancerepository.New(db), agentrepository.New(db, 3*time.Minute),
		assignmentrepository.New(db), outboxrepository.New(db), capacity, 5*time.Minute, 5*time.Second)
}

func queuedRequest(t *testing.T, db *pgxpool.Pool) model.AssistanceEvent {
	t.Helper()

	event := fixture(t)
	apply(t, receiver(db, nil), event, model.OutcomeApplied)

	return event
}

func availableAgent(t *testing.T, db *pgxpool.Pool) uuid.UUID {
	t.Helper()

	id := uuid.New()
	exec(t, db, "INSERT INTO agents (id, is_active) VALUES ($1, true)", id)

	return id
}

func dispatchOnce(t *testing.T, uc *dispatch.UseCase, want bool) {
	t.Helper()

	worked, err := uc.RunOnce(t.Context())
	if err != nil || worked != want {
		t.Fatalf("worked=%v want=%v err=%v", worked, want, err)
	}
}

func TestDispatchOfferBundleIntegration(t *testing.T) {
	db := database(t)
	agentID := availableAgent(t, db)
	event := fixture(t)
	appID := uuid.New()
	event.Snapshot.Scope.ApplicationID = &appID
	event.Snapshot.RequestVersion = 2
	seal(t, &event)
	apply(t, receiver(db, nil), event, model.OutcomeApplied)
	dispatchOnce(t, dispatcher(db, 5), true)
	dispatchOnce(t, dispatcher(db, 5), false)

	var payload []byte
	var id uuid.UUID
	var auditVersion int64
	var offeredAt, expiresAt, occurredAt time.Time
	var topic, actor, status string
	var count int
	err := db.QueryRow(t.Context(), `SELECT a.id, a.status, a.offered_at, a.expires_at, e.payload, e.topic,
  u.assignment_version, u.actor_type, u.occurred_at, (SELECT count(*) FROM assignments)
  FROM assignments a JOIN outbox e ON e.aggregate_id=a.id JOIN assignment_audit u ON u.assignment_id=a.id`).
		Scan(&id, &status, &offeredAt, &expiresAt, &payload, &topic, &auditVersion, &actor, &occurredAt, &count)
	if err != nil {
		t.Fatal(err)
	}

	var envelope assistancepb.AssistanceEvent
	if err := proto.Unmarshal(payload, &envelope); err != nil {
		t.Fatal(err)
	}

	snapshot := envelope.GetAssignmentPublicStatePublished()
	if count != 1 ||
		status != "OFFERED" ||
		topic != "agent.events" ||
		actor != "SYSTEM" ||
		auditVersion != 1 ||
		!occurredAt.Equal(offeredAt) ||
		expiresAt.Sub(offeredAt) != 5*time.Minute ||
		envelope.AggregateId != id.String() ||
		envelope.AggregateVersion != 1 ||
		envelope.CorrelationId == "" ||
		envelope.Producer != "agent-service" ||
		snapshot == nil || snapshot.Status != assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_OFFERED ||
		snapshot.AgentId != agentID.String() ||
		snapshot.AssistanceId != event.Snapshot.ID.String() ||
		snapshot.RequestVersion != 2 ||
		snapshot.Scope.GetApplicationId() != appID.String() ||
		snapshot.Scope.NeedId != event.Snapshot.Scope.NeedID.String() ||
		snapshot.GrantId != nil ||
		snapshot.Reason != nil ||
		!snapshot.OfferedAt.AsTime().Equal(offeredAt) ||
		!snapshot.ExpiresAt.AsTime().Equal(expiresAt) {
		t.Fatalf("invalid offered bundle: envelope=%v count=%d status=%s", &envelope, count, status)
	}

	apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)

	var occupied int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM assignments WHERE slot_no IS NOT NULL").
		Scan(&occupied); err != nil ||
		occupied != 0 {
		t.Fatalf("occupied=%d err=%v", occupied, err)
	}
}

func TestDispatchCapacityIncludesReservationsIntegration(t *testing.T) {
	db := database(t)
	availableAgent(t, db)
	uc := dispatcher(db, 5)
	orgID := uuid.New()

	for range 6 {
		event := fixture(t)
		event.Snapshot.OrgID = orgID
		seal(t, &event)
		apply(t, receiver(db, nil), event, model.OutcomeApplied)
	}

	for range 5 {
		dispatchOnce(t, uc, true)
	}

	exec(t, db, `UPDATE assignments SET status='PENDING_ACTIVATION' WHERE slot_no=1`)
	exec(
		t,
		db,
		`UPDATE assignments SET status='ACTIVE', grant_id=$1, grant_version=1 WHERE slot_no=2`,
		uuid.New(),
	)
	dispatchOnce(t, uc, false)

	var assignments, slots, outbox, audit, waiting int
	err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM assignments), (SELECT count(*) FROM agent_slots),
  (SELECT count(*) FROM outbox), (SELECT count(*) FROM assignment_audit),
  (SELECT count(*) FROM assistance_requests r WHERE next_attempt_at>clock_timestamp() AND
   NOT EXISTS(SELECT 1 FROM assignments a WHERE a.assistance_id=r.assistance_id))`).
		Scan(&assignments, &slots, &outbox, &audit, &waiting)
	if err != nil || assignments != 5 || slots != 5 || outbox != 5 || audit != 5 || waiting != 1 {
		t.Fatalf(
			"assignments=%d slots=%d outbox=%d audit=%d waiting=%d err=%v",
			assignments,
			slots,
			outbox,
			audit,
			waiting,
			err,
		)
	}
}

func TestDispatchWaitsWithoutEligibleAgentIntegration(t *testing.T) {
	db := database(t)
	exec(t, db, "INSERT INTO agents(id) VALUES ($1)", uuid.New())
	event := queuedRequest(t, db)
	uc := dispatcher(db, 2)
	dispatchOnce(t, uc, false)

	var delayed bool
	if err := db.QueryRow(t.Context(), "SELECT next_attempt_at>clock_timestamp() FROM assistance_requests WHERE assistance_id=$1", event.Snapshot.ID).
		Scan(&delayed); err != nil ||
		!delayed {
		t.Fatalf("delayed=%v err=%v", delayed, err)
	}

	availableAgent(t, db)
	dispatchOnce(t, uc, false)
	exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second'")
	dispatchOnce(t, uc, true)

	var slots int
	if err := db.QueryRow(t.Context(), "SELECT count(*) FROM agent_slots").
		Scan(&slots); err != nil ||
		slots != 2 {
		t.Fatalf("slots=%d err=%v", slots, err)
	}
}

func TestDispatchSkipsClosedAndFutureRequestsIntegration(t *testing.T) {
	db := database(t)
	availableAgent(t, db)
	closed := queuedRequest(t, db)
	apply(t, receiver(db, nil), cancelled(t, closed), model.OutcomeApplied)
	future := queuedRequest(t, db)
	exec(
		t,
		db,
		"UPDATE assistance_requests SET next_attempt_at=clock_timestamp()+interval '1 hour' WHERE assistance_id=$1",
		future.Snapshot.ID,
	)
	dispatchOnce(t, dispatcher(db, 5), false)
}

func TestDispatchBalancesByLoadHistoryAndIDIntegration(t *testing.T) {
	db := database(t)
	agents := []uuid.UUID{
		uuid.MustParse("10000000-0000-4000-8000-000000000001"),
		uuid.MustParse("10000000-0000-4000-8000-000000000002"),
		uuid.MustParse("10000000-0000-4000-8000-000000000003"),
	}

	for _, id := range agents {
		exec(t, db, "INSERT INTO agents(id,is_active) VALUES ($1,true)", id)
	}

	uc := dispatcher(db, 5)

	for _, want := range append(agents, agents[0]) {
		event := queuedRequest(t, db)
		dispatchOnce(t, uc, true)

		var got uuid.UUID
		if err := db.QueryRow(t.Context(), "SELECT agent_id FROM assignments WHERE assistance_id=$1", event.Snapshot.ID).
			Scan(&got); err != nil ||
			got != want {
			t.Fatalf("agent=%s want=%s err=%v", got, want, err)
		}
	}
}

func TestDispatchExcludesLastDeclinedOrExpiredAgentIntegration(t *testing.T) {
	for _, status := range []string{"DECLINED", "EXPIRED"} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			availableAgent(t, db)
			event := queuedRequest(t, db)
			uc := dispatcher(db, 5)
			dispatchOnce(t, uc, true)
			exec(t, db, "UPDATE assignments SET status=$1, slot_no=NULL", status)
			dispatchOnce(t, uc, false)
			next := availableAgent(t, db)
			exec(
				t,
				db,
				"UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second'",
			)
			dispatchOnce(t, uc, true)

			var got uuid.UUID
			if err := db.QueryRow(t.Context(), "SELECT agent_id FROM assignments WHERE assistance_id=$1 AND status='OFFERED'", event.Snapshot.ID).
				Scan(&got); err != nil ||
				got != next {
				t.Fatalf("agent=%s want=%s err=%v", got, next, err)
			}
		})
	}
}

func TestDispatchRollbackBundleIntegration(t *testing.T) {
	for _, table := range []string{"assignment_audit", "outbox"} {
		t.Run(table, func(t *testing.T) {
			db := database(t)
			availableAgent(t, db)
			queuedRequest(t, db)
			exec(t, db, "ALTER TABLE "+table+" ADD CONSTRAINT reject_offer CHECK (false)")
			uc := dispatcher(db, 5)
			worked, err := uc.RunOnce(t.Context())
			if err == nil || worked {
				t.Fatalf("worked=%v err=%v", worked, err)
			}

			var count int
			if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM assignments)+(SELECT count(*) FROM agent_slots)+
    (SELECT count(*) FROM assignment_audit)+(SELECT count(*) FROM outbox)`).
				Scan(&count); err != nil ||
				count != 0 {
				t.Fatalf("rows=%d err=%v", count, err)
			}

			exec(t, db, "ALTER TABLE "+table+" DROP CONSTRAINT reject_offer")
			dispatchOnce(t, uc, true)
		})
	}
}

func TestConcurrentDispatchIntegration(t *testing.T) {
	for _, requestCount := range []int{1, 12} {
		t.Run(fmt.Sprintf("requests_%d", requestCount), func(t *testing.T) {
			db := database(t)
			availableAgent(t, db)

			for range requestCount {
				queuedRequest(t, db)
			}

			var wg sync.WaitGroup
			start := make(chan struct{})

			for range 2 {
				wg.Go(func() {
					<-start
					uc := dispatcher(db, 5)

					for range requestCount {
						if _, err := uc.RunOnce(t.Context()); err != nil {
							t.Errorf("concurrent dispatch: %v", err)
							return
						}
					}
				})
			}

			close(start)

			wg.Wait()
			exec(
				t,
				db,
				"UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second'",
			)

			for range requestCount {
				if _, err := dispatcher(db, 5).RunOnce(t.Context()); err != nil {
					t.Fatal(err)
				}
			}

			want := min(requestCount, 5)

			var count, uniqueSlots, uniqueRequests, audit, outbox int
			if err := db.QueryRow(t.Context(), `SELECT count(*),count(DISTINCT slot_no),count(DISTINCT assistance_id),
    (SELECT count(*) FROM assignment_audit),(SELECT count(*) FROM outbox) FROM assignments`).
				Scan(&count, &uniqueSlots, &uniqueRequests, &audit, &outbox); err != nil ||
				count != want || uniqueSlots != want || uniqueRequests != want ||
				audit != want ||
				outbox != want {
				t.Fatalf(
					"assignments=%d slots=%d requests=%d audit=%d outbox=%d want=%d err=%v",
					count,
					uniqueSlots,
					uniqueRequests,
					audit,
					outbox,
					want,
					err,
				)
			}
		})
	}
}

func TestDispatchSkipsLockedQueueAndAgentIntegration(t *testing.T) {
	db := database(t)
	first := availableAgent(t, db)
	second := availableAgent(t, db)
	blocked := queuedRequest(t, db)
	ready := queuedRequest(t, db)
	tx, err := db.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}

	defer func() { _ = tx.Rollback(context.Background()) }()
	if _, err := tx.Exec(
		t.Context(),
		"SELECT 1 FROM assistance_requests WHERE assistance_id=$1 FOR UPDATE",
		blocked.Snapshot.ID,
	); err != nil {
		t.Fatal(err)
	}

	if _, err := tx.Exec(t.Context(), "SELECT 1 FROM agents WHERE id=$1 FOR UPDATE", first); err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	worked, err := dispatcher(db, 5).RunOnce(ctx)
	if err != nil || !worked {
		t.Fatalf("worked=%v err=%v", worked, err)
	}

	var got uuid.UUID
	if err := db.QueryRow(t.Context(), "SELECT agent_id FROM assignments WHERE assistance_id=$1", ready.Snapshot.ID).
		Scan(&got); err != nil ||
		got != second {
		t.Fatalf("agent=%s want=%s err=%v", got, second, err)
	}
}

func TestDispatchCancellationRaceIntegration(t *testing.T) {
	db := database(t)
	availableAgent(t, db)

	for range 6 {
		event := queuedRequest(t, db)
		cancellation := cancelled(t, event)
		start := make(chan struct{})
		results := make(chan error, 2)

		go func() {
			<-start

			_, err := dispatcher(db, 5).RunOnce(t.Context())
			results <- err
		}()

		go func() {
			<-start

			_, err := receiver(db, nil).Execute(t.Context(), cancellation)
			results <- err
		}()

		close(start)

		for range 2 {
			if err := <-results; err != nil {
				t.Fatal(err)
			}
		}
	}

	var live, open int
	if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM assignments WHERE slot_no IS NOT NULL),
  (SELECT count(*) FROM assistance_requests WHERE lifecycle='OPEN')`).Scan(&live, &open); err != nil ||
		live != 0 ||
		open != 0 {
		t.Fatalf("live=%d open=%d err=%v", live, open, err)
	}
}
