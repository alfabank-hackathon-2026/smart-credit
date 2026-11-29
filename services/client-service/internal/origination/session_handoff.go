package origination

import (
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"net/http"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
)

const sessionHandoffResolve = "/internal/client/session-handoffs/resolve"

// The link identifies a representative bound by the bank to this exact case.
// It cannot choose another user merely because that user shares an organization.
type sessionHandoffIdentity struct {
	UserID        uuid.UUID `json:"user_id"`
	OrgID         uuid.UUID `json:"org_id"`
	ApplicationID uuid.UUID `json:"application_id"`
}

func (s *Service) clientSessionLink(ctx context.Context, tx pgx.Tx, l linked, agent uuid.UUID) (string, error) {
	if s.signer == nil {
		return "", unavailable
	}
	if l.grant == nil {
		return "", forbidden
	}
	var representative, representation uuid.UUID
	err := tx.QueryRow(ctx, `SELECT r.representative_user_id,r.id
      FROM client_assistances a LEFT JOIN partner_applications p ON p.assistance_id=a.id
      JOIN agent_representations r ON r.id=COALESCE(p.representation_id,a.representation_id)
      JOIN borrower_mandates m ON m.org_id=r.org_id AND m.user_id=r.representative_user_id
      JOIN companies c ON c.org_id=m.org_id AND c.inn=m.verified_inn
      WHERE a.id=$1 AND a.application_id=$2 AND a.org_id=$3 AND r.org_id=$3
      AND r.partner_id=$4 AND (r.case_id IS NULL OR r.case_id=$5)
      AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() AND m.revoked_at IS NULL
      FOR SHARE OF r,m`, l.help, l.app, l.org, l.partner, l.caseID).Scan(&representative, &representation)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", forbidden
	}
	if err != nil {
		return "", err
	}
	var id, user, authority, issuer, sourceGrant uuid.UUID
	var expires time.Time
	var revoked *time.Time
	var storedHash []byte
	err = tx.QueryRow(ctx, `SELECT id,user_id,representation_id,issued_by,grant_id,expires_at,revoked_at,token_hash
      FROM client_session_links WHERE application_id=$1 FOR UPDATE`, l.app).
		Scan(&id, &user, &authority, &issuer, &sourceGrant, &expires, &revoked, &storedHash)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return "", err
	}
	if err == nil && revoked == nil && expires.After(time.Now()) && user == representative && authority == representation && issuer == agent && sourceGrant == *l.grant {
		token, err := s.signer.InvitationToken("client-session-handoff:" + id.String())
		if err != nil {
			return "", err
		}
		digest := sha256.Sum256([]byte(token))
		if subtle.ConstantTimeCompare(storedHash, digest[:]) == 1 {
			return "/client-access#" + token, nil
		}
	}
	id = uuid.New()
	token, err := s.signer.InvitationToken("client-session-handoff:" + id.String())
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256([]byte(token))
	_, err = tx.Exec(ctx, `INSERT INTO client_session_links(id,application_id,org_id,user_id,representation_id,issued_by,grant_id,token_hash,assistance_id,partner_id,case_id,created_at,expires_at)
       VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11,statement_timestamp(),statement_timestamp()+interval '24 hours')
       ON CONFLICT(application_id) DO UPDATE SET id=EXCLUDED.id,org_id=EXCLUDED.org_id,user_id=EXCLUDED.user_id,
       representation_id=EXCLUDED.representation_id,issued_by=EXCLUDED.issued_by,grant_id=EXCLUDED.grant_id,token_hash=EXCLUDED.token_hash,
       assistance_id=EXCLUDED.assistance_id,partner_id=EXCLUDED.partner_id,case_id=EXCLUDED.case_id,
       created_at=EXCLUDED.created_at,expires_at=EXCLUDED.expires_at,revoked_at=NULL`,
		id, l.app, l.org, representative, representation, agent, *l.grant, digest[:], l.help, l.partner, l.caseID)
	if err != nil {
		return "", err
	}
	return "/client-access#" + token, nil
}

func handoffTokenHash(token string) ([32]byte, bool) {
	raw, err := base64.RawURLEncoding.Strict().DecodeString(token)
	if err != nil || len(token) != 43 || len(raw) != 32 {
		return [32]byte{}, false
	}
	return sha256.Sum256([]byte(token)), true
}

// This internal endpoint is called only by auth. The opaque bearer secret is the
// credential; no agent-supplied user, organization or application ID is accepted.
func (s *Service) resolveSessionHandoffHTTP(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Cache-Control", "no-store")
	if r.Method != http.MethodPost {
		w.Header().Set("Allow", http.MethodPost)
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	var in struct {
		Token string `json:"token"`
	}
	unauthorized := problem{http.StatusUnauthorized, "INVALID_CLIENT_LINK"}
	if readJSON(r, &in) != nil {
		fail(w, r, unauthorized)
		return
	}
	digest, valid := handoffTokenHash(in.Token)
	if !valid {
		fail(w, r, unauthorized)
		return
	}
	var out sessionHandoffIdentity
	err := s.db.QueryRow(r.Context(), `SELECT h.user_id,h.org_id,h.application_id
      FROM client_session_links h JOIN applications app ON app.id=h.application_id AND app.org_id=h.org_id
      JOIN client_assistance_grants g ON g.id=h.grant_id AND g.application_id=h.application_id AND g.org_id=h.org_id
        AND g.agent_id=h.issued_by AND g.revoked_at IS NULL AND g.assistance_id=h.assistance_id
      JOIN agent_representations rep ON rep.id=h.representation_id AND rep.org_id=h.org_id AND rep.representative_user_id=h.user_id
      JOIN borrower_mandates m ON m.org_id=h.org_id AND m.user_id=h.user_id
      JOIN companies c ON c.org_id=h.org_id AND c.inn=m.verified_inn
      WHERE h.token_hash=$1 AND h.revoked_at IS NULL AND h.expires_at>clock_timestamp()
      AND rep.revoked_at IS NULL AND rep.expires_at>clock_timestamp() AND m.revoked_at IS NULL
      AND rep.partner_id=h.partner_id AND (rep.case_id IS NULL OR rep.case_id=h.case_id)
      AND app.status IN ('FORMALIZING','SIGNED','DISBURSED')
      AND EXISTS(SELECT 1 FROM client_assistances a LEFT JOIN partner_applications p ON p.assistance_id=a.id
        WHERE a.id=h.assistance_id AND a.application_id=h.application_id AND a.org_id=h.org_id
        AND COALESCE(p.representation_id,a.representation_id)=h.representation_id)`, digest[:]).
		Scan(&out.UserID, &out.OrgID, &out.ApplicationID)
	if errors.Is(err, pgx.ErrNoRows) {
		fail(w, r, unauthorized)
		return
	}
	if err != nil {
		fail(w, r, unavailable)
		return
	}
	result(w, out)
}

func (s *Service) attachClientSessionLink(ctx context.Context, tx pgx.Tx, l linked, agent uuid.UUID, state *api.AgentApplicationState) error {
	if state.Status != "FORMALIZING" {
		return nil
	}
	link, err := s.clientSessionLink(ctx, tx, l, agent)
	if err != nil {
		var failure problem
		if errors.As(err, &failure) {
			return failure
		}
		return unavailable
	}
	state.DocumentsUrl = link
	return nil
}
