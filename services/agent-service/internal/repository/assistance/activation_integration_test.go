package assistancerepository_test

//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg assistancerepository_test -out activation_mocks_test.go ../../usecase/assignment/activate Client:ActivationClientMock Events:ActivationEventsMock
//go:generate go run github.com/matryer/moq@v0.8.1 -rm -pkg assistancerepository_test -out activation_identity_mocks_test.go ../../client/clientservice ServiceIdentity:ActivationIdentityMock

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/proto"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/client/clientservice"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	activationrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/activation"
	assignmentrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assignment"
	assistancerepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/assistance"
	outboxrepository "github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/outbox"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assignment/activate"
)

func activator(db *pgxpool.Pool, client activate.Client, events activate.Events) *activate.UseCase {
	if events == nil {
		events = outboxrepository.New(db)
	}
	return activate.New(transaction.New(db), activationrepository.New(db), assistancerepository.New(db),
		assignmentrepository.New(db), client, events, time.Minute, time.Microsecond)
}

func pendingActivation(t *testing.T, db *pgxpool.Pool) (domain.Assignment, model.AssistanceEvent) {
	t.Helper()
	cmd, event := offeredCommand(t, db, domain.ActionAccept)
	result, err := responder(db).Execute(t.Context(), cmd)
	if err != nil {
		t.Fatal(err)
	}
	return result, event
}

func activatedGrant(a domain.Assignment) domain.Grant {
	return domain.Grant{
		ID: uuid.New(), Version: 1, AssignmentID: a.ID, AssistanceID: a.AssistanceID, RequestID: a.RequestID,
		AgentID: a.AgentID, OrgID: a.OrgID, Scope: a.Scope, Status: domain.StatusActive, ActivatedAt: time.Now().UTC(),
	}
}

func expireActivationLease(t *testing.T, db *pgxpool.Pool, id uuid.UUID) {
	t.Helper()
	exec(t, db, "UPDATE activation_jobs SET lease_until=clock_timestamp()-interval '1 second' WHERE assignment_id=$1", id)
}

func assertActivation(t *testing.T, db *pgxpool.Pool, a domain.Assignment, status string, occupied, version, attempts int, done, blocked bool, code string) {
	t.Helper()
	actual, err := assignmentrepository.New(db).Get(t.Context(), a.AgentID, a.ID)
	if err != nil || actual.Status != status || actual.Version != int64(version) {
		t.Fatalf("assignment=%+v err=%v", actual, err)
	}
	var gotOccupied, gotAttempts int
	var gotDone, gotBlocked bool
	var gotCode string
	err = db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM assignments WHERE slot_no IS NOT NULL),
  attempts,completed_at IS NOT NULL,blocked_at IS NOT NULL,coalesce(last_error_code,'') FROM activation_jobs WHERE assignment_id=$1`, a.ID).
		Scan(&gotOccupied, &gotAttempts, &gotDone, &gotBlocked, &gotCode)
	if err != nil || gotOccupied != occupied || gotAttempts != attempts || gotDone != done || gotBlocked != blocked || gotCode != code {
		t.Fatalf("occupied=%d attempts=%d done=%v blocked=%v code=%s err=%v", gotOccupied, gotAttempts, gotDone, gotBlocked, gotCode, err)
	}
	var audits, events int
	if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM assignment_audit),(SELECT count(*) FROM outbox)`).Scan(&audits, &events); err != nil || audits != version || events != version {
		t.Fatalf("audit=%d events=%d err=%v", audits, events, err)
	}
	if status == domain.StatusActive {
		var payload []byte
		if err := db.QueryRow(t.Context(), "SELECT payload FROM outbox WHERE aggregate_id=$1 AND aggregate_version=$2", a.ID, version).Scan(&payload); err != nil {
			t.Fatal(err)
		}
		var event pb.AssistanceEvent
		if err := proto.Unmarshal(payload, &event); err != nil {
			t.Fatal(err)
		}
		snapshot := event.GetAssignmentPublicStatePublished()
		if actual.GrantID == nil || actual.GrantVersion == nil || snapshot.GetGrantId() != actual.GrantID.String() || snapshot.GetGrantVersion() != *actual.GrantVersion || snapshot.GetStatus() != pb.AssignmentStatus_ASSIGNMENT_STATUS_ACTIVE {
			t.Fatalf("assignment=%+v event=%v", actual, snapshot)
		}
	}
}

