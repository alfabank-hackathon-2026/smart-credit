package assistancerepository_test

import (
	"fmt"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

func finishRetryOffer(t *testing.T, db *pgxpool.Pool, cmd model.AssignmentCommand, status string) {
	t.Helper()
	// Both the offer and its deadline predate the cooldown. Only the terminal
	// transition is recent, so using offered_at or expires_at would retry too soon.
	overdueOffer(t, db, cmd.AssignmentID)
	if status == domain.StatusExpired {
		exec(t, db, "UPDATE assignments SET expires_at=clock_timestamp()-interval '5 minutes' WHERE id=$1", cmd.AssignmentID)
		expireOnce(t, expirer(db), true)
	} else {
		exec(t, db, "UPDATE assignments SET expires_at=clock_timestamp()+interval '5 minutes' WHERE id=$1", cmd.AssignmentID)
		if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
			t.Fatal(err)
		}
	}
}

func retryReady(t *testing.T, db *pgxpool.Pool) {
	t.Helper()
	// Advance persisted fixture timestamps instead of sleeping.
	exec(t, db, `UPDATE assignments SET updated_at=clock_timestamp()-interval '4 minutes'
  WHERE status IN ('DECLINED','EXPIRED')`)
	exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second'")
}

func assertRetryOffer(t *testing.T, db *pgxpool.Pool, assistanceID, oldID, agentID uuid.UUID) {
	t.Helper()
	var id, gotAgent uuid.UUID
	if err := db.QueryRow(t.Context(), `SELECT id,agent_id FROM assignments
  WHERE assistance_id=$1 AND status='OFFERED'`, assistanceID).Scan(&id, &gotAgent); err != nil ||
		id == oldID || gotAgent != agentID {
		t.Fatalf("retry id=%s old=%s agent=%s want=%s err=%v", id, oldID, gotAgent, agentID, err)
	}
}

func TestReassignmentCooldownIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusDeclined, domain.StatusExpired} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionDecline)
			finishRetryOffer(t, db, cmd, status)
			dispatchOnce(t, dispatcher(db, 1), false)
			var waiting bool
			if err := db.QueryRow(t.Context(), `SELECT lifecycle='OPEN' AND next_attempt_at>clock_timestamp()
  FROM assistance_requests WHERE assistance_id=$1`, event.Snapshot.ID).Scan(&waiting); err != nil || !waiting {
				t.Fatalf("waiting=%v err=%v", waiting, err)
			}
			retryReady(t, db)
			dispatchOnce(t, dispatcher(db, 1), true)
			assertRetryOffer(t, db, event.Snapshot.ID, cmd.AssignmentID, cmd.AgentID)

			// Replaying the previous terminal operation must leave the new slot occupied.
			if status == domain.StatusDeclined {
				if _, err := responder(db).Execute(t.Context(), cmd); err != nil {
					t.Fatal(err)
				}
			} else {
				expireOnce(t, expirer(db), false)
			}
			keys := 0
			if status == domain.StatusDeclined {
				keys = 1
			}
			responseCounts(t, db, 1, 0, 3, 3, keys)
			assertRetryOffer(t, db, event.Snapshot.ID, cmd.AssignmentID, cmd.AgentID)
			dispatchOnce(t, dispatcher(db, 1), false)
		})
	}
}

func TestReassignmentPrefersOtherAgentIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusDeclined, domain.StatusExpired} {
		for _, elapsed := range []bool{false, true} {
			t.Run(fmt.Sprintf("%s/elapsed_%v", status, elapsed), func(t *testing.T) {
				db := database(t)
				cmd, event := offeredCommand(t, db, domain.ActionDecline)
				finishRetryOffer(t, db, cmd, status)
				other := availableAgent(t, db)
				// Give the other agent more occupied slots than the previous one:
				// preference must take precedence over ordinary load balancing.
				exec(t, db, "UPDATE agents SET is_active=false WHERE id=$1", cmd.AgentID)
				queuedRequest(t, db)
				exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()+interval '1 hour' WHERE assistance_id=$1", event.Snapshot.ID)
				dispatchOnce(t, dispatcher(db, 2), true)
				exec(t, db, "UPDATE agents SET is_active=true WHERE id=$1", cmd.AgentID)
				if elapsed {
					retryReady(t, db)
				} else {
					exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second' WHERE assistance_id=$1", event.Snapshot.ID)
				}
				dispatchOnce(t, dispatcher(db, 2), true)
				assertRetryOffer(t, db, event.Snapshot.ID, cmd.AssignmentID, other)
			})
		}
	}
}

func TestReassignmentWaitingDoesNotBlockQueueIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusDeclined, domain.StatusExpired} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionDecline)
			finishRetryOffer(t, db, cmd, status)
			dispatchOnce(t, dispatcher(db, 2), false)
			otherRequest := queuedRequest(t, db)
			dispatchOnce(t, dispatcher(db, 2), true)
			assertRetryOffer(t, db, otherRequest.Snapshot.ID, cmd.AssignmentID, cmd.AgentID)
			// A newly available agent is eligible before the previous agent's cooldown ends.
			other := availableAgent(t, db)
			exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second' WHERE assistance_id=$1", event.Snapshot.ID)
			dispatchOnce(t, dispatcher(db, 2), true)
			assertRetryOffer(t, db, event.Snapshot.ID, cmd.AssignmentID, other)
		})
	}
}

func TestConcurrentReassignmentIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusDeclined, domain.StatusExpired} {
		for _, requests := range []int{1, 6} {
			t.Run(fmt.Sprintf("%s/requests_%d", status, requests), func(t *testing.T) {
				db := database(t)
				agentID := availableAgent(t, db)
				for range requests {
					event := queuedRequest(t, db)
					dispatchOnce(t, dispatcher(db, 2), true)
					cmd := model.AssignmentCommand{AgentID: agentID, Key: uuid.New(), Version: 1, Action: domain.ActionDecline}
					if err := db.QueryRow(t.Context(), "SELECT id FROM assignments WHERE assistance_id=$1", event.Snapshot.ID).Scan(&cmd.AssignmentID); err != nil {
						t.Fatal(err)
					}
					finishRetryOffer(t, db, cmd, status)
					// Keep completed fixtures out of the initial-offer setup loop.
					exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()+interval '1 hour' WHERE assistance_id=$1", event.Snapshot.ID)
				}
				retryReady(t, db)
				var wg sync.WaitGroup
				start := make(chan struct{})
				for range 4 {
					wg.Go(func() {
						<-start
						for range requests {
							if _, err := dispatcher(db, 2).RunOnce(t.Context()); err != nil {
								t.Errorf("concurrent retry: %v", err)
								return
							}
						}
					})
				}
				close(start)
				wg.Wait()
				// Drain requests postponed only because another worker held the agent lock.
				exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()-interval '1 second'")
				for range requests {
					if _, err := dispatcher(db, 2).RunOnce(t.Context()); err != nil {
						t.Fatal(err)
					}
				}
				var live, slots, assistances, total int
				if err := db.QueryRow(t.Context(), `SELECT count(*),count(DISTINCT slot_no),count(DISTINCT assistance_id),
  (SELECT count(*) FROM assignments) FROM assignments WHERE slot_no IS NOT NULL`).Scan(&live, &slots, &assistances, &total); err != nil ||
					live != min(requests, 2) || slots != live || assistances != live || total != requests+live {
					t.Fatalf("live=%d slots=%d assistances=%d total=%d err=%v", live, slots, assistances, total, err)
				}
			})
		}
	}
}

func TestReassignmentKeepsLiveAssignmentsIntegration(t *testing.T) {
	for _, status := range []string{domain.StatusPendingActivation, "ACTIVE"} {
		t.Run(status, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionDecline)
			finishRetryOffer(t, db, cmd, domain.StatusDeclined)
			retryReady(t, db)
			dispatchOnce(t, dispatcher(db, 2), true)
			var id uuid.UUID
			if err := db.QueryRow(t.Context(), "SELECT id FROM assignments WHERE slot_no IS NOT NULL").Scan(&id); err != nil {
				t.Fatal(err)
			}
			if status == "ACTIVE" {
				exec(t, db, "UPDATE assignments SET status='ACTIVE',grant_id=$1,grant_version=1 WHERE id=$2", uuid.New(), id)
			} else {
				exec(t, db, "UPDATE assignments SET status='PENDING_ACTIVATION' WHERE id=$1", id)
			}
			availableAgent(t, db)
			dispatchOnce(t, dispatcher(db, 2), false)
			var count int
			var liveID uuid.UUID
			if err := db.QueryRow(t.Context(), `SELECT id,(SELECT count(*) FROM assignments WHERE assistance_id=$1)
  FROM assignments WHERE assistance_id=$1 AND slot_no IS NOT NULL`, event.Snapshot.ID).Scan(&liveID, &count); err != nil || liveID != id || count != 2 {
				t.Fatalf("live=%s want=%s count=%d err=%v", liveID, id, count, err)
			}
		})
	}
}

func TestReassignmentStillRequiresAvailableAgentIntegration(t *testing.T) {
	for _, unavailable := range []string{"inactive", "full"} {
		t.Run(unavailable, func(t *testing.T) {
			db := database(t)
			cmd, event := offeredCommand(t, db, domain.ActionDecline)
			finishRetryOffer(t, db, cmd, domain.StatusDeclined)
			if unavailable == "inactive" {
				exec(t, db, "UPDATE agents SET is_active=false WHERE id=$1", cmd.AgentID)
			} else {
				exec(t, db, "UPDATE assistance_requests SET next_attempt_at=clock_timestamp()+interval '1 hour' WHERE assistance_id=$1", event.Snapshot.ID)
				queuedRequest(t, db)
				dispatchOnce(t, dispatcher(db, 1), true)
			}
			retryReady(t, db)
			dispatchOnce(t, dispatcher(db, 1), false)
			var live int
			if err := db.QueryRow(t.Context(), "SELECT count(*) FROM assignments WHERE assistance_id=$1 AND slot_no IS NOT NULL", event.Snapshot.ID).Scan(&live); err != nil || live != 0 {
				t.Fatalf("retry live=%d err=%v", live, err)
			}
		})
	}
}
