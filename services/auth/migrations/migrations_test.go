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

// Syntactic PHC fixture for schema constraints; not a usable demo credential.
// #nosec G101 -- Synthetic hash used as migration fixture data.
const testPasswordHash = "$argon2id$v=19$m=65536,t=3,p=4$AAAAAAAAAAAAAAAAAAAAAA$AAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAAA"

func readSQL(t *testing.T, path string) string {
	t.Helper()
	contents, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(contents)
}

func migration(t *testing.T, path string) (string, string) {
	t.Helper()
	up, down, ok := strings.Cut(readSQL(t, path), "-- +goose Down")
	if !ok {
		t.Fatalf("%s must contain Up and Down sections", path)
	}
	return up, down
}

func applySQL(t *testing.T, db *pgxpool.Pool, statements ...string) {
	t.Helper()
	for _, sql := range statements {
		if _, err := db.Exec(t.Context(), sql); err != nil {
			t.Fatal(err)
		}
	}
}

func database(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AUTH_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AUTH_TEST_DATABASE_URL to run PostgreSQL integration tests")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid AUTH_TEST_DATABASE_URL")
	}
	schema := "auth_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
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
	return pool
}

func fixture(t *testing.T, db *pgxpool.Pool) (uuid.UUID, uuid.UUID) {
	t.Helper()
	orgID, userID := uuid.New(), uuid.New()
	if _, err := db.Exec(t.Context(), `INSERT INTO organizations (id, inn, name) VALUES ($1, '7707083893', 'Тест')`, orgID); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(t.Context(), `INSERT INTO users (id, email, full_name, password_hash, role, org_id)
	    VALUES ($1, 'fixture@example.test', 'Тест', $2, 'CLIENT', $3)`, userID, testPasswordHash, orgID); err != nil {
		t.Fatal(err)
	}
	return orgID, userID
}

func TestMigrationRoundTripIntegration(t *testing.T) {
	db := database(t)
	initUp, initDown := migration(t, "00001_auth_init.sql")
	agentUp, agentDown := migration(t, "00002_auth_agent_role.sql")
	applySQL(t, db, initUp, agentUp)
	assertEmpty := func() {
		t.Helper()
		var count int
		if err := db.QueryRow(t.Context(), `SELECT (SELECT count(*) FROM organizations) +
		    (SELECT count(*) FROM users) + (SELECT count(*) FROM refresh_tokens)`).Scan(&count); err != nil || count != 0 {
			t.Fatalf("migration should create empty tables: rows=%d err=%v", count, err)
		}
	}
	assertEmpty()
	_, userID := fixture(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO refresh_tokens (token_hash, user_id, expires_at)
	    VALUES ($1, $2, now() + interval '7 days')`, make([]byte, 32), userID); err != nil {
		t.Fatal(err)
	}
	applySQL(t, db, agentDown, initDown)
	var remaining int
	if err := db.QueryRow(t.Context(), `SELECT count(*) FROM information_schema.tables WHERE table_schema = current_schema()`).Scan(&remaining); err != nil || remaining != 0 {
		t.Fatalf("rollback left %d tables, err=%v", remaining, err)
	}
	applySQL(t, db, initUp, agentUp)
	assertEmpty()
}

func TestAgentRoleMigrationUpgradeIntegration(t *testing.T) {
	db := database(t)
	initUp, _ := migration(t, "00001_auth_init.sql")
	agentUp, agentDown := migration(t, "00002_auth_agent_role.sql")
	applySQL(t, db, initUp)
	orgID, userID := fixture(t, db)
	if _, err := db.Exec(t.Context(), `INSERT INTO refresh_tokens (token_hash, user_id, expires_at)
	    VALUES ($1, $2, now() + interval '7 days')`, make([]byte, 32), userID); err != nil {
		t.Fatal(err)
	}
	const insertAgent = `INSERT INTO users (id, email, full_name, password_hash, role)
	    VALUES ($1, 'agent@example.test', 'Тестовый агент', $2, 'AGENT')`
	agentID := uuid.New()
	_, err := db.Exec(t.Context(), insertAgent, agentID, testPasswordHash)
	assertSQLState(t, err, "23514")

	applySQL(t, db, agentUp)
	if _, err := db.Exec(t.Context(), insertAgent, agentID, testPasswordHash); err != nil {
		t.Fatal(err)
	}
	var role string
	var org *uuid.UUID
	var canSubmit bool
	if err := db.QueryRow(t.Context(), `SELECT role, org_id, can_submit FROM users WHERE id = $1`, agentID).
		Scan(&role, &org, &canSubmit); err != nil || role != "AGENT" || org != nil || canSubmit {
		t.Fatalf("invalid agent after upgrade: role=%s org=%v can_submit=%t err=%v", role, org, canSubmit, err)
	}
	_, err = db.Exec(t.Context(), agentDown)
	assertSQLState(t, err, "23514")
	var agentStillExists bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS (SELECT 1 FROM users WHERE id = $1 AND role = 'AGENT')`, agentID).
		Scan(&agentStillExists); err != nil || !agentStillExists {
		t.Fatalf("failed rollback must preserve the agent: exists=%t err=%v", agentStillExists, err)
	}
	if _, err := db.Exec(t.Context(), `DELETE FROM users WHERE id = $1`, agentID); err != nil {
		t.Fatal(err)
	}
	applySQL(t, db, agentDown)
	_, err = db.Exec(t.Context(), insertAgent, agentID, testPasswordHash)
	assertSQLState(t, err, "23514")
	var clientStillExists bool
	if err := db.QueryRow(t.Context(), `SELECT EXISTS (
	    SELECT 1 FROM users u JOIN refresh_tokens r ON r.user_id = u.id
	    WHERE u.id = $1 AND u.org_id = $2 AND u.role = 'CLIENT' AND r.token_hash = $3
	)`, userID, orgID, make([]byte, 32)).Scan(&clientStillExists); err != nil || !clientStillExists {
		t.Fatalf("migration must preserve the existing client and session: exists=%t err=%v", clientStillExists, err)
	}
}

