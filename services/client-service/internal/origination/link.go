package origination

import (
	"context"
	"errors"
	"math"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/types/known/timestamppb"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/api/common"
	api "github.com/alfabank-hackathon-2026/smart-credit/pkg/api/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnercheck"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/partnerstream"
	"github.com/alfabank-hackathon-2026/smart-credit/pkg/requirements"
	assist "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/assistance"
	cpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	pb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/profile"
	apprepo "github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/repository/application"
)

const (
	intakeClient = "partner.intake.client"
	originClient = "partner.origination.client"
	IntakeBank   = "partner.intake.bank"
	OriginAgent  = "partner.origination.agent"
)

var badDossier = problem{422, "DOSSIER_INVALID"}

func (s *Service) HandleEvent(ctx context.Context, e *pb.PartnerEvent) error {
	if e.GetCounterofferStatePublished() != nil || e.GetCounterofferAvailabilityChanged() != nil {
		return s.HandleCounteroffer(ctx, e)
	}
	if c := e.GetCollectionRequested(); c != nil && c.ApplicationId == e.AggregateId {
		return s.request(ctx, c)
	}
	f := e.GetInvitationConfirmed()
	if f == nil || f.InvitationId != e.AggregateId {
		return errors.New("unexpected partner event")
	}
	if err := validateInvitationIdentity(f); err != nil {
		return err
	}
	// Prepare private objects before taking the linking transaction. This also
	// works with a one-connection pool; interrupted staging is cleaned by the
	// document worker. A concurrent confirmation still links exactly once.
	var alreadyLinked bool
	if err := s.db.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE invitation_id=$1) OR EXISTS(SELECT 1 FROM partner_link_failures WHERE invitation_id=$1)`, f.InvitationId).Scan(&alreadyLinked); err != nil || alreadyLinked {
		return err
	}
	view, objects, preparationError := s.prepare(ctx, f)
	return pgx.BeginFunc(ctx, s.db, func(tx pgx.Tx) error {
		if _, err := tx.Exec(ctx, "SELECT pg_advisory_xact_lock(hashtextextended($1, 0))", f.InvitationId); err != nil {
			return err
		}
		var done bool
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM partner_applications WHERE invitation_id=$1) OR EXISTS(SELECT 1 FROM partner_link_failures WHERE invitation_id=$1)`, f.InvitationId).Scan(&done); err != nil || done {
			return err
		}
		err := pgx.BeginFunc(ctx, tx, func(inner pgx.Tx) error {
			if preparationError != nil {
				return preparationError
			}
			return s.link(ctx, inner, f, view, objects)
		})
		// Ordinary application validation is deterministic for this sealed
		// dossier. Publish the failure so the agent can correct and re-invite.
		var validation *requirements.RuleError
		if errors.As(err, &validation) || errors.Is(err, domain.ErrInvalidApplication) || errors.Is(err, domain.ErrInvalidApplicationPatch) ||
			errors.Is(err, domain.ErrInvalidCompanyProfile) || errors.Is(err, domain.ErrProfileIdentityImmutable) {
			err = badDossier
		}
		var p problem
		if err == nil || !errors.As(err, &p) || (p.status != 422 && p != forbidden && p.status != 404 && p.status != 410) {
			return err
		}
		if _, err = tx.Exec(ctx, `INSERT INTO partner_link_failures VALUES($1,$2)`, f.InvitationId, p.code); err != nil {
			return err
		}
		failed := &pb.PartnerCaseLinkFailed{InvitationId: f.InvitationId, CaseId: f.CaseId, DossierVersion: f.DossierVersion, IssueCode: p.code, PublicReason: "Проверьте версию папки, сведения о компании и повторите приглашение."}
		return partnerstream.Enqueue(ctx, tx, originClient, &pb.PartnerEvent{AggregateId: f.InvitationId, Payload: &pb.PartnerEvent_CaseLinkFailed{CaseLinkFailed: failed}})
	})
}

