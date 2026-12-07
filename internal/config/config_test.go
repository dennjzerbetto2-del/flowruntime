package config

import (
	"os"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

const validYAML = `apiVersion: flowruntime/v0.1
service:
  name: test
server:
  address: ":8080"
dependencies:
  customer:
    baseURL: "http://localhost:9999"
    timeout: 1s
endpoints:
  - method: POST
    path: /orders/{id}
    steps:
      - id: customer
        call:
          dependency: customer
          method: GET
          path: "/customers/${request.path.id}"
      - id: done
        return:
          status: 200
          body: "${steps.customer.body}"
`

func TestLoadValidConfig(t *testing.T) {
	cfg, err := Load(strings.NewReader(validYAML))
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Service.Name != "test" || len(cfg.Endpoints) != 1 {
		t.Fatalf("unexpected config: %#v", cfg)
	}
}
func TestLoadRejectsUnknownFields(t *testing.T) {
	_, err := Load(strings.NewReader(strings.Replace(validYAML, "name: test", "name: test\n  typo: true", 1)))
	if err == nil {
		t.Fatal("expected unknown-field error")
	}
}
func TestValidateAcceptsParallelAndWhen(t *testing.T) {
	cfg := &Config{
		APIVersion:   APIVersion,
		Service:      ServiceConfig{Name: "test"},
		Dependencies: map[string]DependencyConfig{"customer": {BaseURL: "http://localhost:9999"}},
		Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{
			{ID: "gate", When: `request.body.enabled == true`, Transform: &TransformSpec{Value: true}},
			{ID: "fanout", Parallel: &ParallelSpec{MaxConcurrency: 2, Steps: []Step{
				{ID: "a", Call: &CallSpec{Dependency: "customer", Method: "GET", Path: "/a"}},
				{ID: "b", Transform: &TransformSpec{Value: "b"}},
			}}},
			{ID: "done", Return: &ResponseSpec{Body: "${steps.fanout.body}"}},
		}}},
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid parallel config rejected: %v", err)
	}
}

func TestValidateAcceptsNestedParallelAndErrorPolicy(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "nested"},
		Runtime:    RuntimeConfig{MaxConcurrentBranches: 12},
		Endpoints: []Endpoint{{Method: "GET", Path: "/nested", Steps: []Step{
			{ID: "outer", Parallel: &ParallelSpec{MaxConcurrency: 2, ErrorPolicy: "continue-on-error", Steps: []Step{
				{ID: "inner", Parallel: &ParallelSpec{Steps: []Step{{ID: "leaf", Transform: &TransformSpec{Value: true}}}}},
			}}},
			{ID: "done", Return: &ResponseSpec{Body: "${steps.outer.body.inner.body.leaf.body}"}},
		}}},
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("nested parallel rejected: %v", err)
	}
}

func TestValidateRejectsParallelDepthBeyondLimit(t *testing.T) {
	step := Step{ID: "leaf", Transform: &TransformSpec{Value: true}}
	for i := 0; i < maxParallelDepth+1; i++ {
		step = Step{ID: "group-" + string(rune('a'+i)), Parallel: &ParallelSpec{Steps: []Step{step}}}
	}
	cfg := &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "deep"}, Endpoints: []Endpoint{{Method: "GET", Path: "/deep", Steps: []Step{step}}}}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-046") {
		t.Fatalf("expected nested parallel depth diagnostic, got %v", err)
	}
}

func TestValidateRejectsUnknownParallelErrorPolicy(t *testing.T) {
	cfg := &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "policy"}, Endpoints: []Endpoint{{
		Method: "GET", Path: "/policy", Steps: []Step{
			{ID: "fanout", Parallel: &ParallelSpec{ErrorPolicy: "ignore-everything", Steps: []Step{{ID: "leaf", Transform: &TransformSpec{Value: true}}}}},
			{ID: "done", Return: &ResponseSpec{}},
		},
	}}}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-047") {
		t.Fatalf("expected invalid error policy diagnostic, got %v", err)
	}
}

func TestLoadRejectsNestedParallelSiblingReference(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: nested
endpoints:
  - method: GET
    path: /nested
    steps:
      - id: outer
        parallel:
          steps:
            - id: inner
              parallel:
                steps:
                  - id: left
                    transform:
                      value: "${steps.right.body}"
                  - id: right
                    transform:
                      value: true
      - id: done
        return:
          body: "${steps.outer.body.inner.body.left.body}"
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), "unknown step reference") {
		t.Fatalf("expected nested branch reference to be rejected, got %v", err)
	}
}

