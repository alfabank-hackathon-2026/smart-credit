package origination

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
	companyrepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/company"
)

const (
	representationBase    = "/backoffice/agent-representations"
	representationResolve = "/internal/client/agent-representations/resolve"
)

// Authority is registered by a bank employee after inspecting the signed evidence.
// Neither an agency claim nor a legacy assistance consent creates this record.
func (s *Service) representationHTTP(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		w.WriteHeader(http.StatusMethodNotAllowed)
		return
	}
	if r.URL.Path == representationResolve {
		var in api.AgentRepresentationLookup
		if readJSON(r, &in) != nil || in.PartnerId == uuid.Nil || in.CaseId == uuid.Nil {
			fail(w, r, invalid)
			return
		}
		var out api.AgentRepresentation
		err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
			var err error
			out, err = resolveRepresentation(r.Context(), tx, in)
			return err
		})
		if err != nil {
			fail(w, r, err)
			return
		}
		result(w, out)
		return
	}
	p := actor(r)
	if p.Role != "ANALYST" && p.Role != "ADMIN" {
		fail(w, r, forbidden)
		return
	}
	if r.URL.Path != representationBase {
		raw := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, representationBase+"/"), "/revoke")
		id, err := uuid.Parse(raw)
		if err != nil || !strings.HasSuffix(r.URL.Path, "/revoke") {
			fail(w, r, missing)
			return
		}
		// Exclusive lock serializes revocation with submissions and decisions.
		tag, err := s.db.Exec(r.Context(), `UPDATE agent_representations SET revoked_at=COALESCE(revoked_at,now()) WHERE id=$1`, id)
		if err != nil {
			fail(w, r, err)
			return
		}
		if tag.RowsAffected() != 1 {
			fail(w, r, missing)
			return
		}
		w.WriteHeader(204)
		return
	}
	var in api.AgentRepresentationInput
	// Signed PDFs travel only to this bank-only endpoint, never to an agent event.
	dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, 8<<20))
	dec.DisallowUnknownFields()
	if !validRepresentationInput(dec, &in) {
		fail(w, r, invalid)
		return
	}
	digest := sha256.Sum256(in.EvidencePdf)
	var out api.AgentRepresentation
	err := pgx.BeginFunc(r.Context(), s.db, func(tx pgx.Tx) error {
		b := api.VerifiedBorrower{OrgId: in.OrgId, UserId: in.RepresentativeUserId}
		err := tx.QueryRow(r.Context(), `SELECT verified_inn FROM borrower_mandates WHERE org_id=$1 AND user_id=$2 AND revoked_at IS NULL FOR SHARE`, in.OrgId, in.RepresentativeUserId).Scan(&b.VerifiedInn)
		if errors.Is(err, pgx.ErrNoRows) {
			return forbidden
		}
		if err != nil {
			return err
		}
		_, err = companyrepo.New(tx).Fetch(r.Context(), in.OrgId)
		if errors.Is(err, domain.ErrCompanyNotFound) {
			if in.Company == nil || in.Company.Inn != b.VerifiedInn {
				return invalid
			}
			company := profile.FromHTTP(*in.Company)
			if err = domain.ValidateCompany(company); err != nil {
				return invalid
			}
			if _, err = companyrepo.New(tx).Create(r.Context(), in.OrgId, company); err != nil {
				return err
			}
		} else if err != nil {
			return err
		}
		// A fixed document ID is also the idempotency identity. Conflicting evidence
		// or scope never overwrites an existing authority, including a revoked one.
		_, err = tx.Exec(r.Context(), `INSERT INTO agent_representations(id,org_id,representative_user_id,partner_id,case_id,evidence_pdf,evidence_sha256,evidence_reference,allowed_items,verified_by,expires_at)
   VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11) ON CONFLICT(id) DO NOTHING`, in.Id, in.OrgId, in.RepresentativeUserId, in.PartnerId, in.CaseId, in.EvidencePdf, hex.EncodeToString(digest[:]), in.EvidenceReference, in.AllowedItems, p.UserID, in.ExpiresAt)
		if err != nil {
			return err
		}
		var stored api.AgentRepresentationInput
		var hash string
		var revoked *time.Time
		err = tx.QueryRow(r.Context(), `SELECT id,org_id,representative_user_id,partner_id,case_id,evidence_sha256,evidence_reference,allowed_items,expires_at,revoked_at FROM agent_representations WHERE id=$1 FOR SHARE`, in.Id).Scan(&stored.Id, &stored.OrgId, &stored.RepresentativeUserId, &stored.PartnerId, &stored.CaseId, &hash, &stored.EvidenceReference, &stored.AllowedItems, &stored.ExpiresAt, &revoked)
		if err != nil {
			return err
		}
		if representationConflicts(stored, in, hash, hex.EncodeToString(digest[:]), revoked) {
			return conflict
		}
		out = api.AgentRepresentation{Id: in.Id, Borrower: b, PartnerId: in.PartnerId, AllowedItems: in.AllowedItems, ExpiresAt: in.ExpiresAt}
		return nil
	})
	if err != nil {
		fail(w, r, err)
		return
	}
	result(w, out)
}

