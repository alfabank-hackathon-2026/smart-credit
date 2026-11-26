package agentevents

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/twmb/franz-go/pkg/kgo"
	"google.golang.org/protobuf/proto"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/consumer/stream"
)

const topic = "agent.events"

func New(db *pgxpool.Pool, brokers []string, group string) (*stream.Consumer, error) {
	return stream.New(brokers, group, topic, func(ctx context.Context, r *kgo.Record) (string, string, error) {
		event := new(pb.AssistanceEvent)
		if err := proto.Unmarshal(r.Value, event); err != nil {
			return "", "", err
		}
		err := project(ctx, db, event, r)
		return event.EventId, event.AggregateId, err
	})
}

func project(ctx context.Context, db *pgxpool.Pool, e *pb.AssistanceEvent, r *kgo.Record) error {
	s := e.GetAssignmentPublicStatePublished()
	eid, err := uuid.Parse(e.EventId)
	if err != nil || eid == uuid.Nil || e.SchemaVersion != 1 || e.Producer != "agent-service" || e.AggregateType != "ASSIGNMENT" || e.CorrelationId == "" ||
		r.Topic != topic || string(r.Key) != e.AggregateId || e.AggregateId != s.GetAssignmentId() || e.AggregateVersion != s.GetAssignmentVersion() || e.AggregateVersion < 1 || e.OccurredAt.CheckValid() != nil {
		return errors.New("invalid assignment event envelope")
	}
	a, err := assignment(s)
	if err != nil {
		return err
	}
	canonical, err := (proto.MarshalOptions{Deterministic: true}).Marshal(e)
	if err != nil {
		return err
	}
	digest := sha256.Sum256(canonical)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		tag, err := tx.Exec(ctx, `INSERT INTO client_agent_processed_events(event_id,assignment_id,version,payload_hash) VALUES($1,$2,$3,$4)
       ON CONFLICT DO NOTHING`, eid, a.AssignmentId, a.AssignmentVersion, digest[:])
		if err != nil {
			return err
		}
		if tag.RowsAffected() == 0 {
			var prior []byte
			err = tx.QueryRow(ctx, `SELECT payload_hash FROM client_agent_processed_events WHERE event_id=$1 AND assignment_id=$2 AND version=$3`, eid, a.AssignmentId, a.AssignmentVersion).Scan(&prior)
			if errors.Is(err, pgx.ErrNoRows) || (err == nil && !bytes.Equal(prior, digest[:])) {
				return errors.New("conflicting assignment event")
			}
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO client_assignment_states(assignment_id,assistance_id,version,offered_at,updated_at,snapshot)
       SELECT $1,id,$2,$3,$4,$5 FROM client_assistances WHERE id=$6 AND org_id=$7 AND request_id=$8 AND need_id=$9
          AND application_id IS NOT DISTINCT FROM $10::uuid AND request_version=$11 AND closed_at IS NULL
       ON CONFLICT(assignment_id) DO UPDATE SET version=excluded.version, updated_at=excluded.updated_at,snapshot=excluded.snapshot
       WHERE client_assignment_states.version<excluded.version AND client_assignment_states.assistance_id=excluded.assistance_id
         AND client_assignment_states.offered_at=excluded.offered_at`, a.AssignmentId, a.AssignmentVersion, a.OfferedAt, e.OccurredAt.AsTime(), a, a.AssistanceId, a.OrgId, a.AssistanceRequestId, a.Scope.NeedId, a.Scope.ApplicationId, a.RequestVersion)
		return err
	})
}

func assignment(s *pb.AssignmentPublicStatePublished) (api.Assignment, error) {
	var a api.Assignment
	invalid := errors.New("invalid assignment snapshot")
	if s == nil || s.Scope == nil || s.RequestVersion < 1 || s.OfferedAt.CheckValid() != nil || s.ExpiresAt.CheckValid() != nil {
		return a, invalid
	}
	ids := []struct {
		value string
		dest  *uuid.UUID
	}{
		{s.AssistanceId, &a.AssistanceId}, {s.AssistanceRequestId, &a.AssistanceRequestId}, {s.OrgId, &a.OrgId}, {s.AgentId, &a.AgentId}, {s.AssignmentId, &a.AssignmentId}, {s.Scope.NeedId, &a.Scope.NeedId},
	}
	for _, field := range ids {
		id, err := uuid.Parse(field.value)
		if err != nil || id == uuid.Nil {
			return a, invalid
		}
		*field.dest = id
	}
	for _, field := range []struct {
		value *string
		dest  **uuid.UUID
	}{{s.Scope.ApplicationId, &a.Scope.ApplicationId}, {s.GrantId, &a.GrantId}} {
		if field.value != nil {
			id, err := uuid.Parse(*field.value)
			if err != nil || id == uuid.Nil {
				return a, invalid
			}
			*field.dest = &id
		}
	}
	if _, ok := pb.AssignmentStatus_name[int32(s.Status)]; !ok || s.Status == 0 {
		return a, invalid
	}
	a.Status = api.AssignmentStatus(strings.TrimPrefix(s.Status.String(), "ASSIGNMENT_STATUS_"))
	a.GrantVersion = s.GrantVersion
	if (a.GrantId == nil) != (a.GrantVersion == nil) || (a.GrantVersion != nil && *a.GrantVersion < 1) || (a.Status == "ACTIVE" && a.GrantId == nil) || ((a.Status == "OFFERED" || a.Status == "PENDING_ACTIVATION") && a.GrantId != nil) {
		return a, invalid
	}
	if s.Reason != nil {
		if _, ok := pb.AssignmentReason_name[int32(*s.Reason)]; !ok || *s.Reason == 0 {
			return a, invalid
		}
		reason := api.AssignmentReason(strings.TrimPrefix(s.Reason.String(), "ASSIGNMENT_REASON_"))
		a.Reason = &reason
	}
	a.OfferedAt = s.OfferedAt.AsTime()
	a.ExpiresAt = s.ExpiresAt.AsTime()
	a.AssignmentVersion = s.AssignmentVersion
	a.RequestVersion = s.RequestVersion
	return a, nil
}
