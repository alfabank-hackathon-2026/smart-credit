package origination

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/mail"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
)

var innPattern = regexp.MustCompile("^[0-9]{10}([0-9]{2})?$")

func (c *call) loadAccount() error {
	m := &c.account.Membership
	err := c.tx.QueryRow(c.ctx, `SELECT p.id,p.legal_name,m.agent_id,m.display_name,m.role
	FROM active_partner_members m JOIN settlement_partners p ON p.id=m.partner_id
	WHERE m.agent_id=$1 FOR SHARE OF m`, c.actor).Scan(&c.account.PartnerId, &c.account.LegalName, &m.AgentId, &m.DisplayName, &m.Role)
	m.Active = err == nil
	if err == pgx.ErrNoRows {
		return failure{403, "PARTNER_MEMBERSHIP_REQUIRED"}
	}
	return err
}

func pageArgs(c *call) (int, uuid.UUID, error) {
	limit := 20
	if raw := c.URL.Query().Get("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v < 1 || v > 100 {
			return 0, uuid.Nil, invalid
		}
		limit = v
	}
	var cursor uuid.UUID
	if raw := c.URL.Query().Get("cursor"); raw != "" {
		b, err := base64.RawURLEncoding.DecodeString(raw)
		if err != nil {
			return 0, uuid.Nil, invalid
		}
		cursor, err = uuid.FromBytes(b)
		if err != nil {
			return 0, uuid.Nil, invalid
		}
	}
	return limit, cursor, nil
}

func nextCursor(id uuid.UUID) *string { s := base64.RawURLEncoding.EncodeToString(id[:]); return &s }

func (h *Handler) members(c *call) (result, error) {
	n, after, err := pageArgs(c)
	if err != nil {
		return result{}, err
	}
	rows, err := c.tx.Query(c.ctx, `SELECT m.agent_id,m.display_name,m.role,true FROM active_partner_members m WHERE m.partner_id=$1 AND m.agent_id>$2 ORDER BY m.agent_id LIMIT $3`, c.account.PartnerId, after, n+1)
	if err != nil {
		return result{}, err
	}
	items, err := pgx.CollectRows(rows, pgx.RowToStructByPos[partnerMemberRow])
	if err != nil {
		return result{}, err
	}
	page := partner.PartnerMemberPage{Items: []partner.PartnerMember{}}
	for i, m := range items {
		if i == n {
			page.NextCursor = nextCursor(items[i-1].ID)
			break
		}
		page.Items = append(page.Items, partner.PartnerMember{AgentId: m.ID, DisplayName: m.Name, Role: m.Role, Active: m.Active})
	}
	return jsonResult(200, 0, page), nil
}

type partnerMemberRow struct {
	ID     uuid.UUID
	Name   string
	Role   partner.PartnerRole
	Active bool
}

func (h *Handler) products(c *call) (partner.PartnerCatalog, error) {
	var p partner.PartnerCatalog
	req, err := http.NewRequestWithContext(c.ctx, http.MethodGet, h.clientURL+"/agent/partner-products", nil)
	if err != nil {
		return p, err
	}
	req.Header.Set("Authorization", c.Header.Get("Authorization"))
	res, err := h.client.Do(req)
	if err != nil {
		return p, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 2<<20)).Decode(&p) != nil || p.CatalogVersion < 1 {
		return p, unavailable
	}
	return p, nil
}

func (h *Handler) catalog(c *call) (result, error) {
	p, err := h.products(c)
	return jsonResult(200, 0, p), err
}

func prospectInput(c *call) (partner.ProspectInput, error) {
	var p partner.ProspectInput
	if e := decode(c.raw, &p); e != nil {
		return p, e
	}
	if !innPattern.MatchString(p.Inn) || strings.TrimSpace(p.CompanyName) == "" || utf8.RuneCountInString(p.CompanyName) > 256 {
		return p, invalid
	}
	if p.ContactEmail != nil {
		if addr, err := mail.ParseAddress(string(*p.ContactEmail)); err != nil || addr.Address != string(*p.ContactEmail) {
			return p, invalid
		}
	}
	if p.ContactName != nil && (strings.TrimSpace(*p.ContactName) == "" || utf8.RuneCountInString(*p.ContactName) > 256) {
		return p, invalid
	}
	if p.ContactPhone != nil && (strings.TrimSpace(*p.ContactPhone) == "" || len(*p.ContactPhone) > 32) {
		return p, invalid
	}
	return p, nil
}

