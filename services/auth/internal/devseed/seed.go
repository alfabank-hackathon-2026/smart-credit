package devseed

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/pkg/demodata"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/infra/password"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

const (
	organizationID  = "20000000-0000-4000-8000-000000000001"
	clientID        = "30000000-0000-4000-8000-000000000001"
	analystID       = "aaaaaaaa-aaaa-4aaa-8aaa-aaaaaaaaaaaa"
	adminID         = "bbbbbbbb-bbbb-4bbb-8bbb-bbbbbbbbbbbb"
	agentID         = "40000000-0000-4000-8000-000000000001"
	organizationINN = "7707083893"

	insertOrganizationQuery = `INSERT INTO organizations (id, inn, name)
		VALUES ($1, $2, $3) ON CONFLICT (id) DO NOTHING`
	selectOrganizationQuery = `SELECT inn FROM organizations WHERE id = $1`
	insertUserQuery         = `INSERT INTO users (id, email, full_name, password_hash, role, org_id, can_submit)
		VALUES ($1, $2, $3, $4, $5, $6, $7) ON CONFLICT (id) DO NOTHING`
	selectUserQuery = `SELECT email, role, org_id, can_submit, is_active, password_hash
		FROM users WHERE id = $1`
	// #nosec G101 -- Parameterized SQL statement for a password hash.
	updatePasswordQuery = `UPDATE users SET password_hash = $2, updated_at = now() WHERE id = $1`
	revokeSessionsQuery = `DELETE FROM refresh_tokens WHERE user_id = $1`
)

type organization struct {
	id   uuid.UUID
	inn  string
	name string
}

type personaClient struct {
	userID, email, name string
	org                 organization
}

var personaClients = demoClients()

func demoClients() []personaClient {
	clients := []personaClient{}
	for _, c := range demodata.Companies() {
		if c.Number == 1 {
			continue
		}
		clients = append(clients, personaClient{
			userID: fmt.Sprintf("30000000-0000-4000-8000-%012d", c.Number),
			email:  c.Email, name: c.Name,
			org: organization{uuid.MustParse(fmt.Sprintf("20000000-0000-4000-8000-%012d", c.Number)), c.INN, c.Name},
		})
	}
	return clients
}

type Credentials struct {
	AnalystPassword   string
	AdminPassword     string
	ClientPassword    string
	AgentPassword     string
	ResetPasswords    bool
	ServicingProfiles bool
}

type Account struct {
	ID    uuid.UUID
	Email string
	Role  string
}

type identity struct {
	Account
	name      string
	orgID     uuid.UUID
	canSubmit bool
	secret    string
}

func (c Credentials) Validate() error {
	for _, item := range []struct{ name, value string }{
		{"AUTH_DEV_ANALYST_PASSWORD", c.AnalystPassword},
		{"AUTH_DEV_ADMIN_PASSWORD", c.AdminPassword},
		{"AUTH_DEV_CLIENT_PASSWORD", c.ClientPassword},
	} {
		if strings.TrimSpace(item.value) == "" {
			return fmt.Errorf("%s must be set to a nonempty password", item.name)
		}
	}
	if c.AgentPassword != "" && strings.TrimSpace(c.AgentPassword) == "" {
		return errors.New("AUTH_DEV_AGENT_PASSWORD must be nonblank when set")
	}
	return nil
}

func Run(ctx context.Context, db *pgxpool.Pool, credentials Credentials) ([]Account, error) {
	if err := credentials.Validate(); err != nil {
		return nil, err
	}
	if db == nil {
		return nil, errors.New("auth database is required")
	}
	orgID := uuid.MustParse(organizationID)
	organizations := []organization{{orgID, organizationINN, "ООО «Северная пекарня»"}}
	identities := []identity{
		{
			Account: Account{ID: uuid.MustParse(analystID), Email: "analyst@smart-credit.test", Role: model.RoleAnalyst},
			name:    "Демо аналитик", secret: credentials.AnalystPassword,
		},
		{
			Account: Account{ID: uuid.MustParse(adminID), Email: "admin@smart-credit.test", Role: model.RoleAdmin},
			name:    "Демо администратор", secret: credentials.AdminPassword,
		},
		{
			Account: Account{ID: uuid.MustParse(clientID), Email: "client@smart-credit.test", Role: model.RoleClient},
			name:    "Демо клиент", orgID: orgID, canSubmit: true, secret: credentials.ClientPassword,
		},
	}
	if credentials.AgentPassword != "" {
		identities = append(identities, identity{
			Account: Account{ID: uuid.MustParse(agentID), Email: "agent@smart-credit.test", Role: model.RoleAgent},
			name:    "Демо агент", secret: credentials.AgentPassword,
		}, identity{
			Account: Account{ID: uuid.MustParse("40000000-0000-4000-8000-000000000002"), Email: "colleague@smart-credit.test", Role: model.RoleAgent},
			name:    "Коллега агента", secret: credentials.AgentPassword,
		}, identity{
			Account: Account{ID: uuid.MustParse("40000000-0000-4000-8000-000000000003"), Email: "other-agency@smart-credit.test", Role: model.RoleAgent},
			name:    "Другое агентство", secret: credentials.AgentPassword,
		})
	}
	clients := append([]personaClient(nil), personaClients...)
	if credentials.ServicingProfiles {
		for _, profile := range demodata.ServicingProfiles() {
			clients = append(clients, personaClient{
				userID: profile.UserID().String(), email: profile.Email, name: profile.Name,
				org: organization{profile.OrganizationID(), profile.INN, profile.Name},
			})
		}
	}
	for _, persona := range clients {
		organizations = append(organizations, persona.org)
		identities = append(identities, identity{
			Account: Account{ID: uuid.MustParse(persona.userID), Email: persona.email, Role: model.RoleClient},
			name:    persona.name, orgID: persona.org.id, canSubmit: true, secret: credentials.ClientPassword,
		})
	}
	return seedAccounts(ctx, db, organizations, identities, credentials.ResetPasswords)
}

