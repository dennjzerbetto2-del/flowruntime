package config

import (
	"strings"
	"testing"
)

func TestValidateRequiresTerminalReturnOrResponse(t *testing.T) {
	cfg := &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"}, Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{{ID: "noop", Transform: &TransformSpec{Value: map[string]any{"ok": true}}}}}}}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-018") {
		t.Fatalf("expected missing response diagnostic, got %v", err)
	}
}
func TestValidateRejectsUnknownDependency(t *testing.T) {
	cfg := &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"}, Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{{ID: "x", Call: &CallSpec{Dependency: "missing", Method: "GET", Path: "/x"}}, {ID: "done", Return: &ResponseSpec{Status: 204}}}}}}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-014") {
		t.Fatalf("expected unknown dependency diagnostic, got %v", err)
	}
}

func TestValidateRejectsResponseAndReturnTogether(t *testing.T) {
	cfg := &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"}, Endpoints: []Endpoint{{
		Method: "GET", Path: "/x",
		Steps:    []Step{{ID: "done", Return: &ResponseSpec{Status: 204}}},
		Response: &ResponseSpec{Status: 200},
	}}}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-021") {
		t.Fatalf("expected mutually-exclusive response diagnostic, got %v", err)
	}
}

func TestValidateRejectsUnsafeRetryWithoutIdempotencyKey(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "payments"},
		Dependencies: map[string]DependencyConfig{
			"payment": {BaseURL: "http://payment.local"},
		},
		Endpoints: []Endpoint{{Method: "POST", Path: "/payments", Response: &ResponseSpec{}, Steps: []Step{{
			ID: "create", Call: &CallSpec{Dependency: "payment", Method: "POST", Path: "/payments", Retry: &RetryConfig{RetryOn: []int{503}}},
		}}}},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-041") {
		t.Fatalf("expected idempotency validation error, got %v", err)
	}
}

func TestValidateAcceptsRetryAndCircuitBreakerPolicies(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "payments"},
		Runtime:    RuntimeConfig{MaxConcurrentCalls: 128},
		Dependencies: map[string]DependencyConfig{
			"payment": {BaseURL: "http://payment.local", CircuitBreaker: &CircuitBreakerConfig{FailureThreshold: 4, OpenDuration: "8s", HalfOpenMaxCalls: 2}},
		},
		Endpoints: []Endpoint{{Method: "POST", Path: "/payments", Response: &ResponseSpec{}, Steps: []Step{{
			ID: "create", Call: &CallSpec{Dependency: "payment", Method: "POST", Path: "/payments", IdempotencyKey: "${request.header.Idempotency-Key}", Retry: &RetryConfig{MaxAttempts: 3, InitialBackoff: "100ms", MaxBackoff: "1s", RetryOn: []int{502, 503, 504}}},
		}}}},
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid resilience config rejected: %v", err)
	}
}

func TestValidateOutboundSecurityConfiguration(t *testing.T) {
	base := func(dep DependencyConfig) *Config {
		return &Config{
			APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"},
			Dependencies: map[string]DependencyConfig{"catalog": dep},
			Endpoints:    []Endpoint{{Method: "GET", Path: "/items", Response: &ResponseSpec{}}},
		}
	}

	if err := Validate(base(DependencyConfig{BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"127.0.0.0/8"}, TLS: &TLSConfig{CAFile: "/etc/ssl/custom-ca.pem"}})); err != nil {
		t.Fatalf("valid outbound security configuration rejected: %v", err)
	}
	if err := Validate(base(DependencyConfig{BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"10.20.0.0/16"}})); err != nil {
		t.Fatalf("specific private service CIDR rejected: %v", err)
	}
	if err := Validate(base(DependencyConfig{BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"not-a-cidr"}})); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-048") {
		t.Fatalf("expected invalid CIDR diagnostic, got %v", err)
	}
	if err := Validate(base(DependencyConfig{BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"0.0.0.0/0"}})); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-053") {
		t.Fatalf("expected overly broad CIDR diagnostic, got %v", err)
	}
	if err := Validate(base(DependencyConfig{BaseURL: "http://catalog.example.test", TLS: &TLSConfig{CAFile: "/etc/ssl/custom-ca.pem"}})); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-050") {
		t.Fatalf("expected TLS-on-HTTP diagnostic, got %v", err)
	}
	if err := Validate(base(DependencyConfig{BaseURL: "https://catalog.example.test", TLS: &TLSConfig{CertFile: "/etc/certs/client.crt"}})); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-051") {
		t.Fatalf("expected incomplete mTLS pair diagnostic, got %v", err)
	}
}

func TestValidateRejectsDependencyURLWithCredentialsOrQuery(t *testing.T) {
	for _, raw := range []string{
		"https://user:password@catalog.example.test",
		"https://catalog.example.test?token=secret",
		"https://catalog.example.test?",
		"https://catalog.example.test#fragment",
		"https://catalog.example.test#",
	} {
		t.Run(raw, func(t *testing.T) {
			cfg := &Config{
				APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"},
				Dependencies: map[string]DependencyConfig{"catalog": {BaseURL: raw}},
				Endpoints:    []Endpoint{{Method: "GET", Path: "/items", Response: &ResponseSpec{}}},
			}
			if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-004") {
				t.Fatalf("expected invalid baseURL diagnostic, got %v", err)
			}
		})
	}
}

func TestValidateOptionalOAuth2DependencyConfiguration(t *testing.T) {
	base := func(auth *OAuth2Config) *Config {
		return &Config{
			APIVersion: APIVersion, Service: ServiceConfig{Name: "svc"},
			Dependencies: map[string]DependencyConfig{"legacy": {BaseURL: "https://legacy.internal"}, "orders": {BaseURL: "https://orders.example", Auth: auth}},
			Endpoints:    []Endpoint{{Method: "GET", Path: "/x", Response: &ResponseSpec{}}},
		}
	}
	valid := &OAuth2Config{Type: "oauth2-client-credentials", TokenURL: "https://identity.example/token", ClientIDEnv: "ORDERS_CLIENT_ID", ClientSecretEnv: "ORDERS_CLIENT_SECRET", Scopes: []string{"orders.read"}, Audience: "orders-api"}
	if err := Validate(base(valid)); err != nil {
		t.Fatalf("valid OAuth2 config rejected: %v", err)
	}
	if err := Validate(base(nil)); err != nil {
		t.Fatalf("dependency without auth must remain valid: %v", err)
	}
	invalid := *valid
	invalid.TokenURL = "http://identity.example/token"
	if err := Validate(base(&invalid)); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-055") {
		t.Fatalf("expected HTTPS validation error, got %v", err)
	}
}
