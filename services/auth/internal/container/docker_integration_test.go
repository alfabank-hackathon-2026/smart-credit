package container

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/infra/password"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

type dockerUserFixture struct {
	id, org    uuid.UUID
	role, name string
}

// This opt-in test only recreates services in an explicitly named smoke project.
// Fixture identities and companies are removed; no demo seed is installed.
func TestDockerAuthClientIntegration(t *testing.T) {
	baseURL := os.Getenv("AUTH_DOCKER_TEST_URL")
	if baseURL == "" {
		t.Skip("set AUTH_DOCKER_TEST_* to run the isolated Compose smoke test")
	}
	project := os.Getenv("AUTH_DOCKER_TEST_PROJECT")
	if !strings.HasPrefix(project, "smart-credit-auth-smoke-") {
		t.Fatal("Docker smoke test requires its own smart-credit-auth-smoke-* project")
	}
	envFile, override := os.Getenv("AUTH_DOCKER_TEST_ENV"), os.Getenv("AUTH_DOCKER_TEST_OVERRIDE")
	if envFile == "" || override == "" {
		t.Fatal("set AUTH_DOCKER_TEST_ENV and AUTH_DOCKER_TEST_OVERRIDE")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Minute)
	defer cancel()
	open := func(name string) *pgxpool.Pool {
		t.Helper()
		dsn := os.Getenv(name)
		if dsn == "" {
			t.Fatalf("set %s", name)
		}
		pool, err := pgxpool.New(ctx, dsn)
		if err != nil {
			t.Fatal("invalid smoke database configuration")
		}
		t.Cleanup(pool.Close)
		return pool
	}
	authDB, clientDB := open("AUTH_DOCKER_TEST_DATABASE_URL"), open("CLIENT_DOCKER_TEST_DATABASE_URL")
	secret := uuid.NewString() + " пароль "
	hash, err := password.New().Hash(secret)
	if err != nil {
		t.Fatal(err)
	}
	fixtures := seedDockerUsers(t, ctx, authDB, clientDB, hash)
	request := func(client *http.Client, method, path, token string, data []byte, want int) ([]byte, http.Header) {
		t.Helper()
		// #nosec G704 -- The opt-in smoke environment supplies the disposable gateway address.
		r, err := http.NewRequestWithContext(ctx, method, baseURL+path, bytes.NewReader(data))
		if err != nil {
			t.Fatal(err)
		}
		if data != nil {
			r.Header.Set("Content-Type", "application/json")
		}
		if token != "" {
			r.Header.Set("Authorization", "Bearer "+token)
		}
		// #nosec G704 -- The opt-in smoke environment supplies the disposable gateway address.
		response, err := client.Do(r)
		if err != nil {
			t.Fatal("HTTP smoke request failed:", err)
		}
		defer func() { _ = response.Body.Close() }()
		body, err := io.ReadAll(io.LimitReader(response.Body, 1<<20))
		if err != nil {
			t.Fatal(err)
		}
		if response.StatusCode != want {
			t.Fatalf("%s %s: status=%d, want=%d", method, strings.Split(path, "?")[0], response.StatusCode, want)
		}
		return body, response.Header
	}
	plain := &http.Client{Timeout: 5 * time.Second}
	for _, service := range []string{"auth", "client-service"} {
		if err := waitForDockerGateway(ctx, plain, baseURL, service); err != nil {
			t.Fatal(err)
		}
	}
	request(plain, http.MethodGet, "/api/client/company", "", nil, 401)
	request(plain, http.MethodGet, "/api/client/company", "malformed", nil, 401)
	var firstClient *http.Client
	var firstAccess string
	for i, f := range fixtures {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		client := &http.Client{Jar: jar, Timeout: 5 * time.Second}
		data, err := json.Marshal(map[string]string{"email": f.id.String() + "@example.test", "password": secret})
		if err != nil {
			t.Fatal(err)
		}
		body, headers := request(client, http.MethodPost, "/api/auth/login", "", data, 200)
		access := dockerAccessToken(t, body)
		assertDockerRefreshCookie(t, headers)
		body, _ = request(client, http.MethodGet, "/api/auth/me", access, nil, 200)
		assertDockerCurrentUser(t, body, f)
		if f.role == model.RoleClient {
			body, _ = request(client, http.MethodGet, "/api/client/company?org_id="+fixtures[1-i].org.String(), access, nil, 200)
			var company struct {
				Profile struct {
					Name string `json:"name"`
				} `json:"profile"`
			}
			if json.Unmarshal(body, &company) != nil || company.Profile.Name != f.name {
				t.Fatal("client did not enforce the organization from the JWT")
			}
		} else {
			request(client, http.MethodGet, "/api/client/company", access, nil, 403)
		}
		if i == 0 {
			firstClient, firstAccess = client, access
		} else {
			body, _ = request(client, http.MethodPost, "/api/auth/refresh", "", nil, 200)
			body, _ = request(client, http.MethodGet, "/api/auth/me", dockerAccessToken(t, body), nil, 200)
			assertDockerCurrentUser(t, body, f)
			request(client, http.MethodPost, "/api/auth/logout", "", nil, 204)
			request(client, http.MethodPost, "/api/auth/refresh", "", nil, 401)
		}
	}
	before, _ := request(plain, http.MethodGet, "/api/.well-known/jwks.json", "", nil, 200)
	recreateDockerServices(t, ctx, plain, baseURL, envFile, project, override)
	after, _ := request(plain, http.MethodGet, "/api/.well-known/jwks.json", "", nil, 200)
	if !bytes.Equal(before, after) {
		t.Fatal("auth signing key changed after container recreation")
	}
	request(firstClient, http.MethodGet, "/api/auth/me", firstAccess, nil, 200)
	request(firstClient, http.MethodGet, "/api/client/company", firstAccess, nil, 200)
	_, headers := request(firstClient, http.MethodPost, "/api/auth/refresh", "", nil, 200)
	if headers.Get("Set-Cookie") != "" {
		t.Fatal("refresh rotated its cookie after restart")
	}
	request(firstClient, http.MethodPost, "/api/auth/logout", "", nil, 204)
	request(firstClient, http.MethodPost, "/api/auth/refresh", "", nil, 401)
}

