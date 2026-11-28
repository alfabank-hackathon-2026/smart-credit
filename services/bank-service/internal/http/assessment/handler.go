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
	"google.golang.org/protobuf/encoding/protojson"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistantauth"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assistanthelp"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/httpjson"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/telemetry"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistant"
	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	auth "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/http/middleware/auth"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/model"
	repository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/assessment"
)

type Handler struct {
	db        transaction.Queryer
	repo      *repository.Repository
	assistant string
}

func New(db transaction.Queryer, tx *transaction.Manager, target string) *Handler {
	return &Handler{db, repository.New(db, tx), target}
}

func (h *Handler) Wrap(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/backoffice/help" {
			telemetry.SetRoute(r.Context(), "/backoffice/help")
			assistanthelp.ServeCabinet(w, r, h.assistant, "ANALYST")
			return
		}
		parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
		if len(parts) != 4 || parts[0] != "backoffice" || parts[1] != "applications" || (parts[3] != "assessment" && parts[3] != "assessments" && parts[3] != "recheck" && parts[3] != "help" && parts[3] != "credit-guidance") {
			next.ServeHTTP(w, r)
			return
		}
		telemetry.SetRoute(r.Context(), "/backoffice/applications/{id}/"+parts[3])
		if _, ok := auth.UserID(r.Context()); !ok {
			httpjson.Problem(w, 401, "UNAUTHORIZED")
			return
		}
		id, err := uuid.Parse(parts[2])
		if err != nil || id == uuid.Nil || len(parts[2]) != 36 {
			httpjson.Problem(w, 400, "INVALID_APPLICATION_ID")
			return
		}
		w.Header().Set("Cache-Control", "no-store")
		switch parts[3] {
		case "credit-guidance":
			analyst, ok := auth.AnalystID(r.Context())
			if !ok {
				httpjson.Problem(w, 403, "ANALYST_REQUIRED")
				return
			}
			assistanthelp.ServeRecommendation(w, r, h.assistant, assistantauth.Check, func(ctx context.Context) (assistanthelp.AnalystSnapshot, error) {
				return h.guidance(ctx, id, analyst)
			})
		case "help":
			assistanthelp.ServeHTTP(w, r, h.assistant, pb.Audience_AUDIENCE_ANALYST, assistantauth.Check, func(ctx context.Context, scope assistanthelp.HelpScope) (assistanthelp.View, error) {
				return h.helpView(ctx, id, scope)
			})
		case "recheck":
			h.recheck(w, r, id)
		case "assessments":
			h.history(w, r, id)
		default:
			if r.Method != http.MethodGet {
				httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
				return
			}
			data, _, e := h.load(r.Context(), id)
			if e != nil {
				h.problem(w, e)
				return
			}
			w.Header().Set("ETag", fmt.Sprintf(`"%d"`, data.Version))
			httpjson.Write(w, 200, data)
		}
	})
}

type Snapshot struct {
	Version       int64              `json:"version"`
	InputRevision int64              `json:"input_revision"`
	Generation    int64              `json:"assessment_generation"`
	Status        string             `json:"case_status"`
	Freshness     string             `json:"freshness"`
	Assessment    *assessment.Result `json:"assessment"`
	Baseline      json.RawMessage    `json:"baseline_v1"`
}

func assessmentFreshness(status string, result *assessment.Result, now time.Time) string {
	if result != nil {
		if !result.ValidUntil.After(now) {
			return "STALE"
		}
		return "CURRENT"
	}
	switch model.CaseStatus(status) {
	case model.CaseStatusSubmitted, model.CaseStatusValidation, model.CaseStatusEnrichment, model.CaseStatusScoring, model.CaseStatusDecision:
		return "PENDING"
	default:
		return "NOT_RUN"
	}
}

const latestHelpEvent = ` LEFT JOIN LATERAL (
		SELECT l.occurred_at,l.action FROM audit_log l WHERE l.case_id=c.id
		ORDER BY l.occurred_at DESC,l.id DESC LIMIT 1
	) latest ON TRUE `

