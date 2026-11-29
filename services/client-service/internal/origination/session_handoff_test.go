package origination

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestHandoffTokenHashRejectsNonCanonicalOrMalformedSecrets(t *testing.T) {
	secret := base64.RawURLEncoding.EncodeToString(make([]byte, 32))
	got, ok := handoffTokenHash(secret)
	if !ok || got != sha256.Sum256([]byte(secret)) {
		t.Fatal("valid bearer token rejected")
	}
	for _, bad := range []string{"", secret + "=", secret[:42], secret + "A", strings.Repeat("/", 43), secret[:42] + "B"} {
		if _, ok := handoffTokenHash(bad); ok {
			t.Fatalf("malformed bearer token accepted: %q", bad)
		}
	}
}
