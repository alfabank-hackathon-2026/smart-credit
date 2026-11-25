package assistancerepository_test

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/client/clientservice"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/consumer/clientassistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/usecase/assistance/receive"
)

// This exercises the real Kafka consumer and A1 database with B1-format events
// and the real HTTP adapter. The remote HTTP server is a contract fixture, not B1.
func TestGrantKafkaLifecycleIntegration(t *testing.T) {
	brokers := os.Getenv("AGENT_TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("set AGENT_TEST_KAFKA_BROKERS for real Kafka lifecycle verification")
	}
	db := database(t)
	producer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	group := "agent-grant-" + uuid.NewString()
	stop := startGrantConsumer(t, db, brokers, group)
	defer func() { stop() }()
	for _, early := range []bool{true, false} {
		for _, revokeFirst := range []bool{false, true} {
			request := fixture(t)
			request.Metadata.CorrelationID = group
			publishGrantRecord(t, producer, request)
			awaitGrantEvent(t, db, request.Metadata.ID)
			agent := availableAgent(t, db)
			dispatchOnce(t, dispatcher(db, 1), true)
			var assignmentID uuid.UUID
			if err := db.QueryRow(t.Context(), "SELECT id FROM assignments WHERE assistance_id=$1", request.Snapshot.ID).Scan(&assignmentID); err != nil {
				t.Fatal(err)
			}
			a, err := responder(db).Execute(t.Context(), model.AssignmentCommand{
				AgentID: agent, AssignmentID: assignmentID, Version: 1, Key: uuid.New(), Action: domain.ActionAccept,
			})
			if err != nil {
				t.Fatal(err)
			}
			grant := activatedGrant(a)
			event := grantEvent(t, request, grant)
			entered, release := make(chan struct{}), make(chan struct{})
			var once sync.Once
			unblock := func() { once.Do(func() { close(release) }) }
			remote := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var command api.ActivationCommand
				if decodeErr := json.NewDecoder(r.Body).Decode(&command); decodeErr != nil {
					t.Error(decodeErr)
				}
				if r.Header.Get("Authorization") != "Bearer service-test" || r.Header.Get("X-Agent-Authorization") != "" ||
					command.AssignmentId != a.ID || command.RequestVersion != a.RequestVersion || r.Header.Get("Idempotency-Key") == "" {
					t.Errorf("invalid activation request: %+v headers=%v", command, r.Header)
				}
				close(entered)
				<-release
				httpjson.Write(w, http.StatusOK, api.Grant{
					GrantId: grant.ID, GrantVersion: grant.Version, AssistanceId: a.AssistanceID, AssistanceRequestId: a.RequestID,
					AssignmentId: a.ID, AgentId: a.AgentID, OrgId: a.OrgID, Scope: api.Scope{NeedId: a.Scope.NeedID, ApplicationId: a.Scope.ApplicationID},
					Status: api.GrantStatusACTIVE, ActivatedAt: grant.ActivatedAt,
				})
			}))
			// Clean up even on assertion failure while the HTTP response is withheld.
			t.Cleanup(remote.Close)
			t.Cleanup(unblock)
			client := clientservice.New(remote.URL, 10*time.Second, &ActivationIdentityMock{TokenFunc: func() (string, error) { return "service-test", nil }})
			done := make(chan error, 1)
			go func() { _, runErr := activator(db, client, nil).RunOnce(t.Context()); done <- runErr }()
			select {
			case <-entered:
			case <-time.After(10 * time.Second):
				t.Fatal("activation HTTP did not start")
			}
			if early {
				if revokeFirst {
					expireActivationLease(t, db, a.ID)
				}
				publishGrantRecord(t, producer, event)
				awaitGrantEvent(t, db, event.Metadata.ID)
				// Another worker cannot claim the completed job while HTTP is in flight.
				if worked, runErr := activator(db, client, nil).RunOnce(t.Context()); worked || runErr != nil {
					t.Fatalf("second worker=%v %v", worked, runErr)
				}
			}
			if !early {
				unblock()
				if runErr := <-done; runErr != nil {
					t.Fatal(runErr)
				}
				publishGrantRecord(t, producer, event)
				awaitGrantEvent(t, db, event.Metadata.ID)
			}
			assertGrantFlow(t, db, a, domain.StatusActive, 3, true)
			cancelled, revoked := revokedEvents(t, event)
			if revokeFirst {
				publishGrantRecord(t, producer, revoked)
				awaitGrantEvent(t, db, revoked.Metadata.ID)
				publishGrantRecord(t, producer, cancelled)
			} else {
				publishGrantRecord(t, producer, cancelled)
				awaitGrantEvent(t, db, cancelled.Metadata.ID)
				publishGrantRecord(t, producer, revoked)
			}
			awaitGrantEvent(t, db, revoked.Metadata.ID)
			awaitGrantEvent(t, db, cancelled.Metadata.ID)
			if early {
				unblock()
				if runErr := <-done; !errors.Is(runErr, domain.ErrActivationLeaseLost) {
					t.Fatalf("late HTTP after revocation=%v", runErr)
				}
			}
			// Stop and reconstruct both consumer and use case with the same durable state.
			stop()
			stop = startGrantConsumer(t, db, brokers, group)
			publishGrantRecord(t, producer, revoked)
			publishGrantRecord(t, producer, event)
			late := event
			late.Metadata.ID = uuid.New()
			late.Snapshot.ClientEventVersion = 5
			publishGrantRecord(t, producer, late)
			awaitGrantEvent(t, db, late.Metadata.ID)
			assertGrantFlow(t, db, a, domain.StatusClosed, 4, false)
			remote.Close()
		}
	}
	// A following unrelated request proves that grant records did not stall the partition.
	next := fixture(t)
	next.Metadata.CorrelationID = group
	publishGrantRecord(t, producer, next)
	awaitGrantEvent(t, db, next.Metadata.ID)
}

