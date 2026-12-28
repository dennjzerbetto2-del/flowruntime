package config

import (
	"fmt"
	"io"
	"os"
	"path"
	"path/filepath"
	"strings"
	"unicode"
	"unicode/utf8"
)

const (
	MaxBundleFiles     = 64
	MaxBundleFileBytes = 1 << 20
	MaxBundleBytes     = 4 << 20
)

// Bundle stores exact YAML text. Root is a basename, Files uses canonical
// slash-separated paths relative to its directory. Scripts are not part of it.
type Bundle struct {
	Root  string            `json:"root"`
	Files map[string]string `json:"files"`
}

func (b Bundle) Clone() Bundle {
	out := Bundle{Root: b.Root, Files: make(map[string]string, len(b.Files))}
	for name, content := range b.Files {
		out.Files[name] = content
	}
	return out
}

func validBundleName(name string) bool {
	return name != "" && len(name) <= 512 && utf8.ValidString(name) &&
		name == strings.TrimSpace(name) && path.Clean(name) == name &&
		name != "." && !strings.HasPrefix(name, "../") && name != ".." &&
		!path.IsAbs(name) && !strings.ContainsAny(name, "\\:") &&
		strings.IndexFunc(name, unicode.IsControl) < 0 && filepath.IsLocal(filepath.FromSlash(name))
}

func bundleReference(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" || strings.ContainsAny(name, "\\:") || path.IsAbs(name) || !filepath.IsLocal(filepath.FromSlash(name)) {
		return "", fmt.Errorf("flow file %q must be a relative path inside the configuration directory", name)
	}
	name = path.Clean(name)
	if !validBundleName(name) {
		return "", fmt.Errorf("invalid flow file name %q", name)
	}
	return name, nil
}

// ValidateBundle validates the transport shape and resource limits. Full DSL
// validation (including referenced YAML) is performed by LoadBundle.
func ValidateBundle(b Bundle) error {
	if !validBundleName(b.Root) || path.Base(b.Root) != b.Root {
		return fmt.Errorf("bundle root must be a relative file basename")
	}
	if _, ok := b.Files[b.Root]; !ok {
		return fmt.Errorf("bundle is missing root file %q", b.Root)
	}
	if len(b.Files) > MaxBundleFiles {
		return fmt.Errorf("bundle exceeds %d files", MaxBundleFiles)
	}
	total := 0
	for name, content := range b.Files {
		if !validBundleName(name) {
			return fmt.Errorf("invalid bundle file name %q", name)
		}
		if !utf8.ValidString(content) {
			return fmt.Errorf("bundle file %q must be valid UTF-8", name)
		}
		if len(content) > MaxBundleFileBytes {
			return fmt.Errorf("bundle file %q exceeds %d bytes", name, MaxBundleFileBytes)
		}
		total += len(content)
		if total > MaxBundleBytes {
			return fmt.Errorf("bundle exceeds %d bytes", MaxBundleBytes)
		}
	}
	return nil
}

func readBundleFile(file string) (string, error) {
	f, err := os.Open(file)
	if err != nil {
		return "", err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("bundle file %q must be a regular file", file)
	}
	raw, err := io.ReadAll(io.LimitReader(f, MaxBundleFileBytes+1))
	if err != nil {
		return "", err
	}
	if len(raw) > MaxBundleFileBytes {
		return "", fmt.Errorf("bundle file %q exceeds %d bytes", file, MaxBundleFileBytes)
	}
	return string(raw), nil
}

// ReadBundle captures the root and every explicitly listed fragment, without
// modifying files. The root must remain a conventional manifest basename.
func ReadBundle(filename string) (Bundle, error) {
	rootPath, err := filepath.Abs(filename)
	if err != nil {
		return Bundle{}, err
	}
	base, err := filepath.EvalSymlinks(filepath.Dir(rootPath))
	if err != nil {
		return Bundle{}, err
	}
	root := filepath.Base(rootPath)
	if !validBundleName(root) {
		return Bundle{}, fmt.Errorf("invalid root file name %q", root)
	}
	resolved, err := resolveRelativeFile(base, root, "flow")
	if err != nil {
		return Bundle{}, err
	}
	raw, err := readBundleFile(resolved)
	if err != nil {
		return Bundle{}, err
	}
	b := Bundle{Root: root, Files: map[string]string{root: raw}}
	if err := ValidateBundle(b); err != nil {
		return Bundle{}, err
	}
	var manifest Config
	if _, err := decodeYAML(strings.NewReader(raw), filename, &manifest); err != nil {
		return Bundle{}, err
	}
	seen := map[string]bool{resolved: true}
	for _, ref := range manifest.FlowFiles {
		name, err := bundleReference(ref)
		if err != nil {
			return Bundle{}, err
		}
		if len(b.Files) >= MaxBundleFiles {
			return Bundle{}, fmt.Errorf("bundle exceeds %d files", MaxBundleFiles)
		}
		source, err := resolveRelativeFile(base, ref, "flow")
		if err != nil {
			return Bundle{}, err
		}
		if seen[source] {
			return Bundle{}, fmt.Errorf("duplicate flow file %q", ref)
		}
		seen[source] = true
		// Capturing a symlink with a different lexical parent would change
		// the directory used for relative scripts in the original loader.
		if source != filepath.Join(base, filepath.FromSlash(name)) {
			return Bundle{}, fmt.Errorf("flow file %q uses a symlink alias; use its canonical relative path for bundle editing", ref)
		}
		content, err := readBundleFile(source)
		if err != nil {
			return Bundle{}, err
		}
		b.Files[name] = content
		if err := ValidateBundle(b); err != nil {
			return Bundle{}, err
		}
	}
	return b, nil
}

// LoadBundle reads only in-memory YAML; a missing reference never falls back
// to the filesystem. baseDir is the original config directory, used solely
// for source locations and confined external script resolution.
func LoadBundle(b Bundle, baseDir string) (*Config, error) {
	if err := ValidateBundle(b); err != nil {
		return nil, err
	}
	if baseDir == "" {
		return nil, fmt.Errorf("bundle requires a configuration base directory")
	}
	base, err := filepath.Abs(baseDir)
	if err != nil {
		return nil, err
	}
	base, err = filepath.EvalSymlinks(base)
	if err != nil {
		return nil, fmt.Errorf("resolve bundle base directory: %w", err)
	}
	return loadWithFragments(strings.NewReader(b.Files[b.Root]), filepath.Join(base, b.Root), base, func(ref string) (string, []byte, error) {
		name, err := bundleReference(ref)
		if err != nil {
			return "", nil, err
		}
		content, ok := b.Files[name]
		if !ok || name == b.Root {
			return "", nil, fmt.Errorf("flow file %q is not an included fragment in the bundle", ref)
		}
		return filepath.Join(base, filepath.FromSlash(name)), []byte(content), nil
	})
}
