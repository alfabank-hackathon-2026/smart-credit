package assessmenthandler

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/counterofferroute"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/http/middleware"
)

type Handler struct {
	db              *pgxpool.Pool
	assistant       string
	loadApplication applicationLoader
}

func New(db *pgxpool.Pool, target string, loaders ...applicationLoader) *Handler {
	h := &Handler{db: db, assistant: target}
	if len(loaders) > 0 {
		h.loadApplication = loaders[0]
	}
	return h
}

// Cabinet serves only published client-facing guidance. The router authenticates
// the precise client or agent role before invoking this handler.
func (h *Handler) Cabinet(w http.ResponseWriter, r *http.Request) {
	telemetry.SetRoute(r.Context(), r.URL.Path)
	role := "CLIENT"
	if r.URL.Path == "/agent/help" {
		role = "AGENT"
	}
	assistanthelp.ServeCabinet(w, r, h.assistant, role)
}

func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/client/help" {
			h.Cabinet(w, r)
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "client" || parts[1] != "applications" || (parts[3] != "assessment-input" && parts[3] != "assessment" && parts[3] != "help" && parts[3] != "credit-guidance") {
			next.ServeHTTP(w, r)
			return
		}
		telemetry.SetRoute(r.Context(), "/client/applications/{id}/"+parts[3])
		principal, ok := middleware.Client(r.Context())
		if !ok {
			httpjson.Problem(w, 401, "UNAUTHORIZED")
			return
		}
		id, err := uuid.Parse(parts[2])
		if err != nil || id == uuid.Nil || len(parts[2]) != 36 {
			httpjson.Problem(w, 400, "INVALID_APPLICATION_ID")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		if parts[3] == "credit-guidance" {
			assistanthelp.ServePurchase(w, r, h.assistant, assistantauth.Check, func(ctx context.Context) (assistanthelp.ClientOffer, error) {
				var offer assistanthelp.ClientOffer
				err := h.db.QueryRow(ctx, `
					SELECT o.id::text, a.version, o.amount_kopecks, o.expires_at
					FROM applications a JOIN offers o ON o.application_id = a.id AND o.is_active
					WHERE a.id = $1 AND a.org_id = $2 AND a.status = 'OFFER_AVAILABLE' AND a.pending_action IS NULL AND NOT `+counterofferroute.WaitingSQL+`
					  AND (o.credit_terms IS NULL OR o.credit_terms->>'financing_mode' IN ('SINGLE', 'FINANCING_MODE_SINGLE'))`,
					id, principal.OrgID).Scan(&offer.ID, &offer.Version, &offer.Amount, &offer.ExpiresAt)
				return offer, err
			})
			return
		}
		if parts[3] == "help" {
			assistanthelp.ServeHTTP(w, r, h.assistant, pb.Audience_AUDIENCE_CLIENT, assistantauth.Check, func(ctx context.Context, scope assistanthelp.HelpScope) (assistanthelp.View, error) {
				return h.helpView(ctx, id, principal.OrgID, scope)
			})
			return
		}
		if parts[3] == "assessment-input" {
			h.input(w, r, id, principal.OrgID)
			return
		}
		if r.Method != http.MethodGet {
			httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
			return
		}
		s, _, err := h.load(r.Context(), id, principal.OrgID)
		if err != nil {
			problem(w, err)
			return
		}
		w.Header().Set("ETag", fmt.Sprintf(`"%d"`, s.Version))
		httpjson.Write(w, 200, s)
	})
}

type Snapshot struct {
	Version     int64                    `json:"version"`
	BankVersion int64                    `json:"bank_event_version"`
	Status      string                   `json:"application_status"`
	Pending     *string                  `json:"pending_action"`
	Freshness   string                   `json:"freshness"`
	Assessment  *assessment.PublicResult `json:"assessment"`
}

const latestHelpEvent = ` LEFT JOIN LATERAL (
		SELECT t.occurred_at,t.status FROM timeline_entries t WHERE t.application_id=a.id
		ORDER BY t.occurred_at DESC,t.id DESC LIMIT 1
	) latest ON TRUE `

func (h *Handler) helpView(ctx context.Context, id, org uuid.UUID, scope assistanthelp.HelpScope) (assistanthelp.View, error) {
	v := assistanthelp.View{ApplicationID: id.String(), SnapshotKey: assistantauth.Binding(ctx)}
	var bankVersion int64
	var err error
	if scope.Events {
		err = h.db.QueryRow(ctx, `SELECT a.version,a.bank_event_version,`+counterofferroute.StatusSQL+`,a.pending_action IS NOT NULL,latest.occurred_at,COALESCE(latest.status,'') FROM applications a`+latestHelpEvent+`WHERE a.id=$1 AND a.org_id=$2`, id, org).Scan(&v.Version, &bankVersion, &v.Status, &v.Pending, &v.LastEventAt, &v.LastEventCode)
	} else {
		err = h.db.QueryRow(ctx, `SELECT a.version,a.bank_event_version,`+counterofferroute.StatusSQL+`,a.pending_action IS NOT NULL FROM applications a WHERE a.id=$1 AND a.org_id=$2`, id, org).Scan(&v.Version, &bankVersion, &v.Status, &v.Pending)
	}
	if err != nil {
		return v, err
	}
	if v.Status == "TERMS_NEGOTIATION" {
		return v, nil
	}
	v.Revision = fmt.Sprintf("client:%d:%d", v.Version, bankVersion)
	err = h.scopedFacts(ctx, id, org, scope, &v)
	return v, err
}

