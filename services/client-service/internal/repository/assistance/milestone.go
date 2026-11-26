package assistance

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
)

func PublishMilestone(ctx context.Context, tx transaction, a api.Assistance, g api.Grant, application uuid.UUID, stage string, resource, key uuid.UUID, confirmedBy *uuid.UUID) error {
	item := &pb.AssistanceMilestone{Stage: stage, ApplicationId: application.String(), ResourceId: resource.String(), AgentId: g.AgentId.String(), AssignmentId: g.AssignmentId.String(), GrantId: g.GrantId.String(), GrantVersion: g.GrantVersion, OccurredAt: timestamppb.Now()}
	if confirmedBy != nil {
		v := confirmedBy.String()
		item.ConfirmedBy = &v
	}
	tag, err := tx.Exec(ctx, `INSERT INTO assistance_milestones(id,assistance_id,application_id,stage,resource_id,snapshot) VALUES($1,$2,$3,$4,$5,$6) ON CONFLICT DO NOTHING`, uuid.New(), a.AssistanceId, application, stage, resource, item)
	if err != nil || tag.RowsAffected() == 0 {
		return err
	}
	return recordEvent(ctx, tx, a, key, &g)
}

func activeApplication(ctx context.Context, tx transaction, application uuid.UUID) (api.Assistance, api.Grant, error) {
	a, err := scan(tx.QueryRow(ctx, `SELECT `+mutationFields+` FROM client_assistances WHERE application_id=$1 AND closed_at IS NULL FOR UPDATE`, application))
	if err != nil {
		return a, api.Grant{}, err
	}
	var g api.Grant
	err = tx.QueryRow(ctx, `SELECT id,version,assignment_id,agent_id,activated_at FROM client_assistance_grants WHERE assistance_id=$1 AND revoked_at IS NULL AND application_id=$2 FOR UPDATE`, a.AssistanceId, application).Scan(&g.GrantId, &g.GrantVersion, &g.AssignmentId, &g.AgentId, &g.ActivatedAt)
	g.AssistanceId = a.AssistanceId
	g.OrgId = a.OrgId
	g.Scope = a.Scope
	g.AssistanceRequestId = a.AssistanceRequestId
	g.Status = api.GrantStatusACTIVE
	return a, g, err
}

func RecordApplicationMilestone(ctx context.Context, tx transaction, application uuid.UUID, stage string, resource uuid.UUID, confirmedBy *uuid.UUID) error {
	a, g, err := activeApplication(ctx, tx, application)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return PublishMilestone(ctx, tx, a, g, application, stage, resource, resource, confirmedBy)
}

// CurrentContext records association and confirmed contribution references. It
// intentionally makes no decision about eligibility, recipient or reward amount.
func CurrentContext(ctx context.Context, tx transaction, application uuid.UUID, confirmedChangeSet *uuid.UUID) (*commonpb.AssistanceContext, error) {
	a, g, err := activeApplication(ctx, tx, application)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	value := &commonpb.AssistanceContext{AssistanceId: a.AssistanceId.String(), AssignmentId: g.AssignmentId.String(), GrantId: g.GrantId.String(), GrantVersion: g.GrantVersion, AgentId: g.AgentId.String()}
	if confirmedChangeSet != nil {
		id := confirmedChangeSet.String()
		value.EventChangeSetId = &id
	}
	err = tx.QueryRow(ctx, `SELECT
 (SELECT id::text FROM assistance_recommendations WHERE assistance_id=$1 AND snapshot->>'status'='ACCEPTED' AND snapshot->>'application_id'=$2 ORDER BY created_at DESC,id DESC LIMIT 1),
 (SELECT id::text FROM assistance_change_sets WHERE assistance_id=$1 AND application_id=$2::uuid AND snapshot->>'status'='APPLIED' ORDER BY created_at DESC,id DESC LIMIT 1)`, a.AssistanceId, application.String()).Scan(&value.RecommendationId, &value.ChangeSetId)
	return value, err
}