func scanProspect(row pgx.Row) (partner.Prospect, error) {
	var p partner.Prospect
	err := row.Scan(&p.Id, &p.PartnerId, &p.Version, &p.CreatedAt, &p.Details)
	return p, err
}

const prospectCols = "id,partner_id,version,created_at,details"

func (h *Handler) createProspect(c *call) (result, error) {
	p, err := prospectInput(c)
	if err != nil {
		return result{}, err
	}
	v, err := scanProspect(c.tx.QueryRow(c.ctx, "INSERT INTO partner_prospects(id,partner_id,inn,details) VALUES($1,$2,$3,$4) RETURNING "+prospectCols, uuid.New(), c.account.PartnerId, p.Inn, p))
	return jsonResult(201, v.Version, v), err
}

func (h *Handler) getProspect(c *call) (result, error) {
	id, err := uuid.Parse(c.PathValue("prospect_id"))
	if err != nil {
		return result{}, missing
	}
	p, e := scanProspect(c.tx.QueryRow(c.ctx, "SELECT "+prospectCols+" FROM partner_prospects WHERE id=$1 AND partner_id=$2", id, c.account.PartnerId))
	return jsonResult(200, p.Version, p), e
}

func (h *Handler) updateProspect(c *call) (result, error) {
	p, err := prospectInput(c)
	if err != nil {
		return result{}, err
	}
	id, err := uuid.Parse(c.PathValue("prospect_id"))
	if err != nil {
		return result{}, missing
	}
	var version int64
	if err = c.tx.QueryRow(c.ctx, "SELECT version FROM partner_prospects WHERE id=$1 AND partner_id=$2 FOR UPDATE", id, c.account.PartnerId).Scan(&version); err != nil {
		return result{}, err
	}
	if c.expected != version {
		return result{}, conflict
	}
	v, err := scanProspect(c.tx.QueryRow(c.ctx, "UPDATE partner_prospects SET inn=$2,details=$3,version=version+1 WHERE id=$1 RETURNING "+prospectCols, id, p.Inn, p))
	return jsonResult(200, v.Version, v), err
}

func (h *Handler) listProspects(c *call) (result, error) {
	n, after, err := pageArgs(c)
	if err != nil {
		return result{}, err
	}
	q := c.URL.Query().Get("search")
	if utf8.RuneCountInString(q) > 256 {
		return result{}, invalid
	}
	rows, err := c.tx.Query(c.ctx, "SELECT "+prospectCols+` FROM partner_prospects WHERE partner_id=$1 AND id>$2 AND (strpos(lower(details->>'company_name'),lower($3))>0 OR strpos(inn,$3)>0) ORDER BY id LIMIT $4`, c.account.PartnerId, after, q, n+1)
	if err != nil {
		return result{}, err
	}
	page := partner.ProspectPage{Items: []partner.Prospect{}}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == n {
			page.NextCursor = nextCursor(page.Items[n-1].Id)
			break
		}
		p, e := scanProspect(rows)
		if e != nil {
			return result{}, e
		}
		page.Items = append(page.Items, p)
	}
	return jsonResult(200, 0, page), rows.Err()
}

const caseSelect = `SELECT c.id,c.partner_id,c.prospect_id,p.details->>'company_name',c.originator,c.assignee,c.status,c.version,c.invitation_id,c.link,c.created_at,c.updated_at
FROM partner_cases c JOIN partner_prospects p ON p.id=c.prospect_id `

