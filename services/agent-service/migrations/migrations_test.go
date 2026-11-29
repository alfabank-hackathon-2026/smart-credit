package migrations_test

import (
	"context"
	"errors"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgconn"
	"github.com/jackc/pgx/v5/pgxpool"
)

func migration(t *testing.T) (string, string) {
	t.Helper()
	files, err := os.ReadDir(".")
	if err != nil {
		t.Fatal(err)
	}
	var up, down string
	for _, file := range files {
		if !strings.HasSuffix(file.Name(), ".sql") {
			continue
		}
		contents, err := os.ReadFile(file.Name())
		if err != nil {
			t.Fatal(err)
		}
		migrationUp, migrationDown, ok := strings.Cut(string(contents), "-- +goose Down")
		if !ok {
			t.Fatal("migration must contain Up and Down sections")
		}
		up += migrationUp
		down = migrationDown + down
	}
	return up, down
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AGENT_TEST_DATABASE_URL")

	if dsn == "" {
		t.Skip("set AGENT_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid AGENT_TEST_DATABASE_URL")
	}
	schema := "agent_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	pool, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer pool.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()

		if _, err := pool.Exec(ctx, "DROP SCHEMA IF EXISTS "+pgx.Identifier{schema}.Sanitize()+" CASCADE"); err != nil {
			t.Error(err)
		}
	})

	if _, err := pool.Exec(t.Context(), "CREATE SCHEMA "+pgx.Identifier{schema}.Sanitize()); err != nil {
		t.Fatal(err)
	}
	up, _ := migration(t)

	if _, err := pool.Exec(t.Context(), up); err != nil {
		t.Fatal(err)
	}

	return pool
}

func exec(t *testing.T, db interface {
	Exec(context.Context, string, ...any) (pgconn.CommandTag, error)
}, query string, args ...any,
) {
	t.Helper()

	if _, err := db.Exec(t.Context(), query, args...); err != nil {
		t.Fatal(err)
	}
}

func sqlState(t *testing.T, err error, want string) {
	t.Helper()
	var pgErr *pgconn.PgError

	if !errors.As(err, &pgErr) || pgErr.Code != want {
		t.Fatalf("err=%v, want SQLSTATE %s", err, want)
	}
}

func agent(t *testing.T, db *pgxpool.Pool, capacity int) uuid.UUID {
	t.Helper()
	id := uuid.New()
	exec(t, db, `INSERT INTO agents (id, is_active) VALUES ($1, true)`, id)
	exec(t, db, `INSERT INTO agent_slots (agent_id, slot_no) SELECT $1, generate_series(1, $2::integer)`, id, capacity)

	return id
}

const insertRequest = `INSERT INTO assistance_requests
 (assistance_id, assistance_request_id, org_id, need_id, application_id,
 request_version, consent_version, client_event_version, lifecycle, created_at)
 VALUES ($1, $2, $3, $4, $5, 1, 1, 1, 'OPEN', now())`

func request(t *testing.T, db *pgxpool.Pool, org uuid.UUID, application any) uuid.UUID {
	t.Helper()
	id := uuid.New()
	exec(t, db, insertRequest, id, uuid.New(), org, uuid.New(), application)

	return id
}

const insertAssignment = `INSERT INTO assignments
 (id, assistance_id, assistance_request_id, org_id, need_id, application_id,
 request_version, agent_id, slot_no, status, expires_at, grant_id, grant_version)
 SELECT $1, assistance_id, assistance_request_id, org_id, need_id, application_id,
 request_version, $2, $3, $4, now() + interval '5 minutes',
 CASE WHEN $4 = 'ACTIVE' THEN $5::uuid END,
 CASE WHEN $4 = 'ACTIVE' THEN 1 END
 FROM assistance_requests WHERE assistance_id = $6`

