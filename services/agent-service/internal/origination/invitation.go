package origination

import (
	"context"
	"crypto/sha256"
	"errors"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
)

func (h *Handler) issue(c *call) (result, error) {
	d, err := c.editing()
	if err != nil {
		return result{}, err
	}
	if d.Draft.ProductId == nil {
		return result{}, rule
	}
	var inn, name, originator string
	if err = c.tx.QueryRow(c.ctx, `SELECT p.inn,p.details->>'company_name',COALESCE(m.display_name,m.agent_id::text) FROM partner_prospects p JOIN settlement_members m ON m.partner_id=p.partner_id AND m.agent_id=$2 WHERE p.id=$1 FOR SHARE OF p`, c.kase.ProspectId, c.kase.OriginatingAgentId).Scan(&inn, &name, &originator); err != nil {
		return result{}, err
	}
	if err = validateDraft(d, inn); err != nil {
		return result{}, err
	}
	if _, err = c.tx.Exec(c.ctx, "UPDATE partner_invitations SET status='REVOKED',version=version+1 WHERE case_id=$1 AND status='PENDING'", c.kase.Id); err != nil {
		return result{}, err
	}
	inv := partner.Invitation{Id: uuid.New(), CaseId: c.kase.Id, Status: partner.InvitationStatusPENDING, Version: 1, DossierVersion: d.Version, ExpiresAt: time.Now().UTC().Truncate(time.Microsecond).Add(24 * time.Hour)}
	review := partner.BorrowerReview{
		Invitation: inv, CompanyName: name, Inn: inn, PartnerName: c.account.LegalName, OriginatorName: originator, ConsentVersion: 1,
		ConsentText: "Разрешаю передать банку указанную версию досье моей компании. Отмеченные приватные документы и ответы передаю напрямую. Помощь агента разрешаю только для выбранных позиций.", Dossier: d,
	}
	token, err := h.sign.InvitationToken(inv.Id.String())
	if err != nil {
		return result{}, unavailable
	}
	hash := sha256.Sum256([]byte(token))
	_, err = c.tx.Exec(c.ctx, "INSERT INTO partner_invitations(id,case_id,token_hash,snapshot,status,expires_at) VALUES($1,$2,$3,$4,'PENDING',$5)", inv.Id, c.kase.Id, hash[:], review, inv.ExpiresAt)
	if err != nil {
		return result{}, err
	}
	_, err = c.tx.Exec(c.ctx, "UPDATE partner_cases SET invitation_id=$2,status='AWAITING_CLIENT',version=version+1,updated_at=now() WHERE id=$1", c.kase.Id, inv.Id)
	return jsonResult(201, inv.Version, partner.IssuedInvitation{Invitation: inv, InvitationToken: token}), err
}

type sealed struct {
	review                partner.BorrowerReview
	org, user, assignment *uuid.UUID
	fixed                 *time.Time
	tariff                *partner.Tariff
}

func readSealed(ctx context.Context, tx pgx.Tx, id, caseID uuid.UUID) (sealed, error) {
	var s sealed
	var status partner.InvitationStatus
	var version int64
	var feedback *string
	var link *partner.CaseLink
	err := tx.QueryRow(ctx, `SELECT i.snapshot,i.status,i.version,i.feedback,i.org_id,i.user_id,i.assignment_id,i.fixed_at,i.tariff,c.link FROM partner_invitations i JOIN partner_cases c ON c.id=i.case_id WHERE i.id=$1 AND i.case_id=$2 FOR UPDATE OF i`, id, caseID).Scan(&s.review, &status, &version, &feedback, &s.org, &s.user, &s.assignment, &s.fixed, &s.tariff, &link)
	if err != nil {
		return s, err
	}
	inv := &s.review.Invitation
	if status == partner.InvitationStatusPENDING && !time.Now().Before(inv.ExpiresAt) {
		status = partner.InvitationStatusEXPIRED
	}
	inv.Status = status
	inv.Version = version
	inv.Comment = feedback
	if status == partner.InvitationStatusLINKED {
		inv.Link = link
	}
	return s, nil
}

func invitationID(c *call) (uuid.UUID, error) {
	id, err := uuid.Parse(c.PathValue("invitation_id"))
	if err != nil {
		return uuid.Nil, missing
	}
	return id, nil
}

func (h *Handler) invitation(c *call) (result, error) {
	id, err := invitationID(c)
	if err != nil {
		return result{}, err
	}
	s, err := readSealed(c.ctx, c.tx, id, c.kase.Id)
	inv := s.review.Invitation
	return jsonResult(200, inv.Version, inv), err
}