func scanCase(row pgx.Row) (partner.PartnerCase, error) {
	var v partner.PartnerCase
	err := row.Scan(&v.Id, &v.PartnerId, &v.ProspectId, &v.CompanyName, &v.OriginatingAgentId, &v.AssignedAgentId, &v.Status, &v.Version, &v.InvitationId, &v.Link, &v.CreatedAt, &v.UpdatedAt)
	return v, err
}

func (c *call) loadCase(raw string) (partner.PartnerCase, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return partner.PartnerCase{}, missing
	}
	return scanCase(c.tx.QueryRow(c.ctx, caseSelect+"WHERE c.id=$1 AND c.partner_id=$2 FOR UPDATE OF c", id, c.account.PartnerId))
}

func (h *Handler) openCase(c *call) (result, error) {
	var p partner.OpenCase
	if decode(c.raw, &p) != nil || p.ProspectId == uuid.Nil {
		return result{}, invalid
	}
	id := uuid.New()
	res, err := c.tx.Exec(c.ctx, `INSERT INTO partner_cases(id,partner_id,prospect_id,originator,status) SELECT $1,partner_id,id,$2,'AVAILABLE' FROM partner_prospects WHERE partner_id=$3 AND id=$4`, id, c.actor, c.account.PartnerId, p.ProspectId)
	if err != nil {
		return result{}, err
	}
	if res.RowsAffected() != 1 {
		return result{}, missing
	}
	v, err := c.loadCase(id.String())
	return jsonResult(201, v.Version, v), err
}

func (h *Handler) getCase(c *call) (result, error) {
	return jsonResult(200, c.kase.Version, c.kase), nil
}

func (h *Handler) listCases(c *call) (result, error) {
	n, after, err := pageArgs(c)
	if err != nil {
		return result{}, err
	}
	q := c.URL.Query()
	var prospect *uuid.UUID
	if raw := q.Get("prospect_id"); raw != "" {
		id, e := uuid.Parse(raw)
		if e != nil {
			return result{}, invalid
		}
		prospect = &id
	}
	status := partner.CaseStatus(q.Get("status"))
	if status != "" && !status.Valid() {
		return result{}, invalid
	}
	rows, err := c.tx.Query(c.ctx, caseSelect+`WHERE c.partner_id=$1 AND c.id>$2 AND ($3 OR c.assignee=$4 OR c.status='AVAILABLE' OR c.status='CLOSED' AND c.originator=$4) AND ($5='' OR c.status=$5) AND ($6::uuid IS NULL OR c.prospect_id=$6) ORDER BY c.id LIMIT $7`, c.account.PartnerId, after, c.account.Membership.Role == partner.MANAGER, c.actor, status, prospect, n+1)
	if err != nil {
		return result{}, err
	}
	defer rows.Close()
	page := partner.CasePage{Items: []partner.PartnerCase{}}
	for rows.Next() {
		if len(page.Items) == n {
			page.NextCursor = nextCursor(page.Items[n-1].Id)
			break
		}
		v, e := scanCase(rows)
		if e != nil {
			return result{}, e
		}
		page.Items = append(page.Items, v)
	}
	return jsonResult(200, 0, page), rows.Err()
}

func (h *Handler) claim(c *call) (result, error) {
	if c.expected != c.kase.Version || c.kase.Status != partner.CaseStatusAVAILABLE {
		return result{}, conflict
	}
	_, err := c.tx.Exec(c.ctx, `UPDATE partner_cases SET assignee=$2,status='IN_PROGRESS',version=version+1,updated_at=now() WHERE id=$1`, c.kase.Id, c.actor)
	if err != nil {
		return result{}, err
	}
	return h.freshCase(c)
}

func (h *Handler) freshCase(c *call) (result, error) {
	v, err := c.loadCase(c.kase.Id.String())
	return jsonResult(200, v.Version, v), err
}

