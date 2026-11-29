package devseed

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/demodata"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/infra/password"
)

const (
	selectSeedUsersQuery = `SELECT id, email, role, org_id, can_submit, password_hash FROM users ORDER BY email`
	countSeedUsersQuery  = `SELECT count(*) FROM users`
	insertSessionQuery   = `INSERT INTO refresh_tokens (token_hash, user_id, expires_at) VALUES ($1, $2, $3)`
	countSessionsQuery   = `SELECT count(*) FROM refresh_tokens WHERE user_id = $1`
	createSchemaQuery    = `CREATE SCHEMA %s`
	dropSchemaQuery      = `DROP SCHEMA IF EXISTS %s CASCADE`
)

func TestCredentialsRequirePasswords(t *testing.T) {
	for _, credentials := range []Credentials{
		{},
		{AnalystPassword: "   ", AdminPassword: "admin", ClientPassword: "client"},
		{AnalystPassword: "analyst", ClientPassword: "client"},
		{AnalystPassword: "analyst", AdminPassword: "admin"},
		{AnalystPassword: "analyst", AdminPassword: "admin", ClientPassword: "client", AgentPassword: " "},
	} {
		if credentials.Validate() == nil {
			t.Fatalf("accepted missing password: %+v", credentials)
		}
	}
	if err := (Credentials{AnalystPassword: "analyst", AdminPassword: "admin", ClientPassword: "client"}).Validate(); err != nil {
		t.Fatal(err)
	}
}

func TestRunIntegration(t *testing.T) {
	db := isolatedDatabase(t)
	credentials := Credentials{AnalystPassword: uuid.NewString(), AdminPassword: uuid.NewString(), ClientPassword: uuid.NewString()}
	accounts, err := Run(t.Context(), db, credentials)
	if err != nil || len(accounts) != 3+len(personaClients) {
		t.Fatalf("seed accounts = %+v, err = %v", accounts, err)
	}
	firstHashes := readUsers(t, db, credentials)
	if _, err := Run(t.Context(), db, credentials); err != nil {
		t.Fatalf("repeat seed: %v", err)
	}
	secondHashes := readUsers(t, db, credentials)
	for id, hash := range firstHashes {
		if secondHashes[id] != hash {
			t.Fatalf("repeated seed changed password hash for %s", id)
		}
	}
	changed := credentials
	changed.AdminPassword = uuid.NewString()
	if _, err := Run(t.Context(), db, changed); err == nil {
		t.Fatal("seed accepted different password for an existing account")
	}
	finalHashes := readUsers(t, db, credentials)
	for id, hash := range firstHashes {
		if finalHashes[id] != hash {
			t.Fatalf("failed seed changed password hash for %s", id)
		}
	}
	adminUUID := uuid.MustParse(adminID)
	if _, err := db.Exec(t.Context(), insertSessionQuery, make([]byte, 32), adminUUID, time.Now().Add(24*time.Hour)); err != nil {
		t.Fatal(err)
	}
	changed.ResetPasswords = true
	if _, err := Run(t.Context(), db, changed); err != nil {
		t.Fatalf("explicit password reset: %v", err)
	}
	resetHashes := readUsers(t, db, changed)
	for id, hash := range firstHashes {
		if id == adminUUID && resetHashes[id] == hash {
			t.Fatal("admin password was not reset")
		}
		if id != adminUUID && resetHashes[id] != hash {
			t.Fatalf("unchanged account %s was rehashed", id)
		}
	}
	var sessions int
	if err := db.QueryRow(t.Context(), countSessionsQuery, adminUUID).Scan(&sessions); err != nil || sessions != 0 {
		t.Fatalf("admin refresh sessions after reset = %d, err=%v", sessions, err)
	}
	changed.ResetPasswords = false
	changed.AgentPassword = uuid.NewString()
	for range 2 {
		withAgent, err := Run(t.Context(), db, changed)
		if err != nil || len(withAgent) != len(accounts)+3 {
			t.Fatalf("seed with demo agent: count=%d err=%v", len(withAgent), err)
		}
	}
	var role, passwordHash string
	if err := db.QueryRow(t.Context(), `SELECT role, password_hash FROM users
		WHERE id=$1 AND email='agent@smart-credit.test' AND is_active AND org_id IS NULL AND NOT can_submit`,
		agentID).Scan(&role, &passwordHash); err != nil {
		t.Fatal(err)
	}
	if ok, err := password.New().Verify(passwordHash, changed.AgentPassword); role != "AGENT" || !ok || err != nil {
		t.Fatal("invalid demo agent role or password")
	}
}

