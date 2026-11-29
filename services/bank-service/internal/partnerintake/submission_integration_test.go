package partnerintake_test

import (
	"context"
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	commonpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/common"
	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/partnerintake"
	receiverepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/receive"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/settlement"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

func partnerSubmission() (receive.Input, *partnerpb.PartnerEvent) {
	app, org, product := uuid.New(), uuid.New(), uuid.New()
	a := &partnerpb.Attribution{ApplicationId: app.String(), CaseId: uuid.NewString(), PartnerId: uuid.NewString(), OriginatingAgentId: uuid.NewString(), FixedAt: timestamppb.Now(), Channel: partnerpb.Attribution_AGENT}
	input := receive.Input{
		EventID: uuid.New(), ApplicationID: app, AggregateVersion: 1, OrgID: org, ClientUserID: uuid.New(), ProductID: product, ProductVersion: 1,
		CompanyINN: "7707083893", CompanyName: "Test", CompanyJSON: []byte(`{"inn":"7707083893","name":"Test"}`), FormJSON: []byte(`{}`), DocumentsJSON: []byte(`[]`), AmountKopecks: 1000, TermMonths: 12, PurposeTag: "WORKING_CAPITAL", PartnerAttribution: a, SubmissionChannel: "AGENT",
	}
	early := &partnerpb.PartnerIntakeSubmitted{Attribution: a, OrgId: org.String(), ProductId: product.String(), ProductVersion: 1, DossierVersion: 1, Company: &commonpb.CompanySnapshot{Inn: input.CompanyINN}}
	return input, &partnerpb.PartnerEvent{AggregateId: app.String(), Payload: &partnerpb.PartnerEvent_IntakeSubmitted{IntakeSubmitted: early}}
}

func applySubmission(ctx context.Context, db *pgxpool.Pool, input receive.Input) error {
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error { _, err := receiverepo.New(tx).Apply(ctx, input); return err })
}

func TestQualificationAcrossIntakeAndFormalSubmission(t *testing.T) {
	db := setupDatabase(t)
	ctx := t.Context()
	early := partnerintake.New(db)
	for _, order := range []string{"intake first", "submission first"} {
		t.Run(order, func(t *testing.T) {
			input, event := partnerSubmission()
			actions := []func() error{func() error { return early.Handle(ctx, event) }, func() error { return applySubmission(ctx, db, input) }}
			if order == "submission first" {
				actions[0], actions[1] = actions[1], actions[0]
			}
			for range 2 {
				for _, act := range actions {
					if err := act(); err != nil {
						t.Fatal(err)
					}
				}
			}
			var origin, borrower string
			var qualifications, privateFinancialEvents int
			err := db.QueryRow(ctx, `SELECT c.partner_attribution->>'originating_agent_id',a.borrower_key,
   (SELECT count(*) FROM partner_event_outbox WHERE aggregate_id=$1::text AND topic='partner.settlements.bank'),
   (SELECT count(*) FROM partner_stream_outbox WHERE aggregate_id=$1::uuid AND topic='partner.settlements.bank')
   FROM cases c JOIN bank_partner_attributions a ON a.application_id=c.id AND a.org_id=c.org_id WHERE c.id=$1::uuid`, input.ApplicationID.String()).Scan(&origin, &borrower, &qualifications, &privateFinancialEvents)
			if err != nil || origin != input.PartnerAttribution.OriginatingAgentId || borrower != settlement.BorrowerKey(input.CompanyINN) || qualifications != 1 || privateFinancialEvents != 0 {
				t.Fatalf("wrong joined attribution or event count: qualifications=%d duplicate stream=%d err=%v", qualifications, privateFinancialEvents, err)
			}
		})
	}
	t.Run("direct case stays direct", func(t *testing.T) {
		input, event := partnerSubmission()
		input.PartnerAttribution = nil
		input.SubmissionChannel = "DIRECT"
		if err := applySubmission(ctx, db, input); err != nil {
			t.Fatal(err)
		}
		if err := early.Handle(ctx, event); err == nil {
			t.Fatal("direct application accepted an unrelated late intake")
		}
	})
	t.Run("conflicting formal borrower", func(t *testing.T) {
		input, event := partnerSubmission()
		if err := early.Handle(ctx, event); err != nil {
			t.Fatal(err)
		}
		wrong := input
		wrong.OrgID = uuid.New()
		if err := applySubmission(ctx, db, wrong); err == nil {
			t.Fatal("foreign organization inherited attribution")
		}
		wrong = input
		wrong.CompanyINN = "7810755500"
		if err := applySubmission(ctx, db, wrong); err == nil {
			t.Fatal("changed borrower key accepted")
		}
		wrong = input
		wrong.PartnerAttribution = nil
		if err := applySubmission(ctx, db, wrong); err == nil {
			t.Fatal("confirmed origin lost")
		}
		if err := applySubmission(ctx, db, input); err != nil {
			t.Fatal(err)
		}
	})
}

func TestLegacyWithdrawalForOrdinaryRequestDoesNotBlockIntake(t *testing.T) {
	ctx := t.Context()
	db := setupDatabase(t)
	repo := partnerintake.New(db)
	input, intake := partnerSubmission()
	if err := repo.Handle(ctx, intake); err != nil {
		t.Fatal(err)
	}
	if err := applySubmission(ctx, db, input); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `INSERT INTO info_requests(id,case_id,message,requirements,required_fields,required_document_types,status)
	 VALUES ($1,$2,'Example','[{"id":"annual-report"}]',ARRAY['APPLICATION_AMOUNT'],ARRAY['BANK_STATEMENT'],'FULFILLED')`, uuid.New(), input.ApplicationID); err != nil {
		t.Fatal(err)
	}
	routing := &partnerpb.CollectionRouted{ApplicationId: input.ApplicationID.String(), RequestRevision: 1, TaskVersion: 3, Recipient: partnerpb.CollectionRouted_BORROWER_DIRECT}
	event := &partnerpb.PartnerEvent{AggregateId: routing.ApplicationId, Payload: &partnerpb.PartnerEvent_CollectionRouted{CollectionRouted: routing}}
	for _, key := range []string{"annual-report", "field:APPLICATION_AMOUNT", "document:BANK_STATEMENT"} {
		routing.RequirementId = key
		for range 2 {
			if err := repo.Handle(ctx, event); err != nil {
				t.Fatal(err)
			}
		}
	}
	routing.RequirementId = "unknown"
	if err := repo.Handle(ctx, event); !errors.Is(err, partnerintake.ErrNotFound) {
		t.Fatalf("unknown intake task: %v", err)
	}
	routing.RequirementId, routing.Recipient = "annual-report", partnerpb.CollectionRouted_ASSIGNED_AGENT
	if err := repo.Handle(ctx, event); !errors.Is(err, partnerintake.ErrNotFound) {
		t.Fatalf("unexpected agent route: %v", err)
	}
}
