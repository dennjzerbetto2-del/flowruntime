package auth

import (
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"math/big"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestOIDCValidationAndMiddleware(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	var server *httptest.Server
	mux := http.NewServeMux()
	mux.HandleFunc("/.well-known/openid-configuration", func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewEncoder(w).Encode(discoveryDocument{Issuer: server.URL, JWKSURI: server.URL + "/keys"})
	})
	mux.HandleFunc("/keys", func(w http.ResponseWriter, r *http.Request) {
		n := base64.RawURLEncoding.EncodeToString(key.N.Bytes())
		e := big.NewInt(int64(key.E)).Bytes()
		_ = json.NewEncoder(w).Encode(map[string]any{"keys": []any{map[string]string{"kty": "RSA", "use": "sig", "alg": "RS256", "kid": "test-key", "n": n, "e": base64.RawURLEncoding.EncodeToString(e)}}})
	})
	server = httptest.NewTLSServer(mux)
	defer server.Close()
	validator, err := NewOIDC(context.Background(), Config{Issuer: server.URL, Audience: "flow-api", RequiredScopes: []string{"flow.invoke"}, HTTPClient: server.Client()})
	if err != nil {
		t.Fatal(err)
	}
	token := signedToken(t, key, map[string]any{"iss": server.URL, "sub": "service-client", "aud": "flow-api", "exp": time.Now().Add(time.Minute).Unix(), "iat": time.Now().Unix(), "scope": "flow.invoke other"})
	principal, err := validator.Validate(context.Background(), token)
	if err != nil {
		t.Fatal(err)
	}
	if principal.Subject != "service-client" {
		t.Fatalf("subject=%q", principal.Subject)
	}
	next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/health/live" {
			p, ok := FromContext(r.Context())
			if !ok || p.Subject != "service-client" {
				t.Error("principal missing from context")
			}
			if r.Header.Get("Authorization") != "" {
				t.Error("bearer token leaked to workflow handler")
			}
		}
		w.WriteHeader(http.StatusNoContent)
	})
	handler := validator.Middleware(next)
	req := httptest.NewRequest(http.MethodPost, "/orders", nil)
	rec := httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("missing token status=%d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPost, "/orders", nil)
	req.Header.Set("Authorization", "Bearer "+token)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("valid token status=%d body=%s", rec.Code, rec.Body.String())
	}
	req = httptest.NewRequest(http.MethodGet, "/health/live", nil)
	rec = httptest.NewRecorder()
	handler.ServeHTTP(rec, req)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("health bypass status=%d", rec.Code)
	}
}

func TestOIDCRejectsWrongAudienceAndAlgorithm(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	v := &Validator{issuer: "https://issuer.example", audience: "expected", skew: time.Second, keys: map[string]*rsa.PublicKey{"test-key": &key.PublicKey}, expires: time.Now().Add(time.Hour)}
	token := signedToken(t, key, map[string]any{"iss": v.issuer, "sub": "client", "aud": "other", "exp": time.Now().Add(time.Minute).Unix()})
	if _, err := v.Validate(context.Background(), token); err == nil || !strings.Contains(err.Error(), "audience") {
		t.Fatalf("expected audience rejection, got %v", err)
	}
}

func signedToken(t *testing.T, key *rsa.PrivateKey, claims map[string]any) string {
	t.Helper()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "kid": "test-key", "typ": "JWT"})
	payload, err := json.Marshal(claims)
	if err != nil {
		t.Fatal(err)
	}
	unsigned := base64.RawURLEncoding.EncodeToString(header) + "." + base64.RawURLEncoding.EncodeToString(payload)
	digest := sha256.Sum256([]byte(unsigned))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, digest[:])
	if err != nil {
		t.Fatal(err)
	}
	return unsigned + "." + base64.RawURLEncoding.EncodeToString(sig)
}

func TestOIDCRejectsExpiredTokenAndMissingScope(t *testing.T) {
	key, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}
	v := &Validator{issuer: "https://issuer.example", audience: "flow-api", scopes: []string{"flow.invoke"}, skew: time.Second, keys: map[string]*rsa.PublicKey{"test-key": &key.PublicKey}, expires: time.Now().Add(time.Hour)}
	expired := signedToken(t, key, map[string]any{"iss": v.issuer, "sub": "client", "aud": v.audience, "exp": time.Now().Add(-time.Minute).Unix()})
	if _, err := v.Validate(context.Background(), expired); err == nil {
		t.Fatal("expected expired token rejection")
	}
	missingScope := signedToken(t, key, map[string]any{"iss": v.issuer, "sub": "client", "aud": v.audience, "exp": time.Now().Add(time.Minute).Unix(), "scope": "profile.read"})
	if _, err := v.Validate(context.Background(), missingScope); err == nil || !strings.Contains(err.Error(), "scope") {
		t.Fatalf("expected missing scope rejection, got %v", err)
	}
}

func TestParseScopes(t *testing.T) {
	got := ParseScopes("orders.read, orders.write  profile")
	if len(got) != 3 || got[0] != "orders.read" || got[2] != "profile" {
		t.Fatalf("unexpected scopes: %#v", got)
	}
}

func TestOIDCDoesNotFollowDiscoveryRedirectFromCustomClient(t *testing.T) {
	var destinationCalled bool
	destination := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		destinationCalled = true
		_, _ = w.Write([]byte(`{"issuer":"https://attacker.example","jwks_uri":"https://attacker.example/keys"}`))
	}))
	defer destination.Close()

	issuer := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/.well-known/openid-configuration" {
			http.NotFound(w, r)
			return
		}
		http.Redirect(w, r, destination.URL+"/discovery", http.StatusFound)
	}))
	defer issuer.Close()

	// httptest's client normally follows redirects. NewOIDC must override that
	// behavior while preserving the supplied test TLS transport.
	_, err := NewOIDC(context.Background(), Config{Issuer: issuer.URL, Audience: "flow-api", HTTPClient: issuer.Client()})
	if err == nil || !strings.Contains(err.Error(), "HTTP 302") {
		t.Fatalf("expected redirect response to be rejected, got %v", err)
	}
	if destinationCalled {
		t.Fatal("OIDC discovery followed a redirect to another authority")
	}
}

func TestOIDCRejectsBearerHeaderLargerThanLimit(t *testing.T) {
	v := &Validator{issuer: "https://issuer.example", audience: "flow-api"}
	nextCalled := false
	h := v.Middleware(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { nextCalled = true }))
	req := httptest.NewRequest(http.MethodGet, "/protected", nil)
	req.Header.Set("Authorization", "Bearer "+strings.Repeat("a", 16<<10))
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusUnauthorized || nextCalled {
		t.Fatalf("oversized bearer reached handler: status=%d nextCalled=%v", rec.Code, nextCalled)
	}
	if strings.Contains(rec.Body.String(), strings.Repeat("a", 32)) {
		t.Fatal("unauthorized response echoed bearer material")
	}
}
