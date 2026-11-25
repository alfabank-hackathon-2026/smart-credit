package jwt

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/config"
	"github.com/alfabank-hackathon-2026/smart-credit/services/client-service/internal/domain"
)

type ServiceVerifier struct {
	key    *rsa.PublicKey
	keyID  string
	issuer string
	maxTTL int64
}

func NewServiceVerifier(cfg config.AgentServiceJWTConfig) (*ServiceVerifier, error) {
	if cfg.PublicKeyPath == "" && cfg.KeyID == "" {
		return &ServiceVerifier{}, nil
	}
	if cfg.PublicKeyPath == "" || strings.TrimSpace(cfg.KeyID) == "" || strings.TrimSpace(cfg.Issuer) == "" || cfg.MaxTTL < time.Second {
		return nil, fmt.Errorf("configure agent service JWT public key path, key ID, issuer and maximum lifetime")
	}
	data, err := os.ReadFile(cfg.PublicKeyPath)
	if err != nil {
		return nil, fmt.Errorf("read agent service JWT public key: %w", err)
	}
	block, rest := pem.Decode(data)
	if block == nil || len(bytes.TrimSpace(rest)) != 0 {
		return nil, fmt.Errorf("agent service JWT public key must be one PEM block")
	}
	var key *rsa.PublicKey
	switch block.Type {
	case "PUBLIC KEY":
		value, parseErr := x509.ParsePKIXPublicKey(block.Bytes)
		if parseErr != nil {
			return nil, fmt.Errorf("parse agent service JWT public key: %w", parseErr)
		}
		key, _ = value.(*rsa.PublicKey)
	case "RSA PUBLIC KEY":
		key, err = x509.ParsePKCS1PublicKey(block.Bytes)
		if err != nil {
			return nil, fmt.Errorf("parse agent service JWT public key: %w", err)
		}
	}
	if key == nil || key.N.BitLen() < 2048 {
		return nil, fmt.Errorf("agent service JWT public key must be RSA with at least 2048 bits")
	}
	return &ServiceVerifier{key: key, keyID: cfg.KeyID, issuer: cfg.Issuer, maxTTL: int64(cfg.MaxTTL / time.Second)}, nil
}

func (v *ServiceVerifier) Verify(token string) error {
	if v.key == nil {
		return domain.ErrIdentityUnavailable
	}
	signed, err := parseRS256(token)
	now := time.Now().Unix()
	c := signed.claims
	if err != nil || signed.keyID != v.keyID || c.Subject != "agent-service" || !c.validFor(v.issuer, "client-service", now) ||
		c.Expires-now > v.maxTTL || (c.IssuedAt != nil && (*c.IssuedAt > now || *c.IssuedAt < c.Expires-v.maxTTL)) ||
		!signed.validSignature(v.key) {
		return errInvalidToken
	}
	return nil
}