func TestAuthSchemaConstraintsIntegration(t *testing.T) {
	db := database(t)
	initUp, _ := migration(t, "00001_auth_init.sql")
	agentUp, _ := migration(t, "00002_auth_agent_role.sql")
	applySQL(t, db, initUp, agentUp)
	orgID, userID := fixture(t, db)
	userInsert := `INSERT INTO users (id, email, full_name, password_hash, role, org_id, can_submit)
	    SELECT $1, $2, 'Тест', password_hash, $3, $4, $5 FROM users WHERE id = $6`
	if _, err := db.Exec(t.Context(), userInsert, uuid.New(), "agent@example.test", "AGENT", nil, false, userID); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, role string
		org        any
		canSubmit  bool
		code       string
	}{
		{"client without organization", "CLIENT", nil, true, "23514"},
		{"analyst with organization", "ANALYST", orgID, false, "23514"},
		{"admin with submit permission", "ADMIN", nil, true, "23514"},
		{"agent with organization", "AGENT", orgID, false, "23514"},
		{"agent with submit permission", "AGENT", nil, true, "23514"},
		{"unknown role", "UNKNOWN", nil, false, "23514"},
		{"foreign organization", "CLIENT", uuid.NewString(), true, "23503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.Exec(t.Context(), userInsert, uuid.New(), "test@example.test", tc.role, tc.org, tc.canSubmit, userID)
			assertSQLState(t, err, tc.code)
		})
	}
	_, err := db.Exec(t.Context(), `INSERT INTO users (id, email, full_name, password_hash, role, org_id)
	    SELECT $1, upper(email), full_name, password_hash, role, org_id FROM users WHERE id = $2`, uuid.New(), userID)
	assertSQLState(t, err, "23505")
	_, err = db.Exec(t.Context(), `UPDATE users SET password_hash = 'plaintext' WHERE id = $1`, userID)
	assertSQLState(t, err, "23514")
	_, err = db.Exec(t.Context(), `INSERT INTO organizations (id, inn, name) VALUES ($1, '7707083893', 'Дубликат')`, uuid.New())
	assertSQLState(t, err, "23505")

	refreshInsert := `INSERT INTO refresh_tokens (token_hash, user_id, created_at, expires_at, revoked_at)
	    VALUES ($1, $2, now(), now() + $3::interval, CASE WHEN $4 THEN now() - interval '1 second' ELSE NULL END)`
	for _, tc := range []struct {
		name, user, lifetime string
		hash                 []byte
		earlyRevocation      bool
		code                 string
	}{
		{"short hash", userID.String(), "7 days", []byte("raw token"), false, "23514"},
		{"too long lifetime", userID.String(), "7 days 1 second", make([]byte, 32), false, "23514"},
		{"zero lifetime", userID.String(), "0 seconds", make([]byte, 32), false, "23514"},
		{"revoked before creation", userID.String(), "7 days", make([]byte, 32), true, "23514"},
		{"missing user", uuid.NewString(), "7 days", make([]byte, 32), false, "23503"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			_, err := db.Exec(t.Context(), refreshInsert, tc.hash, tc.user, tc.lifetime, tc.earlyRevocation)
			assertSQLState(t, err, tc.code)
		})
	}
	if _, err := db.Exec(t.Context(), refreshInsert, make([]byte, 32), userID, "7 days", false); err != nil {
		t.Fatal(err)
	}
	_, err = db.Exec(t.Context(), refreshInsert, make([]byte, 32), userID, "7 days", false)
	assertSQLState(t, err, "23505")
}

func assertSQLState(t *testing.T, err error, want string) {
	t.Helper()
	var pgErr *pgconn.PgError
	if !errors.As(err, &pgErr) || pgErr.Code != want {
		t.Fatalf("err=%v, want SQLSTATE %s", err, want)
	}
}
