package servicejwt

import (
	"bytes"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
)

func loadKey(path string) (*rsa.PrivateKey, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open JWT private key: %w", err)
	}
	defer func() { _ = f.Close() }()
	const maxKeyBytes = 64 << 10
	data, err := io.ReadAll(io.LimitReader(f, maxKeyBytes+1))
	if err != nil {
		return nil, fmt.Errorf("read JWT private key: %w", err)
	}
	if len(data) > maxKeyBytes {
		return nil, errors.New("JWT private key file is too large")
	}
	data = bytes.TrimSpace(data)
	block, rest := pem.Decode(data)
	if block == nil || !bytes.HasPrefix(data, []byte("-----BEGIN "+block.Type+"-----")) || len(bytes.TrimSpace(rest)) != 0 || len(block.Headers) != 0 {
		return nil, errors.New("JWT private key must contain one unencrypted PEM block")
	}
	var key *rsa.PrivateKey
	switch block.Type {
	case "RSA PRIVATE KEY":
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	case "PRIVATE KEY":
		var parsed any
		parsed, err = x509.ParsePKCS8PrivateKey(block.Bytes)
		if err == nil {
			var ok bool
			key, ok = parsed.(*rsa.PrivateKey)
			if !ok {
				return nil, errors.New("JWT private key must be RSA")
			}
		}
	default:
		return nil, errors.New("JWT private key must be PKCS#1 or PKCS#8 RSA")
	}
	if err != nil {
		return nil, errors.New("cannot parse JWT private key")
	}
	if key.N.BitLen() < 2048 || key.N.BitLen() > 8192 || key.E < 3 || key.E > 2147483647 || key.E%2 == 0 {
		return nil, errors.New("JWT RSA key must have 2048 to 8192 bits and a valid exponent")
	}
	if err := key.Validate(); err != nil {
		return nil, errors.New("invalid JWT RSA private key")
	}
	key.Precompute()
	return key, nil
}