func (h *Handler) revoke(c *call) (result, error) {
	id, err := invitationID(c)
	if err != nil {
		return result{}, err
	}
	s, err := readSealed(c.ctx, c.tx, id, c.kase.Id)
	if err != nil {
		return result{}, err
	}
	inv := s.review.Invitation
	if c.expected != inv.Version || inv.Status != partner.InvitationStatusPENDING {
		return result{}, conflict
	}
	inv.Status = partner.InvitationStatusREVOKED
	inv.Version++
	if _, err = c.tx.Exec(c.ctx, "UPDATE partner_invitations SET status='REVOKED',version=version+1 WHERE id=$1", id); err != nil {
		return result{}, err
	}
	_, err = c.tx.Exec(c.ctx, "UPDATE partner_cases SET status='IN_PROGRESS',version=version+1,updated_at=now() WHERE id=$1", c.kase.Id)
	return jsonResult(200, inv.Version, inv), err
}

// Lock case before invitation, the same order as every agent-side edit.
func (c *call) sealed(id uuid.UUID) (sealed, error) {
	var caseID uuid.UUID
	err := c.tx.QueryRow(c.ctx, "SELECT c.id FROM partner_cases c JOIN partner_invitations i ON i.case_id=c.id WHERE i.id=$1 FOR UPDATE OF c", id).Scan(&caseID)
	if err != nil {
		return sealed{}, err
	}
	return readSealed(c.ctx, c.tx, id, caseID)
}

func (h *Handler) bound(c *call) (sealed, error) {
	id, err := invitationID(c)
	if err != nil {
		return sealed{}, err
	}
	s, err := c.sealed(id)
	if err != nil {
		return s, err
	}
	if s.review.Inn != c.borrower.VerifiedInn || s.user == nil || s.org == nil || *s.user != c.borrower.UserId || *s.org != c.borrower.OrgId {
		return s, missing
	}
	switch s.review.Invitation.Status {
	case partner.InvitationStatusEXPIRED:
		return s, failure{410, "INVITATION_EXPIRED"}
	case partner.InvitationStatusREVOKED:
		return s, missing
	}
	return s, nil
}

func (h *Handler) resolve(c *call) (result, error) {
	var body partner.InternalResolve
	if decode(c.raw, &body) != nil || body.InvitationToken == nil || len(*body.InvitationToken) < 32 || len(*body.InvitationToken) > 256 {
		return result{}, invalid
	}
	hash := sha256.Sum256([]byte(*body.InvitationToken))
	var id uuid.UUID
	if err := c.tx.QueryRow(c.ctx, "SELECT id FROM partner_invitations WHERE token_hash=$1", hash[:]).Scan(&id); err != nil {
		return result{}, err
	}
	s, err := c.sealed(id)
	if err != nil {
		return result{}, err
	}
	if s.review.Inn != c.borrower.VerifiedInn || s.user != nil && (*s.user != c.borrower.UserId || s.org == nil || *s.org != c.borrower.OrgId) {
		return result{}, missing
	}
	if s.review.Invitation.Status == partner.InvitationStatusEXPIRED {
		return result{}, failure{410, "INVITATION_EXPIRED"}
	}
	if s.review.Invitation.Status != partner.InvitationStatusPENDING {
		return result{}, missing
	}
	if s.user == nil {
		_, err = c.tx.Exec(c.ctx, "UPDATE partner_invitations SET user_id=$2,org_id=$3 WHERE id=$1", id, c.actor, c.borrower.OrgId)
		if err != nil {
			return result{}, err
		}
	}
	return jsonResult(200, s.review.Invitation.Version, s.review), nil
}

func (h *Handler) review(c *call) (result, error) {
	var req partner.InternalReviewRequest
	if decode(c.raw, &req) != nil {
		return result{}, invalid
	}
	s, err := h.bound(c)
	return jsonResult(200, s.review.Invitation.Version, s.review), err
}

func (h *Handler) readFile(c *call) (result, error) {
	var in partner.InternalFileRequest
	if decode(c.raw, &in) != nil {
		return result{}, invalid
	}
	s, err := h.bound(c)
	if err != nil {
		return result{}, err
	}
	if in.DossierVersion != s.review.Dossier.Version {
		return result{}, missing
	}
	if s.review.Invitation.Status != partner.InvitationStatusPENDING && s.review.Invitation.Status != partner.InvitationStatusLINKING && s.review.Invitation.Status != partner.InvitationStatusLINKED {
		return result{}, missing
	}
	id, err := uuid.Parse(c.PathValue("document_id"))
	if err != nil {
		return result{}, missing
	}
	index := slices.IndexFunc(s.review.Dossier.Documents, func(d common.DocumentMetadata) bool { return d.Id == id })
	if index < 0 {
		return result{}, missing
	}
	f := fileResult{meta: s.review.Dossier.Documents[index]}
	err = c.tx.QueryRow(c.ctx, "SELECT content FROM partner_documents WHERE id=$1 AND case_id=$2", id, s.review.Dossier.CaseId).Scan(&f.content)
	return result{file: &f}, err
}