func TestLoadRejectsUnknownBranchInNestedParallelResultPath(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: nested
endpoints:
  - method: GET
    path: /nested
    steps:
      - id: outer
        parallel:
          steps:
            - id: inner
              parallel:
                steps:
                  - id: leaf
                    transform:
                      value: true
      - id: done
        return:
          body: "${steps.outer.body.inner.body.missing.body.value}"
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), "FLOW-REF-001") {
		t.Fatalf("expected unknown nested branch diagnostic, got %v", err)
	}
}

func TestValidateRejectsDuplicateNestedStepID(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "test"},
		Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{
			{ID: "same", Transform: &TransformSpec{Value: 1}},
			{ID: "fanout", Parallel: &ParallelSpec{Steps: []Step{{ID: "same", Transform: &TransformSpec{Value: 2}}}}},
			{ID: "done", Return: &ResponseSpec{}},
		}}},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-012") {
		t.Fatalf("expected duplicate nested ID diagnostic, got %v", err)
	}
}

func TestValidateRejectsReservedOperationalPaths(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "test"},
		Endpoints: []Endpoint{{
			Method: "GET", Path: "/metrics", Response: &ResponseSpec{Status: 200},
		}},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-CFG-044") {
		t.Fatalf("expected reserved path diagnostic, got %v", err)
	}
}

func TestLoadReportsStaticStepReferenceWithSourceLocation(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: first
        transform:
          value: "${steps.later.body}"
      - id: later
        transform:
          value: { ok: true }
      - id: done
        return:
          status: 200
          body: "${steps.first.body}"
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil {
		t.Fatal("expected forward reference to be rejected")
	}
	for _, expected := range []string{"FLOW-REF-002", "endpoints[0].steps[0].transform.value", "line 11, column 18"} {
		if !strings.Contains(err.Error(), expected) {
			t.Fatalf("diagnostic %q missing from: %v", expected, err)
		}
	}
}

func TestLoadRejectsUnknownStepReference(t *testing.T) {
	yaml := strings.Replace(validYAML, `"${steps.customer.body}"`, `"${steps.missing.body}"`, 1)
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), "FLOW-REF-001") {
		t.Fatalf("expected unknown step diagnostic, got %v", err)
	}
}

func TestLoadRejectsParallelSiblingReference(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: fanout
        parallel:
          steps:
            - id: left
              transform:
                value: "${steps.right.body}"
            - id: right
              transform:
                value: { ok: true }
      - id: done
        return:
          status: 200
          body: "${steps.left.body}"
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), "parallel branch cannot read sibling step") {
		t.Fatalf("expected parallel sibling diagnostic, got %v", err)
	}
}

func TestLoadAllowsReferencesToCompletedParallelChildren(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: fanout
        parallel:
          steps:
            - id: left
              transform:
                value: { ok: true }
            - id: right
              transform:
                value: { ok: true }
      - id: aggregate
        transform:
          value:
            left: "${steps.left.body}"
            right: "${steps.fanout.body.right.body}"
      - id: done
        return:
          status: 200
          body: "${steps.aggregate.body}"
`
	if _, err := Load(strings.NewReader(yaml)); err != nil {
		t.Fatalf("valid references to completed parallel children rejected: %v", err)
	}
}

func TestLoadChecksCELStepReferencesAndIgnoresStringLiterals(t *testing.T) {
	bad := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: gate
        when: steps.future.body.enabled == true
        transform:
          value: "steps.not-a-reference.body"
      - id: future
        transform:
          value: true
      - id: done
        return: { status: 200 }
`
	_, err := Load(strings.NewReader(bad))
	if err == nil || !strings.Contains(err.Error(), "FLOW-REF-002") {
		t.Fatalf("expected CEL forward reference diagnostic, got %v", err)
	}
	if strings.Contains(err.Error(), "not-a-reference") {
		t.Fatalf("string literal was incorrectly treated as a CEL reference: %v", err)
	}
}

func TestLoadFileIncludesFileLineAndColumn(t *testing.T) {
	content := strings.Replace(validYAML, "name: test", "name: test\n  typo: true", 1)
	path := t.TempDir() + "/flow.yaml"
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	_, err := LoadFile(path)
	if err == nil {
		t.Fatal("expected unknown YAML field")
	}
	if !strings.Contains(err.Error(), path+":4:") {
		t.Fatalf("expected file and source position in diagnostic, got %v", err)
	}
}

func TestLoadRejectsUnknownParallelBranchInGroupBody(t *testing.T) {
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: test
dependencies: {}
endpoints:
  - method: GET
    path: /x
    steps:
      - id: fanout
        parallel:
          steps:
            - id: left
              transform: { value: true }
      - id: done
        return:
          status: 200
          body: "${steps.fanout.body.missing.body}"
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), `parallel group "fanout" has no branch step "missing"`) {
		t.Fatalf("expected unknown parallel branch diagnostic, got %v", err)
	}
}

