package assistancerepository_test

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/domain"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/model"
	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/repository/coins"
)

func coinFact(stage string, basis domain.AssistanceMilestone, offset time.Duration) domain.AssistanceMilestone {
	basis.Stage, basis.ResourceID = stage, uuid.New()
	basis.OccurredAt = basis.OccurredAt.Add(offset)
	return basis
}

func TestCoinLedgerReplayAndOwnershipIntegration(t *testing.T) {
	db := database(t, true)
	event := fixture(t)
	uc := receiver(db, nil)
	ctx := t.Context()
	ledger := coins.New(db)
	agent, client, app := uuid.New(), uuid.New(), uuid.New()
	base := domain.AssistanceMilestone{
		ApplicationID: app, AgentID: agent, AssignmentID: uuid.New(), GrantID: uuid.New(), GrantVersion: 1,
		ConfirmedBy: &client, OccurredAt: event.Snapshot.CreatedAt.Add(time.Second),
	}
	prepare := coinFact("RECOMMENDATION_ACCEPTED", base, 0)
	submit := coinFact("APPLICATION_SUBMITTED", base, time.Second)
	terminal := coinFact("APPLICATION_DISBURSED", base, 2*time.Second)
	terminal.ConfirmedBy = nil
	event.Snapshot.Scope.ApplicationID = &app
	event.Snapshot.Milestones = []domain.AssistanceMilestone{prepare, submit, coinFact("INFO_PROVIDED", base, time.Second), coinFact("APPLICATION_TERMINAL", base, 2*time.Second)}
	seal(t, &event)
	apply(t, uc, event, model.OutcomeApplied)
	apply(t, uc, event, model.OutcomeDuplicate)
	project := func(items ...domain.AssistanceMilestone) {
		event.Metadata.ID = uuid.New()
		event.Snapshot.ClientEventVersion++
		event.Snapshot.Milestones = append(event.Snapshot.Milestones, items...)
		seal(t, &event)
		apply(t, uc, event, model.OutcomeApplied)
	}
	other := coinFact("APPLICATION_REJECTED", base, time.Second)
	other.AgentID = uuid.New()
	project(other)
	page, err := ledger.List(ctx, agent, nil, 1)
	if err != nil || page.Balance != 60 || len(page.Entries) != 1 || page.Entries[0].Reason != "PREPARED_APPLICATION_SUBMITTED" || page.Next != nil {
		t.Fatalf("submission page = %+v, err = %v", page, err)
	}

	event.Snapshot.Lifecycle = "CLOSED"
	closed := terminal.OccurredAt.Add(time.Second)
	reason := domain.ReasonApplicationTerminal
	event.Snapshot.ClosedAt, event.Snapshot.CloseReason = &closed, &reason
	project(terminal)
	project(coinFact("APPLICATION_REJECTED", base, 3*time.Second))
	page, err = ledger.List(ctx, agent, nil, 1)
	if err != nil || page.Balance != 100 || len(page.Entries) != 1 || page.Entries[0].Reason != "LOAN_DISBURSED" || page.Next == nil {
		t.Fatalf("terminal page = %+v, err = %v", page, err)
	}
	cursor := uuid.MustParse(*page.Next)
	next, err := ledger.List(ctx, agent, &cursor, 1)
	if err != nil || next.Balance != 100 || next.Next != nil || len(next.Entries) != 1 || next.Entries[0].Amount != 60 || next.Entries[0].ApplicationID != app || next.Entries[0].AssistanceID != event.Snapshot.ID {
		t.Fatalf("second page = %+v, err = %v", next, err)
	}
	if _, err := ledger.List(ctx, other.AgentID, &cursor, 1); !errors.Is(err, domain.ErrInvalidAssignmentQuery) {
		t.Fatalf("foreign cursor = %v", err)
	}
	foreign, err := ledger.List(ctx, other.AgentID, nil, 1)
	if err != nil || foreign.Balance != 0 || len(foreign.Entries) != 0 {
		t.Fatalf("foreign ledger = %+v, err = %v", foreign, err)
	}
	if _, err := db.Exec(ctx, "UPDATE agent_coin_ledger SET reason = reason WHERE id=$1", cursor); err == nil {
		t.Fatal("accepted rewrite of a coin entry")
	}
	if _, err := db.Exec(ctx, "DELETE FROM agent_coin_ledger WHERE id=$1", cursor); err == nil {
		t.Fatal("accepted deletion of a coin entry")
	}

	// A new, valid cycle for the same application cannot pay a second agent.
	reassigned := fixture(t)
	secondAgent := uuid.New()
	reassigned.Snapshot.Scope.ApplicationID = &app
	base.AgentID, base.AssignmentID, base.GrantID = secondAgent, uuid.New(), uuid.New()
	base.OccurredAt = reassigned.Snapshot.CreatedAt.Add(time.Second)
	reassigned.Snapshot.Milestones = []domain.AssistanceMilestone{
		coinFact("PACKAGE_APPLIED", base, 0),
		coinFact("APPLICATION_SUBMITTED", base, time.Second), coinFact("APPLICATION_REJECTED", base, 2*time.Second),
	}
	seal(t, &reassigned)
	apply(t, uc, reassigned, model.OutcomeApplied)
	foreign, err = ledger.List(ctx, secondAgent, nil, 100)
	if err != nil || foreign.Balance != 0 || len(foreign.Entries) != 0 {
		t.Fatalf("duplicate reward after reassignment = %+v, err = %v", foreign, err)
	}
}

