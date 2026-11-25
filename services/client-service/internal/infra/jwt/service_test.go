package jwt

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
)

func TestServiceIdentity(t *testing.T) {
	serviceKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	authKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "agent-service.pem")
	publicKey := pem.EncodeToMemory(&pem.Block{Type: "RSA PUBLIC KEY", Bytes: x509.MarshalPKCS1PublicKey(&serviceKey.PublicKey)})
	if err := os.WriteFile(path, publicKey, 0o600); err != nil {
		t.Fatal(err)
	}
	const kid = "service-key"
	verifier, err := NewServiceVerifier(config.AgentServiceJWTConfig{
		PublicKeyPath: path, KeyID: kid, Issuer: "agent-service", MaxTTL: 2 * time.Minute,
	})
	if err != nil {
		t.Fatal(err)
	}

	now := time.Now()
	valid := map[string]any{
		"sub": "agent-service", "iss": "agent-service", "aud": "client-service", "exp": now.Add(time.Minute).Unix(), "iat": now.Unix(),
	}
	if err := verifier.Verify(signToken(t, serviceKey, kid, "RS256", valid)); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		name, claim string
		value       any
	}{
		{"wrong subject", "sub", "some-service"},
		{"wrong issuer", "iss", "smart-credit-auth"},
		{"wrong audience", "aud", "smart-credit"},
		{"expired", "exp", now.Add(-time.Minute).Unix()},
		{"long expiry", "exp", now.Add(time.Hour).Unix()},
		{"long lifetime", "iat", now.Add(-time.Hour).Unix()},
		{"future issued-at", "iat", now.Add(time.Minute).Unix()},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload := maps.Clone(valid)
			payload[tc.claim] = tc.value
			if err := verifier.Verify(signToken(t, serviceKey, kid, "RS256", payload)); !errors.Is(err, errInvalidToken) {
				t.Fatalf("invalid claim produced %v", err)
			}
		})
	}
	for _, token := range []string{
		signToken(t, authKey, kid, "RS256", valid),
		signToken(t, serviceKey, "unknown", "RS256", valid),
		signToken(t, serviceKey, kid, "none", valid),
	} {
		if err := verifier.Verify(token); !errors.Is(err, errInvalidToken) {
			t.Fatalf("invalid signature or JOSE header produced %v", err)
		}
	}
}

func TestServiceIdentityWithoutKey(t *testing.T) {
	verifier, err := NewServiceVerifier(config.AgentServiceJWTConfig{})
	if err != nil {
		t.Fatal(err)
	}
	if err := verifier.Verify("token"); !errors.Is(err, domain.ErrIdentityUnavailable) {
		t.Fatalf("unconfigured verifier produced %v", err)
	}
}
