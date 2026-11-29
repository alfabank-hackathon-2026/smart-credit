package origination

import (
	"bytes"
	"encoding/json"
	"io"
	"net/http"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/google/uuid"
)

// Agent commands hold the current agency membership and case assignment locks
// until client-service commits. Reassignment cannot overtake an in-flight call.
func (h *Handler) application(c *call) (result, error) {
	if c.kase.Link == nil || c.kase.AssignedAgentId == nil || *c.kase.AssignedAgentId != c.actor || c.kase.Status != "LINKED" {
		return result{}, missing
	}
	token, err := h.sign.Token()
	if err != nil {
		return result{}, unavailable
	}
	req, err := http.NewRequestWithContext(c.ctx, c.Method, h.clientURL+"/internal/client/partner-cases/"+c.kase.Id.String()+"/application", bytes.NewReader(c.raw))
	if err != nil {
		return result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("X-Agent-Authorization", c.Header.Get("Authorization"))
	for _, key := range []string{"Content-Type", "Idempotency-Key", "If-Match"} {
		req.Header.Set(key, c.Header.Get(key))
	}
	res, err := h.client.Do(req)
	if err != nil {
		return result{}, unavailable
	}
	defer res.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(res.Body, 256<<10))
	if err != nil {
		return result{}, unavailable
	}
	if res.StatusCode != 200 {
		var p struct{ Code string }
		if json.Unmarshal(raw, &p) != nil || p.Code == "" {
			return result{}, unavailable
		}
		return result{}, failure{res.StatusCode, p.Code}
	}
	var v partner.AgentApplicationState
	if json.Unmarshal(raw, &v) != nil || v.ApplicationId != c.kase.Link.ApplicationId {
		return result{}, unavailable
	}
	return jsonResult(200, v.Version, v), nil
}

func (h *Handler) documentedSubmission(c *call) (result, error) {
	if c.kase.AssignedAgentId == nil || *c.kase.AssignedAgentId != c.actor {
		return result{}, missing
	}
	var inn string
	if err := c.tx.QueryRow(c.ctx, `SELECT inn FROM partner_prospects WHERE id=$1 AND partner_id=$2`, c.kase.ProspectId, c.account.PartnerId).Scan(&inn); err != nil {
		return result{}, err
	}
	raw, _ := json.Marshal(partner.AgentRepresentationLookup{PartnerId: c.account.PartnerId, CaseId: c.kase.Id, Inn: inn})
	token, err := h.sign.Token()
	if err != nil {
		return result{}, unavailable
	}
	req, err := http.NewRequestWithContext(c.ctx, http.MethodPost, h.clientURL+"/internal/client/agent-representations/resolve", bytes.NewReader(raw))
	if err != nil {
		return result{}, err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := h.client.Do(req)
	if err != nil {
		return result{}, unavailable
	}
	defer res.Body.Close()
	if res.StatusCode == 403 || res.StatusCode == 404 {
		return result{}, failure{403, "DOCUMENTED_AUTHORITY_REQUIRED"}
	}
	var authority partner.AgentRepresentation
	if res.StatusCode != 200 || json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&authority) != nil || authority.Id == uuid.Nil || authority.Borrower.OrgId == uuid.Nil || authority.PartnerId != c.account.PartnerId || authority.Borrower.VerifiedInn != inn || !authority.ExpiresAt.After(time.Now()) {
		return result{}, unavailable
	}
	out, err := h.issue(c)
	if err != nil {
		return result{}, err
	}
	issued := out.body.(partner.IssuedInvitation)
	inv := issued.Invitation
	if _, err = c.tx.Exec(c.ctx, `UPDATE partner_invitations SET user_id=$2,org_id=$3 WHERE id=$1`, inv.Id, authority.Borrower.UserId, authority.Borrower.OrgId); err != nil {
		return result{}, err
	}
	c.SetPathValue("invitation_id", inv.Id.String())
	c.borrower = authority.Borrower
	c.representation = &authority
	c.expected = inv.Version
	ids := []string{}
	for _, v := range authority.AllowedItems {
		ids = append(ids, v)
	}
	// Scope can contain future checklist entries; the sealed dossier only lists
	// currently applicable entries. Explicit private selectors always win.
	sealed, err := readSealed(c.ctx, c.tx, inv.Id, c.kase.Id)
	if err != nil {
		return result{}, err
	}
	scoped := []string{}
	for _, option := range sealed.review.Dossier.CollectionOptions {
		allowed := false
		for _, id := range ids {
			if id == option.Item.RequirementId {
				allowed = true
			}
		}
		if sealed.review.Dossier.Draft.RequestFromClient != nil {
			for _, item := range *sealed.review.Dossier.Draft.RequestFromClient {
				if item.RequirementId == option.Item.RequirementId {
					allowed = false
				}
			}
		}
		if allowed {
			scoped = append(scoped, option.Item.RequirementId)
		}
	}
	version := sealed.review.ConsentVersion
	c.raw, _ = json.Marshal(partner.InternalDecision{Borrower: c.borrower, Decision: partner.ReviewDecision{Action: "CONFIRM", DossierVersion: inv.DossierVersion, ConsentVersion: &version, AgentAllowedItems: &scoped}})
	return h.decision(c)
}