func TestLoadRejectsInvalidStepResultProperty(t *testing.T) {
	yaml := strings.Replace(validYAML, `"${steps.customer.body}"`, `"${steps.customer.payload}"`, 1)
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), `unknown result property "payload"`) {
		t.Fatalf("expected invalid result property diagnostic, got %v", err)
	}
}

func TestCELReferenceScannerSupportsBracketedStepIDs(t *testing.T) {
	references := extractCELStepReferences(`steps["customer-profile"].body.active == true`)
	if len(references) != 1 {
		t.Fatalf("references=%#v, want one", references)
	}
	want := []string{"steps", "customer-profile", "body", "active"}
	if len(references[0].parts) != len(want) {
		t.Fatalf("reference parts=%#v, want %#v", references[0].parts, want)
	}
	for i := range want {
		if references[0].parts[i] != want[i] {
			t.Fatalf("reference parts=%#v, want %#v", references[0].parts, want)
		}
	}
}

func TestValidateStaticReferenceRulesWithoutYAMLLoader(t *testing.T) {
	tests := []struct {
		name string
		cfg  *Config
		want string
	}{
		{
			name: "unknown step",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "GET", Path: "/x", Steps: []Step{
					{ID: "first", Transform: &TransformSpec{Value: "${steps.missing.body}"}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			}}},
			want: "FLOW-REF-001",
		},
		{
			name: "forward reference",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "GET", Path: "/x", Steps: []Step{
					{ID: "first", Transform: &TransformSpec{Value: "${steps.later.body}"}},
					{ID: "later", Transform: &TransformSpec{Value: true}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			}}},
			want: "FLOW-REF-002",
		},
		{
			name: "script input unknown step",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "POST", Path: "/x", Steps: []Step{
					{ID: "scripted", Script: &ScriptSpec{File: "scripts/map.star", Input: map[string]any{"value": "${steps.missing.body}"}}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			}}},
			want: "FLOW-REF-001",
		},
		{
			name: "script input forward reference",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "POST", Path: "/x", Steps: []Step{
					{ID: "scripted", Script: &ScriptSpec{File: "scripts/map.star", Input: "${steps.later.body}"}},
					{ID: "later", Transform: &TransformSpec{Value: true}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			}}},
			want: "FLOW-REF-002",
		},
		{
			name: "CEL forward reference",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "GET", Path: "/x", Steps: []Step{
					{ID: "gate", When: `steps.future.body.enabled == true`, Transform: &TransformSpec{Value: true}},
					{ID: "future", Transform: &TransformSpec{Value: true}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			}}},
			want: "FLOW-REF-002",
		},
		{
			name: "parallel sibling reference",
			cfg: &Config{APIVersion: APIVersion, Service: ServiceConfig{Name: "test"}, Endpoints: []Endpoint{{
				Method: "GET", Path: "/x", Steps: []Step{
					{ID: "fanout", Parallel: &ParallelSpec{Steps: []Step{
						{ID: "left", Transform: &TransformSpec{Value: "${steps.right.body}"}},
						{ID: "right", Transform: &TransformSpec{Value: true}},
					}}},
					{ID: "done", Return: &ResponseSpec{Body: "${steps.left.body}"}},
				},
			}}},
			want: "FLOW-REF-002",
		},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if err := Validate(test.cfg); err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("expected %s diagnostic, got %v", test.want, err)
			}
		})
	}
}

func TestValidateStaticDiagnosticUsesSourceMap(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "test"},
		Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{
			{ID: "first", Transform: &TransformSpec{Value: "${steps.future.body}"}},
			{ID: "future", Transform: &TransformSpec{Value: true}},
			{ID: "done", Return: &ResponseSpec{}},
		}}},
		sourceName: "flows/orders.yaml",
		positions:  map[string]Position{"endpoints[0].steps[0].transform.value": {Line: 12, Column: 15}},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "flows/orders.yaml:12:15: FLOW-REF-002") {
		t.Fatalf("expected source-mapped diagnostic, got %v", err)
	}
}

func TestValidateAllowsReferencesToCompletedParallelChildren(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "test"},
		Endpoints: []Endpoint{{Method: "GET", Path: "/x", Steps: []Step{
			{ID: "fanout", Parallel: &ParallelSpec{Steps: []Step{
				{ID: "left", Transform: &TransformSpec{Value: map[string]any{"ok": true}}},
				{ID: "right", Transform: &TransformSpec{Value: map[string]any{"ok": true}}},
			}}},
			{ID: "aggregate", Transform: &TransformSpec{Value: map[string]any{
				"left":  "${steps.left.body}",
				"right": "${steps.fanout.body.right.body}",
			}}},
			{ID: "done", Return: &ResponseSpec{Body: "${steps.aggregate.body}"}},
		}}},
	}
	if err := Validate(cfg); err != nil {
		t.Fatalf("valid references to completed parallel children rejected: %v", err)
	}
}