func (s *Service) prepare(ctx context.Context, f *pb.InvitationConfirmed) (api.BorrowerReview, map[uuid.UUID]string, error) {
	var view api.BorrowerReview
	b, err := s.borrower(ctx, model.Principal{OrgID: uuid.MustParse(f.OrgId), UserID: uuid.MustParse(representedUser(f))})
	if err != nil {
		return view, nil, err
	}
	invitation := uuid.MustParse(f.InvitationId)
	view, err = s.review(ctx, invitation, b)
	if err != nil {
		return view, nil, err
	}
	d := view.Dossier
	if d.CaseId.String() != f.CaseId || view.Invitation.Id != invitation || view.Invitation.CaseId != d.CaseId || view.Invitation.DossierVersion != f.DossierVersion || d.Version != f.DossierVersion || view.Inn != b.VerifiedInn || d.Draft.ProductId == nil || d.Draft.ProductVersion == nil {
		return view, nil, badDossier
	}
	objects := make(map[uuid.UUID]string, len(d.Documents))
	for _, doc := range d.Documents {
		data, err := s.file(ctx, invitation, doc.Id, b, d.Version)
		if err != nil {
			return view, nil, err
		}
		if !matchesPDF(doc, data) || objects[doc.Id] != "" {
			return view, nil, badDossier
		}
		objects[doc.Id], err = s.stage(ctx, d.CaseId, doc, data)
		if err != nil {
			return view, nil, err
		}
	}
	return view, objects, nil
}

