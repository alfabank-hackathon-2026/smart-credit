package origination

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/assessment"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	cpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
)

// Ordinary bank info requests use the same scoped collection UI as intake.
// This reconciliation runs under the application lock and survives restarts or
// missed notifications; it never needs a client to confirm an agent response.
func (s *Service) syncStandardTasks(ctx context.Context, tx pgx.Tx, l linked) error {
	repo := apprepo.New(apprepo.Adapt(tx), s.store)
	a, err := repo.Get(ctx, l.org, l.app)
	if err != nil {
		return err
	}
	if a.Status != "NEEDS_INFO" || a.InfoRequest == nil {
		return nil
	}
	request := a.InfoRequest
	items := []api.CollectionItemSpec{}
	for _, r := range request.Requirements {
		v := profile.RequirementHTTP(r)
		item := api.CollectionItemSpec{RequirementId: r.Id, Period: v.Period}
		switch {
		case r.Kind == cpb.RequirementKind_REQUIREMENT_KIND_DOCUMENT:
			if len(v.AcceptedDocumentTypes) == 0 {
				continue
			}
			item.Kind = api.DOCUMENT
			kind := v.AcceptedDocumentTypes[0]
			item.DocumentType = &kind
		case r.FieldPath != "":
			item.Kind = api.FIELD
			path := r.FieldPath
			item.FieldPath = &path
		default:
			continue
		}
		items = append(items, item)
	}
	if len(items) == 0 {
		for _, kind := range request.RequiredDocumentTypes {
			typ := common.DocumentType(kind)
			items = append(items, api.CollectionItemSpec{RequirementId: "document:" + kind, Kind: api.DOCUMENT, DocumentType: &typ})
		}
		fields := map[string]string{"COMPANY_REVENUE_12M": "company.revenue_12m", "COMPANY_PROFIT_12M": "company.profit_12m", "COMPANY_OBLIGATIONS": "company.obligations", "APPLICATION_AMOUNT": "form.amount", "APPLICATION_TERM_MONTHS": "form.term_months", "APPLICATION_PURPOSE": "form.purpose"}
		for _, field := range request.RequiredFields {
			path, ok := fields[field]
			if !ok {
				continue
			}
			items = append(items, api.CollectionItemSpec{RequirementId: "field:" + field, Kind: api.FIELD, FieldPath: &path})
		}
	}
	if l.agent != nil {
		if _, err = tx.Exec(ctx, `UPDATE partner_collection_tasks SET delegated_agent=$2,version=version+1 WHERE application_id=$1
          AND delegated_agent IS NOT NULL AND delegated_agent<>$2 AND NOT privacy_revoked AND NOT answered`, l.app, *l.agent); err != nil {
			return err
		}
	}
	for _, item := range items {
		var delegated *uuid.UUID
		if !slices.Contains(l.direct, item.RequirementId) && partnercheck.Allowed(l.allowed, item) {
			delegated = l.agent
		}
		_, err = tx.Exec(ctx, `INSERT INTO partner_collection_tasks(application_id,requirement_id,selector,revision,version,delegated_agent,bank_request_id)
   VALUES($1,$2,$3,1,1,$4,$5) ON CONFLICT(application_id,requirement_id) DO UPDATE SET selector=excluded.selector,revision=partner_collection_tasks.revision+1,
   version=partner_collection_tasks.version+1,delegated_agent=CASE WHEN partner_collection_tasks.privacy_revoked THEN NULL ELSE excluded.delegated_agent END,bank_request_id=excluded.bank_request_id,answer_json=NULL,answered=false
   WHERE partner_collection_tasks.bank_request_id IS DISTINCT FROM excluded.bank_request_id`, l.app, item.RequirementId, item, delegated, request.ID)
		if err != nil {
			return err
		}
	}
	return nil
}