func TestRunPreparedCreditIntegration(t *testing.T) {
	db := isolatedDatabase(t)
	secret := uuid.NewString()
	profiles := demodata.PreparedCreditProfiles()
	if len(profiles) != 4 {
		t.Fatalf("prepared credit profiles = %d, want 4", len(profiles))
	}
	for range 2 {
		accounts, err := RunPreparedCredit(t.Context(), db, secret)
		if err != nil || len(accounts) != len(profiles) {
			t.Fatalf("prepared credit seeding returned %d accounts: %v", len(accounts), err)
		}
	}
	var users int
	if err := db.QueryRow(t.Context(), countSeedUsersQuery).Scan(&users); err != nil || users != len(profiles) {
		t.Fatalf("prepared credit mode wrote %d users: %v", users, err)
	}
	for _, profile := range profiles {
		var id, orgID string
		var inn, name, role, hash string
		var canSubmit bool
		err := db.QueryRow(t.Context(), `SELECT u.id::text, o.id::text, o.inn, o.name, u.role, u.can_submit, u.password_hash
			FROM users u JOIN organizations o ON o.id = u.org_id WHERE u.email = $1 AND u.is_active`, profile.Email).
			Scan(&id, &orgID, &inn, &name, &role, &canSubmit, &hash)
		if err != nil || id != fmt.Sprintf("30000000-0000-4000-8000-%012d", profile.Number) ||
			orgID != fmt.Sprintf("20000000-0000-4000-8000-%012d", profile.Number) ||
			inn != profile.INN || name != profile.Name || role != "CLIENT" || !canSubmit {
			t.Fatalf("invalid prepared client %s: %v", profile.Email, err)
		}
		if ok, err := password.New().Verify(hash, secret); !ok || err != nil {
			t.Fatalf("invalid password for %s", profile.Email)
		}
	}
	if _, err := RunPreparedCredit(t.Context(), db, uuid.NewString()); err == nil {
		t.Fatal("prepared credit seeding accepted a different password for an existing client")
	}
}

func TestRunServicingIntegration(t *testing.T) {
	db := isolatedDatabase(t)
	credentials := Credentials{
		AnalystPassword: uuid.NewString(), AdminPassword: uuid.NewString(), ClientPassword: uuid.NewString(),
		ServicingProfiles: true,
	}
	profiles := demodata.ServicingProfiles()
	for range 2 {
		accounts, err := Run(t.Context(), db, credentials)
		if err != nil || len(accounts) != 3+len(personaClients)+len(profiles) {
			t.Fatalf("seed with servicing profiles: count=%d err=%v", len(accounts), err)
		}
	}
	for _, profile := range profiles {
		var hash string
		err := db.QueryRow(t.Context(), `SELECT u.password_hash FROM users u JOIN organizations o ON o.id = u.org_id
			WHERE u.id = $1 AND u.email = $2 AND u.role = 'CLIENT' AND u.is_active AND u.can_submit
			  AND o.id = $3 AND o.inn = $4 AND o.name = $5`,
			profile.UserID(), profile.Email, profile.OrganizationID(), profile.INN, profile.Name).Scan(&hash)
		if err != nil {
			t.Fatalf("servicing account %s: %v", profile.ID, err)
		}
		if ok, err := password.New().Verify(hash, credentials.ClientPassword); err != nil || !ok {
			t.Fatalf("servicing account %s has invalid password hash", profile.ID)
		}
	}
}

