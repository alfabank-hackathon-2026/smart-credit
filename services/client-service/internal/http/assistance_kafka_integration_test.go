package httpapi

import (
	"context"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/agentevents"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/worker/outbox"
)

func TestAssistanceKafkaIntegration(t *testing.T) {
	address := os.Getenv("CLIENT_TEST_KAFKA_BROKERS")
	if address == "" {
		t.Skip("set CLIENT_TEST_KAFKA_BROKERS to a separate Kafka broker with both assistance topics")
	}
	f := newAssistanceFixture(t)
	a := openNeedAssistance(t, f)
	brokers := strings.Split(address, ",")
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	t.Cleanup(cancel)
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	relay, err := outbox.New(f.db, brokers, false)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(relay.Close)
	reader, err := agentevents.New(f.db, brokers, "client-test-assistance-"+uuid.NewString())
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(reader.Close)
	started := make(chan struct{})
	received := make(chan struct{})
	go func() { defer close(started); relay.RunAssistance(ctx, logger) }()
	go func() { defer close(received); reader.Run(ctx, logger) }()
	t.Cleanup(func() { cancel(); <-started; <-received })

	client, err := kgo.NewClient(kgo.SeedBrokers(brokers...), kgo.ConsumeTopics("client.assistance.events"), kgo.ConsumeResetOffset(kgo.NewOffset().AtStart()))
	if err != nil {
		t.Fatal(err)
	}
	defer client.Close()
	in := activationInput(a)
	id := a.AssistanceId.String()
	path := "/internal/client/assistances/" + id + "/activate-grant"
	result := callAssistance(t, accessRouter(f, in.AgentId), http.MethodPost, path, activationBody(t, in), "service", uuid.New(), "", 200)
	grant := assistanceJSON[api.Grant](t, result)
	assertAssistancePublished(t, ctx, client, id, grant.GrantId.String())

	snapshot := &pb.AssignmentPublicStatePublished{
		AssignmentId: in.AssignmentId.String(), AssignmentVersion: 2, AssistanceId: id,
		AssistanceRequestId: a.AssistanceRequestId.String(), RequestVersion: a.RequestVersion, OrgId: a.OrgId.String(), AgentId: in.AgentId.String(),
		Scope: &pb.Scope{NeedId: a.Scope.NeedId.String()}, Status: pb.AssignmentStatus_ASSIGNMENT_STATUS_ACTIVE,
		OfferedAt: timestamppb.New(time.Now().Add(-time.Minute)), ExpiresAt: timestamppb.New(time.Now().Add(time.Minute)),
		GrantId: proto.String(grant.GrantId.String()), GrantVersion: proto.Int64(grant.GrantVersion),
	}
	active := assignmentRecord(t, snapshot)
	stale := proto.CloneOf(snapshot)
	stale.AssignmentVersion = 1
	stale.Status = pb.AssignmentStatus_ASSIGNMENT_STATUS_OFFERED
	stale.GrantId, stale.GrantVersion = nil, nil
	wrongScope := proto.CloneOf(stale)
	wrongID := uuid.New()
	wrongScope.AssignmentId = wrongID.String()
	wrongScope.Scope.NeedId = uuid.NewString()
	duplicate := &kgo.Record{Topic: active.Topic, Key: active.Key, Value: active.Value}
	if err := client.ProduceSync(ctx, active, duplicate, assignmentRecord(t, stale), assignmentRecord(t, wrongScope)).FirstErr(); err != nil {
		t.Fatal(err)
	}
	waitForAssignments(t, ctx, f, in.AssignmentId, wrongID)
	var projected int
	if err := f.db.QueryRow(ctx, "SELECT count(*) FROM client_assignment_states WHERE assistance_id=$1", a.AssistanceId).Scan(&projected); err != nil || projected != 1 {
		t.Fatalf("projected %d assignments, want 1: %v", projected, err)
	}
	got := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodGet, "/client/assistances/"+id, "", "client", uuid.Nil, "", 200))
	if got.Assignment == nil || got.Assignment.AssignmentVersion != 2 || got.Assignment.Status != api.AssignmentStatusACTIVE || got.AssignmentProjectionUpdatedAt == nil {
		t.Fatalf("unexpected assignment projection: %+v", got)
	}
	callAssistance(t, f.handler, http.MethodPost, "/client/assistances/"+id+"/cancel", "", "client", uuid.New(), `"1"`, 200)
	closed := assistanceJSON[api.Assistance](t, callAssistance(t, f.handler, http.MethodGet, "/client/assistances/"+id, "", "client", uuid.Nil, "", 200))
	if closed.Assignment != nil || closed.AssignmentProjectionUpdatedAt != nil {
		t.Fatalf("closed assistance still exposes assignment: %+v", closed)
	}
}

func assertAssistancePublished(t *testing.T, ctx context.Context, client *kgo.Client, id, grant string) {
	t.Helper()
	var versions []int64
	for len(versions) < 2 && ctx.Err() == nil {
		fetches := client.PollRecords(ctx, 1)
		if err := fetches.Err(); err != nil {
			t.Fatal(err)
		}
		fetches.EachRecord(func(record *kgo.Record) {
			if string(record.Key) != id {
				return
			}
			var event pb.AssistanceEvent
			if err := proto.Unmarshal(record.Value, &event); err != nil {
				t.Fatal(err)
			}
			versions = append(versions, event.AggregateVersion)
			if event.AggregateVersion == 1 && event.GetAssistanceRequested() == nil {
				t.Fatalf("missing request: %v", &event)
			}
			if event.AggregateVersion == 2 && event.GetAssistanceGrantActivated().GetGrant().GetGrantId() != grant {
				t.Fatalf("missing grant: %v", &event)
			}
		})
	}
	if len(versions) != 2 || versions[0] != 1 || versions[1] != 2 {
		t.Fatalf("events published out of order: %v", versions)
	}
}

func assignmentRecord(t *testing.T, snapshot *pb.AssignmentPublicStatePublished) *kgo.Record {
	t.Helper()
	e := &pb.AssistanceEvent{
		EventId: uuid.NewString(), AggregateType: "ASSIGNMENT", AggregateId: snapshot.AssignmentId,
		AggregateVersion: snapshot.AssignmentVersion, OccurredAt: timestamppb.Now(), Producer: "agent-service",
		CorrelationId: snapshot.AssignmentId, SchemaVersion: 1, Payload: &pb.AssistanceEvent_AssignmentPublicStatePublished{AssignmentPublicStatePublished: snapshot},
	}
	data, err := proto.Marshal(e)
	if err != nil {
		t.Fatal(err)
	}
	return &kgo.Record{Topic: "agent.events", Key: []byte(e.AggregateId), Value: data}
}

func waitForAssignments(t *testing.T, ctx context.Context, f assistanceFixture, assignmentID, wrongID uuid.UUID) {
	t.Helper()
	ticker := time.NewTicker(25 * time.Millisecond)
	defer ticker.Stop()
	for ctx.Err() == nil {
		var count int
		if err := f.db.QueryRow(ctx, "SELECT count(*) FROM client_agent_processed_events WHERE assignment_id IN ($1, $2)", assignmentID, wrongID).Scan(&count); err != nil {
			t.Fatal(err)
		}
		if count == 3 {
			return
		}
		select {
		case <-ctx.Done():
		case <-ticker.C:
		}
	}
	t.Fatal("timed out waiting for Kafka assignment projection")
}
