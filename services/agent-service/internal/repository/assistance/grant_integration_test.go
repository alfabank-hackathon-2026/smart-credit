package assistancerepository_test

import (
	"context"
	"errors"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	activationrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/activation"
)

func grantEvent(t *testing.T, event model.AssistanceEvent, g domain.Grant) model.AssistanceEvent {
	t.Helper()
	event.Metadata.ID = uuid.New()
	event.Snapshot.ClientEventVersion++
	event.Grant = &g
	seal(t, &event)
	return event
}

func revokedEvents(t *testing.T, event model.AssistanceEvent) (model.AssistanceEvent, model.AssistanceEvent) {
	t.Helper()
	closed := cancelled(t, event)
	grant := *event.Grant
	grant.Status = "REVOKED"
	grant.Version++
	closed.Grant = &grant
	seal(t, &closed)
	revoked := closed
	revoked.Metadata.ID = uuid.New()
	revoked.Snapshot.ClientEventVersion++
	seal(t, &revoked)
	return closed, revoked
}

func TestGrantDeliveryOrderIntegration(t *testing.T) {
	for _, httpFirst := range []bool{false, true} {
		for _, revokeFirst := range []bool{false, true} {
			name := "event first"
			if httpFirst {
				name = "HTTP first"
			}
			if revokeFirst {
				name += " revoke first"
			} else {
				name += " cancel first"
			}
			t.Run(name, func(t *testing.T) {
				db := database(t)
				a, request := pendingActivation(t, db)
				g := activatedGrant(a)
				event := grantEvent(t, request, g)
				attempts := 0
				if httpFirst {
					_, err := activator(db, &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) { return g, nil }}, nil).RunOnce(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					attempts = 1
				}
				apply(t, receiver(db, nil), event, model.OutcomeApplied)
				apply(t, receiver(db, nil), event, model.OutcomeDuplicate)
				assertActivation(t, db, a, domain.StatusActive, 1, 3, attempts, true, false, "")
				cancelled, revoked := revokedEvents(t, event)
				if revokeFirst {
					apply(t, receiver(db, nil), revoked, model.OutcomeApplied)
					apply(t, receiver(db, nil), cancelled, model.OutcomeSkipped)
				} else {
					apply(t, receiver(db, nil), cancelled, model.OutcomeApplied)
					apply(t, receiver(db, nil), revoked, model.OutcomeApplied)
				}
				apply(t, receiver(db, nil), revoked, model.OutcomeDuplicate)
				// Restart and a late activation with a fresh delivery ID cannot reopen it.
				event.Metadata.ID = uuid.New()
				event.Snapshot.ClientEventVersion = 5
				seal(t, &event)
				apply(t, receiver(db, nil), event, model.OutcomeSkipped)
				assertActivation(t, db, a, domain.StatusClosed, 0, 4, attempts, true, false, "")
			})
		}
	}
}

func TestGrantFencesInFlightActivationIntegration(t *testing.T) {
	for _, scenario := range []string{"activated", "revoked", "lease lost", "blocked job"} {
		t.Run(scenario, func(t *testing.T) {
			db := database(t)
			a, request := pendingActivation(t, db)
			g := activatedGrant(a)
			event := grantEvent(t, request, g)
			started, release := make(chan struct{}), make(chan struct{})
			var releaseOnce sync.Once
			unblock := func() { releaseOnce.Do(func() { close(release) }) }
			defer unblock()
			done := make(chan error, 1)
			client := &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) {
				close(started)
				<-release
				return g, nil
			}}
			go func() { _, err := activator(db, client, nil).RunOnce(t.Context()); done <- err }()
			<-started
			if scenario == "lease lost" {
				expireActivationLease(t, db, a.ID)
			}
			if scenario == "blocked job" {
				exec(t, db, "UPDATE activation_jobs SET blocked_at=clock_timestamp(),lease_until=NULL,last_error_code='VERSION_CONFLICT' WHERE assignment_id=$1", a.ID)
			}
			if scenario == "revoked" {
				_, event = revokedEvents(t, event)
			}
			apply(t, receiver(db, nil), event, model.OutcomeApplied)
			unblock()
			if err := <-done; !errors.Is(err, domain.ErrActivationLeaseLost) {
				t.Fatalf("late completion err=%v", err)
			}
			status, occupied, version := domain.StatusActive, 1, 3
			if scenario == "revoked" {
				status, occupied, version = domain.StatusClosed, 0, 3
			}
			assertActivation(t, db, a, status, occupied, version, 1, true, false, "")
			if worked, err := activator(db, client, nil).RunOnce(t.Context()); worked || err != nil {
				t.Fatalf("reclaimed job: %v %v", worked, err)
			}
		})
	}
}