func TestActivationHTTPReplayAfterLocalRollbackIntegration(t *testing.T) {
	db := database(t)
	a, _ := pendingActivation(t, db)
	grant := activatedGrant(a)
	var keys []string
	remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer service-test" || r.Header.Get("X-Agent-Authorization") != "" {
			t.Errorf("headers=%v", r.Header)
		}
		var command api.ActivationCommand
		if err := json.NewDecoder(r.Body).Decode(&command); err != nil {
			t.Error(err)
		}
		if command.AssignmentId != a.ID || command.AgentId != a.AgentID || command.RequestVersion != a.RequestVersion {
			t.Errorf("command=%+v", command)
		}
		keys = append(keys, r.Header.Get("Idempotency-Key"))
		// B1 has already committed; replay returns the same grant.
		httpjson.Write(w, http.StatusOK, api.Grant{
			GrantId: grant.ID, GrantVersion: grant.Version,
			AssignmentId: a.ID, AgentId: a.AgentID, AssistanceId: a.AssistanceID, AssistanceRequestId: a.RequestID,
			OrgId: a.OrgID, Scope: api.Scope{NeedId: a.Scope.NeedID, ApplicationId: a.Scope.ApplicationID},
			Status: api.GrantStatusACTIVE, ActivatedAt: grant.ActivatedAt,
		})
	}))
	defer remote.Close()
	client := clientservice.New(remote.URL, time.Second, &ActivationIdentityMock{TokenFunc: func() (string, error) { return "service-test", nil }})
	fail := errors.New("simulate failure after remote commit")
	events := &ActivationEventsMock{AssignmentActivationFinishedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return fail }}
	if worked, err := activator(db, client, events).RunOnce(t.Context()); !worked || !errors.Is(err, fail) {
		t.Fatalf("%v %v", worked, err)
	}
	assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, 1, false, false, "")
	expireActivationLease(t, db, a.ID)
	// A new use case instance represents restart, with no in-memory idempotency state.
	uc := activator(db, client, nil)
	if worked, err := uc.RunOnce(t.Context()); !worked || err != nil {
		t.Fatalf("%v %v", worked, err)
	}
	assertActivation(t, db, a, domain.StatusActive, 1, 3, 2, true, false, "")
	if len(keys) != 2 || keys[0] == "" || keys[0] != keys[1] {
		t.Fatalf("keys=%v", keys)
	}
	if worked, err := uc.RunOnce(t.Context()); worked || err != nil {
		t.Fatalf("completed job reclaimed: %v %v", worked, err)
	}
}

func TestActivationRestartAfterClaimIntegration(t *testing.T) {
	db := database(t)
	a, _ := pendingActivation(t, db)
	jobs := activationrepository.New(db)
	first, found, err := jobs.ClaimNext(t.Context(), time.Minute)
	if err != nil || !found {
		t.Fatalf("%v %v", found, err)
	}
	if _, found, err := jobs.ClaimNext(t.Context(), time.Minute); err != nil || found {
		t.Fatalf("leased job claimed: %v %v", found, err)
	}
	expireActivationLease(t, db, a.ID)
	client := &ActivationClientMock{ActivateFunc: func(_ context.Context, job model.ActivationJob) (domain.Grant, error) {
		if job.Key != first.Key || job.Attempts != 2 {
			t.Errorf("job=%+v first=%+v", job, first)
		}
		return activatedGrant(a), nil
	}}
	if worked, err := activator(db, client, nil).RunOnce(t.Context()); !worked || err != nil {
		t.Fatalf("%v %v", worked, err)
	}
	assertActivation(t, db, a, domain.StatusActive, 1, 3, 2, true, false, "")
}

