package outboxrepository

import (
	"context"
	"encoding/json"
	"fmt"
	"time"

	sq "github.com/Masterminds/squirrel"
	"github.com/google/uuid"
	"go.opentelemetry.io/otel/propagation"
	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

type Repository struct{ db transaction.Queryer }

func New(db transaction.Queryer) *Repository { return &Repository{db: db} }

func (r *Repository) AssignmentClosed(ctx context.Context, a domain.Assignment, occurredAt time.Time, source model.EventMetadata) error {
	reason := assistancepb.AssignmentReason_ASSIGNMENT_REASON_REQUEST_CLOSED
	switch a.Reason {
	case "CLIENT_CANCELLED":
		reason = assistancepb.AssignmentReason_ASSIGNMENT_REASON_CLIENT_CANCELLED
	case "DRAFT_DELETED":
		reason = assistancepb.AssignmentReason_ASSIGNMENT_REASON_DRAFT_DELETED
	case "APPLICATION_TERMINAL":
		reason = assistancepb.AssignmentReason_ASSIGNMENT_REASON_APPLICATION_TERMINAL
	}
	return r.saveAssignment(ctx, a, occurredAt, source, assignmentSnapshot(a, assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_CLOSED, &reason))
}

func (r *Repository) AssignmentOffered(ctx context.Context, a domain.Assignment) error {
	return r.saveAssignment(ctx, a, a.OfferedAt, model.EventMetadata{CorrelationID: a.ID.String()},
		assignmentSnapshot(a, assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_OFFERED, nil))
}

func (r *Repository) AssignmentResponded(ctx context.Context, a domain.Assignment, occurredAt time.Time, source model.EventMetadata) error {
	status := assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_PENDING_ACTIVATION
	var reason *assistancepb.AssignmentReason
	if a.Status == domain.StatusDeclined {
		status = assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_DECLINED
		value := assistancepb.AssignmentReason_ASSIGNMENT_REASON_AGENT_DECLINED
		reason = &value
	}
	if source.CorrelationID == "" {
		source.CorrelationID = a.ID.String()
	}

	return r.saveAssignment(ctx, a, occurredAt, source, assignmentSnapshot(a, status, reason))
}

func (r *Repository) AssignmentExpired(ctx context.Context, a domain.Assignment, occurredAt time.Time) error {
	reason := assistancepb.AssignmentReason_ASSIGNMENT_REASON_OFFER_TIMEOUT
	headers := propagation.MapCarrier{}
	propagation.TraceContext{}.Inject(ctx, headers)
	metadata := model.EventMetadata{
		CorrelationID: a.ID.String(), Traceparent: headers.Get("traceparent"), Tracestate: headers.Get("tracestate"),
	}

	return r.saveAssignment(ctx, a, occurredAt, metadata,
		assignmentSnapshot(a, assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_EXPIRED, &reason))
}

func (r *Repository) AssignmentActivationFinished(ctx context.Context, a domain.Assignment, occurredAt time.Time, source model.EventMetadata) error {
	status := assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_ACTIVE
	var reason *assistancepb.AssignmentReason
	if a.Status == domain.StatusActivationRejected {
		status = assistancepb.AssignmentStatus_ASSIGNMENT_STATUS_ACTIVATION_REJECTED
		value := assistancepb.AssignmentReason_ASSIGNMENT_REASON_REQUEST_CLOSED
		switch a.Reason {
		case domain.ReasonScopeChanged:
			value = assistancepb.AssignmentReason_ASSIGNMENT_REASON_SCOPE_CHANGED
		case "DRAFT_DELETED":
			value = assistancepb.AssignmentReason_ASSIGNMENT_REASON_DRAFT_DELETED
		}
		reason = &value
	}
	return r.saveAssignment(ctx, a, occurredAt, source, assignmentSnapshot(a, status, reason))
}

func assignmentSnapshot(a domain.Assignment, status assistancepb.AssignmentStatus, reason *assistancepb.AssignmentReason) *assistancepb.AssignmentPublicStatePublished {
	snapshot := &assistancepb.AssignmentPublicStatePublished{
		AssignmentId: a.ID.String(), AssignmentVersion: a.Version, AssistanceId: a.AssistanceID.String(),
		AssistanceRequestId: a.RequestID.String(), RequestVersion: a.RequestVersion, OrgId: a.OrgID.String(),
		Scope: &assistancepb.Scope{NeedId: a.Scope.NeedID.String()}, AgentId: a.AgentID.String(),
		Status: status, Reason: reason,
		OfferedAt: timestamppb.New(a.OfferedAt), ExpiresAt: timestamppb.New(a.ExpiresAt), GrantVersion: a.GrantVersion,
	}

	if a.Scope.ApplicationID != nil {
		value := a.Scope.ApplicationID.String()
		snapshot.Scope.ApplicationId = &value
	}

	if a.GrantID != nil {
		value := a.GrantID.String()
		snapshot.GrantId = &value
	}
	return snapshot
}

func (r *Repository) saveAssignment(ctx context.Context, a domain.Assignment, occurredAt time.Time, source model.EventMetadata, snapshot *assistancepb.AssignmentPublicStatePublished) error {
	eventID := uuid.New()
	event := &assistancepb.AssistanceEvent{
		EventId: eventID.String(), AggregateType: "ASSIGNMENT", AggregateId: a.ID.String(), AggregateVersion: a.Version,
		OccurredAt: timestamppb.New(occurredAt), CorrelationId: source.CorrelationID, Producer: "agent-service", SchemaVersion: 1,
		Payload: &assistancepb.AssistanceEvent_AssignmentPublicStatePublished{AssignmentPublicStatePublished: snapshot},
	}
	payload, err := proto.Marshal(event)
	if err != nil {
		return fmt.Errorf("encode assignment event: %w", err)
	}
	headers := map[string]string{}

	if source.Traceparent != "" {
		headers["traceparent"] = source.Traceparent

		if source.Tracestate != "" {
			headers["tracestate"] = source.Tracestate
		}
	}
	headerJSON, err := json.Marshal(headers)
	if err != nil {
		return fmt.Errorf("encode event headers: %w", err)
	}
	query, args, err := sq.Insert("outbox").
		Columns("event_id", "aggregate_id", "aggregate_version", "event_type", "payload", "headers", "created_at").
		Values(eventID, a.ID, a.Version, "AssignmentPublicStatePublished", payload, headerJSON, occurredAt).
		PlaceholderFormat(sq.Dollar).
		ToSql()
	if err != nil {
		return fmt.Errorf("build assignment outbox insert: %w", err)
	}

	q := transaction.QueryerFromContext(ctx, r.db)
	_, err = q.Exec(ctx, query, args...)
	if err != nil {
		return fmt.Errorf("write assignment outbox: %w", err)
	}

	return nil
}
