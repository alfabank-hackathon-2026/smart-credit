package origination

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
)

func TestDocumentedAgentSubmissionJourney(t *testing.T) {
	db := isolatedPool(t)
	agency, staff, product, authority := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	borrower := partner.VerifiedBorrower{OrgId: uuid.New(), UserId: uuid.New(), VerifiedInn: "7707083893"}
	for _, seed := range []struct {
		query string
		args  []any
	}{
		{"INSERT INTO agents(id,is_active) VALUES($1,true)", []any{staff}},
		{"INSERT INTO settlement_partners VALUES($1,'Partner')", []any{agency}},
		{"INSERT INTO settlement_members(agent_id,partner_id,display_name,role,active) VALUES($1,$2,'Agent','MEMBER',true)", []any{staff, agency}},
	} {
		if _, err := db.Exec(t.Context(), seed.query, seed.args...); err != nil {
			t.Fatal(err)
		}
	}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /agent/partner-products", func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "Bearer "+staff.String() {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(partner.PartnerCatalog{CatalogVersion: 1, Items: []common.Product{{Id: product, Version: 1}}})
	})
	mux.HandleFunc("POST /internal/client/agent-representations/resolve", func(w http.ResponseWriter, r *http.Request) {
		var in partner.AgentRepresentationLookup
		if json.NewDecoder(r.Body).Decode(&in) != nil || in.PartnerId != agency || in.Inn != borrower.VerifiedInn || in.CaseId == uuid.Nil || r.Header.Get("Authorization") == "" {
			w.WriteHeader(403)
			return
		}
		_ = json.NewEncoder(w).Encode(partner.AgentRepresentation{Id: authority, PartnerId: agency, Borrower: borrower, AllowedItems: []string{"BANK_STATEMENT", "MANAGEMENT_REPORT", "form.purpose_description"}, ExpiresAt: time.Now().Add(time.Hour)})
	})
	remote := httptest.NewServer(mux)
	defer remote.Close()
	_, verify := testCredentials(t, "client-service", "agent-service", "partner-invitations")
	sign, _ := testCredentials(t, "agent-service", "client-service", "linked-case-access")
	wallet := settlement.New(db)
	handler := New(db, verify, sign, remote.URL, wallet)
	j := journey{t, handler.Wrap(settlement.NewHandler(wallet, testAgentVerifier{}).Wrap(http.NotFoundHandler()), testAgentVerifier{}), staff.String()}
	var prospect partner.Prospect
	j.json("POST", "/agent/prospects", partner.ProspectInput{Inn: borrower.VerifiedInn, CompanyName: "Agency-led borrower"}, uuid.NewString(), 0, 201, &prospect)
	var kase partner.PartnerCase
	j.json("POST", "/agent/partner-cases", partner.OpenCase{ProspectId: prospect.Id}, uuid.NewString(), 0, 201, &kase)
	path := "/agent/partner-cases/" + kase.Id.String()
	j.json("POST", path+"/claim", nil, uuid.NewString(), kase.Version, 200, &kase)
	options := partnercheck.Options(kase.CreatedAt)
	private := []partner.CollectionItemSpec{options[1].Item}
	version := int64(1)
	var dossier partner.Dossier
	j.json("PUT", path+"/dossier", partner.DossierDraft{ProductId: &product, ProductVersion: &version, Fields: &common.ApplicationFormPatch{Amount: &common.Money{AmountKopecks: 100000000, Currency: "RUB"}}, RequestFromClient: &private}, uuid.NewString(), 1, 200, &dossier)
	key := uuid.NewString()
	var submitted, replayed partner.Invitation
	j.json("POST", path+"/submit", nil, key, dossier.Version, 202, &submitted)
	j.json("POST", path+"/submit", nil, key, dossier.Version, 202, &replayed)
	if submitted.Id != replayed.Id || submitted.Status != "LINKING" {
		t.Fatalf("submission replay changed intent: %+v %+v", submitted, replayed)
	}
	event := confirmedEvent(t, db).GetInvitationConfirmed()
	if event.ActingAgentId != staff.String() || event.ConfirmedByUserId != "" || event.RepresentedUserId != borrower.UserId.String() || event.RepresentationId != authority.String() {
		t.Fatalf("agent impersonated borrower or lost authority: %+v", event)
	}
	if !slices.Contains(event.AgentAllowedRequirementIds, options[0].Item.RequirementId) || !slices.Contains(event.AgentAllowedRequirementIds, options[2].Item.RequirementId) || slices.Contains(event.AgentAllowedRequirementIds, options[1].Item.RequirementId) {
		t.Fatalf("broad authority or explicit private selector misrouted: %v", event.AgentAllowedRequirementIds)
	}
}