func TestActivationErrorsIntegration(t *testing.T) {
	for _, scenario := range []string{"temporary", "invalid", "REQUEST_CLOSED", "SCOPE_CHANGED", "RESULT_DELETED", "VERSION_CONFLICT"} {
		t.Run(scenario, func(t *testing.T) {
			db := database(t)
			a, event := pendingActivation(t, db)
			client := &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) {
				switch scenario {
				case "temporary":
					return domain.Grant{}, domain.ErrActivationUnavailable
				case "invalid":
					grant := activatedGrant(a)
					grant.AgentID = uuid.New()
					return grant, nil
				case "VERSION_CONFLICT":
					return domain.Grant{}, &model.ActivationRefusal{Code: scenario}
				default:
					reason := scenario
					if scenario == "RESULT_DELETED" {
						reason = "DRAFT_DELETED"
					}
					return domain.Grant{}, &model.ActivationRefusal{Code: scenario, Reason: reason}
				}
			}}
			uc := activator(db, client, nil)
			worked, err := uc.RunOnce(t.Context())
			if !worked {
				t.Fatal("no job")
			}
			switch scenario {
			case "temporary", "invalid":
				code := "SERVICE_UNAVAILABLE"
				if scenario == "invalid" {
					code = "INVALID_GRANT"
				}
				if err == nil {
					t.Fatal("missing error")
				}
				assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, 1, false, false, code)
				// A successful retry keeps the persisted key.
				key := client.ActivateCalls()[0].ActivationJob.Key
				client.ActivateFunc = func(_ context.Context, job model.ActivationJob) (domain.Grant, error) {
					if job.Key != key {
						t.Error("retry key changed")
					}
					return activatedGrant(a), nil
				}
				if _, err := uc.RunOnce(t.Context()); err != nil {
					t.Fatal(err)
				}
				assertActivation(t, db, a, domain.StatusActive, 1, 3, 2, true, false, "")
			case "VERSION_CONFLICT":
				if !errors.Is(err, domain.ErrActivationUnresolved) {
					t.Fatal(err)
				}
				assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, 1, false, true, scenario)
				if worked, err := uc.RunOnce(t.Context()); worked || err != nil {
					t.Fatalf("blocked job reclaimed: %v %v", worked, err)
				}
				apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
				assertActivation(t, db, a, domain.StatusClosed, 0, 3, 1, true, true, scenario)
			default:
				if err != nil {
					t.Fatal(err)
				}
				assertActivation(t, db, a, domain.StatusActivationRejected, 0, 3, 1, true, false, scenario)
				dispatchOnce(t, dispatcher(db, 1), false)
				// The subsequent authoritative close must not release the slot a second time.
				apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
				assertActivation(t, db, a, domain.StatusActivationRejected, 0, 3, 1, true, false, scenario)
			}
		})
	}
}

func TestActivationLateResponseIntegration(t *testing.T) {
	for _, scenario := range []string{"lease expired", "new owner", "closed", "closed then refused"} {
		t.Run(scenario, func(t *testing.T) {
			db := database(t)
			a, event := pendingActivation(t, db)
			var replacement model.ActivationJob
			client := &ActivationClientMock{ActivateFunc: func(_ context.Context, job model.ActivationJob) (domain.Grant, error) {
				switch scenario {
				case "closed", "closed then refused":
					// This would deadlock if the worker held aggregate locks during HTTP.
					apply(t, receiver(db, nil), cancelled(t, event), model.OutcomeApplied)
				default:
					expireActivationLease(t, db, a.ID)
					if scenario == "new owner" {
						var found bool
						var err error
						replacement, found, err = activationrepository.New(db).ClaimNext(t.Context(), time.Minute)
						if err != nil || !found {
							t.Fatalf("%v %v", found, err)
						}
						if err := activationrepository.New(db).Retry(t.Context(), job, time.Minute, "STALE"); !errors.Is(err, domain.ErrActivationLeaseLost) {
							t.Fatal(err)
						}
						if err := activationrepository.New(db).Block(t.Context(), job, "STALE"); !errors.Is(err, domain.ErrActivationLeaseLost) {
							t.Fatal(err)
						}
					}
				}
				if scenario == "closed then refused" {
					return domain.Grant{}, &model.ActivationRefusal{Code: "REQUEST_CLOSED", Reason: domain.ReasonRequestClosed}
				}
				return activatedGrant(a), nil
			}}
			if _, err := activator(db, client, nil).RunOnce(t.Context()); !errors.Is(err, domain.ErrActivationLeaseLost) {
				t.Fatal(err)
			}
			if scenario == "closed" || scenario == "closed then refused" {
				assertActivation(t, db, a, domain.StatusClosed, 0, 3, 1, true, false, "")
			} else {
				attempts := 1
				if scenario == "new owner" {
					attempts = 2
				}
				assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, attempts, false, false, "")
				if scenario == "new owner" {
					if ok, err := activationrepository.New(db).Complete(t.Context(), replacement, ""); err != nil || !ok {
						t.Fatalf("new owner lost: %v %v", ok, err)
					}
				}
			}
		})
	}
}

