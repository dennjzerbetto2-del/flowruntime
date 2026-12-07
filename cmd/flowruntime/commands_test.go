package main

import (
	"bytes"
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/flowruntime/flowruntime/internal/contracttest"
	"github.com/flowruntime/flowruntime/internal/engine"
	"github.com/flowruntime/flowruntime/internal/expr"
	"github.com/flowruntime/flowruntime/internal/ir"
)

func TestWriteValidationSummaryJSON(t *testing.T) {
	program := &ir.Program{
		Service: "orders", Version: "2.1.0",
		Dependencies: map[string]ir.Dependency{"private": {BaseURL: "https://internal.example", Auth: &ir.OAuth2Config{ClientSecretEnv: "SECRET_ENV"}}},
		Endpoints: []ir.Endpoint{
			{Method: "POST", Path: "/z", Workflow: ir.Workflow{Name: "second", Steps: []ir.Step{{ID: "a"}}}},
			{Method: "GET", Path: "/a", Workflow: ir.Workflow{Name: "first"}},
		},
	}
	var output bytes.Buffer
	if err := writeValidationSummary(&output, program, "json"); err != nil {
		t.Fatal(err)
	}
	var got validationSummary
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatalf("invalid JSON output: %v", err)
	}
	if !got.Valid || got.Service != "orders" || got.Endpoints != 2 || got.Dependencies != 1 {
		t.Fatalf("unexpected summary: %+v", got)
	}
	if len(got.Routes) != 2 || got.Routes[0].Path != "/a" || got.Routes[1].Path != "/z" {
		t.Fatalf("routes are not deterministic: %+v", got.Routes)
	}
	if strings.Contains(output.String(), "SECRET_ENV") || strings.Contains(output.String(), "internal.example") {
		t.Fatalf("summary leaked dependency details: %s", output.String())
	}
}

func TestWriteValidationSummaryText(t *testing.T) {
	var output bytes.Buffer
	if err := writeValidationSummary(&output, &ir.Program{Service: "demo"}, "text"); err != nil {
		t.Fatal(err)
	}
	if got, want := output.String(), "configuration valid: service=demo endpoints=0 dependencies=0\n"; got != want {
		t.Fatalf("got %q, want %q", got, want)
	}
}

func TestWriteValidationSummaryRejectsNilProgram(t *testing.T) {
	if err := writeValidationSummary(&bytes.Buffer{}, nil, "json"); err == nil {
		t.Fatal("expected nil program error")
	}
}

func TestVersion(t *testing.T) {
	if got := version(); got != cliVersion {
		t.Fatalf("version() = %q, want %q", got, cliVersion)
	}
}

func TestBuildDryRunPlanIncludesNestedStepsAndRedactsDependencyDetails(t *testing.T) {
	call := ir.Step{ID: "fetch", Kind: ir.StepCall, Call: &ir.Call{Dependency: "private", Method: "POST", Path: "/v1/orders", Retry: &ir.RetryPolicy{MaxAttempts: 3}}}
	nestedCall := ir.Step{ID: "notify", Kind: ir.StepCall, Call: &ir.Call{Dependency: "legacy", Method: "POST", Path: "/notify"}}
	parallel := ir.Step{ID: "fanout", Kind: ir.StepParallel, Parallel: &ir.Parallel{MaxConcurrency: 2, ErrorPolicy: "continue", Steps: []ir.Step{nestedCall}}}
	program := &ir.Program{
		Service: "orders", Version: "2.1.0",
		Dependencies: map[string]ir.Dependency{
			"private": {BaseURL: "https://internal.example", Timeout: time.Second, Auth: &ir.OAuth2Config{ClientSecretEnv: "PAYMENT_SECRET"}, TLS: &ir.TLSConfig{KeyFile: "/run/secrets/client.key"}},
			"legacy":  {BaseURL: "http://legacy.internal", Timeout: 2 * time.Second},
		},
		Endpoints: []ir.Endpoint{{
			Method: "POST", Path: "/orders",
			Workflow: ir.Workflow{Name: "create-order", Timeout: 30 * time.Second, Steps: []ir.Step{call, parallel}},
		}},
	}
	plan, err := buildDryRunPlan(program, "post", "/orders")
	if err != nil {
		t.Fatal(err)
	}
	if plan.Mode != "static" || len(plan.Endpoints) != 1 || len(plan.Dependencies) != 2 {
		t.Fatalf("unexpected plan: %+v", plan)
	}
	if plan.Endpoints[0].Steps[0].MaxAttempts != 3 || plan.Endpoints[0].Steps[1].Parallel == nil {
		t.Fatalf("call retry or nested parallel details missing: %+v", plan.Endpoints[0].Steps)
	}
	if plan.Dependencies[0].Name != "legacy" || plan.Dependencies[1].Auth != "oauth2-client-credentials" {
		t.Fatalf("dependencies are not sorted or auth metadata is wrong: %+v", plan.Dependencies)
	}
	var output bytes.Buffer
	if err := writeDryRunPlan(&output, plan, "json"); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"internal.example", "legacy.internal", "PAYMENT_SECRET", "/run/secrets/client.key"} {
		if strings.Contains(output.String(), forbidden) {
			t.Fatalf("dry-run output leaked %q: %s", forbidden, output.String())
		}
	}
	for _, expected := range []string{"no outbound HTTP requests are sent", "no execution records or checkpoints are written", "notify"} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("dry-run output missing %q: %s", expected, output.String())
		}
	}
}