func allowed(d partner.Dossier, ids *[]partner.CollectionItemKey) ([]string, error) {
	if ids == nil {
		return nil, nil
	}
	if len(*ids) > 100 {
		return nil, rule
	}
	seen := map[string]bool{}
	if d.Draft.RequestFromClient != nil {
		for _, v := range *d.Draft.RequestFromClient {
			seen[v.RequirementId] = true
		}
	}
	for _, id := range *ids {
		if seen[id] || !slices.ContainsFunc(d.CollectionOptions, func(o partner.CollectionOption) bool { return o.Item.RequirementId == id }) {
			return nil, rule
		}
		seen[id] = true
	}
	return *ids, nil
}

func (h *Handler) decision(c *call) (result, error) {
	var b partner.InternalDecision
	if decode(c.raw, &b) != nil {
		return result{}, invalid
	}
	s, err := h.bound(c)
	if err != nil {
		return result{}, err
	}
	inv := s.review.Invitation
	if inv.Status != partner.InvitationStatusPENDING || c.expected != inv.Version || b.Decision.DossierVersion != inv.DossierVersion {
		return result{}, conflict
	}
	status := partner.CaseStatusINPROGRESS
	var assignment *uuid.UUID
	var fixed *time.Time
	var tariff *partner.Tariff
	switch b.Decision.Action {
	case "CONFIRM":
		if b.Decision.ConsentVersion == nil || *b.Decision.ConsentVersion != s.review.ConsentVersion {
			return result{}, rule
		}
		ids, err := allowed(s.review.Dossier, b.Decision.AgentAllowedItems)
		if err != nil {
			return result{}, err
		}
		var agency, origin, assignee uuid.UUID
		if err = c.tx.QueryRow(c.ctx, `SELECT c.partner_id,c.originator,c.assignee FROM partner_cases c JOIN active_partner_members m ON m.partner_id=c.partner_id AND m.agent_id=c.assignee WHERE c.id=$1 AND c.invitation_id=$2 AND c.status='AWAITING_CLIENT' FOR SHARE OF m`, inv.CaseId, inv.Id).Scan(&agency, &origin, &assignee); err != nil {
			return result{}, err
		}
		id := uuid.New()
		assignment = &id
		now := time.Now().UTC().Truncate(time.Microsecond)
		fixed = &now
		snapshot, err := settlement.SnapshotTariff(c.ctx, c.tx, agency.String(), now)
		if err != nil {
			return result{}, err
		}
		tariff = &snapshot
		event := &partnerpb.InvitationConfirmed{InvitationId: inv.Id.String(), CaseId: inv.CaseId.String(), PartnerId: agency.String(), OriginatingAgentId: origin.String(), AssignedAgentId: assignee.String(), OrgId: c.borrower.OrgId.String(), ConfirmedByUserId: c.actor.String(), DossierVersion: inv.DossierVersion, ConsentVersion: s.review.ConsentVersion, ConfirmedAt: timestamppb.New(now), AssignmentId: id.String(), AgentAllowedRequirementIds: ids}
		if c.representation != nil {
			event.ConfirmedByUserId = ""
			event.ActingAgentId = c.actor.String()
			event.RepresentationId = c.representation.Id.String()
			event.RepresentedUserId = c.borrower.UserId.String()
		}
		if err = partnerstream.Enqueue(c.ctx, c.tx, "partner.origination.agent", &partnerpb.PartnerEvent{AggregateId: inv.Id.String(), Payload: &partnerpb.PartnerEvent_InvitationConfirmed{InvitationConfirmed: event}}); err != nil {
			return result{}, err
		}
		inv.Status = partner.InvitationStatusLINKING
		status = partner.CaseStatusLINKING
	case "REQUEST_CHANGES":
		if b.Decision.Comment == nil || strings.TrimSpace(*b.Decision.Comment) == "" {
			return result{}, rule
		}
		inv.Status = partner.InvitationStatusCHANGESREQUESTED
	case "DECLINE":
		inv.Status = partner.InvitationStatusDECLINED
	default:
		return result{}, invalid
	}
	if b.Decision.Comment != nil && len([]rune(*b.Decision.Comment)) > 1000 {
		return result{}, invalid
	}
	inv.Version++
	inv.Comment = b.Decision.Comment
	if _, err = c.tx.Exec(c.ctx, `UPDATE partner_invitations SET status=$2,version=version+1,feedback=$3,assignment_id=$4,fixed_at=$5,tariff=$6 WHERE id=$1`, inv.Id, inv.Status, inv.Comment, assignment, fixed, tariff); err != nil {
		return result{}, err
	}
	_, err = c.tx.Exec(c.ctx, "UPDATE partner_cases SET status=$2,version=version+1,updated_at=now() WHERE id=$1", inv.CaseId, status)
	return jsonResult(202, inv.Version, inv), err
}

