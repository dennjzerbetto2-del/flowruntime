package security

import (
	"strings"
	"testing"
)

func TestRedactText(t *testing.T) {
	input := `request failed Authorization: Bearer abc.def.ghi client_secret=supersecret {"refresh_token":"refresh-secret"} https://id.example/token?access_token=xyz&state=ok`
	got := RedactText(input)
	for _, secret := range []string{"abc.def.ghi", "supersecret", "refresh-secret", "xyz"} {
		if strings.Contains(got, secret) {
			t.Fatalf("secret %q leaked in %q", secret, got)
		}
	}
	if !strings.Contains(got, "[REDACTED]") || !strings.Contains(got, "state=ok") {
		t.Fatalf("unexpected redaction result: %q", got)
	}
}

func TestIsSensitiveKey(t *testing.T) {
	for _, key := range []string{"Authorization", "X-API-Key", "client_secret", "refreshToken", "Cookie", "db_password"} {
		if !IsSensitiveKey(key) {
			t.Errorf("%q should be sensitive", key)
		}
	}
	if IsSensitiveKey("content-type") {
		t.Fatal("content-type must not be sensitive")
	}
}
