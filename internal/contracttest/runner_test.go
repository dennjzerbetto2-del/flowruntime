package contracttest

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/flowruntime/flowruntime/internal/config"
)

func TestRunContractSuiteWithDependencyMock(t *testing.T) {
	cfg, err := config.LoadFile(writeTemp(t, "flow.yaml", `apiVersion: flowruntime/v0.1
service:
  name: catalog-flow
dependencies:
  catalog:
    baseURL: http://127.0.0.1:1
endpoints:
  - method: GET
    path: /products/{id}
    steps:
      - id: product
        call:
          dependency: catalog
          method: GET
          path: "/products/${request.path.id}"
      - id: result
        return:
          status: 200
          body: "${steps.product.body}"
`))
	if err != nil {
		t.Fatal(err)
	}
	suitePath := writeTemp(t, "flow.test.yaml", `apiVersion: flowruntime.test/v1
mocks:
  catalog:
    - method: GET
      path: /products/42
      response:
        status: 200
        body:
          id: "42"
          available: true
tests:
  - name: product lookup returns upstream body
    request:
      method: GET
      path: /products/42
    expect:
      status: 200
      bodyEquals:
        id: "42"
        available: true
`)
	suite, err := LoadSuite(suitePath)
	if err != nil {
		t.Fatal(err)
	}
	results, err := Run(cfg, suite)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || !results[0].Passed {
		t.Fatalf("unexpected contract results: %#v", results)
	}
}

func TestRunContractSuiteReportsMismatch(t *testing.T) {
	cfg, err := config.LoadFile(writeTemp(t, "flow.yaml", `apiVersion: flowruntime/v0.1
service:
  name: simple-flow
dependencies: {}
endpoints:
  - method: GET
    path: /hello
    response:
      status: 200
      body:
        message: actual
`))
	if err != nil {
		t.Fatal(err)
	}
	suite, err := LoadSuite(writeTemp(t, "flow.test.yaml", `apiVersion: flowruntime.test/v1
tests:
  - name: detects response drift
    request:
      method: GET
      path: /hello
    expect:
      status: 200
      bodyEquals:
        message: expected
`))
	if err != nil {
		t.Fatal(err)
	}
	results, err := Run(cfg, suite)
	if err != nil {
		t.Fatal(err)
	}
	if len(results) != 1 || results[0].Passed || results[0].Error == "" {
		t.Fatalf("expected a body mismatch, got %#v", results)
	}
}

func TestLoadSuiteRejectsUnknownFields(t *testing.T) {
	path := writeTemp(t, "flow.test.yaml", `apiVersion: flowruntime.test/v1
unknown: true
tests:
  - name: invalid
    request:
      method: GET
      path: /x
    expect:
      status: 200
`)
	if _, err := LoadSuite(path); err == nil {
		t.Fatal("expected strict YAML decoder to reject unknown field")
	}
}

func writeTemp(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestSimulateUsesOnlyInProcessMocksAndReturnsSanitizedTrace(t *testing.T) {
	cfg, err := config.LoadFile(writeTemp(t, "flow.yaml", `apiVersion: flowruntime/v0.1
service:
  name: simulation-demo
dependencies:
  catalog:
    baseURL: https://must-not-be-contacted.invalid
    tls:
      caFile: /nonexistent/ca.pem
      certFile: /nonexistent/client.pem
      keyFile: /nonexistent/client-key.pem
    auth:
      type: oauth2-client-credentials
      tokenURL: https://identity.example.invalid/token
      clientIDEnv: SIMULATION_CLIENT_ID
      clientSecretEnv: SIMULATION_CLIENT_SECRET
endpoints:
  - method: GET
    path: /products/{id}
    steps:
      - id: lookup
        call:
          dependency: catalog
          method: GET
          path: "/products/${request.path.id}"
      - id: project
        transform:
          value:
            id: "${steps.lookup.body.id}"
    response:
      status: 200
      body: "${steps.project.body}"
`))
	if err != nil {
		t.Fatal(err)
	}
	suite, err := LoadSuite(writeTemp(t, "flow.test.yaml", `apiVersion: flowruntime.test/v1
mocks:
  catalog:
    - method: GET
      path: /products/42
      response:
        status: 200
        body:
          id: "42"
tests:
  - name: product lookup
    request:
      method: GET
      path: /products/42
    expect:
      status: 200
      bodyEquals:
        id: "42"
`))
	if err != nil {
		t.Fatal(err)
	}
	result, err := Simulate(cfg, suite, "product lookup")
	if err != nil {
		t.Fatal(err)
	}
	if !result.Passed || result.ActualStatus != 200 || result.ExpectedStatus != 200 {
		t.Fatalf("unexpected simulation result: %+v", result)
	}
	foundCall, foundTransform, foundMock, foundWorkflow := false, false, false, false
	for _, event := range result.Trace {
		if event.Type == "workflow.completed" {
			foundWorkflow = true
		}
		if event.Step == "lookup" && event.Type == "step.completed" {
			foundCall = true
		}
		if event.Step == "project" && event.Type == "step.completed" {
			foundTransform = true
		}
		if event.Type == "upstream.mock_response" && event.Dependency == "catalog" && event.Status == 200 {
			foundMock = true
		}
	}
	if !foundCall || !foundTransform || !foundMock || !foundWorkflow {
		t.Fatalf("trace missing call/transform/mock events: %+v", result.Trace)
	}
	if result.Error != "" {
		t.Fatalf("successful simulation has error: %s", result.Error)
	}
}

func TestSimulateRejectsUnknownTestName(t *testing.T) {
	suite := &Suite{APIVersion: APIVersion, Tests: []TestCase{{Name: "known"}}}
	_, err := Simulate(&config.Config{Dependencies: map[string]config.DependencyConfig{}}, suite, "missing")
	if err == nil || !strings.Contains(err.Error(), `simulation test "missing" not found`) {
		t.Fatalf("unexpected error: %v", err)
	}
}
