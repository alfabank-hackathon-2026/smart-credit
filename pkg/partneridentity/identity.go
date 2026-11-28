// Package partneridentity authenticates narrowly scoped calls between partner services.
package partneridentity

import (
	"bytes"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"os"
	"strings"
	"time"
)

type identity struct{ keyID, issuer, audience, scope string }

// Signer issues credentials for a configured partner service identity.
type Signer struct {
	identity
	key *rsa.PrivateKey
}

// Verifier checks credentials presented by the configured partner service.
type Verifier struct {
	identity
	key *rsa.PublicKey
}

func readKey(path string, config identity) (*pem.Block, error) {
	if path == "" || config.keyID == "" || config.issuer == "" || config.audience == "" || config.scope == "" {
		return nil, errors.New("incomplete partner service identity")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, rest := pem.Decode(bytes.TrimSpace(data))
	if block == nil || len(bytes.TrimSpace(rest)) > 0 || len(block.Headers) != 0 {
		return nil, errors.New("expected one unencrypted PEM key")
	}
	return block, nil
}

func NewSigner(path, keyID, issuer, audience, scope string) (*Signer, error) {
	if path == "" && keyID == "" {
		return nil, nil
	}
	config := identity{keyID, issuer, audience, scope}
	block, err := readKey(path, config)
	if err != nil {
		return nil, err
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "PRIVATE KEY":
		value, err := x509.ParsePKCS8PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		key, _ = value.(*rsa.PrivateKey)
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
		if err != nil {
			return nil, err
		}
	}
	if key == nil || key.N.BitLen() < 2048 {
		return nil, errors.New("expected RSA private key of at least 2048 bits")
	}
	return &Signer{config, key}, nil
}

func NewVerifier(path, keyID, issuer, audience, scope string) (*Verifier, error) {
	if path == "" && keyID == "" {
		return nil, nil
	}
	config := identity{keyID, issuer, audience, scope}
	block, err := readKey(path, config)
	if err != nil {
		return nil, err
	}
	var key *rsa.PublicKey
	switch block.Type {
	case "PUBLIC KEY":
		value, err := x509.ParsePKIXPublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
		key, _ = value.(*rsa.PublicKey)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return nil, err
		}
	}
	if key == nil || key.N.BitLen() < 2048 {
		return nil, errors.New("expected RSA public key of at least 2048 bits")
	}
	return &Verifier{config, key}, nil
}

var encoding = base64.RawURLEncoding

type header struct {
	Algorithm string `json:"alg"`
	KeyID     string `json:"kid"`
}

type claims struct {
	Issuer   string `json:"iss"`
	Subject  string `json:"sub"`
	Audience string `json:"aud"`
	Scope    string `json:"scope"`
	Issued   int64  `json:"iat"`
	Expires  int64  `json:"exp"`
}

func (s *Signer) Token() (string, error) {
	if s == nil {
		return "", errors.New("partner service signer unavailable")
	}
	head, _ := json.Marshal(header{"RS256", s.keyID})
	now := time.Now().Unix()
	body, _ := json.Marshal(claims{s.issuer, s.issuer, s.audience, s.scope, now, now + 60})
	data := encoding.EncodeToString(head) + "." + encoding.EncodeToString(body)
	digest := sha256.Sum256([]byte(data))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	return data + "." + encoding.EncodeToString(sig), nil
}

func (v *Verifier) Verify(token string) bool {
	if v == nil || len(token) > 8192 {
		return false
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return false
	}
	head, e1 := encoding.DecodeString(parts[0])
	body, e2 := encoding.DecodeString(parts[1])
	sig, e3 := encoding.DecodeString(parts[2])
	var h header
	var c claims
	if e1 != nil || e2 != nil || e3 != nil || json.Unmarshal(head, &h) != nil || json.Unmarshal(body, &c) != nil || h.Algorithm != "RS256" || h.KeyID != v.keyID {
		return false
	}
	now := time.Now().Unix()
	if c.Issuer != v.issuer || c.Subject != v.issuer || c.Audience != v.audience || c.Scope != v.scope || c.Expires <= now || c.Issued > now || c.Issued < now-60 || c.Expires-c.Issued > 60 {
		return false
	}
	digest := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	return rsa.VerifyPKCS1v15(v.key, crypto.SHA256, digest[:], sig) == nil
}

// InvitationToken derives a repeatable opaque token without persisting the bearer secret.
func (s *Signer) InvitationToken(invitation string) (string, error) {
	if s == nil {
		return "", errors.New("partner service signer unavailable")
	}
	digest := sha256.Sum256([]byte("smartcredit/partner-invitation/v1/" + invitation))
	sig, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}
	secret := sha256.Sum256(sig)
	return encoding.EncodeToString(secret[:]), nil
}
