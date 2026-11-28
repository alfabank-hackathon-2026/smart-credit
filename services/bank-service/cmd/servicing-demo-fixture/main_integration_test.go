package main

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/demodata"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	loanrepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
	receiverepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/receive"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

// Run against a migrated bank database. The entire exercise is rolled back.
func TestPrepareSignedContractAndPreserveSubsequentPayment(t *testing.T) {
	url := os.Getenv("BANK_DATABASE_URL")
	if url == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	db, err := pgx.Connect(ctx, url)
	if err != nil {
		t.Fatal("could not connect to bank database")
	}
	defer db.Close(ctx)
	tx, err := db.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() {
		if err := tx.Rollback(ctx); err != nil {
			t.Error(err)
		}
	}()
	var profile demodata.ServicingProfile
	for _, p := range demodata.ServicingProfiles() {
		if p.ID == "scheduled-due" {
			profile = p
		}
	}
	app, offer := acceptedApplication(t, ctx, tx, profile)
	if err := prepare(ctx, tx, app, profile); err == nil {
		t.Fatal("an unsigned contract must not be prepared")
	}
	now, err := loanrepo.New(tx).Now(ctx)
	if err != nil {
		t.Fatal(err)
	}
	sign := receive.Input{EventID: uuid.New(), ApplicationID: app, AggregateVersion: 2, OfferAction: "ContractSigned", OfferID: offer, SignedAt: now}
	if applied, err := receiverepo.New(tx).Apply(ctx, sign); err != nil || !applied {
		t.Fatalf("sign contract: applied=%t, err=%v", applied, err)
	}
	wrong := profile
	wrong.Number++
	if err := prepare(ctx, tx, app, wrong); err == nil {
		t.Fatal("an application belonging to another profile must not be prepared")
	}
	if err := prepare(ctx, tx, app, profile); err != nil {
		t.Fatal(err)
	}
	var id uuid.UUID
	if err := tx.QueryRow(ctx, "SELECT loan_id FROM cases WHERE id=$1 AND status='DISBURSED'", app).Scan(&id); err != nil {
		t.Fatal(err)
	}
	repo := loanrepo.New(tx)
	s, err := repo.Load(ctx, id, true)
	if err != nil {
		t.Fatal(err)
	}
	if err := verifyScenario(s, profile.ID, now, s.Loan.Interest.Amount); err != nil {
		t.Fatal(err)
	}
	s.Loan.Version++
	if err := repo.Save(ctx, s, "TEST_SCHEDULED_PAYMENT", profile.UserID(), app.String()); err != nil {
		t.Fatal(err)
	}
	if err := prepare(ctx, tx, app, profile); err != nil {
		t.Fatalf("replay after repayment: %v", err)
	}
	if _, err := tx.Exec(ctx, "SET CONSTRAINTS ALL IMMEDIATE"); err != nil {
		t.Fatal(err)
	}
	var audit, snapshots, repayments, schedule int
	if err := tx.QueryRow(ctx, `SELECT
		(SELECT count(*) FROM loan_audit WHERE loan_id=$1 AND action='DEMO_SERVICING_scheduled-due'),
		(SELECT count(*) FROM loan_outbox WHERE aggregate_id=$1::uuid::text),
		(SELECT count(*) FROM loan_transactions WHERE loan_id=$1 AND kind='REPAYMENT'),
		(SELECT count(*) FROM loan_schedule WHERE loan_id=$1)`, id).Scan(&audit, &snapshots, &repayments, &schedule); err != nil {
		t.Fatal(err)
	}
	if audit != 1 || snapshots != 3 || repayments != 1 || schedule != 12 {
		t.Fatalf("audit=%d snapshots=%d repayments=%d schedule=%d", audit, snapshots, repayments, schedule)
	}
}

func acceptedApplication(t *testing.T, ctx context.Context, tx pgx.Tx, p demodata.ServicingProfile) (uuid.UUID, uuid.UUID) {
	t.Helper()
	app, offer, product, decision := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	_, err := tx.Exec(ctx, `INSERT INTO cases(id,org_id,client_user_id,product_id,product_version,product_name,
		company_inn,company_name,company_snapshot,application_snapshot,requested_amount_kopecks,
		requested_term_months,purpose_tag,status,client_event_version)
		VALUES ($1,$2,$3,$4,1,'Loan',$5,$6,'{}','{}',100000000,12,'WORKING_CAPITAL','OFFER_ACCEPTED',1)`,
		app, p.OrganizationID(), p.UserID(), product, p.INN, p.Name)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := tx.Exec(ctx, "INSERT INTO decisions(id,case_id,actor_type,outcome) VALUES($1,$2,'SYSTEM','APPROVE')", decision, app); err != nil {
		t.Fatal(err)
	}
	terms := domain.SingleTerms()
	deadline := domain.Day(time.Now().UTC().AddDate(0, 0, 1))
	terms.Mode, terms.Deadline = domain.ModeLine, &deadline
	raw, err := json.Marshal(terms)
	if err != nil {
		t.Fatal(err)
	}
	_, err = tx.Exec(ctx, `INSERT INTO offers(id,case_id,decision_id,kind,product_id,product_version,
		product_name,amount_kopecks,term_months,rate_bps,status,created_at,accepted_at,expires_at,credit_terms)
		VALUES($1,$2,$3,'OFFER',$4,1,'Loan',100000000,12,1800,'ACCEPTED',now()-interval '2 minutes',
		       now()-interval '1 minute',now()+interval '1 day',$5)`, offer, app, decision, product, raw)
	if err != nil {
		t.Fatal(err)
	}
	return app, offer
}