func TestConcurrentActivationWorkersIntegration(t *testing.T) {
	db := database(t)
	a, _ := pendingActivation(t, db)
	started, release := make(chan struct{}), make(chan struct{})
	client := &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) {
		close(started)
		<-release
		return activatedGrant(a), nil
	}}
	var wg sync.WaitGroup
	wg.Add(1)
	go func() {
		defer wg.Done()
		if _, err := activator(db, client, nil).RunOnce(t.Context()); err != nil {
			t.Error(err)
		}
	}()
	<-started
	if worked, err := activator(db, client, nil).RunOnce(t.Context()); worked || err != nil {
		t.Errorf("second worker: %v %v", worked, err)
	}
	close(release)
	wg.Wait()
	if len(client.ActivateCalls()) != 1 {
		t.Fatalf("calls=%d", len(client.ActivateCalls()))
	}
	assertActivation(t, db, a, domain.StatusActive, 1, 3, 1, true, false, "")
}

func TestActivationRefusalRollbackIntegration(t *testing.T) {
	db := database(t)
	a, _ := pendingActivation(t, db)
	client := &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) {
		return domain.Grant{}, &model.ActivationRefusal{Code: "REQUEST_CLOSED", Reason: domain.ReasonRequestClosed}
	}}
	failure := errors.New("outbox unavailable")
	events := &ActivationEventsMock{AssignmentActivationFinishedFunc: func(context.Context, domain.Assignment, time.Time, model.EventMetadata) error { return failure }}
	if _, err := activator(db, client, events).RunOnce(t.Context()); !errors.Is(err, failure) {
		t.Fatal(err)
	}
	assertActivation(t, db, a, domain.StatusPendingActivation, 1, 2, 1, false, false, "")
	expireActivationLease(t, db, a.ID)
	if _, err := activator(db, client, nil).RunOnce(t.Context()); err != nil {
		t.Fatal(err)
	}
	assertActivation(t, db, a, domain.StatusActivationRejected, 0, 3, 2, true, false, "REQUEST_CLOSED")
}

func TestActivationCloseRaceIntegration(t *testing.T) {
	for range 8 {
		db := database(t)
		a, event := pendingActivation(t, db)
		started, release := make(chan struct{}), make(chan struct{})
		client := &ActivationClientMock{ActivateFunc: func(context.Context, model.ActivationJob) (domain.Grant, error) {
			close(started)
			<-release
			return activatedGrant(a), nil
		}}
		result := make(chan error, 1)
		go func() { _, err := activator(db, client, nil).RunOnce(t.Context()); result <- err }()
		<-started
		closed := make(chan error, 1)
		go func() {
			<-release
			_, err := receiver(db, nil).Execute(t.Context(), cancelled(t, event))
			closed <- err
		}()
		close(release)
		if err := <-result; err != nil && !errors.Is(err, domain.ErrActivationLeaseLost) {
			t.Fatal(err)
		}
		if err := <-closed; err != nil {
			t.Fatal(err)
		}
		current, err := assignmentrepository.New(db).Get(t.Context(), a.AgentID, a.ID)
		if err != nil {
			t.Fatal(err)
		}
		if current.Version != 3 && current.Version != 4 {
			t.Fatalf("version=%d", current.Version)
		}
		assertActivation(t, db, a, domain.StatusClosed, 0, int(current.Version), 1, true, false, "")
	}
}