func TestGrantIdentityRollbackIntegration(t *testing.T) {
	for _, field := range []string{"assignment", "agent", "grant", "request version", "scope", "grant version"} {
		t.Run(field, func(t *testing.T) {
			db := database(t)
			a, request := pendingActivation(t, db)
			g := activatedGrant(a)
			event := grantEvent(t, request, g)
			apply(t, receiver(db, nil), event, model.OutcomeApplied)
			bad := grantEvent(t, event, g)
			switch field {
			case "assignment":
				bad.Grant.AssignmentID = uuid.New()
			case "agent":
				bad.Grant.AgentID = uuid.New()
			case "grant":
				bad.Grant.ID = uuid.New()
			case "request version":
				bad.Snapshot.RequestVersion++
			case "scope":
				id := uuid.New()
				bad.Snapshot.Scope.ApplicationID = &id
				bad.Grant.Scope.ApplicationID = &id
			case "grant version":
				bad.Grant.Version++
			}
			seal(t, &bad)
			if _, err := receiver(db, nil).Execute(t.Context(), bad); err == nil {
				t.Fatal("accepted conflicting grant")
			}
			var count int
			if err := db.QueryRow(t.Context(), "SELECT count(*) FROM processed_events WHERE event_id=$1", bad.Metadata.ID).Scan(&count); err != nil || count != 0 {
				t.Fatalf("inbox=%d err=%v", count, err)
			}
			assertActivation(t, db, a, domain.StatusActive, 1, 3, 0, true, false, "")
		})
	}
}

func TestGrantActivationRollbackIntegration(t *testing.T) {
	db := database(t)
	a, request := pendingActivation(t, db)
	event := grantEvent(t, request, activatedGrant(a))
	job, found, err := activationrepository.New(db).ClaimNext(t.Context(), time.Minute)
	if err != nil || !found {
		t.Fatalf("claim: %v %v", found, err)
	}
	want := errors.New("outbox failure")
	events := &EventsMock{AssignmentActivationFinishedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return want }}
	if _, err := receiver(db, events).Execute(t.Context(), event); !errors.Is(err, want) {
		t.Fatalf("err=%v", err)
	}
	assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, 1, false, false, "")
	var lease time.Time
	if err := db.QueryRow(t.Context(), "SELECT lease_until FROM activation_jobs WHERE assignment_id=$1", a.ID).Scan(&lease); err != nil || !lease.Equal(job.LeaseUntil) {
		t.Fatalf("lease=%v err=%v", lease, err)
	}
	apply(t, receiver(db, nil), event, model.OutcomeApplied)
	assertActivation(t, db, a, domain.StatusActive, 1, 3, 1, true, false, "")
}

func TestConcurrentGrantAndHTTPIntegration(t *testing.T) {
	for range 5 {
		db := database(t)
		a, request := pendingActivation(t, db)
		g := activatedGrant(a)
		event := grantEvent(t, request, g)
		start := make(chan struct{})
		done := make(chan error, 3)
		go func() {
			<-start
			_, err := activator(db, &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) { return g, nil }}, nil).RunOnce(t.Context())
			done <- err
		}()
		for range 2 {
			go func() { <-start; _, err := receiver(db, nil).Execute(t.Context(), event); done <- err }()
		}
		close(start)
		for range 3 {
			if err := <-done; err != nil && !errors.Is(err, domain.ErrActivationLeaseLost) {
				t.Fatal(err)
			}
		}
		var attempts int
		if err := db.QueryRow(t.Context(), "SELECT attempts FROM activation_jobs WHERE assignment_id=$1", a.ID).Scan(&attempts); err != nil {
			t.Fatal(err)
		}
		assertActivation(t, db, a, domain.StatusActive, 1, 3, attempts, true, false, "")
	}
}
