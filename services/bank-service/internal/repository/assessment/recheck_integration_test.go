package assessmentrepository

import (
	"context"
	"os"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"google.golang.org/protobuf/proto"

	eventspb "github.com/alfabank-hackathon-2026/smart-credit/proto/gen/go/events"
	"github.com/alfabank-hackathon-2026/smart-credit/services/bank-service/internal/infra/transaction"
)

// Session-local fixtures exercise the real locking, replay and outbox SQL without
// modifying production cases or requiring financial assessment fixtures.
func TestRecheckNegotiationPostgres(t *testing.T) {
	dsn := os.Getenv("BANK_DATABASE_URL")
	if dsn == "" {
		t.Skip("BANK_DATABASE_URL is not set")
	}
	ctx := t.Context()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close(context.Background()) }()
	tx, err := conn.Begin(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tx.Rollback(context.Background()) }()
	_, err = tx.Exec(ctx, `
 CREATE TEMP TABLE cases(id uuid PRIMARY KEY,version bigint,status text,assignee_id uuid,assessment_generation bigint DEFAULT 1,assessment_as_of timestamptz,assessment_sources jsonb,current_scoring_attempt_id uuid,recommendation text,public_reason text,triggered_rules text[],lease_until timestamptz,next_run_at timestamptz,audit_version bigint DEFAULT 1,updated_at timestamptz,scoring_input_revision bigint DEFAULT 1,loan_id uuid);
 CREATE TEMP TABLE bank_counteroffer_reviews(application_id uuid PRIMARY KEY);
 CREATE TEMP TABLE assessment_commands(case_id uuid,idempotency_key uuid,actor_id uuid,expected_version bigint,generation bigint,PRIMARY KEY(case_id,idempotency_key));
 CREATE TEMP TABLE info_requests(case_id uuid,status text);
 CREATE TEMP TABLE assessments(case_id uuid,input_revision bigint,assessment_generation bigint,public_result bytea);
 CREATE TEMP TABLE application_securities(id uuid,submission jsonb,status text,public_reason text,application_id uuid,position int);
 CREATE TEMP TABLE audit_log(id uuid,case_id uuid,case_version bigint,action text,actor_type text,actor_id uuid,details jsonb);
 CREATE TEMP TABLE outbox(event_id uuid,aggregate_id text,aggregate_version bigint,event_type text,payload bytea,traceparent text,tracestate text)`)
	if err != nil {
		t.Fatal(err)
	}
	repo := New(tx, transaction.New(tx))
	for _, tc := range []struct {
		name, state              string
		wrongActor, wrongVersion bool
		wantErr                  string
	}{
		{name: "negotiation can recheck", state: "AGENT_NEGOTIATION"},
		{name: "expired negotiation in manual review can recheck", state: "MANUAL_REVIEW"},
		{name: "another analyst cannot recheck", state: "AGENT_NEGOTIATION", wrongActor: true, wantErr: "FORBIDDEN"},
		{name: "old version cannot recheck", state: "AGENT_NEGOTIATION", wrongVersion: true, wantErr: "VERSION_CONFLICT"},
		{name: "accepted offer cannot recheck", state: "OFFER_ACCEPTED", wantErr: "VERSION_CONFLICT"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			app, actor, key := uuid.New(), uuid.New(), uuid.New()
			if _, err := tx.Exec(ctx, "INSERT INTO cases(id,version,status,assignee_id) VALUES($1,7,$2,$3)", app, tc.state, actor); err != nil {
				t.Fatal(err)
			}
			if _, err := tx.Exec(ctx, "INSERT INTO bank_counteroffer_reviews VALUES($1)", app); err != nil {
				t.Fatal(err)
			}
			caller := actor
			if tc.wrongActor {
				caller = uuid.New()
			}
			version := int64(7)
			if tc.wrongVersion {
				version = 6
			}
			generation, err := repo.Recheck(ctx, app, caller, key, version)
			if tc.wantErr != "" {
				if err == nil || err.Error() != tc.wantErr {
					t.Fatalf("error=%v want=%s", err, tc.wantErr)
				}
				return
			}
			if err != nil || generation != 2 {
				t.Fatalf("generation=%d error=%v", generation, err)
			}
			var state string
			var cv, gen int64
			if err := tx.QueryRow(ctx, "SELECT status,version,assessment_generation FROM cases WHERE id=$1", app).Scan(&state, &cv, &gen); err != nil {
				t.Fatal(err)
			}
			if state != "VALIDATION" || cv != 8 || gen != 2 {
				t.Fatalf("state=%s version=%d generation=%d", state, cv, gen)
			}
			again, err := repo.Recheck(ctx, app, actor, key, 7)
			if err != nil || again != generation {
				t.Fatalf("replay generation=%d error=%v", again, err)
			}
			var raw []byte
			var count int
			if err := tx.QueryRow(ctx, "SELECT count(*) FROM outbox WHERE aggregate_id=$1", app.String()).Scan(&count); err != nil {
				t.Fatal(err)
			}
			if count != 1 {
				t.Fatalf("outbox count=%d", count)
			}
			if err := tx.QueryRow(ctx, "SELECT payload FROM outbox WHERE aggregate_id=$1", app.String()).Scan(&raw); err != nil {
				t.Fatal(err)
			}
			event := new(eventspb.Event)
			if err := proto.Unmarshal(raw, event); err != nil {
				t.Fatal(err)
			}
			p := event.GetApplicationPublicStatePublished()
			if p.GetStatus() != eventspb.ClientStatus_CLIENT_STATUS_TERMS_NEGOTIATION || p.GetActiveOffer() != nil || p.GetStageLabel() != "Условия согласовываются" || p.GetPublicReason() != "" {
				t.Fatalf("unsafe waiting event=%v", p)
			}
		})
	}
}
