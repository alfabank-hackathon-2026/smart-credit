package receiverepository

import (
	"os"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
	disbursementrepository "github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/repository/disbursement"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/usecase/case/receive"
)

func TestAgentOfferAndSkippedCommandAuditIdentity(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	for _, action := range []string{"OfferAccepted", "OfferDeclined", "skip"} {
		t.Run(action, func(t *testing.T) {
			tx, err := pool.Begin(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(t.Context()) }()
			app, product, decision, offer := uuid.New(), uuid.New(), uuid.New(), uuid.New()
			if _, err = tx.Exec(t.Context(), insertOfferCaseTestQuery, app, uuid.New(), uuid.New(), product, "OFFER"); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(t.Context(), insertOfferDecisionTestQuery, decision, app); err != nil {
				t.Fatal(err)
			}
			if _, err = tx.Exec(t.Context(), insertOfferTestQuery, offer, app, decision, "OFFER", product, time.Now().Add(time.Hour), time.Now().Add(-time.Hour)); err != nil {
				t.Fatal(err)
			}
			actor := &eventspb.CommandActor{UserId: uuid.NewString(), Role: "AGENT", RepresentationId: uuid.NewString(), AssignmentId: uuid.NewString(), GrantId: uuid.NewString(), PartnerId: uuid.NewString()}
			in := receive.Input{Actor: actor, EventID: uuid.New(), ApplicationID: app, AggregateVersion: 3, OfferAction: action, OfferID: offer}
			repo := New(tx)
			for attempt := range 2 {
				if action == "skip" {
					if err = repo.Skip(t.Context(), in, "stale offer"); err != nil {
						t.Fatal(err)
					}
				} else {
					applied, e := repo.Apply(t.Context(), in)
					if e != nil || applied != (attempt == 0) {
						t.Fatalf("Apply = %v %v", applied, e)
					}
				}
			}
			assertAgentCommandAudit(t, tx, in)
		})
	}
}

func assertAgentCommandAudit(t *testing.T, tx pgx.Tx, in receive.Input) {
	t.Helper()
	var role string
	var id uuid.UUID
	var details map[string]any
	if err := tx.QueryRow(t.Context(), `SELECT actor_type,actor_id,details FROM audit_log WHERE case_id=$1 AND details->>'event_id'=$2`, in.ApplicationID, in.EventID.String()).Scan(&role, &id, &details); err != nil {
		t.Fatal(err)
	}
	if role != "AGENT" || id.String() != in.Actor.UserId || details["representation_id"] != in.Actor.RepresentationId || details["assignment_id"] != in.Actor.AssignmentId || details["grant_id"] != in.Actor.GrantId || details["partner_id"] != in.Actor.PartnerId {
		t.Fatalf("agent command audit lost identity: %s %s %v", role, id, details)
	}
	var n int
	if err := tx.QueryRow(t.Context(), `SELECT count(*) FROM audit_log WHERE case_id=$1 AND details->>'event_id'=$2`, in.ApplicationID, in.EventID.String()).Scan(&n); err != nil || n != 1 {
		t.Fatalf("audit duplicate: %d %v", n, err)
	}
}

// The bank receives an already authorized agent acceptance; signing remains a
// separate client event and only the normal bank worker records disbursement.
func TestAgentAcceptanceThenClientSignatureAndBankDisbursement(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	pool, err := pgxpool.New(t.Context(), dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer pool.Close()
	tx, err := pool.Begin(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(t.Context()) }()
	app, user, product, decision, offer := uuid.New(), uuid.New(), uuid.New(), uuid.New(), uuid.New()
	if _, err = tx.Exec(t.Context(), insertOfferCaseTestQuery, app, uuid.New(), user, product, "OFFER"); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), insertOfferDecisionTestQuery, decision, app); err != nil {
		t.Fatal(err)
	}
	if _, err = tx.Exec(t.Context(), insertOfferTestQuery, offer, app, decision, "OFFER", product, time.Now().Add(time.Hour), time.Now().Add(-time.Hour)); err != nil {
		t.Fatal(err)
	}
	actor := &eventspb.CommandActor{UserId: uuid.NewString(), Role: "AGENT", RepresentationId: uuid.NewString(), AssignmentId: uuid.NewString(), GrantId: uuid.NewString(), PartnerId: uuid.NewString()}
	accept := receive.Input{Actor: actor, EventID: uuid.New(), ApplicationID: app, AggregateVersion: 3, OfferAction: "OfferAccepted", OfferID: offer}
	repo := New(tx)
	for attempt := range 2 {
		applied, e := repo.Apply(t.Context(), accept)
		if e != nil || applied != (attempt == 0) {
			t.Fatalf("accept = %v %v", applied, e)
		}
	}
	assertAgentCommandAudit(t, tx, accept)
	signed := receive.Input{EventID: uuid.New(), ApplicationID: app, AggregateVersion: 4, OfferAction: "ContractSigned", OfferID: offer, SignedAt: time.Now().UTC()}
	for attempt := range 2 {
		applied, e := repo.Apply(t.Context(), signed)
		if e != nil || applied != (attempt == 0) {
			t.Fatalf("signature = %v %v", applied, e)
		}
	}
	var status string
	if err = tx.QueryRow(t.Context(), `SELECT status FROM cases WHERE id=$1`, app).Scan(&status); err != nil || status != "SIGNING" {
		t.Fatalf("signature must not mean disbursement: %s %v", status, err)
	}
	var signatureRole string
	var signatureUser uuid.UUID
	if err = tx.QueryRow(t.Context(), `SELECT actor_type,actor_id FROM audit_log WHERE case_id=$1 AND action='CONTRACT_SIGNED'`, app).Scan(&signatureRole, &signatureUser); err != nil || signatureRole != "CLIENT" || signatureUser != user {
		t.Fatalf("signature actor = %s %s %v", signatureRole, signatureUser, err)
	}
	worker := disbursementrepository.New(tx, transaction.New(tx))
	for range 2 {
		if _, err = worker.RunOnce(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	if err = tx.QueryRow(t.Context(), `SELECT status FROM cases WHERE id=$1`, app).Scan(&status); err != nil || status != "DISBURSED" {
		t.Fatalf("bank disbursement = %s %v", status, err)
	}
	for _, q := range []string{
		`SELECT count(*) FROM loans WHERE application_id=$1`,
		`SELECT count(*) FROM loan_transactions t JOIN loans l ON l.id=t.loan_id WHERE l.application_id=$1 AND t.kind='DISBURSEMENT'`,
		`SELECT count(*) FROM audit_log WHERE case_id=$1 AND action='LOAN_DISBURSED' AND actor_type='SYSTEM'`,
	} {
		var n int
		if err = tx.QueryRow(t.Context(), q, app).Scan(&n); err != nil || n != 1 {
			t.Fatalf("exactly one disbursement fact: %d %v", n, err)
		}
	}
}
