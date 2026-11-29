package origination

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	gen "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/generated/origination"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/assistance"
)

func (s *Service) SetLinkedCaseAccess(w http.ResponseWriter, r *http.Request, id uuid.UUID, p gen.SetLinkedCaseAccessParams) {
	var in api.CaseAccessUpdate
	if readJSON(r, &in) != nil || !validCaseAccess(in) || p.IdempotencyKey == uuid.Nil {
		fail(w, r, invalid)
		return
	}
	ctx := r.Context()
	var out api.CaseAccessState
	err := pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		l, err := lockLink(ctx, tx, id, true)
		if err != nil {
			return err
		}
		if l.partner != in.PartnerId {
			return missing
		}
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		digest := sha256.Sum256(raw)
		var hash, body []byte
		err = tx.QueryRow(ctx, "SELECT request_hash,response_body FROM idempotency_keys WHERE actor_id=$1 AND route=$2 AND idempotency_key=$3", l.partner, r.URL.Path, p.IdempotencyKey).Scan(&hash, &body)
		if err == nil {
			if !bytes.Equal(hash, digest[:]) || in.AccessRevision != l.revision {
				return conflict
			}
			if err = json.Unmarshal(body, &out); err != nil {
				return err
			}
			if out.Active && (l.grant == nil || out.GrantId == nil || *out.GrantId != *l.grant) {
				return forbidden
			}
			return nil
		}
		if !errors.Is(err, pgx.ErrNoRows) {
			return err
		}
		if in.AccessRevision <= l.revision {
			return conflict
		}
		out = api.CaseAccessState{CaseId: id, AccessRevision: in.AccessRevision}
		if in.Action == api.REASSIGN && l.grant == nil {
			return forbidden
		}
		if _, err = tx.Exec(ctx, `UPDATE client_assistance_grants SET revoked_at=greatest(now(),activated_at),version=version+1 WHERE assistance_id=$1 AND revoked_at IS NULL`, l.help); err != nil {
			return err
		}
		if in.Action == api.REASSIGN {
			grant := uuid.New()
			_, err = tx.Exec(ctx, `INSERT INTO client_assistance_grants(id,assistance_id,assignment_id,agent_id,org_id,need_id,application_id)
               SELECT $1,id,$2,$3,org_id,need_id,application_id FROM client_assistances WHERE id=$4 AND closed_at IS NULL`, grant, *in.AssignmentId, *in.AssignedAgentId, l.help)
			if err != nil {
				return err
			}
			out.Active = true
			out.AssignmentId = in.AssignmentId
			out.AssignedAgentId = in.AssignedAgentId
			out.GrantId = &grant
		} else {
			_, err = tx.Exec(ctx, `UPDATE client_assistances SET closed_at=now(),close_reason='NEED_COMPLETED',request_version=request_version+1 WHERE id=$1 AND closed_at IS NULL`, l.help)
			if err != nil {
				return err
			}
		}
		var representation *uuid.UUID
		if err = tx.QueryRow(ctx, `SELECT representation_id FROM partner_applications WHERE application_id=$1`, l.app).Scan(&representation); err != nil {
			return err
		}
		documented := false
		if in.Action == api.REASSIGN && representation != nil {
			if err = lockRepresentation(ctx, tx, *representation, l.org, l.partner, l.caseID); err == nil {
				documented = true
			} else {
				var p problem
				if !errors.As(err, &p) {
					return err
				}
			}
		}
		if err = applyDelegationAccess(ctx, tx, l, in, id, documented); err != nil {
			return err
		}
		_, err = tx.Exec(ctx, `INSERT INTO idempotency_keys(actor_id,route,idempotency_key,request_hash,response_status,response_body,expires_at) VALUES($1,$2,$3,$4,200,$5,now()+interval '24 hours')`, l.partner, r.URL.Path, p.IdempotencyKey, digest[:], out)
		return err
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	result(w, out)
}

func validCaseAccess(in api.CaseAccessUpdate) bool {
	if in.PartnerId == uuid.Nil || in.AccessRevision <= 0 {
		return false
	}
	switch in.Action {
	case api.REASSIGN:
		return in.AssignmentId != nil && *in.AssignmentId != uuid.Nil && in.AssignedAgentId != nil && *in.AssignedAgentId != uuid.Nil
	case api.CLOSE:
		return in.AssignedAgentId == nil && in.AssignmentId == nil
	default:
		return false
	}
}

func applyDelegationAccess(ctx context.Context, tx pgx.Tx, l linked, in api.CaseAccessUpdate, id uuid.UUID, documented bool) error {
	var err error
	if documented {
		if _, err = tx.Exec(ctx, `UPDATE partner_applications SET access_revision=$2 WHERE case_id=$1`, id, in.AccessRevision); err != nil {
			return err
		}
		rows, err := tx.Query(ctx, `UPDATE partner_collection_tasks SET delegated_agent=$2,version=version+1
             WHERE application_id=$1 AND delegated_agent IS NOT NULL AND NOT answered RETURNING requirement_id`, l.app, *in.AssignedAgentId)
		if err != nil {
			return err
		}
		keys, err := pgx.CollectRows(rows, pgx.RowTo[string])
		if err != nil {
			return err
		}
		for _, key := range keys {
			t, err := readTask(ctx, tx, l.app, key)
			if err != nil {
				return err
			}
			if err = route(ctx, tx, l.app, t); err != nil {
				return err
			}
		}
	} else {
		if _, err = tx.Exec(ctx, `UPDATE partner_applications SET allowed_items='{}',access_revision=$2 WHERE case_id=$1`, id, in.AccessRevision); err != nil {
			return err
		}
		if err = assistance.WithdrawPartnerDelegations(ctx, tx, l.app); err != nil {
			return err
		}
	}

	return nil
}