func (s *Service) link(ctx context.Context, tx pgx.Tx, f *pb.InvitationConfirmed, view api.BorrowerReview, objects map[uuid.UUID]string) error {
	b := api.VerifiedBorrower{OrgId: uuid.MustParse(f.OrgId), UserId: uuid.MustParse(representedUser(f))}
	err := tx.QueryRow(ctx, `SELECT m.verified_inn FROM borrower_mandates m JOIN companies c ON c.org_id=m.org_id AND c.inn=m.verified_inn WHERE m.org_id=$1 AND m.user_id=$2 AND m.revoked_at IS NULL FOR SHARE OF m`, b.OrgId, b.UserId).Scan(&b.VerifiedInn)
	if errors.Is(err, pgx.ErrNoRows) {
		return forbidden
	}
	if err != nil {
		return err
	}
	invitation := uuid.MustParse(f.InvitationId)
	d := view.Dossier
	draft := d.Draft
	if view.Inn != b.VerifiedInn {
		return badDossier
	}
	actorID, err := linkedActor(ctx, tx, f, b, d)
	if err != nil {
		return err
	}
	appRepo := apprepo.New(apprepo.Adapt(tx), s.store)
	app, err := appRepo.Create(ctx, model.CreateApplicationParams{ActorType: commandRole(f), OrgID: b.OrgId, UserID: actorID, ProductID: *draft.ProductId, IdempotencyID: invitation})
	if errors.Is(err, domain.ErrProductNotFound) {
		return badDossier
	}
	if err != nil {
		return err
	}
	if app.ProductVersion != *draft.ProductVersion {
		return badDossier
	}

	need, assistance, request, grant := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err = tx.Exec(ctx, `INSERT INTO credit_needs(id,org_id,source_application_id,source_application_version,product_id) VALUES($1,$2,$3,$4,$5)`, need, b.OrgId, app.ID, app.Version, app.ProductID)
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO client_assistances(id,request_id,org_id,need_id,application_id,requested_by,consent_version,created_at) VALUES($1,$2,$3,$4,$5,$6,$7,$8)`, assistance, request, b.OrgId, need, app.ID, actorID, f.ConsentVersion, f.ConfirmedAt.AsTime())
	if err != nil {
		return err
	}
	_, err = tx.Exec(ctx, `INSERT INTO client_assistance_grants(id,assistance_id,assignment_id,agent_id,org_id,need_id,application_id) VALUES($1,$2,$3,$4,$5,$6,$7)`, grant, assistance, f.AssignmentId, f.AssignedAgentId, b.OrgId, need, app.ID)
	if err != nil {
		return err
	}

	attribution := &pb.Attribution{CaseId: f.CaseId, ApplicationId: app.ID.String(), PartnerId: f.PartnerId, OriginatingAgentId: f.OriginatingAgentId, FixedAt: f.ConfirmedAt, Channel: pb.Attribution_AGENT}
	form, err := formProto(draft.Fields)
	if err != nil {
		return err
	}
	intake := &pb.PartnerIntakeSubmitted{Attribution: attribution, OrgId: f.OrgId, ProductId: app.ProductID.String(), ProductVersion: app.ProductVersion, DossierVersion: d.Version, SuppliedForm: form}
	direct, err := freezeIntakeChecklist(intake, d, f.AgentAllowedRequirementIds)
	if err != nil {
		return err
	}
	allowed := append([]string{}, f.AgentAllowedRequirementIds...)
	if f.RepresentationId != "" {
		if err = tx.QueryRow(ctx, `SELECT allowed_items FROM agent_representations WHERE id=$1`, f.RepresentationId).Scan(&allowed); err != nil {
			return err
		}
		allowed = slices.DeleteFunc(allowed, func(id string) bool { return slices.Contains(direct, id) })
	}
	_, err = tx.Exec(ctx, `INSERT INTO partner_applications(application_id,case_id,invitation_id,org_id,partner_id,originator_id,fixed_at,dossier_version,assistance_id,direct_items,allowed_items)
        VALUES($1,$2,$3,$4,$5,$6,$7,$8,$9,$10,$11)`, app.ID, f.CaseId, invitation, b.OrgId, f.PartnerId, f.OriginatingAgentId, f.ConfirmedAt.AsTime(), d.Version, assistance, direct, allowed)
	if err != nil {
		return err
	}
	if f.RepresentationId != "" {
		if _, err = tx.Exec(ctx, `UPDATE partner_applications SET representation_id=$2 WHERE application_id=$1`, app.ID, f.RepresentationId); err != nil {
			return err
		}
	}
	for _, doc := range d.Documents {
		key := objects[doc.Id]
		applicationDoc := applicationDocument(doc, d.CollectionOptions)
		if err = s.attach(ctx, tx, app.ID, actorID, applicationDoc, key, nil, nil); err != nil {
			return err
		}
		intake.SuppliedDocuments = append(intake.SuppliedDocuments, documentProto(doc))
	}
	// A staged financing request may reference its own supporting PDFs.
	if draft.Fields != nil {
		patch := formPatch(draft.Fields)
		if err := domain.ValidateApplicationPatch(patch); err != nil {
			return badDossier
		}
		if patch.Company != nil && patch.Company.INN != b.VerifiedInn {
			return badDossier
		}
		app, err = appRepo.Update(ctx, model.UpdateApplicationParams{OrgID: b.OrgId, ApplicationID: app.ID, ExpectedVersion: app.Version, Patch: patch})
		if err != nil {
			return err
		}
	}

	intake.Company = profile.ToProto(app.Company)
	_, err = tx.Exec(ctx, `UPDATE credit_needs n SET source_application_version=a.version,
		purpose=a.purpose_tag,purpose_description=nullif(a.purpose_description,''),requested_amount_kopecks=a.requested_amount_kopecks,
		requested_term_months=a.requested_term_months FROM applications a WHERE n.id=$1 AND a.id=$2`, need, app.ID)
	if err != nil {
		return err
	}
	aid := app.ID.String()
	scope := &assist.Scope{NeedId: need.String(), ApplicationId: &aid}
	linked := &pb.PartnerCaseLinked{
		InvitationId: f.InvitationId, Attribution: attribution,
		Assistance: &assist.AssistanceSnapshot{AssistanceId: assistance.String(), AssistanceRequestId: request.String(), OrgId: f.OrgId, Scope: scope, RequestVersion: 1, ConsentVersion: f.ConsentVersion, Lifecycle: assist.AssistanceLifecycle_ASSISTANCE_LIFECYCLE_OPEN, CreatedAt: f.ConfirmedAt},
		Grant:      &assist.GrantSnapshot{GrantId: grant.String(), GrantVersion: 1, AssistanceId: assistance.String(), AssistanceRequestId: request.String(), OrgId: f.OrgId, Scope: scope, AssignmentId: f.AssignmentId, AgentId: f.AssignedAgentId, ActivatedAt: timestamppb.Now(), Status: assist.GrantStatus_GRANT_STATUS_ACTIVE},
	}
	if err = partnerstream.Enqueue(ctx, tx, originClient, &pb.PartnerEvent{AggregateId: f.InvitationId, Payload: &pb.PartnerEvent_CaseLinked{CaseLinked: linked}}); err != nil {
		return err
	}
	if f.ActingAgentId != "" {
		// Formal submission uses the ordinary financial validation and durable
		// application outbox in the same transaction as linking the dossier.
		if _, err = appRepo.Submit(ctx, model.SubmitApplicationParams{ActorType: roleAgent, OrgID: b.OrgId, UserID: actorID, ApplicationID: app.ID, IdempotencyID: invitation}); err != nil {
			return err
		}
	}
	return partnerstream.Enqueue(ctx, tx, intakeClient, &pb.PartnerEvent{AggregateId: aid, Payload: &pb.PartnerEvent_IntakeSubmitted{IntakeSubmitted: intake}})
}

func formPatch(f *common.ApplicationFormPatch) model.ApplicationPatch {
	p := model.ApplicationPatch{TermMonths: f.TermMonths, PurposeDescription: f.PurposeDescription, CreditRequest: f.CreditRequest}
	if f.Amount != nil {
		p.AmountCurrency = string(f.Amount.Currency)
		p.AmountKopecks = &f.Amount.AmountKopecks
	}
	if f.Purpose != nil {
		v := string(*f.Purpose)
		p.Purpose = &v
	}
	if f.Company != nil {
		v := profile.FromHTTP(*f.Company)
		p.Company = &v
	}
	return p
}

func formProto(f *common.ApplicationFormPatch) (*cpb.ApplicationForm, error) {
	if f == nil {
		return nil, nil
	}
	p := &cpb.ApplicationForm{}
	if f.Amount != nil {
		p.Amount = &cpb.Money{AmountKopecks: f.Amount.AmountKopecks, Currency: string(f.Amount.Currency)}
	}
	if f.TermMonths != nil {
		months := *f.TermMonths
		if months < 1 || months > math.MaxInt32 {
			return nil, badDossier
		}
		p.TermMonths = int32(months)
	}
	if f.Purpose != nil {
		p.Purpose = cpb.PurposeTag(cpb.PurposeTag_value["PURPOSE_TAG_"+string(*f.Purpose)])
	}
	if f.PurposeDescription != nil {
		p.PurposeDescription = *f.PurposeDescription
	}
	if f.CreditRequest != nil {
		p.CreditRequest = apprepo.CreditRequestProto(f.CreditRequest)
	}
	return p, nil
}

func freezeIntakeChecklist(intake *pb.PartnerIntakeSubmitted, d api.Dossier, allowed []string) ([]string, error) {
	known := map[string]bool{}
	for _, option := range d.CollectionOptions {
		selector, err := partnercheck.ToProto(option.Item)
		if err != nil || known[option.Item.RequirementId] {
			return nil, badDossier
		}
		known[option.Item.RequirementId] = true
		intake.CollectionOptions = append(intake.CollectionOptions, selector)
	}
	for _, id := range allowed {
		if len(known) > 0 && !known[id] {
			return nil, badDossier
		}
	}
	direct := []string{}
	if d.Draft.RequestFromClient != nil {
		for _, item := range *d.Draft.RequestFromClient {
			selector, err := partnercheck.ToProto(item)
			if err != nil {
				return nil, badDossier
			}
			if (len(known) > 0 && !known[item.RequirementId]) || slices.Contains(allowed, item.RequirementId) || slices.Contains(direct, item.RequirementId) {
				return nil, badDossier
			}
			intake.RequestFromClient = append(intake.RequestFromClient, selector)
			direct = append(direct, item.RequirementId)
		}
	}
	return direct, nil
}

func applicationDocument(doc common.DocumentMetadata, options []api.CollectionOption) common.DocumentMetadata {
	// The early bank handoff carries the original sealed metadata. The ordinary
	// application binds coverage to a checklist key when the file covers it.
	applicationDoc := doc
	if doc.CoveragePeriod != nil && doc.RequirementId == nil {
		applicationDoc.CoveragePeriod = nil
		for _, option := range options {
			item := option.Item
			if item.DocumentType != nil && *item.DocumentType == doc.DocumentType && item.Period != nil &&
				!doc.CoveragePeriod.From.After(item.Period.From.Time) && !doc.CoveragePeriod.To.Before(item.Period.To.Time) {
				applicationDoc.RequirementId = &item.RequirementId
				applicationDoc.CoveragePeriod = doc.CoveragePeriod
				break
			}
		}
	}
	return applicationDoc
}

func representedUser(f *pb.InvitationConfirmed) string {
	if f.ActingAgentId != "" {
		return f.RepresentedUserId
	}
	return f.ConfirmedByUserId
}

func commandRole(f *pb.InvitationConfirmed) string {
	if f.ActingAgentId != "" {
		return roleAgent
	}
	return roleClient
}

func validateInvitationIdentity(f *pb.InvitationConfirmed) error {
	for _, id := range []string{f.InvitationId, f.CaseId, f.OrgId, f.PartnerId, f.OriginatingAgentId, f.AssignedAgentId, f.AssignmentId, representedUser(f)} {
		if _, err := checkedID(id); err != nil {
			return err
		}
	}
	if f.ActingAgentId != "" {
		if f.ActingAgentId != f.AssignedAgentId || f.ConfirmedByUserId != "" {
			return errors.New("invalid agent submission identity")
		}
		if _, err := checkedID(f.RepresentationId); err != nil {
			return err
		}
	} else if f.RepresentationId != "" || f.RepresentedUserId != "" {
		return errors.New("invalid legacy identity")
	}
	if f.ConfirmedAt == nil || f.ConfirmedAt.CheckValid() != nil || f.DossierVersion < 1 || f.ConsentVersion < 1 {
		return errors.New("invalid confirmed invitation")
	}

	return nil
}

func linkedActor(ctx context.Context, tx pgx.Tx, f *pb.InvitationConfirmed, b api.VerifiedBorrower, d api.Dossier) (uuid.UUID, error) {
	actorID := b.UserId
	if f.ActingAgentId != "" {
		if err := lockRepresentation(ctx, tx, uuid.MustParse(f.RepresentationId), b.OrgId, uuid.MustParse(f.PartnerId), uuid.MustParse(f.CaseId)); err != nil {
			return uuid.Nil, err
		}
		var scope []string
		if err := tx.QueryRow(ctx, `SELECT allowed_items FROM agent_representations WHERE id=$1`, f.RepresentationId).Scan(&scope); err != nil {
			return uuid.Nil, err
		}
		for _, id := range f.AgentAllowedRequirementIds {
			permitted := false
			for _, option := range d.CollectionOptions {
				if option.Item.RequirementId == id && partnercheck.Allowed(scope, option.Item) {
					permitted = true
				}
			}
			if !permitted {
				return uuid.Nil, forbidden
			}
		}
		actorID = uuid.MustParse(f.ActingAgentId)
	}

	return actorID, nil
}