func RunPreparedCredit(ctx context.Context, db *pgxpool.Pool, secret string) ([]Account, error) {
	if db == nil {
		return nil, errors.New("auth database is required")
	}
	if strings.TrimSpace(secret) == "" {
		return nil, errors.New("AUTH_PREPARED_PROFILE_PASSWORD must be set to a nonempty password")
	}
	profiles := demodata.PreparedCreditProfiles()
	organizations := make([]organization, 0, len(profiles))
	identities := make([]identity, 0, len(profiles))
	for _, profile := range profiles {
		orgID := uuid.MustParse(fmt.Sprintf("20000000-0000-4000-8000-%012d", profile.Number))
		userID := uuid.MustParse(fmt.Sprintf("30000000-0000-4000-8000-%012d", profile.Number))
		organizations = append(organizations, organization{orgID, profile.INN, profile.Name})
		identities = append(identities, identity{
			Account: Account{ID: userID, Email: profile.Email, Role: model.RoleClient},
			name:    profile.Name, orgID: orgID, canSubmit: true, secret: secret,
		})
	}
	return seedAccounts(ctx, db, organizations, identities, false)
}

func seedAccounts(ctx context.Context, db *pgxpool.Pool, organizations []organization, identities []identity, resetPasswords bool) ([]Account, error) {
	tx, err := db.BeginTx(ctx, pgx.TxOptions{})
	if err != nil {
		return nil, fmt.Errorf("start auth dev seed: %w", err)
	}
	defer func() { _ = tx.Rollback(ctx) }()
	for _, org := range organizations {
		if err := ensureOrganization(ctx, tx, org); err != nil {
			return nil, err
		}
	}
	accounts := make([]Account, 0, len(identities))
	for _, person := range identities {
		if err := ensureUser(ctx, tx, person, resetPasswords); err != nil {
			return nil, err
		}
		accounts = append(accounts, person.Account)
	}
	if err := tx.Commit(ctx); err != nil {
		return nil, fmt.Errorf("commit auth dev seed: %w", err)
	}
	return accounts, nil
}

func ensureOrganization(ctx context.Context, tx pgx.Tx, org organization) error {
	if _, err := tx.Exec(ctx, insertOrganizationQuery, org.id, org.inn, org.name); err != nil {
		return fmt.Errorf("insert demo organization: %w", err)
	}
	var inn string
	if err := tx.QueryRow(ctx, selectOrganizationQuery, org.id).Scan(&inn); err != nil {
		return fmt.Errorf("read demo organization: %w", err)
	}
	if inn != org.inn {
		return errors.New("demo organization ID already belongs to another INN")
	}
	return nil
}

func ensureUser(ctx context.Context, tx pgx.Tx, person identity, resetPassword bool) error {
	var org any
	if person.orgID != uuid.Nil {
		org = person.orgID
	}
	hasher := password.New()
	var existing struct {
		email     string
		role      string
		orgID     *uuid.UUID
		canSubmit bool
		active    bool
		hash      string
	}
	err := tx.QueryRow(ctx, selectUserQuery, person.ID).Scan(
		&existing.email, &existing.role, &existing.orgID, &existing.canSubmit, &existing.active, &existing.hash,
	)
	if errors.Is(err, pgx.ErrNoRows) {
		hash, hashErr := hasher.Hash(person.secret)
		if hashErr != nil {
			return fmt.Errorf("hash demo %s password: %w", person.Role, hashErr)
		}
		if _, err := tx.Exec(ctx, insertUserQuery, person.ID, person.Email, person.name, hash,
			person.Role, org, person.canSubmit); err != nil {
			return fmt.Errorf("insert demo %s: %w", person.Role, err)
		}
		err = tx.QueryRow(ctx, selectUserQuery, person.ID).Scan(
			&existing.email, &existing.role, &existing.orgID, &existing.canSubmit, &existing.active, &existing.hash,
		)
	}
	if err != nil {
		return fmt.Errorf("read demo %s: %w", person.Role, err)
	}
	if existing.email != person.Email || existing.role != person.Role || !existing.active ||
		existing.canSubmit != person.canSubmit || !sameOrg(existing.orgID, person.orgID) {
		return fmt.Errorf("demo %s ID already belongs to a different account", person.Role)
	}
	match, err := hasher.Verify(existing.hash, person.secret)
	if err != nil || !match {
		if !resetPassword {
			return fmt.Errorf("demo %s password differs from existing account", person.Role)
		}
		hash, hashErr := hasher.Hash(person.secret)
		if hashErr != nil {
			return fmt.Errorf("hash new demo %s password: %w", person.Role, hashErr)
		}
		if _, err := tx.Exec(ctx, updatePasswordQuery, person.ID, hash); err != nil {
			return fmt.Errorf("update demo %s password: %w", person.Role, err)
		}
		if _, err := tx.Exec(ctx, revokeSessionsQuery, person.ID); err != nil {
			return fmt.Errorf("revoke demo %s sessions: %w", person.Role, err)
		}
	}
	return nil
}

func sameOrg(actual *uuid.UUID, expected uuid.UUID) bool {
	if expected == uuid.Nil {
		return actual == nil
	}
	return actual != nil && *actual == expected
}