func (s *Service) answerStandardField(ctx context.Context, tx pgx.Tx, l linked, t task, u upload) error {
	if u.text == nil || t.item.FieldPath == nil || len(*u.text) > 16384 {
		return invalidItem
	}
	// The field selector comes exclusively from the bank's validated request.
	path := *t.item.FieldPath
	if !strings.HasPrefix(path, "company.") && !strings.HasPrefix(path, "form.") && !strings.HasPrefix(path, "financials.") {
		return invalidItem
	}
	raw := json.RawMessage(*u.text)
	// Textual scalar fields can be entered as plain text. Money, dates, arrays
	// and structures use their ordinary API representation.
	if !json.Valid(raw) {
		encoded, _ := json.Marshal(*u.text)
		raw = encoded
	}
	if strings.HasPrefix(path, "financials.") {
		var current assessment.Submission
		var stored []byte
		if err := tx.QueryRow(ctx, `SELECT assessment_input FROM applications WHERE id=$1`, l.app).Scan(&stored); err != nil {
			return err
		}
		if err := json.Unmarshal(stored, &current); err != nil {
			return err
		}
		if err := mergeFinancialAnswer(&current, path, raw); err != nil {
			return err
		}
	}
	_, err := tx.Exec(ctx, `UPDATE partner_collection_tasks SET answer_json=$3 WHERE application_id=$1 AND requirement_id=$2`, l.app, t.item.RequirementId, raw)
	return err
}