func assignment(t *testing.T, db *pgxpool.Pool, agentID, requestID uuid.UUID, slot any, status string) uuid.UUID {
	t.Helper()
	id := uuid.New()
	exec(t, db, insertAssignment, id, agentID, slot, status, uuid.New(), requestID)

	return id
}

func TestMigrationRoundTrip(t *testing.T) {
	db := database(t)
	agentID := agent(t, db, 5)
	assignment(t, db, agentID, request(t, db, uuid.New(), nil), 1, "OFFERED")
	_, down := migration(t)
	exec(t, db, down)
	var count int

	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()`).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rollback left %d tables: %v", count, err)
	}
	up, _ := migration(t)
	exec(t, db, up)

	var views int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FILTER (WHERE table_type='BASE TABLE'), count(*) FILTER (WHERE table_type='VIEW')
        FROM information_schema.tables WHERE table_schema = current_schema()`).Scan(&count, &views); err != nil || count != 34 || views != 2 {
		t.Fatalf("reapply created %d tables and %d views: %v", count, views, err)
	}
}

func TestUpgradeKeepsWalletIdentityAndLegacyTariff(t *testing.T) {
	db := database(t)
	migrationParts := func(path string) (up, down string) {
		t.Helper()
		b, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		up, down, ok := strings.Cut(string(b), "-- +goose Down")
		if !ok {
			t.Fatal("missing rollback", path)
		}
		return up, down
	}
	originUp, originDown := migrationParts("00008_partner_origination.sql")
	transportUp, transportDown := migrationParts("00009_partner_transport.sql")
	reviewUp, reviewDown := migrationParts("00010_counteroffer_review.sql")
	exec(t, db, reviewDown)
	exec(t, db, transportDown)
	exec(t, db, originDown)
	agency, member, app, subject := uuid.New(), uuid.New(), uuid.New(), uuid.New()
	exec(t, db, "INSERT INTO settlement_partners VALUES($1,'Existing agency')", agency)
	exec(t, db, "INSERT INTO settlement_members(partner_id,agent_id,role) VALUES($1,$2,'MEMBER')", agency, member)
	exec(t, db, `INSERT INTO settlement_attributions(application_id,case_id,partner_id,originating_agent_id,fixed_at,tariff)
		VALUES ($1,$2,$3,$4,now(),'{"rule_version":1,"rate_bps":100,"currency":"RUB","basis":"POSTED_DISBURSEMENT"}')`, app, subject, agency, member)
	exec(t, db, originUp)
	exec(t, db, transportUp)
	exec(t, db, reviewUp)
	var displayName, role string
	if err := db.QueryRow(t.Context(), "SELECT display_name,role FROM active_partner_members WHERE partner_id=$1 AND agent_id=$2", agency, member).Scan(&displayName, &role); err != nil || displayName != member.String() || role != "MEMBER" {
		t.Fatal("preexisting wallet membership lost on upgrade", err)
	}
	exec(t, db, reviewDown)
	exec(t, db, transportDown)
	exec(t, db, originDown)
	var version int
	if err := db.QueryRow(t.Context(), `SELECT (a.tariff->>'rule_version')::int FROM settlement_attributions a
		JOIN settlement_members m ON m.partner_id=a.partner_id AND m.agent_id=a.originating_agent_id
		WHERE a.application_id=$1 AND m.active`, app).Scan(&version); err != nil || version != 1 {
		t.Fatal("rollback changed an existing wallet attribution", err)
	}
}

