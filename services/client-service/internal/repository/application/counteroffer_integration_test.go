package application

import (
	"crypto/sha256"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/google/uuid"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
)

func attachCounterofferPartner(t *testing.T, f applicationFixture) {
	t.Helper()
	ctx := t.Context()
	need, help := uuid.New(), uuid.New()
	exec := func(sql string, args ...any) {
		t.Helper()
		if _, err := f.db.Exec(ctx, sql, args...); err != nil {
			t.Fatal(err)
		}
	}
	exec(`INSERT INTO credit_needs(id,org_id,source_application_id,source_application_version,product_id) VALUES($1,$2,$3,1,$4)`, need, f.params.OrgID, f.draft.ID, f.params.ProductID)
	exec(`INSERT INTO client_assistances(id,request_id,org_id,need_id,application_id,requested_by,consent_version) VALUES($1,$2,$3,$4,$5,$6,1)`, help, uuid.New(), f.params.OrgID, need, f.draft.ID, f.params.UserID)
	exec(`INSERT INTO partner_applications(application_id,case_id,invitation_id,org_id,partner_id,originator_id,fixed_at,dossier_version,assistance_id,direct_items,allowed_items) VALUES($1,$2,$3,$4,$5,$6,now(),1,$7,'{}','{}')`, f.draft.ID, uuid.New(), uuid.New(), f.params.OrgID, uuid.New(), uuid.New(), help)
}

func counterofferFixtureOffer(f applicationFixture) *commonpb.Offer {
	return &commonpb.Offer{OfferId: uuid.NewString(), Kind: commonpb.OfferKind_OFFER_KIND_COUNTER_OFFER, ProductId: f.params.ProductID.String(), ProductVersion: 1, ProductName: "Demo", Amount: &commonpb.Money{AmountKopecks: 10000, Currency: "RUB"}, TermMonths: 12, RateBps: 1900, Explanation: "Intermediate terms", ExpiresAt: timestamppb.New(time.Now().Add(time.Hour))}
}

func TestCounterofferLegacyAgentCannotAcceptDeclineOrSign(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	attachCounterofferPartner(t, f)
	offer := counterofferFixtureOffer(f)
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_OFFER_AVAILABLE, StageLabel: "Legacy", ActiveOffer: offer})
	got, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || got.Status != "TERMS_NEGOTIATION" || got.Offer != nil || len(got.Documents) != 0 || slices.Contains(got.AllowedActions, "ACCEPT_OFFER") || slices.Contains(got.AllowedActions, "SIGN") {
		t.Fatal("legacy projection", got, err)
	}
	// Undrained legacy commands keep their pending state without exposing the
	// intermediate financial snapshot while operators reconcile the old command.
	if _, err = f.db.Exec(t.Context(), `UPDATE applications SET pending_action='ACCEPT_PENDING',pending_since=now() WHERE id=$1`, f.draft.ID); err != nil {
		t.Fatal(err)
	}
	pending, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || pending.Status != "TERMS_NEGOTIATION" || pending.Offer != nil || pending.PendingAction == nil || len(pending.AllowedActions) != 0 {
		t.Fatal("undrained legacy exposed intermediate terms", pending, err)
	}
	if _, err = f.db.Exec(t.Context(), `UPDATE applications SET pending_action=NULL,pending_since=NULL WHERE id=$1`, f.draft.ID); err != nil {
		t.Fatal(err)
	}
	hash := sha256.Sum256([]byte("attempt"))
	id := uuid.MustParse(offer.OfferId)
	if _, err = f.repo.AcceptOffer(t.Context(), model.AcceptOfferParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); !errors.Is(err, domain.ErrApplicationOfferConflict) {
		t.Fatal("accepted intermediate", err)
	}
	if _, err = f.repo.DeclineOffer(t.Context(), model.DeclineOfferParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); !errors.Is(err, domain.ErrApplicationOfferConflict) {
		t.Fatal("declined intermediate", err)
	}
	if _, err = f.repo.SignContract(t.Context(), model.SignContractParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); !errors.Is(err, domain.ErrApplicationSignConflict) {
		t.Fatal("signed intermediate", err)
	}
	// A bank-confirmed acceptance from before migration remains signable.
	f.project(t, 2, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_FORMALIZING, StageLabel: "Accepted legacy"})
	if _, err = f.repo.SignContract(t.Context(), model.SignContractParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); err != nil {
		t.Fatal("accepted legacy cannot sign", err)
	}
}

func TestCounterofferWaitingStripsEnrichmentAndKeepsCancellation(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	attachCounterofferPartner(t, f)
	offer := counterofferFixtureOffer(f)
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_OFFER_AVAILABLE, StageLabel: "Legacy", ActiveOffer: offer})
	// Intentionally invalid old enrichment must be discarded before any parsing.
	f.project(t, 2, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION, StageLabel: "leak", PublicReason: "private", NextAction: "SIGN", ActiveOffer: offer, AssessmentJson: []byte("invalid old assessment")})
	got, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || got.Offer != nil || got.Form != nil || got.DraftFields != nil || got.InfoRequest != nil || got.PublicReason != nil || got.RequirementsPlan != nil || len(got.Documents) > 0 || len(got.Securities) > 0 || got.StageLabel != "Условия согласовываются" || !slices.Equal(got.AllowedActions, []string{"CANCEL"}) {
		t.Fatal(got, err)
	}
	if _, err = f.repo.CancelApplication(t.Context(), cancellationParams(f)); err != nil {
		t.Fatal("ordinary cancellation lost", err)
	}
}

func TestCounterofferFinalOrdinaryOfferKeepsProvenanceAndBorrowerCommands(t *testing.T) {
	f := newApplicationFixture(t)
	f.submit(t)
	attachCounterofferPartner(t, f)
	offer := counterofferFixtureOffer(f)
	offer.Kind = commonpb.OfferKind_OFFER_KIND_OFFER
	offer.SourceCounteroffer = &commonpb.CounterofferSource{NegotiationId: uuid.NewString(), ProposalVersion: 2, DecisionId: uuid.NewString()}
	f.project(t, 1, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_OFFER_AVAILABLE, StageLabel: "Final offer", ActiveOffer: offer})
	got, err := f.repo.Get(t.Context(), f.params.OrgID, f.draft.ID)
	if err != nil || got.Offer == nil || got.Offer.SourceCounteroffer == nil || got.Offer.SourceCounteroffer.NegotiationId.String() != offer.SourceCounteroffer.NegotiationId || !slices.Contains(got.AllowedActions, "ACCEPT_OFFER") {
		t.Fatal(got, err)
	}
	hash := sha256.Sum256([]byte("accept-final"))
	id := uuid.MustParse(offer.OfferId)
	if _, err = f.repo.AcceptOffer(t.Context(), model.AcceptOfferParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); err != nil {
		t.Fatal(err)
	}
	f.project(t, 2, &eventspb.ApplicationPublicStatePublished{Status: eventspb.ClientStatus_CLIENT_STATUS_FORMALIZING, StageLabel: "Accepted final"})
	if _, err = f.repo.SignContract(t.Context(), model.SignContractParams{OrgID: f.params.OrgID, UserID: f.params.UserID, ApplicationID: f.draft.ID, OfferID: id, IdempotencyID: uuid.New(), RequestHash: hash[:]}); err != nil {
		t.Fatal(err)
	}
}
