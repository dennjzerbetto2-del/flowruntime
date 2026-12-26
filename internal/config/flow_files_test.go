package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const fragmentBase = "apiVersion: flowruntime/v0.1\nservice: {name: split}\n"
const fragmentOne = "endpoints:\n  - method: GET\n    path: /one\n    response: {body: one}\n"
const fragmentTwo = "endpoints:\n  - method: GET\n    path: /two\n    response: {body: two}\n"

func writeFlowFile(t *testing.T, root, name, content string) string {
	t.Helper()
	p := filepath.Join(root, name)
	if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(content), 0o600); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestLoadFlowFilesMergesInlineAndFragments(t *testing.T) {
	root := t.TempDir()
	first := writeFlowFile(t, root, "flows/one.yaml", fragmentOne)
	second := writeFlowFile(t, root, "flows/two.yaml", strings.Replace(fragmentTwo, "    response: {body: two}", "    steps:\n      - id: call\n        call: {dependency: shared, method: GET, path: /items}\n      - id: done\n        return: {body: '${steps.call.body}'}", 1))
	manifest := writeFlowFile(t, root, "flow.yaml", fragmentBase+"dependencies:\n  shared: {baseURL: https://example.com}\nflowFiles: [flows/one.yaml, flows/two.yaml]\nendpoints:\n  - method: GET\n    path: /inline\n    response: {body: inline}\n")
	cfg, err := LoadFile(manifest)
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"/inline", "/one", "/two"}
	sources := []string{manifest, first, second}
	if len(cfg.Endpoints) != len(want) || cfg.Service.Name != "split" || len(cfg.Dependencies) != 1 {
		t.Fatalf("unexpected merged config: %#v", cfg)
	}
	for i, path := range want {
		if got := cfg.Endpoints[i].Path; got != path {
			t.Errorf("endpoint[%d] = %q, want %q", i, got, path)
		}
	}
	for i, source := range sources {
		path := []string{"endpoints[0].path", "endpoints[1].response.body", "endpoints[2].steps[0].call.dependency"}[i]
		if got := cfg.SourceFile(path); got != source || cfg.SourcePosition(path).Line == 0 {
			t.Errorf("source for %s = %s:%+v, want %s and line", path, got, cfg.SourcePosition(path), source)
		}
	}
}

func TestLoadFlowFilesRejectsInvalidFragments(t *testing.T) {
	for _, tc := range []struct {
		name, manifest, fragment, want string
	}{
		{"missing", "flowFiles: [missing.yaml]\n", "", "resolve flow"},
		{"outside", "flowFiles: [../escape.yaml]\n", "", "relative path"},
		{"absolute", "flowFiles: [/outside.yaml]\n", "", "relative path"},
		{"directory", "flowFiles: [flows]\n", fragmentOne, "regular file"},
		{"same file twice", "flowFiles: [flows/x.yaml, ./flows/x.yaml]\n", fragmentOne, "duplicate flow file"},
		{"unknown fields", "flowFiles: [flows/x.yaml]\n", fragmentOne + "server: {}\n", "flows/x.yaml:5:"},
		{"nested includes", "flowFiles: [flows/x.yaml]\n", fragmentOne + "flowFiles: [nested.yaml]\n", "field flowFiles not found"},
		{"multiple documents", "flowFiles: [flows/x.yaml]\n", fragmentOne + "---\n" + fragmentTwo, "exactly one YAML document"},
		{"empty endpoints", "flowFiles: [flows/x.yaml]\n", "endpoints: []\n", "must define at least one endpoint"},
		{"invalid endpoint", "flowFiles: [flows/x.yaml]\n", strings.Replace(fragmentOne, "/one", "one", 1), "flows/x.yaml:3:"},
		{"duplicate route", "flowFiles: [flows/x.yaml]\n" + fragmentOne, fragmentOne, "duplicate method/path"},
		{"unknown step reference", "flowFiles: [flows/x.yaml]\n", "endpoints:\n  - method: GET\n    path: /one\n    response: {body: '${steps.missing.body}'}\n", "flows/x.yaml:4:"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			root := t.TempDir()
			if tc.fragment != "" {
				writeFlowFile(t, root, "flows/x.yaml", tc.fragment)
			}
			manifest := writeFlowFile(t, root, "flow.yaml", fragmentBase+tc.manifest)
			_, err := LoadFile(manifest)
			if err == nil || !strings.Contains(err.Error(), tc.want) {
				t.Fatalf("expected %q, got %v", tc.want, err)
			}
		})
	}
}

func TestLoadFlowFilesRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := writeFlowFile(t, t.TempDir(), "outside.yaml", fragmentOne)
	if err := os.Symlink(outside, filepath.Join(root, "escaped.yaml")); err != nil {
		t.Skipf("symlink not available: %v", err)
	}
	manifest := writeFlowFile(t, root, "flow.yaml", fragmentBase+"flowFiles: [escaped.yaml]\n")
	_, err := LoadFile(manifest)
	if err == nil || !strings.Contains(err.Error(), "outside the configuration directory") {
		t.Fatalf("expected symlink escape error, got %v", err)
	}
}

func TestLoadFlowFilesRequiresFileBasedManifest(t *testing.T) {
	_, err := Load(strings.NewReader(fragmentBase + "flowFiles: [one.yaml]\n"))
	if err == nil || !strings.Contains(err.Error(), "requires a file-based configuration") {
		t.Fatalf("expected missing file context, got %v", err)
	}
}
