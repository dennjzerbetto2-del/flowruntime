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
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("script file must not be empty")
	}
	if filepath.IsAbs(name) || !filepath.IsLocal(name) {
		return "", fmt.Errorf("script file %q must be a relative path inside the configuration directory", name)
	}
	base := "."
	if c != nil && c.sourceName != "" {
		base = filepath.Dir(c.sourceName)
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
		return "", fmt.Errorf("resolve script path: %w", err)
	}
	targetReal, err := filepath.EvalSymlinks(target)
	if err != nil {
		return "", fmt.Errorf("resolve script %q: %w", name, err)
	}
	rel, err := filepath.Rel(baseReal, targetReal)
	if err != nil || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("script file %q resolves outside the configuration directory", name)
	}
	info, err := os.Stat(targetReal)
	if err != nil {
		return "", fmt.Errorf("stat script %q: %w", name, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("script file %q must be a regular file", name)
	}
	return targetReal, nil
}