func TestBuildDryRunPlanRejectsUnknownEndpointFilter(t *testing.T) {
	_, err := buildDryRunPlan(&ir.Program{Service: "demo"}, "GET", "/missing")
	if err == nil || !strings.Contains(err.Error(), "no endpoint matches GET /missing") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestWriteDryRunPlanText(t *testing.T) {
	var output bytes.Buffer
	plan := dryRunPlan{Service: "demo", Endpoints: []dryRunEndpoint{{Method: "GET", Path: "/health", Workflow: "health", Timeout: "30s", Steps: []dryRunStep{{ID: "reply", Kind: "transform"}}}}}
	if err := writeDryRunPlan(&output, plan, "text"); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(output.String(), "GET /health -> health") || !strings.Contains(output.String(), "reply: transform") {
		t.Fatalf("unexpected text plan: %s", output.String())
	}
}

func TestWriteSimulationResultJSONOmitsSensitiveExecutionData(t *testing.T) {
	result := contracttest.SimulationResult{
		Name: "mock payment", Passed: true, ExpectedStatus: 200, ActualStatus: 200,
		Trace: []contracttest.TraceEvent{{Sequence: 1, Type: "upstream.mock_response", Dependency: "payments", Method: "POST", Status: 200}},
	}
	var output bytes.Buffer
	if err := writeSimulationResult(&output, result, "json"); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"Authorization", "Bearer", "clientSecret", "https://", "responseBody"} {
		if strings.Contains(output.String(), forbidden) {
			t.Fatalf("simulation output leaked %q: %s", forbidden, output.String())
		}
	}
	for _, expected := range []string{"mocked", "upstream.mock_response", "no configured downstream URL is contacted"} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("simulation output missing %q: %s", expected, output.String())
		}
	}
}

func TestRunSimulateRequiresNamedTest(t *testing.T) {
	err := runSimulate(nil)
	if err == nil || !strings.Contains(err.Error(), "--test is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestBuildExecutionDetailOmitsRequestAndStepPayloads(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	record := engine.ExecutionRecord{
		ID: "exec-123", WorkflowName: "orders", WorkflowHash: "abc123", Status: engine.ExecutionFailed,
		Request:        expr.Request{Headers: map[string]string{"Authorization": "Bearer super-secret"}, Body: map[string]any{"password": "hidden"}},
		Steps:          map[string]expr.StepResult{"charge": {Status: 502, Headers: map[string]string{"Set-Cookie": "secret-cookie"}, Body: map[string]any{"access_token": "hidden-token"}}},
		CompletedSteps: []string{"validate"}, CurrentStep: "charge", Attempts: map[string]int{"charge": 2},
		RetryAt: map[string]time.Time{"charge": now.Add(time.Minute)}, Error: "FLOW_UPSTREAM_HTTP_ERROR", CreatedAt: now, UpdatedAt: now,
	}
	var output bytes.Buffer
	if err := writeExecutionDetail(&output, buildExecutionDetail(record), "json"); err != nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"super-secret", "hidden-token", "secret-cookie", "password", "Authorization", "access_token", "Set-Cookie"} {
		if strings.Contains(output.String(), forbidden) {
			t.Fatalf("inspector leaked %q: %s", forbidden, output.String())
		}
	}
	for _, expected := range []string{"exec-123", "FLOW_UPSTREAM_HTTP_ERROR", "validate", "charge", "502", "2"} {
		if !strings.Contains(output.String(), expected) {
			t.Fatalf("inspector output missing %q: %s", expected, output.String())
		}
	}
}