func startGrantConsumer(t *testing.T, db *pgxpool.Pool, brokers, group string) func() {
	t.Helper()
	consumer, err := clientassistance.New(strings.Split(brokers, ","), group, &kafkaScopedReceiver{group: group, receiver: receiver(db, nil)})
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() { consumer.Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil))); close(done) }()
	var once sync.Once
	return func() {
		once.Do(func() {
			cancel()
			consumer.Close()
			select {
			case <-done:
			case <-time.After(10 * time.Second):
				t.Error("consumer failed to stop")
			}
		})
	}
}

func awaitGrantEvent(t *testing.T, db *pgxpool.Pool, id uuid.UUID) {
	t.Helper()
	deadline := time.NewTimer(15 * time.Second)
	defer deadline.Stop()
	ticker := time.NewTicker(10 * time.Millisecond)
	defer ticker.Stop()
	for {
		var found bool
		if err := db.QueryRow(t.Context(), "SELECT EXISTS(SELECT 1 FROM processed_events WHERE event_id=$1)", id).Scan(&found); err != nil {
			t.Fatal(err)
		}
		if found {
			return
		}
		select {
		case <-ticker.C:
		case <-deadline.C:
			t.Fatalf("consumer did not process event %s", id)
		}
	}
}

func assertGrantFlow(t *testing.T, db *pgxpool.Pool, a domain.Assignment, status string, version int, occupied bool) {
	t.Helper()
	var gotStatus string
	var gotVersion, audits, outbox int
	var gotOccupied, done, unleased bool
	err := db.QueryRow(t.Context(), `SELECT a.status,a.version,a.slot_no IS NOT NULL,j.completed_at IS NOT NULL,j.lease_until IS NULL,
 (SELECT count(*) FROM assignment_audit WHERE assignment_id=a.id),(SELECT count(*) FROM outbox WHERE aggregate_id=a.id)
 FROM assignments a JOIN activation_jobs j ON j.assignment_id=a.id WHERE a.id=$1`, a.ID).
		Scan(&gotStatus, &gotVersion, &gotOccupied, &done, &unleased, &audits, &outbox)
	if err != nil || gotStatus != status || gotVersion != version || gotOccupied != occupied || !done || !unleased || audits != version || outbox != version {
		t.Fatalf("status=%s version=%d slot=%v job=%v lease cleared=%v audit=%d outbox=%d err=%v", gotStatus, gotVersion, gotOccupied, done, unleased, audits, outbox, err)
	}
}