func (h *Handler) load(ctx context.Context, id, org uuid.UUID) (Snapshot, assistanthelp.View, error) {
	var s Snapshot
	var raw, submission []byte
	var lastEventAt *time.Time
	var lastEventCode string
	var next, reason string
	err := h.db.QueryRow(ctx, `SELECT a.version,a.bank_event_version,`+counterofferroute.StatusSQL+`,a.pending_action,a.next_action,COALESCE(a.public_reason,''),a.public_assessment,a.assessment_input,latest.occurred_at,COALESCE(latest.status,'') FROM applications a`+latestHelpEvent+`WHERE a.id=$1 AND a.org_id=$2`, id, org).Scan(&s.Version, &s.BankVersion, &s.Status, &s.Pending, &next, &reason, &raw, &submission, &lastEventAt, &lastEventCode)
	if err != nil {
		return s, assistanthelp.View{}, err
	}
	s.Freshness = "PENDING"
	if s.Status == "TERMS_NEGOTIATION" {
		return s, assistanthelp.View{ApplicationID: id.String(), Status: s.Status, Version: s.Version, NextStep: "Условия согласовываются"}, nil
	}
	if len(raw) > 0 {
		if err = json.Unmarshal(raw, &s.Assessment); err != nil {
			return s, assistanthelp.View{}, err
		}
		s.Freshness = "CURRENT"
		if s.Assessment != nil && !s.Assessment.ValidUntil.After(time.Now()) {
			s.Freshness = "STALE"
		}
	}
	if s.Pending != nil {
		s.Freshness = "PENDING"
	}
	v := assistanthelp.View{ApplicationID: id.String(), Revision: fmt.Sprintf("client:%d:%d", s.Version, s.BankVersion), Status: s.Status, LastEventAt: lastEventAt, LastEventCode: lastEventCode, NextStep: next, Reason: reason, Pending: s.Pending != nil, Public: s.Assessment}
	if err = h.authority(ctx, id, org, s.Version, submission, &v); err != nil {
		return s, v, err
	}
	if h.loadApplication != nil {
		return s, v, nil
	}
	rows, err := h.db.Query(ctx, `SELECT requirements FROM info_requests WHERE application_id=$1 AND is_active`, id)
	if err != nil {
		return s, v, err
	}
	defer rows.Close()
	for rows.Next() {
		var data []byte
		if err = rows.Scan(&data); err != nil {
			return s, v, err
		}
		var list []json.RawMessage
		if err = json.Unmarshal(data, &list); err != nil {
			return s, v, err
		}
		for _, b := range list {
			var q commonpb.Requirement
			if err = protojson.Unmarshal(b, &q); err != nil {
				return s, v, err
			}
			v.Requirements = append(v.Requirements, assistanthelp.Requirement{ID: q.Id, Label: q.Label, Reason: q.Reason, IsDocument: q.GetKind() == commonpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT, Provided: q.Status == commonpb.RequirementStatus_REQUIREMENT_STATUS_PROVIDED})
		}
	}
	return s, v, rows.Err()
}

func (h *Handler) input(w http.ResponseWriter, r *http.Request, id, org uuid.UUID) {
	if r.Method != http.MethodGet && r.Method != http.MethodPut {
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	var version, amount int64
	var raw json.RawMessage
	err := h.db.QueryRow(r.Context(), `SELECT version,COALESCE(requested_amount_kopecks,0),assessment_input FROM applications WHERE id=$1 AND org_id=$2`, id, org).Scan(&version, &amount, &raw)
	if err != nil {
		problem(w, err)
		return
	}
	if r.Method == http.MethodPut {
		expected, e := httpjson.Version(r)
		if e != nil {
			httpjson.Problem(w, 400, "INVALID_IF_MATCH")
			return
		}
		var sub assessment.Submission
		if httpjson.Read(w, r, &sub) != nil {
			httpjson.Problem(w, 400, "INVALID_ASSESSMENT_INPUT")
			return
		}
		if e = assessment.ValidateSubmission(sub, amount); e != nil {
			httpjson.Problem(w, 422, e.Error())
			return
		}
		raw, e = json.Marshal(sub)
		if e != nil {
			httpjson.Problem(w, 500, "INTERNAL_ERROR")
			return
		}
		err = h.db.QueryRow(r.Context(), `UPDATE applications SET assessment_input=$4,public_assessment=NULL,version=version+1,updated_at=greatest(now(), updated_at) WHERE id=$1 AND org_id=$2 AND version=$3 AND status IN ('DRAFT','NEEDS_INFO') AND pending_action IS NULL RETURNING version`, id, org, expected, raw).Scan(&version)
		if errors.Is(err, pgx.ErrNoRows) {
			httpjson.Problem(w, 409, "APPLICATION_VERSION_OR_STATE_CONFLICT")
			return
		}
		if err != nil {
			problem(w, err)
			return
		}
	}
	w.Header().Set("ETag", fmt.Sprintf(`"%d"`, version))
	httpjson.Write(w, 200, map[string]any{"version": version, "assessment_input": raw})
}

func problem(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		httpjson.Problem(w, 404, "APPLICATION_NOT_FOUND")
	} else {
		httpjson.Problem(w, 500, "INTERNAL_ERROR")
	}
}
