package httpclient

import (
	"context"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestOAuth2ClientCredentialsAndTokenCache(t *testing.T) {
	t.Setenv("FLOW_TEST_OAUTH_CLIENT_ID", "client-id")
	t.Setenv("FLOW_TEST_OAUTH_CLIENT_SECRET", "client-secret")
	var tokenCalls atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/token":
			tokenCalls.Add(1)
			user, password, ok := r.BasicAuth()
			if !ok || user != "client-id" || password != "client-secret" {
				http.Error(w, "invalid client", http.StatusUnauthorized)
				return
			}
			if err := r.ParseForm(); err != nil {
				http.Error(w, "invalid form", http.StatusBadRequest)
				return
			}
			if r.Form.Get("grant_type") != "client_credentials" || r.Form.Get("scope") != "orders.read orders.write" || r.Form.Get("audience") != "orders-api" {
				http.Error(w, "invalid form values", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"access_token":"test-access-token","token_type":"Bearer","expires_in":3600}`)
		case "/resource":
			if got := r.Header.Get("Authorization"); got != "Bearer test-access-token" {
				http.Error(w, "missing bearer", http.StatusUnauthorized)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprint(w, `{"ok":true}`)
		default:
			http.NotFound(w, r)
		}
	}))
	defer server.Close()

	cert := server.Certificate()
	caPath := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := x509.ParseCertificate(cert.Raw); err != nil {
		t.Fatal(err)
	}

	client, err := NewWithPolicies(map[string]DependencyPolicy{
		"orders": {
			BaseURL: server.URL, AllowedCIDRs: []string{"127.0.0.1/32"}, TLS: &TLSConfig{CAFile: caPath},
			Auth: &OAuth2Config{TokenURL: server.URL + "/token", ClientIDEnv: "FLOW_TEST_OAUTH_CLIENT_ID", ClientSecretEnv: "FLOW_TEST_OAUTH_CLIENT_SECRET", Scopes: []string{"orders.read", "orders.write"}, Audience: "orders-api", AllowedCIDRs: []string{"127.0.0.1/32"}, CAFile: caPath},
		},
	})
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 2; i++ {
		result, callErr := client.Do(context.Background(), Request{Dependency: "orders", Method: http.MethodGet, URL: server.URL + "/resource", Headers: map[string]string{"Authorization": "Bearer workflow-token"}})
		if callErr != nil {
			t.Fatal(callErr)
		}
		if result.Status != http.StatusOK {
			t.Fatalf("status = %d", result.Status)
		}
	}
	if got := tokenCalls.Load(); got != 1 {
		t.Fatalf("token endpoint calls = %d, want 1", got)
	}
}

func TestDependencyWithoutAuthDoesNotInjectAuthorization(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "" {
			t.Errorf("unexpected Authorization header: %q", got)
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer server.Close()
	client, err := NewWithPolicies(map[string]DependencyPolicy{"legacy": {BaseURL: server.URL, AllowedCIDRs: []string{"127.0.0.1/32"}}})
	if err != nil {
		t.Fatal(err)
	}
	result, err := client.Do(context.Background(), Request{Dependency: "legacy", Method: http.MethodGet, URL: server.URL, Headers: map[string]string{"X-Request-ID": "test"}})
	if err != nil {
		t.Fatal(err)
	}
	if result.Status != http.StatusNoContent {
		t.Fatalf("status = %d", result.Status)
	}
}

func TestOAuth2RequiresHTTPSAndCredentials(t *testing.T) {
	t.Setenv("ID", "client")
	t.Setenv("SECRET", "secret")
	if _, err := newOAuthTokenSource(OAuth2Config{TokenURL: "http://identity.example/token", ClientIDEnv: "ID", ClientSecretEnv: "SECRET"}); err == nil || !strings.Contains(err.Error(), "HTTPS") {
		t.Fatalf("expected HTTPS validation error, got %v", err)
	}
}

func TestOAuth2ProviderErrorDoesNotExposeCredentialsOrResponseBody(t *testing.T) {
	const clientID = "contract-client-id"
	const clientSecret = "contract-client-secret"
	const providerSecret = "provider-debug-secret"
	t.Setenv("FLOW_TEST_OAUTH_CONTRACT_ID", clientID)
	t.Setenv("FLOW_TEST_OAUTH_CONTRACT_SECRET", clientSecret)
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		user, password, ok := r.BasicAuth()
		if !ok || user != clientID || password != clientSecret {
			t.Errorf("OAuth2 client authentication was not supplied")
		}
		http.Error(w, "provider diagnostic: "+providerSecret, http.StatusInternalServerError)
	}))
	defer server.Close()

	cert := server.Certificate()
	caPath := filepath.Join(t.TempDir(), "oauth-contract-ca.pem")
	if err := os.WriteFile(caPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	source, err := newOAuthTokenSource(OAuth2Config{
		TokenURL: server.URL + "/token", ClientIDEnv: "FLOW_TEST_OAUTH_CONTRACT_ID",
		ClientSecretEnv: "FLOW_TEST_OAUTH_CONTRACT_SECRET", AllowedCIDRs: []string{"127.0.0.1/32"}, CAFile: caPath,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = source.Token(context.Background())
	if err == nil || !strings.Contains(err.Error(), "HTTP 500") {
		t.Fatalf("expected generic provider status error, got %v", err)
	}
	for _, secret := range []string{clientID, clientSecret, providerSecret} {
		if strings.Contains(err.Error(), secret) {
			t.Fatalf("OAuth2 error leaked sensitive value %q: %v", secret, err)
		}
	}
}