func (h *Handler) helpView(ctx context.Context, id uuid.UUID, scope assistanthelp.HelpScope) (assistanthelp.View, error) {
	v := assistanthelp.View{ApplicationID: id.String(), SnapshotKey: assistantauth.Binding(ctx)}

	var inputRevision, generation, auditVersion int64
	var err error
	if scope.Events {
		err = h.db.QueryRow(ctx, `SELECT c.version,c.status,c.scoring_input_revision,c.assessment_generation,c.audit_version,latest.occurred_at,COALESCE(latest.action,'') FROM cases c`+latestHelpEvent+`WHERE c.id=$1`, id).Scan(&v.Version, &v.Status, &inputRevision, &generation, &auditVersion, &v.LastEventAt, &v.LastEventCode)
	} else {
		err = h.db.QueryRow(ctx, `SELECT c.version,c.status,c.scoring_input_revision,c.assessment_generation,c.audit_version FROM cases c WHERE c.id=$1`, id).Scan(&v.Version, &v.Status, &inputRevision, &generation, &auditVersion)
	}
	if err != nil {
		return v, err
	}
	v.Revision = fmt.Sprintf("bank:%d:%d:%d:%d", v.Version, inputRevision, generation, auditVersion)
	err = h.scopedFacts(ctx, id, scope, &v)
	return v, err
}

