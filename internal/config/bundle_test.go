package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestBundleCapturesExactYAMLAndNoDiskFallback(t *testing.T) {
	root := t.TempDir()
	manifest := fragmentBase + "# preserved comment\nflowFiles: [./flows/x.yaml]\n"
	fragment := fragmentOne + "# preserved\n"
	file := writeFlowFile(t, root, "flow.yaml", manifest)
	fragFile := writeFlowFile(t, root, "flows/x.yaml", fragment)
	b, err := ReadBundle(file)
	if err != nil {
		t.Fatal(err)
	}
	if b.Root != "flow.yaml" || b.Files[b.Root] != manifest || b.Files["flows/x.yaml"] != fragment {
		t.Fatalf("bundle %#v", b)
	}
	// Disk changes cannot alter the compiled YAML.
	if err := os.WriteFile(fragFile, []byte(fragmentTwo), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(file); err != nil {
		t.Fatal(err)
	}
	cfg, err := LoadBundle(b, root)
	if err != nil || cfg.Endpoints[0].Path != "/one" {
		t.Fatalf("%#v %v", cfg, err)
	}
	copy := b.Clone()
	delete(copy.Files, "flows/x.yaml")
	if _, err := LoadBundle(copy, root); err == nil || !strings.Contains(err.Error(), "not an included fragment") {
		t.Fatalf("missing in-memory fragment: %v", err)
	}
	if b.Files["flows/x.yaml"] != fragment {
		t.Fatal("clone modified original")
	}
	copy.Files["flows/new.yaml"] = fragmentTwo
	copy.Files[copy.Root] = fragmentBase + "flowFiles: [flows/new.yaml]\n"
	cfg, err = LoadBundle(copy, root)
	if err != nil || cfg.Endpoints[0].Path != "/two" {
		t.Fatalf("new virtual fragment: %#v %v", cfg, err)
	}
}

func TestBundleRejectsUnsafeNamesAndLimits(t *testing.T) {
	for _, name := range []string{"../bad.yaml", "/bad.yaml", "dir/../bad.yaml", "./bad.yaml", "dir\\bad.yaml", "C:/bad.yaml", "dir//bad.yaml", "bad\nname.yaml"} {
		b := Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": fragmentBase, name: fragmentOne}}
		if err := ValidateBundle(b); err == nil {
			t.Errorf("accepted name %q", name)
		}
	}
	b := Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": strings.Repeat("x", MaxBundleFileBytes+1)}}
	if err := ValidateBundle(b); err == nil {
		t.Fatal("accepted oversized file")
	}
	b.Files["flow.yaml"] = fragmentBase
	for i := 0; i < MaxBundleFiles; i++ {
		b.Files[strings.Repeat("x", i+1)] = fragmentOne
	}
	if err := ValidateBundle(b); err == nil {
		t.Fatal("accepted too many files")
	}
}

func TestBundleRejectsTraversalAndFragmentDiagnostics(t *testing.T) {
	root := t.TempDir()
	for _, ref := range []string{"../x.yaml", "/x.yaml", "flow.yaml", "missing.yaml"} {
		b := Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": fragmentBase + "flowFiles: [" + ref + "]\n"}}
		if _, err := LoadBundle(b, root); err == nil {
			t.Errorf("accepted reference %q", ref)
		}
	}
	b := Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": fragmentBase + "flowFiles: [x.yaml]\n", "x.yaml": "endpoints:\n  - method: GET\n    path: x\n    response: {body: test}\n"}}
	if _, err := LoadBundle(b, root); err == nil || !strings.Contains(err.Error(), "x.yaml:3:") {
		t.Fatalf("expected source diagnostic: %v", err)
	}
}

func TestBundleScriptCannotEscapeBase(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	writeFlowFile(t, outside, "test.star", "def run(input):\n    return 42\n")
	if err := os.Symlink(outside, filepath.Join(root, "outside")); err != nil {
		t.Skip(err)
	}
	b := Bundle{Root: "flow.yaml", Files: map[string]string{"flow.yaml": fragmentBase + "flowFiles: [outside/flow.yaml]\n", "outside/flow.yaml": fragmentOne}}
	cfg, err := LoadBundle(b, root)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := cfg.ResolveScriptPathAt("endpoints[0].steps[0].script.file", "test.star"); err == nil || !strings.Contains(err.Error(), "outside the bundle") {
		t.Fatalf("script escape: %v", err)
	}
	writeFlowFile(t, root, "flows/test.star", "def run(input):\n    return 42\n")
	b.Files[b.Root] = fragmentBase + "flowFiles: [flows/x.yaml]\n"
	b.Files["flows/x.yaml"] = fragmentOne
	cfg, err = LoadBundle(b, root)
	if err != nil {
		t.Fatal(err)
	}
	got, err := cfg.ResolveScriptPathAt("endpoints[0].steps[0].script.file", "test.star")
	if err != nil || got != filepath.Join(root, "flows/test.star") {
		t.Fatalf("script: %s %v", got, err)
	}
}
