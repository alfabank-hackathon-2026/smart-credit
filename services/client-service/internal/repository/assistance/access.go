package assistance

import (
	"context"
	"fmt"

	"github.com/google/uuid"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/assistance"
)

func (r *Repository) ActiveGrant(ctx context.Context, assistanceID, agentID uuid.UUID, input api.AccessCheck) (api.AccessDecision, error) {
	var decision api.AccessDecision
	g := &decision.Grant
	err := r.db.QueryRow(ctx, `
		SELECT g.id, g.version, g.assistance_id, a.request_id, g.assignment_id, g.agent_id,
		       g.org_id, g.need_id, g.application_id, g.activated_at, statement_timestamp()
		FROM client_assistance_grants g
		JOIN client_assistances a ON a.id = g.assistance_id AND a.org_id = g.org_id
		    AND a.need_id = g.need_id AND a.application_id IS NOT DISTINCT FROM g.application_id
		WHERE g.assistance_id = $1 AND g.agent_id = $2 AND g.assignment_id = $3 AND g.id = $4
		  AND g.need_id = $5 AND g.application_id IS NOT DISTINCT FROM $6::uuid
		  AND a.closed_at IS NULL AND g.revoked_at IS NULL
		  AND (g.application_id IS NULL OR EXISTS (
		      SELECT 1 FROM applications p WHERE p.id = g.application_id AND p.org_id = g.org_id
		        AND p.status NOT IN ('CLOSED', 'REJECTED', 'DISBURSED')
		        AND p.pending_action IS DISTINCT FROM 'CANCEL_PENDING'
		  ))`, assistanceID, agentID, input.AssignmentId, input.GrantId, input.Scope.NeedId, input.Scope.ApplicationId).
		Scan(&g.GrantId, &g.GrantVersion, &g.AssistanceId, &g.AssistanceRequestId, &g.AssignmentId, &g.AgentId,
			&g.OrgId, &g.Scope.NeedId, &g.Scope.ApplicationId, &g.ActivatedAt, &decision.CheckedAt)
	if err != nil {
		return api.AccessDecision{}, notFound(fmt.Errorf("read active assistance grant: %w", err))
	}
	g.Status = api.GrantStatusACTIVE
	g.ActivatedAt = g.ActivatedAt.UTC()
	decision.CheckedAt = decision.CheckedAt.UTC()
	return decision, nil
}