func TestCapacityIncludesOffersPendingAndActive(t *testing.T) {
	db := database(t)
	agentID, orgID := agent(t, db, 5), uuid.New()
	var first uuid.UUID
	for i, status := range []string{"OFFERED", "PENDING_ACTIVATION", "ACTIVE", "OFFERED", "ACTIVE"} {
		id := assignment(t, db, agentID, request(t, db, orgID, nil), i+1, status)

		if i == 0 {
			first = id
		}
	}
	sixth := request(t, db, orgID, nil)
	for _, tc := range []struct {
		slot any
		code string
	}{{1, "23505"}, {6, "23503"}, {nil, "23514"}} {
		_, err := db.Exec(t.Context(), insertAssignment, uuid.New(), agentID, tc.slot, "OFFERED", uuid.New(), sixth)
		sqlState(t, err, tc.code)
	}
	_, err := db.Exec(t.Context(), `UPDATE assignments SET status = 'DECLINED' WHERE id = $1`, first)
	sqlState(t, err, "23514")
	exec(t, db, `UPDATE assignments SET status = 'DECLINED', reason = 'AGENT_DECLINED', slot_no = NULL WHERE id = $1`, first)
	assignment(t, db, agentID, sixth, 1, "OFFERED")
	exec(t, db, `INSERT INTO agent_slots (agent_id, slot_no) VALUES ($1, 6)`, agentID)
	assignment(t, db, agentID, request(t, db, orgID, nil), 6, "OFFERED")
	_, err = db.Exec(t.Context(), `DELETE FROM agent_slots WHERE agent_id = $1 AND slot_no = 6`, agentID)
	sqlState(t, err, "23503")
}

