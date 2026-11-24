package outbox

import (
	"errors"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/testutil"
)

func TestLoanOutboxRolloutAndOrdering(t *testing.T) {
	ctx := t.Context()
	db := testutil.Postgres(t)
	orgID, aggregateID := uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `
		INSERT INTO companies (org_id, inn, name, okved, registered_at, revenue_12m_kopecks, profit_12m_kopecks, obligations_kopecks)
		VALUES ($1, '7707083893', 'Test', '62.01', '2020-01-02', 100, 10, 0)`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO applications (id, org_id, client_user_id, product_id, product_version, product_snapshot, company_snapshot)
		VALUES ($1, $2, $3, $4, 1, '{}', '{}')`, aggregateID, orgID, uuid.New(), uuid.New()); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO client_loans (id, application_id, org_id, bank_version, status, opened_at, loan, history)
		VALUES ($1, $1, $2, 1, 'ACTIVE', now(), '{}', '{}')`, aggregateID, orgID); err != nil {
		t.Fatal(err)
	}
	appEvent, loanFirst, loanSecond := uuid.New(), uuid.New(), uuid.New()
	if _, err := db.Exec(ctx, `
		INSERT INTO outbox (event_id, aggregate_id, aggregate_version, event_type, payload)
		VALUES ($1, $2, 1, 'ApplicationSubmitted', $3)`, appEvent, aggregateID, []byte{1}); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(ctx, `
		INSERT INTO outbox (event_id, aggregate_type, aggregate_id, aggregate_version, event_type, payload, created_at)
		VALUES ($1, 'Loan', $3, 1, 'TrancheRequested', $4, now() - interval '1 minute'),
		       ($2, 'Loan', $3, 2, 'RepaymentRequested', $4, now() - interval '2 minutes')`,
		loanFirst, loanSecond, aggregateID, []byte{1}); err != nil {
		t.Fatal(err)
	}

	worker := Worker{db: db}
	claim := func(want uuid.UUID) {
		t.Helper()
		item, err := worker.claim(ctx)
		if item.eventID != want || err != nil {
			t.Fatalf("claim event %s: got %s, err=%v", want, item.eventID, err)
		}
	}
	assertWaiting := func() {
		t.Helper()
		if _, err := worker.claim(ctx); !errors.Is(err, pgx.ErrNoRows) {
			t.Fatalf("expected no claimable events: %v", err)
		}
	}
	claim(appEvent)
	assertWaiting()
	worker.loanEventsEnabled = true
	claim(loanFirst)
	assertWaiting()
	if _, err := db.Exec(ctx, `UPDATE outbox SET published_at = now(), lease_until = NULL WHERE event_id = $1`, loanFirst); err != nil {
		t.Fatal(err)
	}
	claim(loanSecond)
}
