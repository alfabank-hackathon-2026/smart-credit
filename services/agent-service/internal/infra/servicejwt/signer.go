package servicejwt

import (
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"time"
)

type Signer struct {
	key    *rsa.PrivateKey
	keyID  string
	issuer string
}

func New(path, keyID, issuer string) (*Signer, error) {
	if path == "" && keyID == "" {
		return nil, nil
	}

	if path == "" || keyID == "" || issuer == "" {
		return nil, errors.New("incomplete agent service JWT configuration")
	}

	key, err := loadKey(path)
	if err != nil {
		return nil, err
	}

	return &Signer{key: key, keyID: keyID, issuer: issuer}, nil
}

func (s *Signer) Token() (string, error) {
	if s == nil || s.key == nil {
		return "", errors.New("agent service JWT signing key is not configured")
	}

	header, err := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT", "kid": s.keyID})
	if err != nil {
		return "", err
	}

	now := time.Now().Unix()
	claims, err := json.Marshal(map[string]any{
		"iss": s.issuer, "sub": "agent-service", "aud": "client-service",
		"iat": now, "exp": now + 60,
	})
	if err != nil {
		return "", err
	}

	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(claims)
	digest := sha256.Sum256([]byte(unsigned))
	signature, err := rsa.SignPKCS1v15(rand.Reader, s.key, crypto.SHA256, digest[:])
	if err != nil {
		return "", err
	}

	return unsigned + "." + base64.RawURLEncoding.EncodeToString(signature), nil
}
