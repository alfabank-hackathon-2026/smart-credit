package origination

import (
	"context"
	"errors"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/consumer/clientassistance"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
)

// Linked cases already have an explicit assignment. Standard client events also
// describe milestones and closure for them, but must never enter legacy dispatch.
type AssistanceReceiver struct {
	DB     *pgxpool.Pool
	Legacy clientassistance.Receiver
}

func (r AssistanceReceiver) Execute(ctx context.Context, e model.AssistanceEvent) (model.ReceiveOutcome, error) {
	if e.Snapshot.Scope.ApplicationID == nil {
		return r.Legacy.Execute(ctx, e)
	}
	if err := e.Snapshot.Validate(); err != nil {
		return "", err
	}
	if e.Grant != nil {
		if err := e.Grant.ValidateSnapshot(e.Snapshot); err != nil {
			return "", err
		}
	}
	var handled bool
	err := pgx.BeginFunc(ctx, r.DB, func(tx pgx.Tx) error {
		var id uuid.UUID
		var status partner.CaseStatus
		err := tx.QueryRow(ctx, `SELECT id,status FROM partner_cases WHERE link->>'assistance_id'=$1 AND link->>'application_id'=$2 AND link->>'org_id'=$3 FOR UPDATE`, e.Snapshot.ID.String(), e.Snapshot.Scope.ApplicationID.String(), e.Snapshot.OrgID.String()).Scan(&id, &status)
		if errors.Is(err, pgx.ErrNoRows) {
			if e.Grant != nil {
				var linking bool
				if err = tx.QueryRow(ctx, "SELECT EXISTS(SELECT 1 FROM partner_invitations WHERE assignment_id=$1 AND status='LINKING')", e.Grant.AssignmentID).Scan(&linking); err != nil {
					return err
				}
				if linking {
					return errors.New("waiting for confirmed partner application linkage")
				}
			}
			return nil
		}
		if err != nil {
			return err
		}
		handled = true
		if e.Snapshot.Lifecycle == domain.StatusClosed && status != partner.CaseStatusCLOSED {
			_, err = tx.Exec(ctx, "UPDATE partner_cases SET status='CLOSED',version=version+1,grant_id=NULL,updated_at=now() WHERE id=$1", id)
		}
		return err
	})
	if err != nil {
		return "", err
	}
	if handled {
		return model.OutcomeApplied, nil
	}
	return r.Legacy.Execute(ctx, e)
}
