package jwt

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"maps"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/google/uuid"

	"github.com/alfabank-hackathon-2026/smart-credit/services/agent-service/internal/config"
)

type fixture struct {
	key       *rsa.PrivateKey
	verifier  *Verifier
	claims    map[string]any
	requests  atomic.Int32
	kid       atomic.Value
	available atomic.Bool
}

func newFixture(t *testing.T) *fixture {
	t.Helper()
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{key: key}
	f.kid.Store("first")
	f.available.Store(true)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		f.requests.Add(1)
		if !f.available.Load() {
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		if err := json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]any{
			"kid": f.kid.Load(), "kty": "RSA", "alg": "RS256", "use": "sig",
			"n": base64.RawURLEncoding.EncodeToString(key.N.Bytes()),
			"e": base64.RawURLEncoding.EncodeToString(big.NewInt(int64(key.E)).Bytes()),
		}}}); err != nil {
			t.Error(err)
		}
	}))
	t.Cleanup(server.Close)
	f.verifier = New(config.JWTConfig{
		JWKSURL: server.URL, Issuer: "smart-credit-auth", Audience: "smart-credit",
		Timeout: time.Second, CacheTTL: time.Minute,
	})
	now := time.Now().Unix()
	f.claims = map[string]any{
		"sub": uuid.NewString(), "role": "AGENT", "can_submit": false,
		"iss": "smart-credit-auth", "aud": "smart-credit", "iat": now, "exp": now + 3600,
	}
	return f
}

func TestVerifyAuthTokenAndRotateJWKS(t *testing.T) {
	f := newFixture(t)
	token := signToken(t, f.key, "first", f.claims)
	for range 2 {
		principal, err := f.verifier.Verify(t.Context(), token)
		if err != nil || principal.UserID.String() != f.claims["sub"] || principal.Role != "AGENT" {
			t.Fatalf("principal=%+v err=%v", principal, err)
		}
	}
	if f.requests.Load() != 1 {
		t.Fatalf("JWKS requests=%d want=1", f.requests.Load())
	}
	f.kid.Store("second")
	rotated := signToken(t, f.key, "second", f.claims)
	if _, err := f.verifier.Verify(t.Context(), rotated); err != nil {
		t.Fatal(err)
	}
	if f.requests.Load() != 2 {
		t.Fatal("unknown kid did not refresh JWKS")
	}
	for range 3 {
		if _, err := f.verifier.Verify(t.Context(), signToken(t, f.key, "unknown", f.claims)); err == nil {
			t.Fatal("unknown kid accepted")
		}
	}
	if f.requests.Load() != 2 {
		t.Fatal("unknown kid bypassed refresh cooldown")
	}
	f.verifier.cache.Store(&keySet{keys: f.verifier.cache.Load().keys, expires: time.Now().Add(-time.Second)})
	if _, err := f.verifier.Verify(t.Context(), rotated); err != nil {
		t.Fatal(err)
	}
	if f.requests.Load() != 3 {
		t.Fatal("expired JWKS cache did not refresh")
	}
	f.available.Store(false)
	if _, err := f.verifier.Verify(t.Context(), rotated); err != nil {
		t.Fatalf("valid cached key unavailable: %v", err)
	}
	f.verifier.cache.Store(&keySet{keys: f.verifier.cache.Load().keys, expires: time.Now().Add(-time.Second)})
	if _, err := f.verifier.Verify(t.Context(), rotated); err == nil {
		t.Fatal("unavailable JWKS with expired cache accepted")
	}
}

func TestRejectInvalidTokenClaims(t *testing.T) {
	f := newFixture(t)
	now := time.Now().Unix()
	for _, tc := range []struct {
		name  string
		field string
		value any
	}{
		{"expired", "exp", now - 1},
		{"future issued", "iat", now + 3600},
		{"missing issued", "iat", 0},
		{"wrong issuer", "iss", "other"},
		{"wrong audience", "aud", "other"},
		{"future not before", "nbf", now + 3600},
		{"invalid subject", "sub", uuid.Nil.String()},
		{"invalid role", "role", "OTHER"},
		{"agent organization", "org_id", uuid.NewString()},
		{"empty organization", "org_id", ""},
		{"null organization", "org_id", nil},
		{"can submit", "can_submit", true},
		{"null permission", "can_submit", nil},
		{"invalid permission", "can_submit", "false"},
		{"null subject", "sub", nil},
		{"missing audience", "aud", nil},
		{"expiry before issued", "exp", now - 3600},
	} {
		t.Run(tc.name, func(t *testing.T) {
			changed := maps.Clone(f.claims)
			changed[tc.field] = tc.value
			if _, err := f.verifier.Verify(t.Context(), signToken(t, f.key, "first", changed)); err == nil {
				t.Fatal("invalid access token accepted")
			}
		})
	}
	delete(f.claims, "can_submit")
	if _, err := f.verifier.Verify(t.Context(), signToken(t, f.key, "first", f.claims)); err == nil {
		t.Fatal("agent token without can_submit accepted")
	}
}

func TestOtherRolesReachMiddleware(t *testing.T) {
	f := newFixture(t)
	for _, role := range []string{"CLIENT", "ANALYST", "ADMIN"} {
		t.Run(role, func(t *testing.T) {
			changed := maps.Clone(f.claims)
			changed["role"] = role
			if role == "CLIENT" {
				changed["org_id"] = uuid.NewString()
			}
			principal, err := f.verifier.Verify(t.Context(), signToken(t, f.key, "first", changed))
			if err != nil || principal.Role != role {
				t.Fatalf("principal=%+v err=%v", principal, err)
			}
		})
	}
	f.claims["aud"] = []string{"other", "smart-credit"}
	if _, err := f.verifier.Verify(t.Context(), signToken(t, f.key, "first", f.claims)); err != nil {
		t.Fatalf("audience list: %v", err)
	}
}

func TestConcurrentVerification(t *testing.T) {
	f := newFixture(t)
	token := signToken(t, f.key, "first", f.claims)
	var wg sync.WaitGroup
	for range 20 {
		wg.Go(func() {
			if _, err := f.verifier.Verify(t.Context(), token); err != nil {
				t.Errorf("concurrent verification: %v", err)
			}
		})
	}
	wg.Wait()
}

func TestRejectMalformedTokensAndInvalidSignatures(t *testing.T) {
	f := newFixture(t)
	for _, invalid := range []string{"", "a.b", "a.b.c", strings.Repeat("a", 16385)} {
		if _, err := f.verifier.Verify(t.Context(), invalid); err == nil {
			t.Fatal("malformed token accepted")
		}
	}
	other, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := f.verifier.Verify(context.Background(), signToken(t, other, "first", f.claims)); err == nil {
		t.Fatal("invalid signature accepted")
	}
}

func signToken(t *testing.T, key *rsa.PrivateKey, kid string, claims map[string]any) string {
	t.Helper()
	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": kid})
	if err != nil {
		t.Fatal(err)
	}
	body, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(body)
	hash := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, hash[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature)
}