func readUsers(t *testing.T, db *pgxpool.Pool, credentials Credentials) map[uuid.UUID]string {
	t.Helper()
	rows, err := db.Query(t.Context(), selectSeedUsersQuery)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	secrets := map[string]string{
		"analyst@smart-credit.test": credentials.AnalystPassword,
		"admin@smart-credit.test":   credentials.AdminPassword,
		"client@smart-credit.test":  credentials.ClientPassword,
	}
	personas := make(map[string]string)
	for _, persona := range personaClients {
		secrets[persona.email] = credentials.ClientPassword
		personas[persona.email] = persona.org.id.String()
	}
	result := make(map[uuid.UUID]string)
	for rows.Next() {
		var id uuid.UUID
		var email, role, hash string
		var orgID *uuid.UUID
		var canSubmit bool
		if err := rows.Scan(&id, &email, &role, &orgID, &canSubmit, &hash); err != nil {
			t.Fatal(err)
		}
		secret, ok := secrets[email]
		if !ok || hash == secret {
			t.Fatalf("unexpected or plaintext account %q", email)
		}
		valid, err := password.New().Verify(hash, secret)
		if err != nil || !valid {
			t.Fatalf("account %q has invalid Argon2id hash: %v", email, err)
		}
		checkSeedUser(t, id, email, role, orgID, canSubmit, personas[email])
		result[id] = hash
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	if len(result) != 3+len(personaClients) {
		t.Fatalf("seeded %d accounts, want %d", len(result), 3+len(personaClients))
	}
	return result
}

func checkSeedUser(t *testing.T, id uuid.UUID, email, role string, orgID *uuid.UUID, canSubmit bool, personaOrgID string) {
	t.Helper()
	switch email {
	case "analyst@smart-credit.test":
		if id.String() != analystID || role != "ANALYST" || orgID != nil || canSubmit {
			t.Fatalf("invalid analyst: %s %s %v %v", id, role, orgID, canSubmit)
		}
	case "admin@smart-credit.test":
		if id.String() != adminID || role != "ADMIN" || orgID != nil || canSubmit {
			t.Fatalf("invalid admin: %s %s %v %v", id, role, orgID, canSubmit)
		}
	case "client@smart-credit.test":
		if id.String() != clientID || role != "CLIENT" || orgID == nil || orgID.String() != organizationID || !canSubmit {
			t.Fatalf("invalid client: %s %s %v %v", id, role, orgID, canSubmit)
		}
	default:
		if role != "CLIENT" || orgID == nil || orgID.String() != personaOrgID || !canSubmit {
			t.Fatalf("invalid persona client %s: %s %v %v", email, role, orgID, canSubmit)
		}
	}
}

func isolatedDatabase(t *testing.T) *pgxpool.Pool {
	t.Helper()
	dsn := os.Getenv("AUTH_TEST_DATABASE_URL")
	if dsn == "" {
		t.Skip("set AUTH_TEST_DATABASE_URL to run PostgreSQL seed test")
	}
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		t.Fatal("invalid AUTH_TEST_DATABASE_URL")
	}
	schema := "auth_seed_test_" + strings.ReplaceAll(uuid.NewString(), "-", "")
	cfg.ConnConfig.RuntimeParams["search_path"] = schema
	db, err := pgxpool.NewWithConfig(t.Context(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		defer db.Close()
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if _, err := db.Exec(ctx, fmt.Sprintf(dropSchemaQuery, pgx.Identifier{schema}.Sanitize())); err != nil {
			t.Error(err)
		}
	})
	if _, err := db.Exec(t.Context(), fmt.Sprintf(createSchemaQuery, pgx.Identifier{schema}.Sanitize())); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"00001_auth_init.sql", "00002_auth_agent_role.sql"} {
		contents, err := os.ReadFile(filepath.Join("../../migrations", name))
		if err != nil {
			t.Fatal(err)
		}
		up, _, found := strings.Cut(string(contents), "-- +goose Down")
		if !found {
			t.Fatalf("%s has no Down marker", name)
		}
		if _, err := db.Exec(t.Context(), up); err != nil {
			t.Fatalf("apply %s: %v", name, err)
		}
	}
	var count int
	if err := db.QueryRow(t.Context(), countSeedUsersQuery).Scan(&count); err != nil || count != 0 {
		t.Fatalf("isolated auth schema not empty: count=%d err=%v", count, err)
	}
	return db
}
