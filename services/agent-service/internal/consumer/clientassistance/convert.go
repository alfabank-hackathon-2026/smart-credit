package clientassistance

import (
	"crypto/sha256"
	"errors"
	"fmt"
	"regexp"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	assistancepb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

var (
	ErrUnsupportedEvent = errors.New("unsupported assistance event payload or schema version")
	traceparentPattern  = regexp.MustCompile(`^00-[0-9a-f]{32}-[0-9a-f]{16}-[0-9a-f]{2}$`)
)

func convert(record *kgo.Record) (model.AssistanceEvent, error) {
	var input model.AssistanceEvent

	if record == nil || record.Topic != topic || len(record.Value) > 1024*1024 {
		return input, domain.ErrInvalidEvent
	}
	event := new(assistancepb.AssistanceEvent)

	if err := proto.Unmarshal(record.Value, event); err != nil {
		return input, fmt.Errorf("decode assistance event: %w", err)
	}

	if event.GetSchemaVersion() != 1 {
		return input, ErrUnsupportedEvent
	}

	if event.GetProducer() != "client-service" || event.GetAggregateType() != "ASSISTANCE" ||
		string(record.Key) != event.GetAggregateId() || event.GetAggregateVersion() <= 0 ||
		event.GetOccurredAt() == nil || event.GetOccurredAt().CheckValid() != nil || strings.TrimSpace(event.GetCorrelationId()) == "" {
		return input, domain.ErrInvalidEvent
	}
	snapshot, err := routingSnapshot(event)
	if err != nil {
		return input, err
	}

	input, err = convertSnapshot(record, event, snapshot)
	if err != nil {
		return input, err
	}
	grant, required := routingGrant(event)
	if grant != nil || required {
		input.Grant, err = convertGrant(grant, input.Snapshot)
	}
	return input, err
}

func routingSnapshot(event *assistancepb.AssistanceEvent) (*assistancepb.AssistanceSnapshot, error) {
	var snapshot *assistancepb.AssistanceSnapshot
	switch payload := event.GetPayload().(type) {
	case *assistancepb.AssistanceEvent_AssistanceRequested:
		snapshot = payload.AssistanceRequested.GetAssistance()

		if snapshot.GetLifecycle() != assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN {
			return nil, domain.ErrInvalidEvent
		}
	case *assistancepb.AssistanceEvent_AssistanceRequestCancelled:
		snapshot = payload.AssistanceRequestCancelled.GetAssistance()

		if snapshot.GetLifecycle() != assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED {
			return nil, domain.ErrInvalidEvent
		}
	case *assistancepb.AssistanceEvent_AssistanceGrantActivated:
		snapshot = payload.AssistanceGrantActivated.GetAssistance()
		if snapshot.GetLifecycle() != assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN {
			return nil, domain.ErrInvalidEvent
		}
	case *assistancepb.AssistanceEvent_AssistanceGrantRevoked:
		snapshot = payload.AssistanceGrantRevoked.GetAssistance()
		if snapshot.GetLifecycle() != assistancepb.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_CLOSED ||
			payload.AssistanceGrantRevoked.GetReason() != snapshot.GetCloseReason() {
			return nil, domain.ErrInvalidEvent
		}
	default:
		return nil, ErrUnsupportedEvent
	}

	return snapshot, nil
}

func convertSnapshot(record *kgo.Record, event *assistancepb.AssistanceEvent, snapshot *assistancepb.AssistanceSnapshot) (model.AssistanceEvent, error) {
	var input model.AssistanceEvent
	idFields := []struct {
		value  string
		target *uuid.UUID
	}{
		{event.GetEventId(), &input.Metadata.ID},
		{snapshot.GetAssistanceId(), &input.Snapshot.ID},
		{snapshot.GetAssistanceRequestId(), &input.Snapshot.RequestID},
		{snapshot.GetOrgId(), &input.Snapshot.OrgID},
		{snapshot.GetScope().GetNeedId(), &input.Snapshot.Scope.NeedID},
	}
	for _, field := range idFields {
		id, err := uuid.Parse(field.value)

		if err != nil || id == uuid.Nil {
			return input, domain.ErrInvalidEvent
		}
		*field.target = id
	}
	aggregateID, err := uuid.Parse(event.GetAggregateId())

	if err != nil || aggregateID != input.Snapshot.ID {
		return input, domain.ErrInvalidEvent
	}

	if snapshot.GetScope().ApplicationId != nil {
		id, err := uuid.Parse(snapshot.GetScope().GetApplicationId())

		if err != nil || id == uuid.Nil {
			return input, domain.ErrInvalidEvent
		}
		input.Snapshot.Scope.ApplicationID = &id
	}

	if snapshot.GetCreatedAt() == nil || snapshot.GetCreatedAt().CheckValid() != nil {
		return input, domain.ErrInvalidEvent
	}
	input.Snapshot.CreatedAt = snapshot.GetCreatedAt().AsTime().UTC().Truncate(time.Microsecond)
	for _, v := range snapshot.GetMilestones() {
		ids := []uuid.UUID{}
		for _, raw := range []string{v.GetApplicationId(), v.GetResourceId(), v.GetAgentId(), v.GetAssignmentId(), v.GetGrantId()} {
			id, err := uuid.Parse(raw)
			if err != nil || id == uuid.Nil {
				return input, domain.ErrInvalidEvent
			}
			ids = append(ids, id)
		}
		if v.GetOccurredAt() == nil || v.GetOccurredAt().CheckValid() != nil {
			return input, domain.ErrInvalidEvent
		}
		m := domain.AssistanceMilestone{Stage: v.GetStage(), ApplicationID: ids[0], ResourceID: ids[1], AgentID: ids[2], AssignmentID: ids[3], GrantID: ids[4], GrantVersion: v.GetGrantVersion(), OccurredAt: v.GetOccurredAt().AsTime().UTC()}
		if v.ConfirmedBy != nil {
			id, err := uuid.Parse(v.GetConfirmedBy())
			if err != nil {
				return input, domain.ErrInvalidEvent
			}
			m.ConfirmedBy = &id
		}
		input.Snapshot.Milestones = append(input.Snapshot.Milestones, m)
	}
	input.Snapshot.ClientEventVersion = event.GetAggregateVersion()
	input.Snapshot.RequestVersion = snapshot.GetRequestVersion()
	input.Snapshot.ConsentVersion = snapshot.GetConsentVersion()
	input.Snapshot.Lifecycle = strings.TrimPrefix(snapshot.GetLifecycle().String(), "ASSISTANCE_LIFECYCLE_")

	if snapshot.ClosedAt != nil {
		if snapshot.ClosedAt.CheckValid() != nil {
			return input, domain.ErrInvalidEvent
		}
		value := snapshot.ClosedAt.AsTime().UTC().Truncate(time.Microsecond)
		input.Snapshot.ClosedAt = &value
	}

	if snapshot.CloseReason != nil {
		value := strings.TrimPrefix(snapshot.GetCloseReason().String(), "CLOSE_REASON_")
		input.Snapshot.CloseReason = &value
	}

	if err := input.Snapshot.Validate(); err != nil {
		return input, err
	}
	input.Metadata.CorrelationID = event.GetCorrelationId()
	canonical, err := (proto.MarshalOptions{Deterministic: true}).Marshal(event)
	if err != nil {
		return input, fmt.Errorf("hash assistance event: %w", err)
	}
	input.Metadata.PayloadHash = sha256.Sum256(canonical)
	input.Metadata.Traceparent, input.Metadata.Tracestate = traceHeaders(record.Headers)

	return input, nil
}

func traceHeaders(headers []kgo.RecordHeader) (string, string) {
	var traceparent, tracestate string
	for _, header := range headers {
		value := string(header.Value)
		switch header.Key {
		case "traceparent":
			if traceparentPattern.MatchString(value) && value[3:35] != strings.Repeat("0", 32) && value[36:52] != strings.Repeat("0", 16) {
				traceparent = value
			}
		case "tracestate":
			if len(value) <= 512 && !strings.ContainsAny(value, "\x00\r\n") {
				tracestate = value
			}
		}
	}

	if traceparent == "" {
		tracestate = ""
	}

	return traceparent, tracestate
}

func routingGrant(event *assistancepb.AssistanceEvent) (*assistancepb.GrantSnapshot, bool) {
	switch payload := event.GetPayload().(type) {
	case *assistancepb.AssistanceEvent_AssistanceGrantActivated:
		return payload.AssistanceGrantActivated.GetGrant(), true
	case *assistancepb.AssistanceEvent_AssistanceGrantRevoked:
		return payload.AssistanceGrantRevoked.GetGrant(), true
	case *assistancepb.AssistanceEvent_AssistanceRequestCancelled:
		return payload.AssistanceRequestCancelled.GetRevokedGrant(), false
	default:
		return nil, false
	}
}

func convertGrant(snapshot *assistancepb.GrantSnapshot, request domain.Assistance) (*domain.Grant, error) {
	grant := new(domain.Grant)
	fields := []struct {
		value  string
		target *uuid.UUID
	}{
		{snapshot.GetGrantId(), &grant.ID},
		{snapshot.GetAssistanceId(), &grant.AssistanceID},
		{snapshot.GetAssistanceRequestId(), &grant.RequestID},
		{snapshot.GetAssignmentId(), &grant.AssignmentID},
		{snapshot.GetAgentId(), &grant.AgentID},
		{snapshot.GetOrgId(), &grant.OrgID},
		{snapshot.GetScope().GetNeedId(), &grant.Scope.NeedID},
	}
	for _, field := range fields {
		id, err := uuid.Parse(field.value)
		if err != nil || id == uuid.Nil {
			return nil, domain.ErrInvalidEvent
		}
		*field.target = id
	}
	if snapshot.GetScope().ApplicationId != nil {
		id, err := uuid.Parse(snapshot.GetScope().GetApplicationId())
		if err != nil || id == uuid.Nil {
			return nil, domain.ErrInvalidEvent
		}
		grant.Scope.ApplicationID = &id
	}
	if snapshot.GetActivatedAt() == nil || snapshot.GetActivatedAt().CheckValid() != nil {
		return nil, domain.ErrInvalidEvent
	}
	grant.ActivatedAt = snapshot.GetActivatedAt().AsTime().UTC().Truncate(time.Microsecond)
	grant.Version = snapshot.GetGrantVersion()
	grant.Status = strings.TrimPrefix(snapshot.GetStatus().String(), "GRANT_STATUS_")
	if err := grant.ValidateSnapshot(request); err != nil {
		return nil, err
	}
	return grant, nil
}
