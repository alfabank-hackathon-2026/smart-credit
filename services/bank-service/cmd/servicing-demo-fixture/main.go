// Command servicing-demo-fixture prepares dated servicing examples for signed demo loans.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/demodata"
	domain "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/domain/loan"
	loanrepo "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/loan"
)

func main() {
	scenario := flag.String("scenario", "", "historical servicing profile ID")
	application := flag.String("application", "", "signed application UUID")
	partner := flag.String("partner-id", "", "confirmed contracting partner UUID")
	partnerCase := flag.String("case-id", "", "confirmed originating partner case UUID")
	originator := flag.String("originating-agent-id", "", "originating employee UUID")
	org := flag.String("org-id", "", "prepared borrower organization UUID")
	user := flag.String("client-user-id", "", "prepared borrower director UUID")
	inn := flag.String("inn", "7701234560", "prepared borrower INN")
	fixed := flag.String("fixed-at", "", "RFC3339 confirmation time (default now)")
	flag.Parse()
	if *scenario == "partner-empty" {
		if err := runPartner(*application, *partner, *partnerCase, *originator, *org, *user, *inn, *fixed); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if err := run(*scenario, *application); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(scenario, application string) error {
	app, err := uuid.Parse(application)
	if err != nil || app == uuid.Nil {
		return errors.New("a valid -application UUID is required")
	}
	var profile demodata.ServicingProfile
	for _, p := range demodata.ServicingProfiles() {
		if p.ID == scenario {
			profile = p
			break
		}
	}
	switch scenario {
	case "scheduled-due", "overdue", expiredLine, changedPayoff, finalScheduled:
	default:
		return fmt.Errorf("unsupported historical profile %q", scenario)
	}
	if profile.ID == "" {
		return errors.New("profile missing from servicing manifest")
	}
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		return errors.New("BANK_DATABASE_URL is required")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	db, err := pgx.Connect(ctx, dsn)
	if err != nil {
		// Connection errors may include the supplied connection string.
		return errors.New("cannot connect using BANK_DATABASE_URL")
	}
	defer db.Close(ctx)
	return pgx.BeginFunc(ctx, db, func(tx pgx.Tx) error {
		return prepare(ctx, tx, app, profile)
	})
}

func prepare(ctx context.Context, tx pgx.Tx, app uuid.UUID, profile demodata.ServicingProfile) error {
	var loanID uuid.UUID
	err := tx.QueryRow(ctx, `SELECT c.loan_id FROM cases c
		JOIN offers o ON o.case_id=c.id AND o.status='SIGNED' AND o.signed_at IS NOT NULL
		WHERE c.id=$1 AND c.org_id=$2 AND c.client_user_id=$3 AND c.company_inn=$4
		  AND c.loan_id IS NOT NULL
		  AND EXISTS (SELECT 1 FROM audit_log a WHERE a.case_id=c.id
		    AND a.action='CONTRACT_SIGNED' AND a.actor_type='CLIENT' AND a.actor_id=c.client_user_id
		    AND a.details->>'offer_id'=o.id::text AND (a.details->>'signed_at')::timestamptz=o.signed_at)`,
		app, profile.OrganizationID(), profile.UserID(), profile.INN).Scan(&loanID)
	if errors.Is(err, pgx.ErrNoRows) {
		return errors.New("no contract signed by the registered demo client for this profile and application")
	}
	if err != nil {
		return fmt.Errorf("verify contract signature: %w", err)
	}
	repo := loanrepo.New(tx)
	current, err := repo.Load(ctx, loanID, true)
	if err != nil {
		return err
	}
	action := "DEMO_SERVICING_" + profile.ID
	var prepared bool
	if err := tx.QueryRow(ctx, "SELECT EXISTS (SELECT 1 FROM loan_audit WHERE loan_id=$1 AND action=$2)", loanID, action).Scan(&prepared); err != nil {
		return err
	}
	if prepared {
		return nil
	}
	now, err := repo.Now(ctx)
	if err != nil {
		return err
	}
	if current.Loan.Version != 1 || current.Loan.ApplicationID != app || current.Loan.OrgID != profile.OrganizationID() ||
		current.Loan.Terms.Mode != domain.ModeLine || current.Loan.AsOf != domain.Day(now) ||
		len(current.Tranches)+len(current.Repayments)+len(current.Transactions) != 0 {
		return errors.New("fixture requires a freshly signed credit line with no existing servicing activity")
	}
	next, err := history(current, profile.ID, now)
	if err != nil {
		return err
	}
	// Only an untouched zero-balance schedule can be dated for this exercise.
	// The original offer, signature, audit, and all journal entries are immutable here.
	for i, row := range next.Schedule {
		tag, err := tx.Exec(ctx, `UPDATE loan_schedule SET due_date=$1 WHERE loan_id=$2 AND id=$3
			AND due_date=$4 AND principal_due=0 AND interest_due=0 AND principal_paid=0 AND interest_paid=0`,
			row.Due, loanID, row.ID, current.Schedule[i].Due)
		if err != nil {
			return err
		}
		if tag.RowsAffected() != 1 {
			return errors.New("schedule has already changed")
		}
	}
	next.Loan.Version++
	return repo.Save(ctx, next, action, uuid.Nil, app.String())
}