func (h *Handler) Consume(ctx context.Context, e *partnerpb.PartnerEvent) error {
	id, err := uuid.Parse(e.GetAggregateId())
	if err != nil {
		return err
	}
	return pgx.BeginFunc(ctx, h.db, func(tx pgx.Tx) error {
		c := call{ctx: ctx, tx: tx}
		s, err := c.sealed(id)
		if errors.Is(err, pgx.ErrNoRows) && e.GetCaseLinked() != nil {
			// A settlement-only installation may have linked cases before local invitations existed.
			return h.wallet.Apply(ctx, tx, e)
		}
		if err != nil {
			return err
		}
		if failed := e.GetCaseLinkFailed(); failed != nil {
			return recordLinkFailure(ctx, tx, s.review.Invitation, failed)
		}
		linked := e.GetCaseLinked()
		if linked == nil {
			return errors.New("unexpected origination reply")
		}
		return h.recordLink(ctx, tx, s, linked)
	})
}

func recordLinkFailure(ctx context.Context, tx pgx.Tx, inv partner.Invitation, failed *partnerpb.PartnerCaseLinkFailed) error {
	if failed.InvitationId != inv.Id.String() || failed.CaseId != inv.CaseId.String() || failed.DossierVersion != inv.DossierVersion {
		return errors.New("invalid link failure")
	}
	if inv.Status == partner.InvitationStatusCHANGESREQUESTED {
		return nil
	}
	if inv.Status != partner.InvitationStatusLINKING {
		return errors.New("unexpected link failure")
	}
	if _, err := tx.Exec(ctx, "UPDATE partner_invitations SET version=version+1,status='CHANGES_REQUESTED',feedback=$2 WHERE id=$1", inv.Id, failed.PublicReason); err != nil {
		return err
	}
	_, err := tx.Exec(ctx, "UPDATE partner_cases SET status='IN_PROGRESS',version=version+1,updated_at=now() WHERE id=$1", inv.CaseId)
	return err
}

func (h *Handler) recordLink(ctx context.Context, tx pgx.Tx, s sealed, linked *partnerpb.PartnerCaseLinked) error {
	inv := s.review.Invitation
	a, g, scope := linked.Attribution, linked.Grant, linked.Assistance
	if s.org == nil || s.assignment == nil || s.fixed == nil || linked.InvitationId != inv.Id.String() || a.GetCaseId() != inv.CaseId.String() || a.GetChannel() != partnerpb.Attribution_AGENT || !a.GetFixedAt().AsTime().Equal(*s.fixed) || g.GetAssignmentId() != s.assignment.String() || scope.GetOrgId() != s.org.String() || g.GetOrgId() != s.org.String() || g.GetAssistanceId() != scope.GetAssistanceId() || a.GetApplicationId() != scope.GetScope().GetApplicationId() || a.GetApplicationId() != g.GetScope().GetApplicationId() {
		return errors.New("invalid linked case scope")
	}
	app, e1 := uuid.Parse(a.ApplicationId)
	aid, e2 := uuid.Parse(scope.AssistanceId)
	grant, e3 := uuid.Parse(g.GetGrantId())
	if e1 != nil || e2 != nil || e3 != nil {
		return errors.New("invalid linked case identifiers")
	}
	if inv.Status == partner.InvitationStatusLINKED && inv.Link != nil && inv.Link.ApplicationId == app && inv.Link.AssistanceId == aid {
		return nil
	}
	if inv.Status != partner.InvitationStatusLINKING {
		return errors.New("unexpected linked case state")
	}
	link := partner.CaseLink{OrgId: *s.org, ApplicationId: app, AssignmentId: *s.assignment, AssistanceId: aid}
	tag, err := tx.Exec(ctx, `UPDATE partner_cases SET status='LINKED',version=version+1,link=$2,grant_id=$3,updated_at=now() WHERE id=$1 AND invitation_id=$4 AND partner_id=$5 AND originator=$6 AND assignee=$7`, inv.CaseId, link, grant, inv.Id, a.PartnerId, a.OriginatingAgentId, g.AgentId)
	if err != nil {
		return err
	}
	if tag.RowsAffected() != 1 {
		return errors.New("linked case attribution mismatch")
	}
	if s.tariff == nil {
		return errors.New("missing confirmed tariff")
	}
	var expectedFunding int64
	if fields := s.review.Dossier.Draft.Fields; fields != nil && fields.Amount != nil {
		expectedFunding = fields.Amount.AmountKopecks
	}
	if err = h.wallet.LinkConfirmed(ctx, tx, a, *s.tariff, expectedFunding); err != nil {
		return err
	}
	_, err = tx.Exec(ctx, "UPDATE partner_invitations SET status='LINKED',version=version+1 WHERE id=$1", inv.Id)
	return err
}