func TestWriteExecutionListJSON(t *testing.T) {
	now := time.Date(2026, 11, 15, 12, 0, 0, 0, time.UTC)
	records := []engine.ExecutionRecord{{ID: "exec-1", WorkflowName: "orders", Status: engine.ExecutionCompleted, CreatedAt: now, UpdatedAt: now}}
	var output bytes.Buffer
	if err := writeExecutionList(&output, records, engine.ExecutionListOptions{Limit: 20}, "json"); err != nil {
		t.Fatal(err)
	}
	var got executionListOutput
	if err := json.Unmarshal(output.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if len(got.Items) != 1 || got.Items[0].ID != "exec-1" || got.Limit != 20 {
		t.Fatalf("unexpected list output: %+v", got)
	}
}

func TestSafeInspectorErrorCodeRedactsUnexpectedText(t *testing.T) {
	if got := safeInspectorErrorCode("password=super-secret"); got != "FLOW_INTERNAL_ERROR" {
		t.Fatalf("unsafe error value returned: %q", got)
	}
	if got := safeInspectorErrorCode("FLOW_UPSTREAM_TIMEOUT"); got != "FLOW_UPSTREAM_TIMEOUT" {
		t.Fatalf("stable code changed: %q", got)
	}
}

func TestRunExecutionShowRequiresID(t *testing.T) {
	if err := runExecutionShow(context.Background(), nil, nil); err == nil || !strings.Contains(err.Error(), "--id is required") {
		t.Fatalf("unexpected error: %v", err)
	}
}

func TestScaffoldTemplatesGenerateValidProjects(t *testing.T) {
	for name, template := range projectTemplates() {
		t.Run(name, func(t *testing.T) {
			files := renderTemplateFiles(template, "test-"+name)
			for _, required := range []string{"flow.yaml", "flow.test.yaml", "README.md"} {
				if _, ok := files[required]; !ok {
					t.Fatalf("template %q missing %s", name, required)
				}
			}
			if err := validateGeneratedProject(files); err != nil {
				t.Fatalf("template %q failed validation/simulation: %v", name, err)
			}
		})
	}
}

func TestScaffoldInitCreatesProjectAndRefusesOverwrite(t *testing.T) {
	dir := t.TempDir()
	if err := runScaffoldInit([]string{"--dir", dir, "--template", "rest-proxy", "--name", "orders-api"}); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"flow.yaml", "flow.test.yaml", "README.md"} {
		if _, err := os.Stat(filepath.Join(dir, name)); err != nil {
			t.Fatalf("expected generated file %s: %v", name, err)
		}
	}
	if err := runScaffoldInit([]string{"--dir", dir, "--template", "retry"}); err == nil || !strings.Contains(err.Error(), "already exists") {
		t.Fatalf("expected overwrite refusal, got %v", err)
	}
	if err := runScaffoldInit([]string{"--dir", dir, "--template", "retry", "--force"}); err != nil {
		t.Fatalf("--force should replace generated files: %v", err)
	}
}

func TestScaffoldInitRejectsUnknownTemplateAndInvalidName(t *testing.T) {
	if err := runScaffoldInit([]string{"--template", "unknown"}); err == nil || !strings.Contains(err.Error(), "unknown template") {
		t.Fatalf("unexpected unknown-template result: %v", err)
	}
	if err := runScaffoldInit([]string{"--name", "../escape"}); err == nil || !strings.Contains(err.Error(), "invalid project name") {
		t.Fatalf("unexpected invalid-name result: %v", err)
	}
}

func TestWriteGeneratedProjectRejectsSymlinkTarget(t *testing.T) {
	dir := t.TempDir()
	target := filepath.Join(dir, "flow.yaml")
	if err := os.Symlink(filepath.Join(dir, "outside"), target); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	if err := writeGeneratedProject(dir, map[string]string{"flow.yaml": "data"}, true); err == nil || !strings.Contains(err.Error(), "non-regular") {
		t.Fatalf("expected symlink refusal, got %v", err)
	}
}