func TestCoinLedgerBackfillAndEligibilityIntegration(t *testing.T) {
	db := database(t, true)
	script, err := os.ReadFile("../../../migrations/00005_coin_ledger.sql")
	if err != nil {
		t.Fatal(err)
	}
	up, down, _ := strings.Cut(string(script), "-- +goose Down")
	exec(t, db, down)
	agent, client := uuid.New(), uuid.New()
	uc := receiver(db, nil)
	for _, stage := range []string{"prepared", "no_contribution", "late", "unconfirmed", "cancelled", "different_grant", "unconfirmed_submit"} {
		e := fixture(t)
		app := uuid.New()
		e.Snapshot.Scope.ApplicationID = &app
		base := domain.AssistanceMilestone{
			ApplicationID: app, AgentID: agent, AssignmentID: uuid.New(), GrantID: uuid.New(), GrantVersion: 1,
			ConfirmedBy: &client, OccurredAt: e.Snapshot.CreatedAt.Add(time.Second),
		}
		sub := coinFact("APPLICATION_SUBMITTED", base, time.Second)
		accepted := coinFact("PACKAGE_APPLIED", base, 0)
		if stage == "different_grant" {
			accepted.GrantID = uuid.New()
		}
		if stage == "late" {
			accepted.OccurredAt = sub.OccurredAt.Add(time.Second)
		}
		if stage == "unconfirmed" {
			accepted.ConfirmedBy = nil
		}
		if stage == "unconfirmed_submit" {
			sub.ConfirmedBy = nil
		}
		if stage != "no_contribution" {
			e.Snapshot.Milestones = append(e.Snapshot.Milestones, accepted)
		}
		e.Snapshot.Milestones = append(e.Snapshot.Milestones, sub)
		e.Snapshot.Milestones = append(e.Snapshot.Milestones, coinFact("APPLICATION_REJECTED", base, 3*time.Second))
		if stage == "cancelled" {
			e = cancelled(t, e)
		}
		seal(t, &e)
		apply(t, uc, e, model.OutcomeApplied)
	}

	exec(t, db, up)
	p, err := coins.New(db).List(t.Context(), agent, nil, 100)
	if err != nil || p.Balance != 160 || len(p.Entries) != 3 {
		t.Fatalf("backfilled ledger = %+v, err = %v", p, err)
	}
	var rejected int
	for _, item := range p.Entries {
		if item.Reason == "APPLICATION_REJECTED" {
			rejected++
		}
	}
	if rejected != 1 {
		t.Fatalf("got %d rejection rewards", rejected)
	}
}
