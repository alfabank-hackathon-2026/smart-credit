package container

import (
	"encoding/base64"
	"encoding/json"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/generated"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/infra/jwt"
	"github.com/alfabank-hackathon-2026/smart-credit/services/auth/internal/model"
)

func TestClientHandoffReplacesAgentRefreshAndRestoresClient(t *testing.T) {
	db, dsn := sessionDatabase(t)
	secret := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	var identity model.HandoffIdentity
	linkService := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Token string `json:"token"`
		}
		if r.URL.Path != "/internal/client/session-handoffs/resolve" || r.Method != http.MethodPost || json.NewDecoder(r.Body).Decode(&in) != nil || in.Token != secret {
			w.WriteHeader(http.StatusUnauthorized)
			return
		}
		_ = json.NewEncoder(w).Encode(identity)
	}))
	defer linkService.Close()
	key := filepath.Join(t.TempDir(), "private.pem")
	if err := jwt.GenerateKey(key); err != nil {
		t.Fatal(err)
	}
	cfg := testConfig(key)
	cfg.Database.URL = dsn
	cfg.Database.MaxConnections = 4
	cfg.Database.ConnectTimeout = 5 * time.Second
	cfg.ClientServiceURL = linkService.URL
	cfg.Cookie = config.CookieConfig{Name: "refresh", Path: "/api/auth", Secure: true}
	c, err := New(t.Context(), cfg, slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatal(err)
	}
	defer c.Close()
	borrower := addUser(t, db, c, model.RoleClient)
	borrower.CanSubmit = true
	if _, err = db.Exec(t.Context(), "UPDATE users SET can_submit=true WHERE id=$1", borrower.UserID); err != nil {
		t.Fatal(err)
	}
	agent := addUser(t, db, c, model.RoleAgent)
	identity = model.HandoffIdentity{UserID: borrower.UserID, OrgID: borrower.OrgID, ApplicationID: uuid.New()}
	agentCookie, _ := loginUser(t, c, agent)
	body, _ := json.Marshal(map[string]string{"token": secret})
	exchange := sessionRequest(c, "/auth/client-handoff", string(body), agentCookie)
	checkStatus(t, exchange, http.StatusOK)
	if exchange.Header().Get("Cache-Control") != "no-store" {
		t.Fatal("auth exchange must not be cached")
	}
	var out generated.ClientHandoffResponse
	if json.Unmarshal(exchange.Body.Bytes(), &out) != nil || out.RedirectPath != "/cabinet/applications/"+identity.ApplicationID.String()+"#documents" {
		t.Fatal("wrong documents target")
	}
	principal, err := c.Tokens.Verify(t.Context(), out.AccessToken)
	if err != nil || principal != borrower {
		t.Fatal("did not issue the exact client principal")
	}
	cookies := exchange.Result().Cookies()
	if len(cookies) != 1 || !cookies[0].HttpOnly || !cookies[0].Secure || cookies[0].SameSite != http.SameSiteStrictMode || cookies[0].Path != "/api/auth" {
		t.Fatal("invalid replacement refresh cookie")
	}
	checkStatus(t, sessionRequest(c, "/auth/refresh", "", agentCookie), http.StatusUnauthorized)
	if got := accessResponse(t, c, sessionRequest(c, "/auth/refresh", "", cookies[0])); got != borrower {
		t.Fatal("refresh lost client")
	}
	invalid := sessionRequest(c, "/auth/client-handoff", `{"token":"BBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBBA"}`, cookies[0])
	checkStatus(t, invalid, http.StatusUnauthorized)
	if len(invalid.Result().Cookies()) != 0 {
		t.Fatal("invalid link changed browser cookie")
	}
	if got := accessResponse(t, c, sessionRequest(c, "/auth/refresh", "", cookies[0])); got != borrower {
		t.Fatal("invalid link destroyed valid session")
	}
	// Reopening the same valid link starts the same client's session, never a different target.
	repeated := sessionRequest(c, "/auth/client-handoff", string(body), cookies[0])
	checkStatus(t, repeated, http.StatusOK)
	var again generated.ClientHandoffResponse
	if json.Unmarshal(repeated.Body.Bytes(), &again) != nil || again.RedirectPath != out.RedirectPath {
		t.Fatal("repeat changed documents target")
	}
}
