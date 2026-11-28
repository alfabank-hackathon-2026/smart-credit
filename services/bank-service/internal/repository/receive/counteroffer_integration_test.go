package receiverepository

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

// Legacy AVAILABLE counters need protection before any mass migration, even
// when the client has not received the new waiting state yet. Existing accepted
// counters retain their previous signing workflow.
func TestLegacyAgentCounterCannotBeAcceptedOrDeclined(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := context.Background()
	pool, err := pgxpool.New(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, scenario := range []struct{ action, attribution string }{
		{"OfferAccepted", "case"},
		{"OfferDeclined", "case"},
		{"OfferAccepted", "registry"},
		{"OfferDeclined", "registry"},
	} {
		t.Run(scenario.action+"/"+scenario.attribution, func(t *testing.T) {
			tx, err := pool.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(ctx) }()
			app, product, decision, offer := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			if _, err = tx.Exec(ctx, insertOfferCaseTestQuery, app, uuid.New(), uuid.New(), product, "COUNTER_OFFER"); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, insertOfferDecisionTestQuery, decision, app); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, insertOfferTestQuery, offer, app, decision, "COUNTER_OFFER", product, time.Now().Add(time.Hour), time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			if scenario.attribution == "case" {
				_, err = tx.Exec(ctx, `UPDATE cases SET partner_attribution='{"channel":"AGENT"}'::jsonb WHERE id=$1`, app)
			} else {
				_, err = tx.Exec(ctx, `INSERT INTO bank_partner_attributions(application_id,attribution,borrower_key,eligible) VALUES($1,'{"channel":"AGENT"}'::jsonb,$2,false)`, app, uuid.NewString())
			}
			if err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, "SAVEPOINT rejected_counter"); err != nil {
				t.Fatal(err)
			}
			in := receive.Input{EventID: uuid.New(), ApplicationID: app, AggregateVersion: 3, OfferAction: scenario.action, OfferID: offer}
			if applied, err := New(tx).Apply(ctx, in); applied || !errors.Is(err, ErrOfferResponseConflict) {
				t.Fatalf("agent counter response = %v, %v", applied, err)
			}
			if _, err = tx.Exec(ctx, "ROLLBACK TO SAVEPOINT rejected_counter"); err != nil {
				t.Fatal(err)
			}
			var status string
			if err = tx.QueryRow(ctx, "SELECT status FROM offers WHERE id=$1", offer).Scan(&status); err != nil || status != "AVAILABLE" {
				t.Fatalf("offer mutated: %s, %v", status, err)
			}
			var n int
			if err = tx.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1", app.String()).Scan(&n); err != nil || n != 0 {
				t.Fatalf("public event emitted for forbidden response: %d, %v", n, err)
			}
			// Attribution, rather than a transient grant or the COUNTER kind alone,
			// chooses the workflow. The same response remains valid for direct cases.
			if _, err = tx.Exec(ctx, "UPDATE cases SET partner_attribution=NULL WHERE id=$1", app); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(ctx, "DELETE FROM bank_partner_attributions WHERE application_id=$1", app); err != nil {
				t.Fatal(err)
			}
			if applied, err := New(tx).Apply(ctx, in); err != nil || !applied {
				t.Fatalf("direct counter response = %v, %v", applied, err)
			}
		})
	}
}

func TestNegotiationCanBeCancelled(t *testing.T) {
	if !cancellableStatus("AGENT_NEGOTIATION") {
		t.Fatal("client must retain cancellation during negotiation")
	}
}
