package compiler

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/ir"
)

func TestCompileBuildsIRAndMovesReturnToWorkflowResponse(t *testing.T) {
	cfg := &config.Config{
		APIVersion:   config.APIVersion,
		Service:      config.ServiceConfig{Name: "orders"},
		Server:       config.ServerConfig{Address: ":8080"},
		Dependencies: map[string]config.DependencyConfig{"customer": {BaseURL: "http://customer:8080", Timeout: "2s"}},
		Endpoints: []config.Endpoint{{Method: "post", Path: "/orders/{id}", Timeout: "4s", Steps: []config.Step{
			{ID: "customer", Call: &config.CallSpec{Dependency: "customer", Method: "get", Path: "/customers/${request.path.id}"}},
			{ID: "result", Return: &config.ResponseSpec{Status: 202, Body: "${steps.customer.body}"}},
		}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(program.Endpoints) != 1 {
		t.Fatalf("endpoints=%d", len(program.Endpoints))
	}
	ep := program.Endpoints[0]
	if ep.Method != "POST" {
		t.Fatalf("method=%s", ep.Method)
	}
	if len(ep.Workflow.Steps) != 1 || ep.Workflow.Steps[0].Kind != ir.StepCall {
		t.Fatalf("workflow=%#v", ep.Workflow)
	}
	if ep.Workflow.Response.Status != 202 {
		t.Fatalf("response=%#v", ep.Workflow.Response)
	}
	if key := ep.Workflow.Steps[0].Call.IdempotencyKey; key != nil {
		t.Fatalf("omitted idempotencyKey must compile to nil, got %#v", key)
	}
	if program.Dependencies["customer"].Timeout.Seconds() != 2 {
		t.Fatalf("dependency=%#v", program.Dependencies["customer"])
	}
}

func TestCompileDetachesIRValuesFromConfig(t *testing.T) {
	body := map[string]any{"nested": map[string]any{"value": "before"}}
	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "svc"},
		Endpoints:  []config.Endpoint{{Method: "GET", Path: "/x", Steps: []config.Step{{ID: "mapped", Transform: &config.TransformSpec{Value: body}}, {ID: "done", Return: &config.ResponseSpec{Body: "${steps.mapped.body}"}}}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	body["nested"].(map[string]any)["value"] = "after"
	compiled := program.Endpoints[0].Workflow.Steps[0].Transform.Value.(map[string]any)
	got := compiled["nested"].(map[string]any)["value"]
	if got != "before" {
		t.Fatalf("IR aliased mutable config: got %v", got)
	}
}

func TestCompileCELConditionAndParallelGroup(t *testing.T) {
	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "orders"},
		Dependencies: map[string]config.DependencyConfig{
			"customer": {BaseURL: "http://customer:8080"},
		},
		Endpoints: []config.Endpoint{{Method: "GET", Path: "/orders/{id}", Steps: []config.Step{
			{ID: "customer", Call: &config.CallSpec{Dependency: "customer", Method: "GET", Path: "/customers/${request.path.id}"}},
			{ID: "optional", When: `steps.customer.body.active == true`, Transform: &config.TransformSpec{Value: map[string]any{"enabled": true}}},
			{ID: "lookups", Parallel: &config.ParallelSpec{MaxConcurrency: 2, Timeout: "1500ms", Steps: []config.Step{
				{ID: "profile", Transform: &config.TransformSpec{Value: map[string]any{"kind": "profile"}}},
				{ID: "flags", When: `request.body.includeFlags == true`, Transform: &config.TransformSpec{Value: map[string]any{"kind": "flags"}}},
			}}},
			{ID: "done", Return: &config.ResponseSpec{Body: "${steps.lookups.body}"}},
		}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	steps := program.Endpoints[0].Workflow.Steps
	if len(steps) != 3 {
		t.Fatalf("compiled steps=%d, want 3", len(steps))
	}
	if steps[1].When == nil || steps[1].When.Source != `steps.customer.body.active == true` {
		t.Fatalf("CEL condition not compiled: %#v", steps[1].When)
	}
	if steps[2].Kind != ir.StepParallel || steps[2].Parallel.MaxConcurrency != 2 || steps[2].Parallel.Timeout.String() != "1.5s" {
		t.Fatalf("parallel IR mismatch: %#v", steps[2])
	}
	if len(steps[2].Parallel.Steps) != 2 || steps[2].Parallel.Steps[1].When == nil {
		t.Fatalf("parallel child conditions not compiled: %#v", steps[2].Parallel.Steps)
	}
}

func TestCompileBuildsNestedParallelAndSharedRuntimeBudget(t *testing.T) {
	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "nested"},
		Runtime:    config.RuntimeConfig{MaxConcurrentCalls: 32, MaxConcurrentBranches: 12},
		Endpoints: []config.Endpoint{{Method: "GET", Path: "/nested", Steps: []config.Step{
			{ID: "outer", Parallel: &config.ParallelSpec{ErrorPolicy: "continue-on-error", Steps: []config.Step{
				{ID: "inner", Parallel: &config.ParallelSpec{MaxConcurrency: 2, Steps: []config.Step{{ID: "leaf", Transform: &config.TransformSpec{Value: true}}}}},
			}}},
			{ID: "done", Return: &config.ResponseSpec{Body: "${steps.outer.body.inner.body.leaf.body}"}},
		}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if program.Runtime.MaxConcurrentBranches != 12 {
		t.Fatalf("runtime branch budget=%d, want 12", program.Runtime.MaxConcurrentBranches)
	}
	outer := program.Endpoints[0].Workflow.Steps[0]
	if outer.Parallel.ErrorPolicy != "continue-on-error" || outer.Parallel.Steps[0].Kind != ir.StepParallel {
		t.Fatalf("nested parallel not compiled: %#v", outer.Parallel)
	}
}

func TestCompileBuildsResiliencePoliciesIntoDSLIndependentIR(t *testing.T) {
	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "payments"},
		Runtime:    config.RuntimeConfig{MaxConcurrentCalls: 96},
		Dependencies: map[string]config.DependencyConfig{
			"payment": {BaseURL: "http://payment.local", CircuitBreaker: &config.CircuitBreakerConfig{FailureThreshold: 4, OpenDuration: "8s", HalfOpenMaxCalls: 2}},
		},
		Endpoints: []config.Endpoint{{Method: "POST", Path: "/payments", Response: &config.ResponseSpec{}, Steps: []config.Step{{
			ID: "create", Call: &config.CallSpec{
				Dependency: "payment", Method: "POST", Path: "/payments", IdempotencyKey: "${request.header.Idempotency-Key}",
				Retry: &config.RetryConfig{MaxAttempts: 3, InitialBackoff: "100ms", MaxBackoff: "1s", RetryOn: []int{502, 503, 504}},
			},
		}}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if program.Runtime.MaxConcurrentCalls != 96 {
		t.Fatalf("runtime concurrency=%d, want 96", program.Runtime.MaxConcurrentCalls)
	}
	dep := program.Dependencies["payment"]
	if dep.CircuitBreaker == nil || dep.CircuitBreaker.FailureThreshold != 4 || dep.CircuitBreaker.OpenDuration != 8*time.Second || dep.CircuitBreaker.HalfOpenMaxCalls != 2 {
		t.Fatalf("circuit breaker policy not compiled: %#v", dep.CircuitBreaker)
	}
	call := program.Endpoints[0].Workflow.Steps[0].Call
	if call.Retry == nil || call.Retry.MaxAttempts != 3 || call.Retry.InitialBackoff != 100*time.Millisecond || call.Retry.MaxBackoff != time.Second || call.Retry.Jitter != 0.2 {
		t.Fatalf("retry policy not compiled: %#v", call.Retry)
	}
	if call.IdempotencyKey != "${request.header.Idempotency-Key}" {
		t.Fatalf("idempotency key expression not preserved: %#v", call.IdempotencyKey)
	}
}

func TestCompileCELDiagnosticIncludesYAMLSourcePosition(t *testing.T) {
	content := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: gate
        when: request.body. == true
        transform:
          value: true
      - id: done
        return: { status: 200 }
`
	path := filepath.Join(t.TempDir(), "flow.yaml")
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(path)
	if err != nil {
		t.Fatalf("configuration validation should defer CEL parsing to compiler: %v", err)
	}
	_, err = Compile(cfg)
	if err == nil {
		t.Fatal("expected invalid CEL expression")
	}
	if !strings.Contains(err.Error(), path+":10:") || !strings.Contains(err.Error(), "when:") {
		t.Fatalf("expected CEL error with YAML file and line, got %v", err)
	}
}

func TestCompileLoadsAndCompilesStarlarkScript(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, "scripts", "normalize.star"), []byte("def run(input):\n    return {\"value\": input[\"value\"] + 1}\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(root, "flow.yaml")
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: script-service
dependencies: {}
endpoints:
  - method: POST
    path: /normalize
    steps:
      - id: normalized
        script:
          file: scripts/normalize.star
          input:
            value: "${request.body.value}"
    response:
      status: 200
      body: "${steps.normalized.body}"
`
	if err := os.WriteFile(configFile, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatalf("Compile() error = %v", err)
	}
	steps := program.Endpoints[0].Workflow.Steps
	if len(steps) != 1 || steps[0].Kind != ir.StepScript || steps[0].Script == nil || steps[0].Script.Program == nil {
		t.Fatalf("unexpected compiled script step: %#v", steps)
	}
}

func TestCompileRejectsScriptOutsideConfigDirectory(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	if err := os.WriteFile(filepath.Join(outside, "escape.star"), []byte("def run(input): return input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(root, "flow.yaml")
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: script-service
dependencies: {}
endpoints:
  - method: POST
    path: /normalize
    steps:
      - id: normalized
        script:
          file: ../` + filepath.Base(outside) + `/escape.star
          input: {}
    response:
      status: 200
      body: "${steps.normalized.body}"
`
	if err := os.WriteFile(configFile, []byte(yaml), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg, err := config.LoadFile(configFile)
	if err != nil {
		t.Fatal(err)
	}
	_, err = Compile(cfg)
	if err == nil || !strings.Contains(err.Error(), "relative path inside the configuration directory") {
		t.Fatalf("Compile() error = %v, want script path escape rejection", err)
	}
}

func TestCompileCarriesOutboundSecurityPolicyIntoIR(t *testing.T) {
	cfg := &config.Config{
		APIVersion: config.APIVersion,
		Service:    config.ServiceConfig{Name: "secure-service"},
		Dependencies: map[string]config.DependencyConfig{
			"catalog": {
				BaseURL: "https://catalog.example.test", AllowedCIDRs: []string{"127.0.0.0/8"},
				TLS: &config.TLSConfig{CAFile: "/etc/flowruntime/ca.pem", CertFile: "/etc/flowruntime/client.crt", KeyFile: "/etc/flowruntime/client.key", ServerName: "catalog.internal"},
			},
		},
		Endpoints: []config.Endpoint{{Method: "GET", Path: "/items", Response: &config.ResponseSpec{}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	dep := program.Dependencies["catalog"]
	if len(dep.AllowedCIDRs) != 1 || dep.AllowedCIDRs[0] != "127.0.0.0/8" {
		t.Fatalf("allowed CIDRs not copied to IR: %#v", dep.AllowedCIDRs)
	}
	if dep.TLS == nil || dep.TLS.CAFile != "/etc/flowruntime/ca.pem" || dep.TLS.ServerName != "catalog.internal" {
		t.Fatalf("TLS policy not copied to IR: %#v", dep.TLS)
	}
}

func TestCompileCopiesOptionalOAuth2DependencyPolicy(t *testing.T) {
	cfg := &config.Config{
		APIVersion: config.APIVersion, Service: config.ServiceConfig{Name: "svc"},
		Dependencies: map[string]config.DependencyConfig{
			"legacy": {BaseURL: "https://legacy.internal"},
			"orders": {BaseURL: "https://orders.example", Auth: &config.OAuth2Config{Type: "oauth2-client-credentials", TokenURL: "https://identity.example/token", ClientIDEnv: "ORDERS_CLIENT_ID", ClientSecretEnv: "ORDERS_CLIENT_SECRET", Scopes: []string{"orders.read"}, Audience: "orders-api", AllowedCIDRs: []string{"10.30.0.0/16"}, CAFile: "/etc/flowruntime/identity-ca.pem"}},
		},
		Endpoints: []config.Endpoint{{Method: "GET", Path: "/x", Response: &config.ResponseSpec{}}},
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if program.Dependencies["legacy"].Auth != nil {
		t.Fatal("dependency without auth must remain unauthenticated")
	}
	auth := program.Dependencies["orders"].Auth
	if auth == nil || auth.TokenURL != "https://identity.example/token" || auth.ClientIDEnv != "ORDERS_CLIENT_ID" || auth.ClientSecretEnv != "ORDERS_CLIENT_SECRET" || auth.Audience != "orders-api" || auth.CAFile != "/etc/flowruntime/identity-ca.pem" {
		t.Fatalf("OAuth2 policy was not copied into IR: %#v", auth)
	}
	if len(auth.Scopes) != 1 || auth.Scopes[0] != "orders.read" || len(auth.AllowedCIDRs) != 1 || auth.AllowedCIDRs[0] != "10.30.0.0/16" {
		t.Fatalf("OAuth2 slices were not copied into IR: %#v", auth)
	}
}

func TestCompileFlowFileRelativeScriptAndDiagnostic(t *testing.T) {
	root := t.TempDir()
	fragments := filepath.Join(root, "flows")
	if err := os.MkdirAll(fragments, 0o755); err != nil {
		t.Fatal(err)
	}
	fragmentPath := filepath.Join(fragments, "normalize.yaml")
	write := func(path, content string) {
		t.Helper()
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	manifest := filepath.Join(root, "flow.yaml")
	write(manifest, "apiVersion: flowruntime/v0.1\nservice: {name: split}\nflowFiles: [flows/normalize.yaml]\n")
	write(filepath.Join(fragments, "normalize.star"), "def run(input):\n    return 42\n")
	write(fragmentPath, "endpoints:\n  - method: GET\n    path: /normalize\n    steps:\n      - id: normalized\n        script: {file: normalize.star}\n    response: {body: '${steps.normalized.body}'}\n")
	cfg, err := config.LoadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Compile(cfg); err != nil {
		t.Fatalf("script in fragment directory should compile: %v", err)
	}
	write(fragmentPath, "endpoints:\n  - method: GET\n    path: /normalize\n    steps:\n      - id: normalized\n        script: {file: missing.star}\n    response: {body: '${steps.normalized.body}'}\n")
	cfg, err = config.LoadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if _, err = Compile(cfg); err == nil || !strings.Contains(err.Error(), fragmentPath+":6:") {
		t.Fatalf("expected fragment source location, got %v", err)
	}
}

func TestCompileBundleReadsVirtualFragmentAndExternalScript(t *testing.T) {
	root := t.TempDir()
	fragments := filepath.Join(root, "flows")
	if err := os.MkdirAll(fragments, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(fragments, "test.star"), []byte("def run(input):\n    return 42\n"), 0600); err != nil {
		t.Fatal(err)
	}
	bundle := config.Bundle{Root: "flow.yaml", Files: map[string]string{
		"flow.yaml":          "apiVersion: flowruntime/v0.1\nservice: {name: bundle}\nflowFiles: [flows/virtual.yaml]\n",
		"flows/virtual.yaml": "endpoints:\n  - method: GET\n    path: /test\n    steps:\n      - id: test\n        script: {file: test.star}\n    response: {body: '${steps.test.body}'}\n",
	}}
	cfg, err := config.LoadBundle(bundle, root)
	if err != nil {
		t.Fatal(err)
	}
	program, err := Compile(cfg)
	if err != nil {
		t.Fatal(err)
	}
	if len(program.Endpoints) != 1 || program.Endpoints[0].Path != "/test" {
		t.Fatalf("unexpected compiled virtual fragment: %#v", program.Endpoints)
	}
}
