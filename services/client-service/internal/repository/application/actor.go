package application

import (
	"context"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
)

// The authenticated command actor never replaces the bank-verified borrower.
// Authorization is checked again here before the normal command outbox commits.
func commandIdentity(ctx context.Context, tx Tx, app, user uuid.UUID, role string) (*eventspb.CommandActor, uuid.UUID, error) {
	if role != actorAgent {
		return nil, user, nil
	}
	out := &eventspb.CommandActor{UserId: user.String(), Role: actorAgent}
	var represented uuid.UUID
	err := tx.QueryRow(ctx, `SELECT r.id::text,g.assignment_id::text,g.id::text,r.partner_id::text,r.representative_user_id
 FROM client_assistances a JOIN client_assistance_grants g ON g.assistance_id=a.id
 JOIN agent_representations r ON r.id=COALESCE(a.representation_id,(SELECT p.representation_id FROM partner_applications p WHERE p.application_id=a.application_id))
 JOIN borrower_mandates m ON m.org_id=r.org_id AND m.user_id=r.representative_user_id
 WHERE a.application_id=$1 AND g.agent_id=$2 AND a.closed_at IS NULL AND g.revoked_at IS NULL
 AND r.org_id=a.org_id AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() AND m.revoked_at IS NULL
 FOR SHARE OF a,g,r,m`, app, user).Scan(&out.RepresentationId, &out.AssignmentId, &out.GrantId, &out.PartnerId, &represented)
	if err == pgx.ErrNoRows {
		return nil, uuid.Nil, domain.ErrAssistanceNotFound
	}
	return out, represented, err
}
