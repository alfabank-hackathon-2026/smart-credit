// settlement-demo-fixture prepares confirmed commercial origin, never ledger or payment facts.
package main

import (
	"context"
	"flag"
	"fmt"
	"os"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"google.golang.org/protobuf/types/known/timestamppb"

	partnerpb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/partner"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/settlement"
)

func main() {
	if err := run(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run() error {
	enabled := flag.Bool("demo", false, "explicitly authorize disposable demo fixtures")
	partnerID := flag.String("partner-id", "", "contracting partner UUID")
	caseID := flag.String("case-id", "", "confirmed case UUID")
	app := flag.String("application", "", "linked application UUID")
	origin := flag.String("originating-agent-id", "", "originating member UUID")
	manager := flag.String("manager-id", "", "manager UUID (defaults to origin)")
	fixed := flag.String("fixed-at", "", "commercial confirmation RFC3339 time")
	previous := flag.Int("previous-month-companies", 5, "prepared historical distinct financed companies")
	amount := flag.Int64("expected-funding", 100000000, "indicative principal in kopecks")
	flag.Parse()
	if !*enabled {
		return fmt.Errorf("requires -demo for a disposable demo database")
	}
	for _, id := range []string{*partnerID, *caseID, *app, *origin} {
		if parsed, err := uuid.Parse(id); err != nil || parsed == uuid.Nil {
			return fmt.Errorf("valid partner, case, application and originating-agent IDs required")
		}
	}
	if *manager == "" {
		*manager = *origin
	}
	if _, err := uuid.Parse(*manager); err != nil {
		return err
	}
	at, err := time.Parse(time.RFC3339, *fixed)
	if err != nil {
		return err
	}
	if *previous < 0 || *previous > 100 || *amount < 0 {
		return fmt.Errorf("invalid fixture limits")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	db, err := pgxpool.New(ctx, os.Getenv("AGENT_DATABASE_URL"))
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.Begin(ctx)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback(ctx) }()
	if _, err := tx.Exec(ctx, `INSERT INTO settlement_partners(id,legal_name) VALUES($1,'Demo contracting agency') ON CONFLICT DO NOTHING`, *partnerID); err != nil {
		return err
	}
	for _, entry := range []struct{ id, role string }{{*origin, "MEMBER"}, {*manager, "MANAGER"}} {
		if _, err := tx.Exec(ctx, `INSERT INTO settlement_members(partner_id,agent_id,role,active) VALUES($1,$2,$3,true) ON CONFLICT(partner_id,agent_id) DO UPDATE SET role=EXCLUDED.role,active=true`, *partnerID, entry.id, entry.role); err != nil {
			return err
		}
	}
	local := at.In(time.FixedZone("Europe/Moscow", 10800))
	monthStart := time.Date(local.Year(), local.Month(), 1, 0, 0, 0, 0, local.Location()).AddDate(0, -1, 0)
	for i := 0; i < *previous; i++ {
		if _, err := tx.Exec(ctx, `INSERT INTO settlement_financed_companies(partner_id,borrower_key,first_financed_on) VALUES($1,$2,$3) ON CONFLICT DO NOTHING`, *partnerID, fmt.Sprintf("prepared-history-%s-%s-%d", *partnerID, monthStart.Format("2006-01"), i), monthStart.AddDate(0, 0, i)); err != nil {
			return err
		}
	}
	s := settlement.New(db)
	if err := s.ConfirmAttribution(ctx, tx, &partnerpb.Attribution{ApplicationId: *app, CaseId: *caseID, PartnerId: *partnerID, OriginatingAgentId: *origin, FixedAt: timestamppb.New(at), Channel: partnerpb.Attribution_AGENT}); err != nil {
		return err
	}
	if _, err := tx.Exec(ctx, `UPDATE settlement_attributions SET expected_funding=$2 WHERE application_id=$1`, *app, *amount); err != nil {
		return err
	}
	if err := tx.Commit(ctx); err != nil {
		return err
	}
	fmt.Println("Prepared confirmed attribution and historical tier inputs; ledger and payouts are event-driven.")
	return nil
}