func dockerAccessToken(t *testing.T, body []byte) string {
	t.Helper()
	var access generated.AccessTokenResponse
	if json.Unmarshal(body, &access) != nil || access.AccessToken == "" {
		t.Fatal("expected an access token in the response")
	}
	return access.AccessToken
}

func assertDockerCurrentUser(t *testing.T, body []byte, f dockerUserFixture) {
	t.Helper()
	var user generated.CurrentUser
	if json.Unmarshal(body, &user) != nil || user.Id != f.id || string(user.Role) != f.role ||
		user.CanSubmit != (f.role == model.RoleClient) || (user.Organization != nil) != (f.org != uuid.Nil) {
		t.Fatalf("unexpected /auth/me profile for %s", f.role)
	}
}

func seedDockerUsers(t *testing.T, ctx context.Context, authDB, clientDB *pgxpool.Pool, hash string) []dockerUserFixture {
	t.Helper()
	roles := []string{model.RoleClient, model.RoleClient, model.RoleAnalyst, model.RoleAdmin, model.RoleAgent}
	fixtures := make([]dockerUserFixture, 0, len(roles))
	t.Cleanup(func() {
		cleanup, stop := context.WithTimeout(context.Background(), 10*time.Second)
		defer stop()
		for _, f := range fixtures {
			if _, err := authDB.Exec(cleanup, `DELETE FROM refresh_tokens WHERE user_id=$1`, f.id); err != nil {
				t.Error(err)
			}
			if _, err := authDB.Exec(cleanup, `DELETE FROM users WHERE id=$1`, f.id); err != nil {
				t.Error(err)
			}
			if f.org != uuid.Nil {
				if _, err := clientDB.Exec(cleanup, `DELETE FROM companies WHERE org_id=$1`, f.org); err != nil {
					t.Error(err)
				}
				if _, err := authDB.Exec(cleanup, `DELETE FROM organizations WHERE id=$1`, f.org); err != nil {
					t.Error(err)
				}
			}
		}
	})
	for i, role := range roles {
		f := dockerUserFixture{id: uuid.New(), role: role, name: "docker-smoke-" + uuid.NewString()}
		if role == model.RoleClient {
			f.org = uuid.New()
		}
		fixtures = append(fixtures, f)
		var org any
		if f.org != uuid.Nil {
			org = f.org
			inn := fmt.Sprintf("%010d", 1000000000+time.Now().UnixNano()%8000000000+int64(i))
			if _, err := authDB.Exec(ctx, `INSERT INTO organizations (id, inn, name) VALUES ($1,$2,$3)`, f.org, inn, f.name); err != nil {
				t.Fatal(err)
			}
			if _, err := clientDB.Exec(ctx, `INSERT INTO companies (org_id, inn, name, okved, registered_at, revenue_12m_kopecks, profit_12m_kopecks, obligations_kopecks)
			VALUES ($1,$2,$3,'62.01','2020-01-01',0,0,0)`, f.org, inn, f.name); err != nil {
				t.Fatal(err)
			}
		}
		if _, err := authDB.Exec(ctx, `INSERT INTO users (id,email,full_name,password_hash,role,org_id,can_submit)
		VALUES ($1,$2,'Docker smoke',$3,$4,$5,$6)`, f.id, f.id.String()+"@example.test", hash, role, org, role == model.RoleClient); err != nil {
			t.Fatal(err)
		}
	}
	return fixtures
}

