package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// ResolveScriptPath resolves a workflow script relative to the configuration
// file (or the current working directory for reader-based configs). Absolute
// paths, traversal outside the config directory, and symlinks escaping it are
// rejected.
func (c *Config) ResolveScriptPath(name string) (string, error) {
	return c.ResolveScriptPathAt("", name)
}

// ResolveScriptPathAt resolves scripts relative to the YAML file owning path.
func (c *Config) ResolveScriptPathAt(path, name string) (string, error) {
	base := "."
	if source := c.SourceFile(path); source != "" {
		base = filepath.Dir(source)
	}
	resolved, err := resolveRelativeFile(base, name, "script")
	if err != nil {
		return "", err
	}
	if c != nil && c.scriptBase != "" {
		rel, err := filepath.Rel(c.scriptBase, resolved)
		if err != nil || !filepath.IsLocal(rel) {
			return "", fmt.Errorf("script file %q resolves outside the bundle configuration directory", name)
		}
	}
	return resolved, nil
}

func resolveRelativeFile(base, name, kind string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("%s file must not be empty", kind)
	}
	if filepath.IsAbs(name) || !filepath.IsLocal(name) {
		return "", fmt.Errorf("%s file %q must be a relative path inside the configuration directory", kind, name)
	}
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return "", fmt.Errorf("resolve configuration directory: %w", err)
	}
	baseReal, err := filepath.EvalSymlinks(baseAbs)
	if err != nil {
		return "", fmt.Errorf("resolve configuration directory: %w", err)
	}
	target, err := filepath.Abs(filepath.Join(baseReal, filepath.Clean(name)))
	if err != nil {
		return "", fmt.Errorf("resolve %s path: %w", kind, err)
	}
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("resolve %s %q: %w", kind, name, err)
	}
	rel, err := filepath.Rel(baseReal, targetReal)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("%s file %q resolves outside the configuration directory", kind, name)
	}
	info, err := os.Stat(targetReal)
	if err != nil {
		return "", fmt.Errorf("stat %s %q: %w", kind, name, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("%s file %q must be a regular file", kind, name)
	}
	return targetReal, nil
}
