package clientassistance

import (
	"errors"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
)

func grantFixture(revoked, cancellation bool) *pb.AssistanceEvent {
	e := fixture()
	s := e.GetAssistanceRequested().GetAssistance()
	g := &pb.GrantSnapshot{
		GrantId: uuid.NewString(), GrantVersion: 1, AssistanceId: s.AssistanceId,
		AssistanceRequestId: s.AssistanceRequestId, AssignmentId: uuid.NewString(),
		AgentId: uuid.NewString(), OrgId: s.OrgId, Scope: proto.Clone(s.Scope).(*pb.Scope),
		Status: pb.GrantStatus_GRANT_STATUS_ACTIVE, ActivatedAt: timestamppb.New(s.CreatedAt.AsTime().Add(time.Second)),
	}
	e.AggregateVersion = 2
	if !revoked {
		e.Payload = &pb.AssistanceEvent_AssistanceGrantActivated{AssistanceGrantActivated: &pb.AssistanceGrantActivated{Assistance: s, Grant: g}}
		return e
	}
	g.Status, g.GrantVersion = pb.GrantStatus_GRANT_STATUS_REVOKED, 2
	s.Lifecycle = pb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED
	reason := pb.CloseReason_CLOSE_REASON_CLIENT_CANCELLED
	s.CloseReason, s.ClosedAt = &reason, timestamppb.New(s.CreatedAt.AsTime().Add(time.Minute))
	if cancellation {
		e.Payload = &pb.AssistanceEvent_AssistanceRequestCancelled{AssistanceRequestCancelled: &pb.AssistanceRequestCancelled{Assistance: s, RevokedGrant: g}}
	} else {
		e.Payload = &pb.AssistanceEvent_AssistanceGrantRevoked{AssistanceGrantRevoked: &pb.AssistanceGrantRevoked{Assistance: s, Grant: g, Reason: reason}}
	}
	return e
}

func TestConvertGrantSnapshots(t *testing.T) {
	for _, tc := range []struct {
		name                  string
		revoked, cancellation bool
	}{
		{"activated", false, false}, {"revoked", true, false}, {"cancelled with grant", true, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := grantFixture(tc.revoked, tc.cancellation)
			g, _ := routingGrant(e)
			input, err := convert(record(t, e))
			if err != nil || input.Grant == nil || input.Grant.ID.String() != g.GrantId || input.Grant.Version != g.GrantVersion {
				t.Fatalf("input=%+v err=%v", input, err)
			}
		})
	}
}

func TestConvertInvalidGrants(t *testing.T) {
	for _, tc := range []struct {
		name   string
		change func(*pb.AssistanceEvent, *pb.GrantSnapshot)
	}{
		{"missing grant", func(e *pb.AssistanceEvent, _ *pb.GrantSnapshot) { e.GetAssistanceGrantActivated().Grant = nil }},
		{"grant id", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.GrantId = uuid.Nil.String() }},
		{"assignment", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.AssignmentId = "bad" }},
		{"agent", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.AgentId = uuid.Nil.String() }},
		{"assistance", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.AssistanceId = uuid.NewString() }},
		{"request", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.AssistanceRequestId = uuid.NewString() }},
		{"org", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.OrgId = uuid.NewString() }},
		{"need", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.Scope.NeedId = uuid.NewString() }},
		{"scope missing", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.Scope = nil }},
		{"application mismatch", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { id := uuid.NewString(); g.Scope.ApplicationId = &id }},
		{"application empty", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { id := ""; g.Scope.ApplicationId = &id }},
		{"version", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.GrantVersion = 0 }},
		{"status", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.Status = pb.GrantStatus_GRANT_STATUS_REVOKED }},
		{"unknown status", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.Status = 99 }},
		{"activated at missing", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.ActivatedAt = nil }},
		{"activated before request", func(_ *pb.AssistanceEvent, g *pb.GrantSnapshot) { g.ActivatedAt = timestamppb.New(time.Unix(1, 0)) }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			e := grantFixture(false, false)
			g, _ := routingGrant(e)
			tc.change(e, g)
			if _, err := convert(record(t, e)); !errors.Is(err, domain.ErrInvalidEvent) {
				t.Fatalf("err=%v", err)
			}
		})
	}
	for _, cancelled := range []bool{true, false} {
		e := grantFixture(true, cancelled)
		g, _ := routingGrant(e)
		g.Status = pb.GrantStatus_GRANT_STATUS_ACTIVE
		if _, err := convert(record(t, e)); !errors.Is(err, domain.ErrInvalidEvent) {
			t.Fatalf("revoked status err=%v", err)
		}
	}
	e := grantFixture(true, false)
	e.GetAssistanceGrantRevoked().Reason = pb.CloseReason_CLOSE_REASON_DRAFT_DELETED
	if _, err := convert(record(t, e)); !errors.Is(err, domain.ErrInvalidEvent) {
		t.Fatalf("reason err=%v", err)
	}
}