func recreateDockerServices(t *testing.T, ctx context.Context, plain *http.Client, baseURL, envFile, project, override string) {
	t.Helper()
	composeFile, err := filepath.Abs("../../../../deploy/docker-compose.yml")
	if err != nil {
		t.Fatal(err)
	}
	for _, service := range []string{"auth", "client-service"} {
		// #nosec G702 -- The opt-in smoke uses fixed Docker arguments and a dedicated Compose project.
		command := exec.CommandContext(ctx, "docker", "compose", "--env-file", envFile, "--project-name", project,
			"-f", composeFile, "-f", override, "up", "-d", "--no-deps", "--force-recreate", "--wait", service)
		if output, err := command.CombinedOutput(); err != nil {
			t.Fatalf("recreate %s: %v\n%s", service, err, output)
		}
		if err := waitForDockerGateway(ctx, plain, baseURL, service); err != nil {
			t.Fatal(err)
		}
	}
}

// Container health does not imply nginx has resolved its upstream yet.
// Poll at startup and after recreation; business requests are never retried here.
func waitForDockerGateway(ctx context.Context, client *http.Client, baseURL, service string) error {
	ctx, cancel := context.WithTimeout(ctx, 35*time.Second)
	defer cancel()
	url := baseURL + "/internal/" + strings.TrimSuffix(service, "-service") + "/readyz"
	var lastErr error
	for {
		// #nosec G704 -- The opt-in smoke environment supplies the disposable gateway address.
		r, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return err
		}
		// #nosec G704 -- The opt-in smoke environment supplies the disposable gateway address.
		response, err := client.Do(r)
		if err == nil {
			_ = response.Body.Close()
			if response.StatusCode == http.StatusNoContent {
				return nil
			}
			lastErr = fmt.Errorf("HTTP status %d", response.StatusCode)
		} else {
			lastErr = err
		}
		select {
		case <-ctx.Done():
			return fmt.Errorf("gateway readiness for %s: %w (last response: %v)", service, ctx.Err(), lastErr)
		case <-time.After(250 * time.Millisecond):
		}
	}
}

func TestWaitForDockerGatewayRetriesUntilReady(t *testing.T) {
	var attempts atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/internal/client/readyz" {
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if attempts.Add(1) < 3 {
			w.WriteHeader(http.StatusBadGateway)
			return
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if err := waitForDockerGateway(ctx, server.Client(), server.URL, "client-service"); err != nil {
		t.Fatal(err)
	}
	if attempts.Load() != 3 {
		t.Fatalf("readiness attempts=%d, want=3", attempts.Load())
	}
}

func TestWaitForDockerGatewayStopsAtDeadline(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusBadGateway)
	}))
	defer server.Close()
	ctx, cancel := context.WithTimeout(t.Context(), 50*time.Millisecond)
	defer cancel()
	err := waitForDockerGateway(ctx, server.Client(), server.URL, "auth")
	if err == nil || !strings.Contains(err.Error(), "gateway readiness for auth") {
		t.Fatalf("expected readiness deadline error, got %v", err)
	}
}

func assertDockerRefreshCookie(t *testing.T, headers http.Header) {
	t.Helper()
	cookies := (&http.Response{Header: headers}).Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || cookies[0].Path != "/api/auth" || cookies[0].SameSite != http.SameSiteStrictMode {
		t.Fatal("incorrect refresh cookie through gateway")
	}
}
