package servicejwt

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestServiceJWTSeparateIdentity(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "service.pem")
	data, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: data}), 0o600); err != nil {
		t.Fatal(err)
	}
	signer, err := New(path, "service-key", "agent-issuer")
	if err != nil {
		t.Fatal(err)
	}
	token, err := signer.Token()
	if err != nil {
		t.Fatal(err)
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		t.Fatal("invalid JWT")
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if err := rsa.VerifyPKCS1v15(&key.PublicKey, crypto.SHA256, digest[:], signature); err != nil {
		t.Fatal(err)
	}
	var header map[string]string
	rawHeader, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawHeader, &header); err != nil || header["kid"] != "service-key" || header["alg"] != "RS256" {
		t.Fatal("invalid header", err)
	}
	var claims struct {
		Issuer   string `json:"iss"`
		Subject  string `json:"sub"`
		Audience string `json:"aud"`
		IssuedAt int64  `json:"iat"`
		Expires  int64  `json:"exp"`
	}
	rawClaims, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(rawClaims, &claims); err != nil {
		t.Fatal(err)
	}
	if claims.Issuer != "agent-issuer" || claims.Subject != "agent-service" || claims.Audience != "client-service" || claims.Expires-claims.IssuedAt != 60 || claims.Expires <= time.Now().Unix() {
		t.Fatalf("claims=%+v", claims)
	}
}

func TestServiceJWTMissingAndInvalidKey(t *testing.T) {
	signer, err := New("", "", "issuer")
	if err != nil || signer != nil {
		t.Fatal("missing key must leave access unavailable")
	}
	if _, err := signer.Token(); err == nil {
		t.Fatal("missing key issued a token")
	}
	for _, values := range [][3]string{{"", "kid", "issuer"}, {"missing", "", "issuer"}, {"missing", "kid", ""}, {"missing", "kid", "issuer"}} {
		if _, err := New(values[0], values[1], values[2]); err == nil {
			t.Fatal("invalid key accepted")
		}
	}
	path := filepath.Join(t.TempDir(), "invalid.pem")
	if err := os.WriteFile(path, []byte("not a key"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := New(path, "kid", "issuer"); err == nil {
		t.Fatal("invalid PEM accepted")
	}
}