func TestScopeAndSingleLiveAttempt(t *testing.T) {
	db := database(t)
	orgID, appID := uuid.New(), uuid.New()
	firstAgent, secondAgent := agent(t, db, 5), agent(t, db, 5)
	needOnly := request(t, db, orgID, nil)
	withApp := request(t, db, orgID, appID)
	first := assignment(t, db, firstAgent, needOnly, 1, "OFFERED")
	assignment(t, db, secondAgent, withApp, 1, "OFFERED")
	_, err := db.Exec(t.Context(), insertAssignment, uuid.New(), secondAgent, 2, "OFFERED", uuid.New(), needOnly)
	sqlState(t, err, "23505")
	_, err = db.Exec(t.Context(), insertRequest, uuid.New(), uuid.New(), orgID, uuid.New(), appID)
	sqlState(t, err, "23505")
	_, err = db.Exec(t.Context(), `UPDATE assistance_requests SET need_id = NULL WHERE assistance_id = $1`, needOnly)
	sqlState(t, err, "23502")
	_, err = db.Exec(t.Context(), `UPDATE assignments SET org_id = $1 WHERE id = $2`, uuid.New(), first)
	sqlState(t, err, "23503")
	exec(t, db, `UPDATE assistance_requests SET application_id = $1, request_version = 2, client_event_version = 2 WHERE assistance_id = $2`, uuid.New(), needOnly)
	var count int

	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM assignments WHERE assistance_id = $1 AND slot_no IS NOT NULL`, needOnly).Scan(&count); err != nil || count != 1 {
		t.Fatalf("binding must preserve one reservation: count=%d err=%v", count, err)
	}
}

func TestAssignmentAndLifecycleConstraints(t *testing.T) {
	db := database(t)
	id := assignment(t, db, agent(t, db, 5), request(t, db, uuid.New(), nil), 1, "OFFERED")
	for _, set := range []string{
		"status = 'ACTIVE'", "grant_id = '11111111-1111-1111-1111-111111111111'",
		"grant_id = '11111111-1111-1111-1111-111111111111', grant_version = 1",
		"expires_at = offered_at", "version = 0", "status = 'UNKNOWN'", "slot_no = 0",
	} {
		t.Run(set, func(t *testing.T) {
			_, err := db.Exec(t.Context(), `UPDATE assignments SET `+set+` WHERE id = $1`, id)
			sqlState(t, err, "23514")
		})
	}
	for _, set := range []string{"lifecycle = 'CLOSED'", "request_version = 0", "client_event_version = 0", "need_id = '00000000-0000-0000-0000-000000000000'"} {
		_, err := db.Exec(t.Context(), `UPDATE assistance_requests SET `+set)
		sqlState(t, err, "23514")
	}
	exec(t, db, `UPDATE assignments SET status = 'PENDING_ACTIVATION' WHERE id = $1`, id)
	exec(t, db, `UPDATE assignments SET status = 'ACTIVE', grant_id = $2, grant_version = 1 WHERE id = $1`, id, uuid.New())
}

func TestConcurrentReservation(t *testing.T) {
	for _, commit := range []bool{true, false} {
		name := "rollback permits waiting reservation"

		if commit {
			name = "commit rejects waiting reservation"
		}
		t.Run(name, func(t *testing.T) {
			db := database(t)
			agentID := agent(t, db, 1)
			firstRequest, secondRequest := request(t, db, uuid.New(), nil), request(t, db, uuid.New(), nil)
			ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
			defer cancel()
			tx, err := db.Begin(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = tx.Rollback(context.Background()) }()
			_, err = tx.Exec(ctx, insertAssignment, uuid.New(), agentID, 1, "OFFERED", uuid.New(), firstRequest)
			if err != nil {
				t.Fatal(err)
			}
			conn, err := db.Acquire(ctx)
			if err != nil {
				t.Fatal(err)
			}
			defer conn.Release()
			pid := conn.Conn().PgConn().PID()
			done := make(chan error, 1)
			go func() {
				_, err := conn.Exec(ctx, insertAssignment, uuid.New(), agentID, 1, "OFFERED", uuid.New(), secondRequest)
				done <- err
			}()
			ticker := time.NewTicker(10 * time.Millisecond)
			defer ticker.Stop()
			waiting := false
			for !waiting {
				if err := db.QueryRow(ctx, `SELECT COALESCE(wait_event_type = 'Lock', false) FROM pg_stat_activity WHERE pid = $1`, pid).Scan(&waiting); err != nil {
					t.Fatal(err)
				}

				if !waiting {
					select {
					case err := <-done:
						t.Fatalf("reservation did not wait: %v", err)
					case <-ctx.Done():
						t.Fatal(ctx.Err())
					case <-ticker.C:
					}
				}
			}

			if commit {
				err = tx.Commit(ctx)
			} else {
				err = tx.Rollback(ctx)
			}

			if err != nil {
				t.Fatal(err)
			}
			err = <-done

			if commit {
				sqlState(t, err, "23505")
			} else if err != nil {
				t.Fatal(err)
			}
			var count int

			if err := db.QueryRow(ctx, `SELECT count(*) FROM assignments WHERE slot_no IS NOT NULL`).Scan(&count); err != nil || count != 1 {
				t.Fatalf("occupied slots=%d, err=%v", count, err)
			}
		})
	}
}

func TestOutboxAndConsumerConstraints(t *testing.T) {
	db := database(t)
	assignmentID := assignment(t, db, agent(t, db, 5), request(t, db, uuid.New(), nil), 1, "OFFERED")
	outbox := `INSERT INTO outbox (event_id, aggregate_id, aggregate_version, event_type, payload, headers)
 VALUES ($1, $2, 1, 'AssignmentPublicStatePublished', $3, $4)`
	eventID := uuid.New()
	exec(t, db, outbox, eventID, assignmentID, []byte("protobuf fixture"), `{"traceparent":"00-fixture"}`)
	_, err := db.Exec(t.Context(), outbox, uuid.New(), assignmentID, []byte("duplicate version"), `{}`)
	sqlState(t, err, "23505")
	for _, set := range []string{
		"topic = 'client.events'", "producer = 'client-service'", "aggregate_type = 'ASSISTANCE'",
		"schema_version = 2", "payload = ''::bytea", "headers = '{\"Authorization\":\"secret\"}'",
		"headers = '{\"traceparent\":null}'", "headers = '{\"tracestate\":\"fixture\"}'",
	} {
		_, err := db.Exec(t.Context(), `UPDATE outbox SET `+set+` WHERE event_id = $1`, eventID)
		sqlState(t, err, "23514")
	}
	processed := `INSERT INTO processed_events (event_id, aggregate_id, aggregate_version) VALUES ($1, $2, 1)`
	aggregateID := uuid.New()
	exec(t, db, processed, uuid.New(), aggregateID)
	_, err = db.Exec(t.Context(), processed, uuid.New(), aggregateID)
	sqlState(t, err, "23505")
	for _, topic := range []string{"client.events", "bank.events", "agent.events"} {
		_, err := db.Exec(t.Context(), `UPDATE processed_events SET topic = $1`, topic)
		sqlState(t, err, "23514")
	}
}

func TestAcceptBundleRollbackAndCommit(t *testing.T) {
	db := database(t)
	agentID := agent(t, db, 5)
	id := assignment(t, db, agentID, request(t, db, uuid.New(), nil), 1, "OFFERED")
	for _, commit := range []bool{false, true} {
		tx, err := db.Begin(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		func() {
			defer func() { _ = tx.Rollback(context.Background()) }()
			exec(t, tx, `UPDATE assignments SET status = 'PENDING_ACTIVATION', version = 2 WHERE id = $1`, id)
			exec(t, tx, `INSERT INTO activation_jobs (assignment_id, idempotency_key) VALUES ($1, $2)`, id, uuid.New())
			exec(t, tx, `INSERT INTO assignment_audit (id, assignment_id, assignment_version, action, actor_type, actor_id)
    VALUES ($1, $2, 2, 'PENDING_ACTIVATION', 'AGENT', $3)`, uuid.New(), id, agentID)
			exec(t, tx, `INSERT INTO outbox (event_id, aggregate_id, aggregate_version, event_type, payload)
    VALUES ($1, $2, 2, 'AssignmentPublicStatePublished', $3)`, uuid.New(), id, []byte("protobuf fixture"))
			exec(t, tx, `INSERT INTO idempotency_keys
    (actor_id, route, idempotency_key, request_hash, response_status, response_body, assignment_id, expires_at)
    VALUES ($1, $2, $3, $4, 202, '{"status":"PENDING_ACTIVATION"}', $5, now() + interval '1 day')`,
				agentID, "/agent/assignments/"+id.String()+"/accept", uuid.New(), make([]byte, 32), id)

			if commit {
				if err := tx.Commit(t.Context()); err != nil {
					t.Fatal(err)
				}
			}
		}()
		var status string
		var count int

		if err := db.QueryRow(t.Context(), `SELECT status FROM assignments WHERE id = $1`, id).Scan(&status); err != nil {
			t.Fatal(err)
		}

		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM activation_jobs) +
   (SELECT count(*) FROM assignment_audit) + (SELECT count(*) FROM outbox) + (SELECT count(*) FROM idempotency_keys)`).Scan(&count); err != nil {
			t.Fatal(err)
		}
		wantStatus, wantCount := "OFFERED", 0

		if commit {
			wantStatus, wantCount = "PENDING_ACTIVATION", 4
		}

		if status != wantStatus || count != wantCount {
			t.Fatalf("commit=%v: status=%s, bundle rows=%d", commit, status, count)
		}
	}
}

func TestScopeChangeAuditIsAllowed(t *testing.T) {
	db := database(t)
	agentID := agent(t, db, 5)
	id := assignment(t, db, agentID, request(t, db, uuid.New(), nil), 1, "OFFERED")
	exec(t, db, `INSERT INTO assignment_audit(id,assignment_id,assignment_version,action,actor_type) VALUES($1,$2,2,'SCOPE_CHANGED','SYSTEM')`, uuid.New(), id)
	_, err := db.Exec(t.Context(), `INSERT INTO assignment_audit(id,assignment_id,assignment_version,action,actor_type) VALUES($1,$2,3,'UNKNOWN','SYSTEM')`, uuid.New(), id)
	sqlState(t, err, "23514")
}