func (h *Handler) load(ctx context.Context, id uuid.UUID) (Snapshot, assistanthelp.View, error) {
	var s Snapshot
	var raw []byte
	var reason string
	var lastEventAt *time.Time
	var lastEventCode string
	err := h.db.QueryRow(ctx, `SELECT c.version,c.scoring_input_revision,c.assessment_generation,c.status,COALESCE(c.public_reason,''),a.result,CASE WHEN b.id IS NULL THEN NULL ELSE jsonb_build_object('attempt_id',b.id,'status',b.status,'input_revision',b.input_revision,'assessment_generation',b.assessment_generation,'as_of_date',b.as_of_date,'response',b.response,'error_code',b.error_code) END,latest.occurred_at,COALESCE(latest.action,'') FROM cases c`+latestHelpEvent+`LEFT JOIN assessments a ON a.case_id=c.id AND a.input_revision=c.scoring_input_revision AND a.assessment_generation=c.assessment_generation LEFT JOIN scoring_attempts b ON b.id=c.current_scoring_attempt_id WHERE c.id=$1`, id).Scan(&s.Version, &s.InputRevision, &s.Generation, &s.Status, &reason, &raw, &s.Baseline, &lastEventAt, &lastEventCode)
	if err != nil {
		return s, assistanthelp.View{}, err
	}
	if len(raw) > 0 {
		var result assessment.Result
		if err = json.Unmarshal(raw, &result); err != nil {
			return s, assistanthelp.View{}, err
		}
		s.Assessment = &result
	}
	s.Freshness = assessmentFreshness(s.Status, s.Assessment, time.Now())
	v := assistanthelp.View{ApplicationID: id.String(), Revision: fmt.Sprintf("bank:%d:%d:%d", s.Version, s.InputRevision, s.Generation), Status: s.Status, LastEventAt: lastEventAt, LastEventCode: lastEventCode, Reason: reason, Pending: s.Freshness == "PENDING"}
	if s.Assessment != nil {
		p := assessment.Public(*s.Assessment)
		p.Changes = s.Assessment.Changes
		v.Public = &p
		v.Risk = &s.Assessment.Risk
		v.Checks = &s.Assessment.Checks
		v.OriginalFailureCodes = append([]string(nil), s.Assessment.OriginalFailureCodes...)
	}
	if err = h.authority(ctx, id, s.Version, &v); err != nil {
		return s, v, err
	}
	rows, err := h.db.Query(ctx, `SELECT requirements FROM info_requests WHERE case_id=$1 AND status='OPEN'`, id)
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

func (h *Handler) guidance(ctx context.Context, id, analyst uuid.UUID) (assistanthelp.AnalystSnapshot, error) {
	var s assistanthelp.AnalystSnapshot
	var raw []byte
	err := h.db.QueryRow(ctx, `
		SELECT c.version, c.assessment_generation, c.status, a.result, COALESCE(q.id::text, ''), COALESCE(q.message, '')
		FROM cases c
		LEFT JOIN assessments a ON a.case_id = c.id AND a.input_revision = c.scoring_input_revision
		  AND a.assessment_generation = c.assessment_generation
		LEFT JOIN info_requests q ON q.case_id = c.id AND q.status = 'OPEN'
		WHERE c.id = $1 AND (c.assignee_id = $2 OR c.status = 'NEEDS_INFO')`, id, analyst).
		Scan(&s.Version, &s.Generation, &s.Input.Status, &raw, &s.Input.OpenRequestID, &s.Input.OpenRequestMessage)
	if err != nil || len(raw) == 0 {
		return s, err
	}
	if err = json.Unmarshal(raw, &s.Input.Result); err != nil || s.Input.Status != "MANUAL_REVIEW" || s.Input.Result == nil {
		return s, err
	}
	in, err := repository.LoadInput(ctx, h.db, id)
	if err != nil {
		return s, err
	}
	if !assessment.IsCurrent(*s.Input.Result, in, time.Now()) {
		s.Input.Result = nil
		return s, nil
	}
	s.Input.Amount = in.RequestedAmount
	s.Input.Term = in.RequestedTerm
	s.Input.ProductID = in.RequestedProductID
	s.Input.Preferences = in.Submission.Preferences
	return s, nil
}

func (h *Handler) recheck(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	if r.Method != http.MethodPost {
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	actor, ok := auth.AnalystID(r.Context())
	if !ok {
		httpjson.Problem(w, 403, "ANALYST_REQUIRED")
		return
	}
	v, err := httpjson.Version(r)
	if err != nil {
		httpjson.Problem(w, 400, "INVALID_IF_MATCH")
		return
	}
	key, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
	if err != nil || key == uuid.Nil {
		httpjson.Problem(w, 400, "INVALID_IDEMPOTENCY_KEY")
		return
	}
	generation, err := h.repo.Recheck(r.Context(), id, actor, key, v)
	if err != nil {
		switch err.Error() {
		case "FORBIDDEN":
			httpjson.Problem(w, 403, "CASE_NOT_ASSIGNED")
		case "VERSION_CONFLICT", "IDEMPOTENCY_CONFLICT":
			httpjson.Problem(w, 409, err.Error())
		default:
			h.problem(w, err)
		}
		return
	}
	httpjson.Write(w, 202, map[string]any{"assessment_generation": generation})
}

func (h *Handler) history(w http.ResponseWriter, r *http.Request, id uuid.UUID) {
	if r.Method != http.MethodGet {
		httpjson.Problem(w, 405, "METHOD_NOT_ALLOWED")
		return
	}
	var exists bool
	if err := h.db.QueryRow(r.Context(), `SELECT EXISTS(SELECT 1 FROM cases WHERE id=$1)`, id).Scan(&exists); err != nil {
		h.problem(w, err)
		return
	}
	if !exists {
		httpjson.Problem(w, 404, "APPLICATION_NOT_FOUND")
		return
	}
	rows, err := h.db.Query(r.Context(), `SELECT result FROM assessments WHERE case_id=$1 ORDER BY assessment_generation DESC LIMIT 20`, id)
	if err != nil {
		h.problem(w, err)
		return
	}
	defer rows.Close()
	items := []json.RawMessage{}
	for rows.Next() {
		var raw json.RawMessage
		if err = rows.Scan(&raw); err != nil {
			h.problem(w, err)
			return
		}
		items = append(items, raw)
	}
	if err = rows.Err(); err != nil {
		h.problem(w, err)
		return
	}
	httpjson.Write(w, 200, map[string]any{"items": items, "limit": 20})
}

func (h *Handler) problem(w http.ResponseWriter, err error) {
	if errors.Is(err, pgx.ErrNoRows) {
		httpjson.Problem(w, 404, "APPLICATION_NOT_FOUND")
	} else {
		httpjson.Problem(w, 500, "INTERNAL_ERROR")
	}
}