func (h *Handler) assign(c *call) (result, error) {
	if c.account.Membership.Role != partner.MANAGER {
		return result{}, failure{403, "MANAGER_REQUIRED"}
	}
	if c.expected != c.kase.Version || c.kase.Status == partner.CaseStatusCLOSED || c.kase.Status == partner.CaseStatusLINKING {
		return result{}, conflict
	}
	var body partner.AssignCase
	if decode(c.raw, &body) != nil || body.AgentId == uuid.Nil {
		return result{}, invalid
	}
	var ok bool
	if err := c.tx.QueryRow(c.ctx, `SELECT EXISTS(SELECT 1 FROM active_partner_members m WHERE m.agent_id=$1 AND m.partner_id=$2)`, body.AgentId, c.account.PartnerId).Scan(&ok); err != nil {
		return result{}, err
	}
	if !ok {
		return result{}, missing
	}
	return h.changeAccess(c, &body.AgentId)
}

func (h *Handler) closeCase(c *call) (result, error) {
	if c.kase.Status == partner.CaseStatusCLOSED {
		return result{}, missing
	}
	if c.expected != c.kase.Version || c.kase.Status == partner.CaseStatusLINKING {
		return result{}, conflict
	}
	return h.changeAccess(c, nil)
}

func (h *Handler) changeAccess(c *call, agent *uuid.UUID) (result, error) {
	status := partner.CaseStatusCLOSED
	if agent != nil {
		status = partner.CaseStatusINPROGRESS
	}
	var revision int64
	if err := c.tx.QueryRow(c.ctx, "SELECT access_revision+1 FROM partner_cases WHERE id=$1", c.kase.Id).Scan(&revision); err != nil {
		return result{}, err
	}
	link := c.kase.Link
	var grant *uuid.UUID
	if link != nil {
		update := partner.CaseAccessUpdate{PartnerId: c.account.PartnerId, AccessRevision: revision, Action: "CLOSE"}
		if agent != nil {
			assignment := uuid.NewSHA1(c.kase.Id, []byte(fmt.Sprintf("assignment/%d/%s", revision, agent.String())))
			update.Action = "REASSIGN"
			update.AssignmentId = &assignment
			update.AssignedAgentId = agent
			status = partner.CaseStatusLINKED
			link.AssignmentId = assignment
		}
		encoded, _ := json.Marshal(update)
		url := h.clientURL + "/internal/client/partner-cases/" + c.kase.Id.String() + "/access"
		req, err := http.NewRequestWithContext(c.ctx, http.MethodPost, url, bytes.NewReader(encoded))
		if err != nil {
			return result{}, err
		}
		token, err := h.sign.Token()
		if err != nil {
			return result{}, unavailable
		}
		req.Header.Set("Authorization", "Bearer "+token)
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("Idempotency-Key", c.Header.Get("Idempotency-Key"))
		res, err := h.client.Do(req)
		if err != nil {
			return result{}, unavailable
		}
		defer res.Body.Close()
		if res.StatusCode == 409 || res.StatusCode == 403 || res.StatusCode == 404 {
			return result{}, conflict
		}
		if res.StatusCode != 200 {
			return result{}, unavailable
		}
		var state partner.CaseAccessState
		if json.NewDecoder(res.Body).Decode(&state) != nil || state.CaseId != c.kase.Id || state.AccessRevision != revision || state.Active != (agent != nil) {
			return result{}, unavailable
		}
		if agent != nil && (state.GrantId == nil || state.AssignmentId == nil || *state.AssignmentId != link.AssignmentId || state.AssignedAgentId == nil || *state.AssignedAgentId != *agent) {
			return result{}, unavailable
		}
		grant = state.GrantId
	}
	if _, err := c.tx.Exec(c.ctx, "UPDATE partner_invitations SET status='REVOKED',version=version+1 WHERE case_id=$1 AND status='PENDING'", c.kase.Id); err != nil {
		return result{}, err
	}
	_, err := c.tx.Exec(c.ctx, `UPDATE partner_cases SET status=$2,assignee=$3,version=version+1,updated_at=now(),access_revision=$4,link=$5,grant_id=$6 WHERE id=$1`, c.kase.Id, status, agent, revision, link, grant)
	if err != nil {
		return result{}, err
	}
	return h.freshCase(c)
}