func publishGrantRecord(t *testing.T, producer *kgo.Client, event model.AssistanceEvent) {
	t.Helper()
	value := grantProto(event)
	data, err := proto.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	if err := producer.ProduceSync(ctx, &kgo.Record{Topic: "client.assistance.events", Key: []byte(value.AggregateId), Value: data}).FirstErr(); err != nil {
		t.Fatal(err)
	}
}

func grantProto(event model.AssistanceEvent) *pb.AssistanceEvent {
	a := event.Snapshot
	scope := &pb.Scope{NeedId: a.Scope.NeedID.String()}
	if a.Scope.ApplicationID != nil {
		id := a.Scope.ApplicationID.String()
		scope.ApplicationId = &id
	}
	snapshot := &pb.AssistanceSnapshot{
		AssistanceId: a.ID.String(), AssistanceRequestId: a.RequestID.String(), OrgId: a.OrgID.String(), Scope: scope,
		RequestVersion: a.RequestVersion, ConsentVersion: a.ConsentVersion, CreatedAt: timestamppb.New(a.CreatedAt), Lifecycle: pb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN,
	}
	e := &pb.AssistanceEvent{
		EventId: event.Metadata.ID.String(), AggregateType: "ASSISTANCE", AggregateId: a.ID.String(), AggregateVersion: a.ClientEventVersion,
		Producer: "client-service", SchemaVersion: 1, CorrelationId: event.Metadata.CorrelationID, OccurredAt: timestamppb.New(a.CreatedAt),
		Payload: &pb.AssistanceEvent_AssistanceRequested{AssistanceRequested: &pb.AssistanceRequested{Assistance: snapshot}},
	}
	if a.Lifecycle == domain.StatusClosed {
		reason := pb.CloseReason_CLOSE_REASON_CLIENT_CANCELLED
		snapshot.Lifecycle = pb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED
		snapshot.CloseReason = &reason
		snapshot.ClosedAt = timestamppb.New(*a.ClosedAt)
		e.OccurredAt = snapshot.ClosedAt
		e.Payload = &pb.AssistanceEvent_AssistanceRequestCancelled{AssistanceRequestCancelled: &pb.AssistanceRequestCancelled{Assistance: snapshot}}
	}
	if event.Grant == nil {
		return e
	}
	g := event.Grant
	grant := &pb.GrantSnapshot{
		GrantId: g.ID.String(), GrantVersion: g.Version, AssistanceId: g.AssistanceID.String(), AssistanceRequestId: g.RequestID.String(),
		AssignmentId: g.AssignmentID.String(), AgentId: g.AgentID.String(), OrgId: g.OrgID.String(), Scope: scope, Status: pb.GrantStatus_GRANT_STATUS_ACTIVE, ActivatedAt: timestamppb.New(g.ActivatedAt),
	}
	if g.Status == domain.StatusActive {
		e.OccurredAt = grant.ActivatedAt
		e.Payload = &pb.AssistanceEvent_AssistanceGrantActivated{AssistanceGrantActivated: &pb.AssistanceGrantActivated{Assistance: snapshot, Grant: grant}}
	} else {
		grant.Status = pb.GrantStatus_GRANT_STATUS_REVOKED
		// B1 emits cancellation and revocation as consecutive assistance versions.
		if a.ClientEventVersion == 4 {
			e.Payload = &pb.AssistanceEvent_AssistanceGrantRevoked{AssistanceGrantRevoked: &pb.AssistanceGrantRevoked{Assistance: snapshot, Grant: grant, Reason: *snapshot.CloseReason}}
		} else {
			e.GetAssistanceRequestCancelled().RevokedGrant = grant
		}
	}
	return e
}

