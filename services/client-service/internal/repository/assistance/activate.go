package assistance

import (
	"context"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func (r *Repository) Activate(ctx context.Context, id, key uuid.UUID, in api.ActivationCommand) (api.Grant, error) {
	cmd := model.AssistanceCommand{Key: key}
	run := func(tx pgx.Tx) (api.Grant, error) {
		a, err := lockActivation(ctx, tx, id, in)
		if err != nil {
			return api.Grant{}, err
		}
		var partner bool
		if err = tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE assistance_id=$1)`, id).Scan(&partner); err != nil {
			return api.Grant{}, err
		}
		if partner {
			return api.Grant{}, domain.ErrAssignmentConflict
		}
		g := api.Grant{GrantId: uuid.New(), GrantVersion: 1, AssistanceId: id, AssistanceRequestId: a.AssistanceRequestId, OrgId: a.OrgId, Scope: a.Scope, AgentId: in.AgentId, AssignmentId: in.AssignmentId, Status: api.GrantStatusACTIVE}
		err = tx.QueryRow(ctx, `INSERT INTO client_assistance_grants(id,assistance_id,assignment_id,agent_id,org_id,need_id,application_id)
       VALUES($1,$2,$3,$4,$5,$6,$7) ON CONFLICT DO NOTHING RETURNING activated_at`, g.GrantId, id, in.AssignmentId, in.AgentId, in.OrgId, in.Scope.NeedId, in.Scope.ApplicationId).Scan(&g.ActivatedAt)
		if errors.Is(err, pgx.ErrNoRows) {
			err = tx.QueryRow(ctx, `SELECT id,version,activated_at FROM client_assistance_grants WHERE assistance_id=$1 AND assignment_id=$2 AND agent_id=$3 AND org_id=$4 AND need_id=$5 AND application_id IS NOT DISTINCT FROM $6::uuid AND revoked_at IS NULL FOR UPDATE`, id, in.AssignmentId, in.AgentId, in.OrgId, in.Scope.NeedId, in.Scope.ApplicationId).Scan(&g.GrantId, &g.GrantVersion, &g.ActivatedAt)
			if errors.Is(err, pgx.ErrNoRows) {
				return g, domain.ErrAssignmentConflict
			}
			return g, err
		}
		if err != nil {
			return g, err
		}
		return g, recordEvent(ctx, tx, a, key, &g)
	}
	replay := func(ctx context.Context, tx pgx.Tx, g api.Grant) error {
		if _, err := lockActivation(ctx, tx, id, in); err != nil {
			return err
		}
		var active bool
		err := tx.QueryRow(ctx, `SELECT revoked_at IS NULL AND version=$2 FROM client_assistance_grants WHERE id=$1 FOR UPDATE`, g.GrantId, g.GrantVersion).Scan(&active)
		if errors.Is(err, pgx.ErrNoRows) || (err == nil && !active) {
			return domain.ErrAssignmentConflict
		}
		return err
	}
	return execute(ctx, r.db, cmd, "activate/"+id.String(), http.StatusOK, in, replay, run)
}

func lockActivation(ctx context.Context, tx pgx.Tx, id uuid.UUID, in api.ActivationCommand) (api.Assistance, error) {
	terminal := false
	if in.Scope.ApplicationId != nil {
		err := tx.QueryRow(ctx, `SELECT status IN ('DISBURSED','CLOSED','REJECTED') OR pending_action IS NOT DISTINCT FROM 'CANCEL_PENDING' FROM applications WHERE org_id=$1 AND id=$2 FOR SHARE`, in.OrgId, in.Scope.ApplicationId).Scan(&terminal)
		if errors.Is(err, pgx.ErrNoRows) {
			terminal = true
		} else if err != nil {
			return api.Assistance{}, err
		}
	}
	a, err := scan(tx.QueryRow(ctx, "SELECT "+mutationFields+" FROM client_assistances WHERE id=$1 AND org_id=$2 AND request_id=$3 FOR UPDATE", id, in.OrgId, in.AssistanceRequestId))
	if err != nil {
		return a, notFound(err)
	}
	if a.CloseReason != nil && *a.CloseReason == api.AssistanceCloseReasonDRAFTDELETED {
		return a, domain.ErrAssistanceDraftDeleted
	}
	if a.ClosedAt != nil {
		return a, domain.ErrAssistanceClosed
	}
	if a.Scope.NeedId != in.Scope.NeedId || (a.Scope.ApplicationId == nil) != (in.Scope.ApplicationId == nil) || (a.Scope.ApplicationId != nil && *a.Scope.ApplicationId != *in.Scope.ApplicationId) {
		return a, domain.ErrScopeChanged
	}
	if terminal {
		return a, domain.ErrAssistanceClosed
	}
	if a.RequestVersion != in.RequestVersion {
		return a, domain.ErrAssistanceVersion
	}
	return a, nil
}
