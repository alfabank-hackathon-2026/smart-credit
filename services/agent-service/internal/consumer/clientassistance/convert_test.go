package clientassistance

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

func fixture() *assistancepb.AssistanceEvent {
	id := uuid.NewString()

	return &assistancepb.AssistanceEvent{
		EventId: uuid.NewString(), Producer: "client-service", SchemaVersion: 1,
		AggregateType: "ASSISTANCE", AggregateId: id, AggregateVersion: 1, OccurredAt: timestamppb.Now(), CorrelationId: "correlation",
		Payload: &assistancepb.AssistanceEvent_AssistanceRequested{AssistanceRequested: &assistancepb.AssistanceRequested{
			Assistance: &assistancepb.AssistanceSnapshot{
				AssistanceId: id, AssistanceRequestId: uuid.NewString(), OrgId: uuid.NewString(),
				Scope: &assistancepb.Scope{NeedId: uuid.NewString()}, RequestVersion: 1, ConsentVersion: 1,
				Lifecycle: assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN, CreatedAt: timestamppb.Now(),
			},
		}},
	}
}

func record(t *testing.T, event *assistancepb.AssistanceEvent) *kgo.Record {
	t.Helper()
	value, err := proto.Marshal(event)
	if err != nil {
		t.Fatal(err)
	}

	return &kgo.Record{Topic: topic, Key: []byte(event.GetAggregateId()), Value: value}
}

func TestConvertRoutingSnapshot(t *testing.T) {
	event := fixture()
	input, err := convert(record(t, event))

	if err != nil || input.Snapshot.Scope.ApplicationID != nil || input.Snapshot.Scope.NeedID.String() != event.GetAssistanceRequested().GetAssistance().GetScope().GetNeedId() {
		t.Fatalf("input=%+v err=%v", input, err)
	}
	snapshot := event.GetAssistanceRequested().GetAssistance()
	applicationID := uuid.NewString()
	snapshot.Scope.ApplicationId = &applicationID
	input, err = convert(record(t, event))

	if err != nil || input.Snapshot.Scope.ApplicationID == nil || input.Snapshot.Scope.ApplicationID.String() != applicationID {
		t.Fatalf("draft input=%+v err=%v", input, err)
	}
	closedAt, reason := timestamppb.New(snapshot.CreatedAt.AsTime().Add(time.Minute)), assistancepb.CloseReason_CLOSE_REASON_DRAFT_DELETED
	snapshot.Lifecycle, snapshot.ClosedAt, snapshot.CloseReason = assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED, closedAt, &reason
	event.Payload = &assistancepb.AssistanceEvent_AssistanceRequestCancelled{AssistanceRequestCancelled: &assistancepb.AssistanceRequestCancelled{Assistance: snapshot}}
	input, err = convert(record(t, event))

	if err != nil || input.Snapshot.Lifecycle != "CLOSED" || *input.Snapshot.CloseReason != "DRAFT_DELETED" {
		t.Fatalf("cancellation input=%+v err=%v", input, err)
	}
}

func TestConvertRejectsInvalidEnvelopeAndSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name        string
		change      func(*assistancepb.AssistanceEvent)
		unsupported bool
	}{
		{"wrong producer", func(e *assistancepb.AssistanceEvent) { e.Producer = "bank-service" }, false},
		{"wrong aggregate type", func(e *assistancepb.AssistanceEvent) { e.AggregateType = "APPLICATION" }, false},
		{"zero event ID", func(e *assistancepb.AssistanceEvent) { e.EventId = uuid.Nil.String() }, false},
		{"scope missing", func(e *assistancepb.AssistanceEvent) { e.GetAssistanceRequested().Assistance.Scope = nil }, false},
		{"empty application ID", func(e *assistancepb.AssistanceEvent) {
			s := ""
			e.GetAssistanceRequested().Assistance.Scope.ApplicationId = &s
		}, false},
		{"scope mismatch", func(e *assistancepb.AssistanceEvent) {
			e.GetAssistanceRequested().Assistance.AssistanceId = uuid.NewString()
		}, false},
		{"request version missing", func(e *assistancepb.AssistanceEvent) { e.GetAssistanceRequested().Assistance.RequestVersion = 0 }, false},
		{"closed without cancellation", func(e *assistancepb.AssistanceEvent) {
			e.GetAssistanceRequested().Assistance.Lifecycle = assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED
		}, false},
		{"future schema", func(e *assistancepb.AssistanceEvent) { e.SchemaVersion = 2 }, true},
		{"missing grant snapshot", func(e *assistancepb.AssistanceEvent) {
			e.Payload = &assistancepb.AssistanceEvent_AssistanceGrantActivated{AssistanceGrantActivated: &assistancepb.AssistanceGrantActivated{}}
		}, false},
		{"unknown payload", func(e *assistancepb.AssistanceEvent) { e.Payload = nil }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			event := fixture()
			tc.change(event)
			_, err := convert(record(t, event))

			if err == nil || (tc.unsupported && !errors.Is(err, ErrUnsupportedEvent)) || (!tc.unsupported && !errors.Is(err, domain.ErrInvalidEvent)) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	r := record(t, fixture())
	r.Topic = "client.events"

	if _, err := convert(r); err == nil {
		t.Fatal("accepted forbidden topic")
	}
	r.Topic, r.Key = topic, []byte(uuid.NewString())

	if _, err := convert(r); err == nil {
		t.Fatal("accepted wrong Kafka key")
	}
	r.Value = []byte{0xff}

	if _, err := convert(r); err == nil {
		t.Fatal("accepted invalid protobuf")
	}
}

func TestTraceMetadataDoesNotChangePayloadIdentity(t *testing.T) {
	r := record(t, fixture())
	original, err := convert(r)
	if err != nil {
		t.Fatal(err)
	}
	const trace = "00-11111111111111111111111111111111-2222222222222222-01"
	r.Headers = []kgo.RecordHeader{{Key: "traceparent", Value: []byte(trace)}, {Key: "tracestate", Value: []byte("vendor=value")}}
	traced, err := convert(r)

	if err != nil || traced.Metadata.PayloadHash != original.Metadata.PayloadHash || traced.Metadata.Traceparent != trace || traced.Metadata.Tracestate != "vendor=value" {
		t.Fatalf("metadata=%+v err=%v", traced.Metadata, err)
	}
	r.Headers[0].Value = []byte("bad trace")
	traced, err = convert(r)

	if err != nil || traced.Metadata.Traceparent != "" || traced.Metadata.Tracestate != "" {
		t.Fatalf("bad telemetry must not block business: %+v %v", traced.Metadata, err)
	}
}