// A dedicated correlation separates this test's aggregates from earlier runs
// on the same isolated broker. Production still uses the unfiltered receiver.
type kafkaScopedReceiver struct {
	group    string
	receiver *receive.UseCase
	onError  chan<- error
}

func (r *kafkaScopedReceiver) Execute(ctx context.Context, event model.AssistanceEvent) (model.ReceiveOutcome, error) {
	if event.Metadata.CorrelationID != r.group {
		return model.OutcomeSkipped, nil
	}
	outcome, err := r.receiver.Execute(ctx, event)
	if err != nil && r.onError != nil {
		select {
		case r.onError <- err:
		default:
		}
	}
	return outcome, err
}

func TestGrantKafkaConflictsRemainUncommittedIntegration(t *testing.T) {
	brokers := os.Getenv("AGENT_TEST_KAFKA_BROKERS")
	if brokers == "" {
		t.Skip("set AGENT_TEST_KAFKA_BROKERS for real Kafka conflict verification")
	}
	producer, err := kgo.NewClient(kgo.SeedBrokers(strings.Split(brokers, ",")...))
	if err != nil {
		t.Fatal(err)
	}
	defer producer.Close()
	for _, field := range []string{"assignment", "agent", "grant", "scope", "request version", "grant version"} {
		t.Run(field, func(t *testing.T) {
			db := database(t)
			a, request := pendingActivation(t, db)
			grant := activatedGrant(a)
			event := grantEvent(t, request, grant)
			apply(t, receiver(db, nil), event, model.OutcomeApplied)
			group := "grant-conflict-" + uuid.NewString()
			bad := grantEvent(t, event, grant)
			bad.Metadata.CorrelationID = group
			switch field {
			case "assignment":
				bad.Grant.AssignmentID = uuid.New()
			case "agent":
				bad.Grant.AgentID = uuid.New()
			case "grant":
				bad.Grant.ID = uuid.New()
			case "scope":
				id := uuid.New()
				bad.Snapshot.Scope.ApplicationID = &id
				bad.Grant.Scope.ApplicationID = &id
			case "request version":
				bad.Snapshot.RequestVersion++
			case "grant version":
				bad.Grant.Version++
			}
			next := fixture(t)
			next.Metadata.CorrelationID = group
			publishGrantRecord(t, producer, bad)
			publishGrantRecord(t, producer, next)
			for range 2 {
				rejected := make(chan error, 1)
				consumer, createErr := clientassistance.New(strings.Split(brokers, ","), group, &kafkaScopedReceiver{group: group, receiver: receiver(db, nil), onError: rejected})
				if createErr != nil {
					t.Fatal(createErr)
				}
				ctx, cancel := context.WithCancel(t.Context())
				done := make(chan struct{})
				go func() { consumer.Run(ctx, slog.New(slog.NewTextHandler(io.Discard, nil))); close(done) }()
				select {
				case receiveErr := <-rejected:
					if !errors.Is(receiveErr, domain.ErrEventConflict) && !errors.Is(receiveErr, domain.ErrAssignmentNotFound) {
						t.Errorf("unexpected grant failure: %v", receiveErr)
					}
				case <-time.After(10 * time.Second):
					cancel()
					consumer.Close()
					<-done
					t.Fatal("consumer did not retry the conflicting grant")
				}
				deadline := time.Now().Add(time.Second)
				for consumer.Ready(t.Context()) == nil && time.Now().Before(deadline) {
					time.Sleep(time.Millisecond)
				}
				blocked := consumer.Ready(t.Context()) != nil
				cancel()
				consumer.Close()
				<-done
				if !blocked {
					t.Fatal("invalid grant did not block the consumer")
				}

				var count int
				if queryErr := db.QueryRow(t.Context(), "SELECT count(*) FROM processed_events WHERE event_id IN ($1,$2)", bad.Metadata.ID, next.Metadata.ID).Scan(&count); queryErr != nil || count != 0 {
					t.Fatalf("conflict or following event committed: %d %v", count, queryErr)
				}
				assertActivation(t, db, a, domain.StatusActive, 1, 3, 0, true, false, "")
			}
		})
	}
}