func TestIndexYAMLPositionsUsesValueColumn(t *testing.T) {
	step := &yaml.Node{Kind: yaml.MappingNode, Line: 8, Column: 7, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "transform", Line: 9, Column: 9},
		{Kind: yaml.MappingNode, Line: 9, Column: 20, Content: []*yaml.Node{
			{Kind: yaml.ScalarNode, Value: "value", Line: 10, Column: 11},
			{Kind: yaml.ScalarNode, Value: "${steps.future.body}", Line: 10, Column: 18},
		}},
	}}
	steps := &yaml.Node{Kind: yaml.SequenceNode, Line: 7, Column: 12, Content: []*yaml.Node{step}}
	endpoint := &yaml.Node{Kind: yaml.MappingNode, Line: 6, Column: 3, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "steps", Line: 7, Column: 5}, steps,
	}}
	endpoints := &yaml.Node{Kind: yaml.SequenceNode, Line: 5, Column: 3, Content: []*yaml.Node{endpoint}}
	root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		{Kind: yaml.ScalarNode, Value: "endpoints", Line: 5, Column: 1}, endpoints,
	}}
	document := &yaml.Node{Content: []*yaml.Node{root}}
	positions := indexYAMLPositions(document)
	if got := positions["endpoints[0].steps[0].transform.value"]; got != (Position{Line: 10, Column: 18}) {
		t.Fatalf("source position=%#v, want line 10 column 18", got)
	}
}

func TestCELReferenceScannerIgnoresStringLiteralsCommentsAndDynamicKeys(t *testing.T) {
	source := `request.body.text == "steps.fake.body" && steps.real.body == true && steps[request.body.stepId].status > 0 // steps.comment.body`
	references := extractCELStepReferences(source)
	if len(references) != 1 || strings.Join(references[0].parts, ".") != "steps.real.body" {
		t.Fatalf("unexpected CEL step references: %#v", references)
	}
}

func TestValidateRejectsScriptInsideParallel(t *testing.T) {
	cfg := &Config{
		APIVersion: APIVersion,
		Service:    ServiceConfig{Name: "test"},
		Endpoints: []Endpoint{
			{
				Method: "GET",
				Path:   "/x",
				Steps: []Step{
					{ID: "fanout", Parallel: &ParallelSpec{Steps: []Step{
						{ID: "scripted", Script: &ScriptSpec{File: "scripts/map.star"}},
					}}},
					{ID: "done", Return: &ResponseSpec{}},
				},
			},
		},
	}
	if err := Validate(cfg); err == nil || !strings.Contains(err.Error(), "FLOW-SCRIPT-002") {
		t.Fatalf("expected script-in-parallel diagnostic, got %v", err)
	}
}

func TestLoadExpandsTLSFileEnvironmentVariables(t *testing.T) {
	t.Setenv("FLOW_TEST_CA", "/run/secrets/ca.pem")
	t.Setenv("FLOW_TEST_CERT", "/run/secrets/client.crt")
	t.Setenv("FLOW_TEST_KEY", "/run/secrets/client.key")
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: secure
dependencies:
  catalog:
    baseURL: "https://catalog.example.test"
    tls:
      caFile: "${FLOW_TEST_CA}"
      certFile: "${FLOW_TEST_CERT}"
      keyFile: "${FLOW_TEST_KEY}"
endpoints:
  - method: GET
    path: /items
    response: {}
`
	cfg, err := Load(strings.NewReader(yaml))
	if err != nil {
		t.Fatal(err)
	}
	tls := cfg.Dependencies["catalog"].TLS
	if tls == nil || tls.CAFile != "/run/secrets/ca.pem" || tls.CertFile != "/run/secrets/client.crt" || tls.KeyFile != "/run/secrets/client.key" {
		t.Fatalf("TLS environment variables not expanded: %#v", tls)
	}
}

func TestLoadRejectsUnsetTLSFileEnvironmentVariable(t *testing.T) {
	previous, existed := os.LookupEnv("FLOW_TEST_MISSING_CA")
	if err := os.Unsetenv("FLOW_TEST_MISSING_CA"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if existed {
			_ = os.Setenv("FLOW_TEST_MISSING_CA", previous)
		} else {
			_ = os.Unsetenv("FLOW_TEST_MISSING_CA")
		}
	})
	yaml := `apiVersion: flowruntime/v0.1
service:
  name: secure
dependencies:
  catalog:
    baseURL: "https://catalog.example.test"
    tls:
      caFile: "${FLOW_TEST_MISSING_CA}"
endpoints:
  - method: GET
    path: /items
    response: {}
`
	_, err := Load(strings.NewReader(yaml))
	if err == nil || !strings.Contains(err.Error(), "FLOW_TEST_MISSING_CA") {
		t.Fatalf("expected unset TLS environment variable error, got %v", err)
	}
}
