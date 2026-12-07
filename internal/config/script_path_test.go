package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestResolveScriptPathRelativeToConfig(t *testing.T) {
	root := t.TempDir()
	if err := os.Mkdir(filepath.Join(root, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	configFile := filepath.Join(root, "flow.yaml")
	scriptFile := filepath.Join(root, "scripts", "map.star")
	if err := os.WriteFile(scriptFile, []byte("def run(input): return input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	cfg := &Config{sourceName: configFile}
	got, err := cfg.ResolveScriptPath("scripts/map.star")
	if err != nil {
		t.Fatalf("ResolveScriptPath() error = %v", err)
	}
	if got != scriptFile {
		t.Fatalf("ResolveScriptPath() = %q, want %q", got, scriptFile)
	}
}

func TestResolveScriptPathRejectsTraversalAndAbsolutePaths(t *testing.T) {
	root := t.TempDir()
	cfg := &Config{sourceName: filepath.Join(root, "flow.yaml")}
	for _, name := range []string{"../outside.star", filepath.Join(root, "outside.star")} {
		if _, err := cfg.ResolveScriptPath(name); err == nil {
			t.Errorf("ResolveScriptPath(%q) unexpectedly succeeded", name)
		}
	}
}

func TestResolveScriptPathRejectsSymlinkEscape(t *testing.T) {
	root := t.TempDir()
	outside := t.TempDir()
	outsideFile := filepath.Join(outside, "outside.star")
	if err := os.WriteFile(outsideFile, []byte("def run(input): return input\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outsideFile, filepath.Join(root, "escape.star")); err != nil {
		t.Skipf("symlink unavailable: %v", err)
	}
	cfg := &Config{sourceName: filepath.Join(root, "flow.yaml")}
	_, err := cfg.ResolveScriptPath("escape.star")
	if err == nil || !strings.Contains(err.Error(), "outside") {
		t.Fatalf("ResolveScriptPath() error = %v, want symlink escape rejection", err)
	}
}