func resolveRepresentation(ctx context.Context, tx pgx.Tx, in api.AgentRepresentationLookup) (api.AgentRepresentation, error) {
	var out api.AgentRepresentation
	err := tx.QueryRow(ctx, `SELECT r.id,r.org_id,r.representative_user_id,m.verified_inn,r.partner_id,r.allowed_items,r.expires_at
 FROM agent_representations r JOIN borrower_mandates m ON m.org_id=r.org_id AND m.user_id=r.representative_user_id
 JOIN companies c ON c.org_id=m.org_id AND c.inn=m.verified_inn
 WHERE r.partner_id=$1 AND (r.case_id IS NULL OR r.case_id=$2) AND m.verified_inn=$3 AND m.revoked_at IS NULL
 AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() ORDER BY (r.case_id IS NOT NULL) DESC,r.verified_at DESC,r.id LIMIT 1 FOR SHARE OF r,m`, in.PartnerId, in.CaseId, in.Inn).
		Scan(&out.Id, &out.Borrower.OrgId, &out.Borrower.UserId, &out.Borrower.VerifiedInn, &out.PartnerId, &out.AllowedItems, &out.ExpiresAt)
	if errors.Is(err, pgx.ErrNoRows) {
		return out, problem{403, authorityRequired}
	}
	return out, err
}

// Commands lock the exact registered authority, rather than replacing it with a
// newer document or silently extending a historical assistance grant.
func lockRepresentation(ctx context.Context, tx pgx.Tx, id, org, partner, caseID uuid.UUID) error {
	var found uuid.UUID
	err := tx.QueryRow(ctx, `SELECT r.id FROM agent_representations r JOIN borrower_mandates m ON m.org_id=r.org_id AND m.user_id=r.representative_user_id
 WHERE r.id=$1 AND r.org_id=$2 AND r.partner_id=$3 AND (r.case_id IS NULL OR r.case_id=$4)
 AND r.revoked_at IS NULL AND r.expires_at>clock_timestamp() AND m.revoked_at IS NULL FOR SHARE OF r,m`, id, org, partner, caseID).Scan(&found)
	if errors.Is(err, pgx.ErrNoRows) {
		return problem{403, authorityRequired}
	}
	return err
}

// LockAssistanceRepresentation is also used by the original assistance workflow.
// Its caller supplies the agency identity fenced by agent-service, never a
// borrower identity. Existing preparation-only grants are not upgraded by consent.
func LockAssistanceRepresentation(ctx context.Context, tx pgx.Tx, org, assistance, partner uuid.UUID) error {
	if partner == uuid.Nil {
		return problem{403, authorityRequired}
	}
	// A bound authority is immutable: revocation must not silently select a
	// different document. Partner-linked assistances use the partner case ID.
	var bound *uuid.UUID
	var caseID uuid.UUID
	if err := tx.QueryRow(ctx, `SELECT COALESCE(a.representation_id,p.representation_id),COALESCE(p.case_id,a.id)
 FROM client_assistances a LEFT JOIN partner_applications p ON p.assistance_id=a.id
 WHERE a.id=$1 AND a.org_id=$2 AND a.closed_at IS NULL FOR SHARE OF a`, assistance, org).Scan(&bound, &caseID); err != nil {
		return err
	}
	if bound != nil {
		if err := lockRepresentation(ctx, tx, *bound, org, partner, caseID); err != nil {
			return err
		}
		// The old workspace reads its scope through client_assistances. Bind
		// the exact partner authority there too, so this alternative route
		// applies the same privacy filtering as the partner application.
		_, err := tx.Exec(ctx, `UPDATE client_assistances SET representation_id=$2 WHERE id=$1 AND representation_id IS NULL`, assistance, *bound)
		return err
	}
	var inn string
	if err := tx.QueryRow(ctx, `SELECT inn FROM companies WHERE org_id=$1`, org).Scan(&inn); err != nil {
		return err
	}
	a, err := resolveRepresentation(ctx, tx, api.AgentRepresentationLookup{CaseId: caseID, PartnerId: partner, Inn: inn})
	if err != nil {
		return err
	}
	if err = lockRepresentation(ctx, tx, a.Id, org, partner, caseID); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `UPDATE client_assistances SET representation_id=$2 WHERE id=$1 AND org_id=$3 AND closed_at IS NULL`, assistance, a.Id, org)
	return err
}

func validRepresentationInput(dec *json.Decoder, in *api.AgentRepresentationInput) bool {
	if dec.Decode(in) != nil || dec.Decode(new(any)) != io.EOF || in.Id == uuid.Nil || in.OrgId == uuid.Nil || in.PartnerId == uuid.Nil || in.RepresentativeUserId == uuid.Nil ||
		len(in.EvidencePdf) == 0 || len(in.EvidencePdf) > 6<<20 || !strings.HasPrefix(string(in.EvidencePdf), "%PDF-") ||
		strings.TrimSpace(in.EvidenceReference) == "" || len(in.EvidenceReference) > 1000 || !in.ExpiresAt.After(time.Now()) || len(in.AllowedItems) > 100 {
		return false
	}
	seen := map[string]bool{}
	for _, v := range in.AllowedItems {
		if len(v) == 0 || len(v) > 512 || seen[v] {
			return false
		}
		seen[v] = true
	}

	return true
}

func representationConflicts(stored, in api.AgentRepresentationInput, hash, digest string, revoked *time.Time) bool {
	return revoked != nil || stored.OrgId != in.OrgId || stored.RepresentativeUserId != in.RepresentativeUserId || stored.PartnerId != in.PartnerId ||
		(stored.CaseId == nil) != (in.CaseId == nil) || stored.CaseId != nil && *stored.CaseId != *in.CaseId || hash != digest ||
		stored.EvidenceReference != in.EvidenceReference || !slices.Equal(stored.AllowedItems, in.AllowedItems) || !stored.ExpiresAt.Equal(in.ExpiresAt)
}