func (s *Service) completeStandardRequest(ctx context.Context, tx pgx.Tx, l linked, request uuid.UUID, p model.Principal) error {
	var remaining bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_collection_tasks WHERE application_id=$1 AND bank_request_id=$2 AND NOT answered)`, l.app, request).Scan(&remaining); err != nil {
		return err
	}
	if remaining {
		return nil
	}
	repo := apprepo.New(apprepo.Adapt(tx), s.store)
	a, err := repo.Get(ctx, l.org, l.app)
	if err != nil {
		return err
	}
	if a.InfoRequest == nil || a.InfoRequest.ID != request || a.Status != "NEEDS_INFO" {
		return conflict
	}
	companyBytes, _ := json.Marshal(profile.ToHTTP(a.Company))
	company := map[string]json.RawMessage{}
	if err = json.Unmarshal(companyBytes, &company); err != nil {
		return err
	}
	fields := map[string]json.RawMessage{}
	rows, err := tx.Query(ctx, `SELECT selector,answer_json FROM partner_collection_tasks WHERE application_id=$1 AND bank_request_id=$2 AND answered`, l.app, request)
	if err != nil {
		return err
	}
	type answer struct {
		item api.CollectionItemSpec
		raw  json.RawMessage
	}
	answers, err := pgx.CollectRows(rows, func(row pgx.CollectableRow) (answer, error) {
		var v answer
		err := row.Scan(&v.item, &v.raw)
		return v, err
	})
	if err != nil {
		return err
	}
	var submission assessment.Submission
	var submissionRaw []byte
	if err = tx.QueryRow(ctx, `SELECT assessment_input FROM applications WHERE id=$1`, l.app).Scan(&submissionRaw); err != nil {
		return err
	}
	if err = json.Unmarshal(submissionRaw, &submission); err != nil {
		return err
	}
	financialChanged := false
	for _, v := range answers {
		if v.item.FieldPath == nil {
			continue
		}
		if strings.HasPrefix(*v.item.FieldPath, "financials.") {
			if err = mergeFinancialAnswer(&submission, *v.item.FieldPath, v.raw); err != nil {
				return err
			}
			financialChanged = true
		} else if path, ok := strings.CutPrefix(*v.item.FieldPath, "company."); ok {
			company[path] = v.raw
		} else if path, ok := strings.CutPrefix(*v.item.FieldPath, "form."); ok {
			fields[path] = v.raw
		}
	}
	var companyHTTP common.CompanyProfile
	raw, _ := json.Marshal(company)
	if json.Unmarshal(raw, &companyHTTP) != nil {
		return invalidItem
	}
	var form common.ApplicationFormPatch
	raw, _ = json.Marshal(fields)
	if json.Unmarshal(raw, &form) != nil {
		return invalidItem
	}
	if financialChanged {
		amount := int64(0)
		if a.Form != nil {
			amount = a.Form.AmountKopecks
		}
		if form.Amount != nil {
			amount = form.Amount.AmountKopecks
		}
		if assessment.ValidateSubmission(submission, amount) != nil {
			return invalidItem
		}
		if _, err = tx.Exec(ctx, `UPDATE applications SET assessment_input=$2 WHERE id=$1`, l.app, submission); err != nil {
			return err
		}
	}
	patch := formPatch(&form)
	c := profile.FromHTTP(companyHTTP)
	hash := sha256.Sum256([]byte(request.String()))
	_, err = repo.ProvideInfo(ctx, model.ProvideInfoParams{ActorType: p.Role, OrgID: l.org, UserID: p.UserID, ApplicationID: l.app, RequestID: request, IdempotencyID: request, Company: &c, Fields: &patch, RequestHash: hash[:]})
	return err
}

func lockAssistanceLink(ctx context.Context, tx pgx.Tx, id uuid.UUID, byCase bool) (linked, error) {
	l := linked{generic: true, direct: []string{}, allowed: []string{}}
	column := "a.application_id"
	if byCase {
		column = "a.id"
	}
	// Same lock order as the ordinary workflow: application, assistance, grant.
	var app uuid.UUID
	err := tx.QueryRow(ctx, `SELECT p.id FROM applications p JOIN client_assistances a ON a.application_id=p.id WHERE `+column+`=$1 AND a.representation_id IS NOT NULL ORDER BY a.created_at DESC LIMIT 1 FOR UPDATE OF p`, id).Scan(&app)
	if err != nil {
		return l, err
	}
	var representation uuid.UUID
	err = tx.QueryRow(ctx, `SELECT a.application_id,a.org_id,a.id,r.partner_id,r.id,r.allowed_items FROM client_assistances a
 JOIN agent_representations r ON r.id=a.representation_id WHERE `+column+`=$1 ORDER BY a.created_at DESC LIMIT 1 FOR SHARE OF a`, id).
		Scan(&l.app, &l.org, &l.help, &l.partner, &representation, &l.allowed)
	if err != nil {
		return l, err
	}
	l.caseID = l.help
	if err = lockRepresentation(ctx, tx, representation, l.org, l.partner, l.help); err != nil {
		var p problem
		if !errors.As(err, &p) {
			return l, err
		}
		l.inactive = true
	}
	err = tx.QueryRow(ctx, `SELECT agent_id,assignment_id,id FROM client_assistance_grants WHERE assistance_id=$1 AND revoked_at IS NULL AND EXISTS(SELECT 1 FROM client_assistances WHERE id=$1 AND closed_at IS NULL) FOR SHARE`, l.help).Scan(&l.agent, &l.assignment, &l.grant)
	if err != nil && !errors.Is(err, pgx.ErrNoRows) {
		return l, err
	}
	// A client-selected direct recipient is durable across reconciliation/revisions.
	rows, err := tx.Query(ctx, `SELECT requirement_id FROM partner_collection_tasks WHERE application_id=$1 AND privacy_revoked`, l.app)
	if err != nil {
		return l, err
	}
	l.direct, err = pgx.CollectRows(rows, pgx.RowTo[string])
	return l, err
}

func (s *Service) internalCollection(w http.ResponseWriter, r *http.Request) {
	fields := strings.Fields(r.Header.Get("X-Agent-Authorization"))
	if len(fields) != 2 || !strings.EqualFold(fields[0], "Bearer") {
		fail(w, r, forbidden)
		return
	}
	p, err := s.users.Verify(r.Context(), fields[1])
	if err != nil || p.Role != roleAgent {
		fail(w, r, forbidden)
		return
	}
	parts := strings.Split(strings.Trim(r.URL.Path, "/"), "/")
	if len(parts) < 6 {
		fail(w, r, missing)
		return
	}
	id, err := uuid.Parse(parts[3])
	if err != nil {
		fail(w, r, missing)
		return
	}
	r = r.WithContext(context.WithValue(r.Context(), actorKey{}, p))
	r.Header.Set("Authorization", "Bearer "+fields[1])
	if r.Method == http.MethodGet && len(parts) == 6 {
		s.list(w, r, id, true)
		return
	}
	if r.Method == http.MethodPost && len(parts) == 8 && parts[7] == "answer" {
		u, err := readAnswer(w, r)
		if err != nil {
			fail(w, r, err)
			return
		}
		key, err := uuid.Parse(r.Header.Get("Idempotency-Key"))
		if err != nil {
			fail(w, r, invalid)
			return
		}
		s.mutate(w, r, mutation{id: id, key: key, match: r.Header.Get("If-Match"), requirement: parts[6], agency: true, upload: u})
		return
	}
	w.WriteHeader(http.StatusMethodNotAllowed)
}
