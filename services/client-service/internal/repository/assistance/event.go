package assistance

import (
	"context"

	"github.com/google/uuid"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
)

func recordEvent(ctx context.Context, tx transaction, a api.Assistance, correlation uuid.UUID, grant *api.Grant) error {
	scope := &pb.Scope{NeedId: a.Scope.NeedId.String()}
	if a.Scope.ApplicationId != nil {
		id := a.Scope.ApplicationId.String()
		scope.ApplicationId = &id
	}
	snapshot := &pb.AssistanceSnapshot{
		AssistanceId: a.AssistanceId.String(), AssistanceRequestId: a.AssistanceRequestId.String(),
		OrgId: a.OrgId.String(), Scope: scope,
		RequestVersion: a.RequestVersion, ConsentVersion: a.ConsentVersion,
		CreatedAt: timestamppb.New(a.CreatedAt), Lifecycle: pb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN,
	}
	id := uuid.New()
	event := &pb.AssistanceEvent{
		EventId: id.String(), AggregateType: "ASSISTANCE",
		AggregateId: a.AssistanceId.String(), AggregateVersion: a.RequestVersion,
		OccurredAt: snapshot.CreatedAt, CorrelationId: correlation.String(),
		Producer: "client-service", SchemaVersion: 1,
	}
	eventType := "AssistanceRequested"
	event.Payload = &pb.AssistanceEvent_AssistanceRequested{AssistanceRequested: &pb.AssistanceRequested{Assistance: snapshot}}
	if a.ClosedAt != nil {
		snapshot.Lifecycle = pb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED
		reason := pb.CloseReason_CLOSE_REASON_CLIENT_CANCELLED
		if *a.CloseReason == api.AssistanceCloseReasonDRAFTDELETED {
			reason = pb.CloseReason_CLOSE_REASON_DRAFT_DELETED
		}
		snapshot.CloseReason = &reason
		snapshot.ClosedAt = timestamppb.New(*a.ClosedAt)
		event.OccurredAt = snapshot.ClosedAt
		eventType = "AssistanceRequestCancelled"
		event.Payload = &pb.AssistanceEvent_AssistanceRequestCancelled{AssistanceRequestCancelled: &pb.AssistanceRequestCancelled{Assistance: snapshot}}
	}
	if grant != nil {
		g := &pb.GrantSnapshot{
			GrantId: grant.GrantId.String(), GrantVersion: grant.GrantVersion, AssistanceId: snapshot.AssistanceId,
			AssistanceRequestId: snapshot.AssistanceRequestId, AssignmentId: grant.AssignmentId.String(), AgentId: grant.AgentId.String(),
			OrgId: snapshot.OrgId, Scope: scope, Status: pb.GrantStatus_GRANT_STATUS_ACTIVE, ActivatedAt: timestamppb.New(grant.ActivatedAt),
		}
		if a.ClosedAt == nil {
			event.OccurredAt = g.ActivatedAt
			eventType = "AssistanceGrantActivated"
			event.Payload = &pb.AssistanceEvent_AssistanceGrantActivated{AssistanceGrantActivated: &pb.AssistanceGrantActivated{Assistance: snapshot, Grant: g}}
		} else {
			g.Status = pb.GrantStatus_GRANT_STATUS_REVOKED
			event.GetAssistanceRequestCancelled().RevokedGrant = g
			if err := saveEvent(ctx, tx, event, eventType); err != nil {
				return err
			}
			event.EventId = uuid.NewString()
			eventType = "AssistanceGrantRevoked"
			event.Payload = &pb.AssistanceEvent_AssistanceGrantRevoked{AssistanceGrantRevoked: &pb.AssistanceGrantRevoked{Assistance: snapshot, Grant: g, Reason: *snapshot.CloseReason}}
		}
	}
	return saveEvent(ctx, tx, event, eventType)
}

func saveEvent(ctx context.Context, tx transaction, event *pb.AssistanceEvent, eventType string) error {
	err := tx.QueryRow(ctx, "UPDATE client_assistances SET event_version=event_version+1 WHERE id=$1 RETURNING event_version", event.AggregateId).Scan(&event.AggregateVersion)
	if err != nil {
		return err
	}
	data, err := proto.Marshal(event)
	if err != nil {
		return err
	}
	parent, state := telemetry.TraceHeaders(ctx)
	headers := map[string]string{}
	if parent != "" {
		headers["traceparent"] = parent
	}
	if state != "" {
		headers["tracestate"] = state
	}
	_, err = tx.Exec(ctx, `INSERT INTO assistance_outbox(event_id,aggregate_type,aggregate_id,aggregate_version,event_type,payload,headers)
        VALUES ($1,'ASSISTANCE',$2,$3,$4,$5,$6)`, event.EventId, event.AggregateId, event.AggregateVersion, eventType, data, headers)
	return err
}
