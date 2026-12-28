package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"gopkg.in/yaml.v3"
)

var yamlLineRE = regexp.MustCompile(`line ([0-9]+):`)

func Load(r io.Reader) (*Config, error) {
	return load(r, "")
}

func LoadFile(path string) (*Config, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, fmt.Errorf("open %s: %w", path, err)
	}
	defer f.Close()
	return load(f, path)
}

type fragmentReader func(name string) (source string, raw []byte, err error)

func load(r io.Reader, sourceName string) (*Config, error) {
	return loadWithFragments(r, sourceName, "", func(name string) (string, []byte, error) {
		resolved, err := resolveRelativeFile(filepath.Dir(sourceName), name, "flow")
		if err != nil {
			return "", nil, err
		}
		raw, err := os.ReadFile(resolved)
		return resolved, raw, err
	})
}

func loadWithFragments(r io.Reader, sourceName, scriptBase string, read fragmentReader) (*Config, error) {
	var cfg Config
	document, err := decodeYAML(r, sourceName, &cfg)
	if err != nil {
		return nil, err
	}

	cfg.sourceName = sourceName
	cfg.scriptBase = scriptBase
	cfg.positions = indexYAMLPositions(document)
	if err := cfg.loadFlowFiles(read); err != nil {
		return nil, err
	}
	if cfg.Server.Address == "" {
		cfg.Server.Address = ":8080"
	}
	// Expand environment variables only in deployment configuration, never in workflow expressions.
	for name, dep := range cfg.Dependencies {
		field := "dependencies." + name + ".baseURL"
		dep.BaseURL, err = expandEnvironment(dep.BaseURL, field)
		if err != nil {
			return nil, err
		}
		if dep.Auth != nil {
			for fieldName, value := range map[string]*string{"tokenURL": &dep.Auth.TokenURL, "caFile": &dep.Auth.CAFile} {
				*value, err = expandEnvironment(*value, "dependencies."+name+".auth."+fieldName)
				if err != nil {
					return nil, err
				}
			}
		}
		if dep.TLS != nil {
			for fieldName, value := range map[string]*string{
				"caFile": &dep.TLS.CAFile, "certFile": &dep.TLS.CertFile,
				"keyFile": &dep.TLS.KeyFile, "serverName": &dep.TLS.ServerName,
			} {
				*value, err = expandEnvironment(*value, "dependencies."+name+".tls."+fieldName)
				if err != nil {
					return nil, err
				}
			}
		}
		cfg.Dependencies[name] = dep
	}
	cfg.Server.Address = os.ExpandEnv(cfg.Server.Address)
	if err := Validate(&cfg); err != nil {
		return nil, err
	}
	return &cfg, nil
}

// decodeYAML performs strict, single-document decoding for both manifests and flow fragments.
func decodeYAML(r io.Reader, sourceName string, out any) (*yaml.Node, error) {
	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("read flow configuration: %w", err)
	}

	var document yaml.Node
	nodeDecoder := yaml.NewDecoder(bytes.NewReader(raw))
	if err := nodeDecoder.Decode(&document); err != nil {
		return nil, withYAMLDecodeLocation(sourceName, err, nil)
	}

	dec := yaml.NewDecoder(bytes.NewReader(raw))
	dec.KnownFields(true)
	if err := dec.Decode(out); err != nil {
		return nil, withYAMLDecodeLocation(sourceName, err, &document)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%sconfiguration must contain exactly one YAML document", sourcePrefix(sourceName))
	} else if err != io.EOF {
		return nil, withYAMLDecodeLocation(sourceName, err, &document)
	}

	return &document, nil
}

type flowFragment struct {
	Endpoints []Endpoint `yaml:"endpoints"`
}

// loadFlowFiles flattens fragments in manifest order before validation/compiler work.
// Fragments may only define endpoints; the manifest owns all deployment settings.
func (c *Config) loadFlowFiles(read fragmentReader) error {
	if len(c.FlowFiles) == 0 {
		return nil
	}
	if c.sourceName == "" {
		return fmt.Errorf("flowFiles requires a file-based configuration; use LoadFile")
	}
	c.sources = make(map[string]string)
	seen := make(map[string]bool)
	for i, name := range c.FlowFiles {
		refPath := fmt.Sprintf("flowFiles[%d]", i)
		resolved, raw, err := read(name)
		if err != nil {
			return c.LocateError(refPath, err)
		}
		if seen[resolved] {
			return c.LocateError(refPath, fmt.Errorf("duplicate flow file %q", name))
		}
		seen[resolved] = true
		var fragment flowFragment
		document, err := decodeYAML(bytes.NewReader(raw), resolved, &fragment)
		if err != nil {
			return err
		}
		if len(fragment.Endpoints) == 0 {
			return c.LocateError(refPath, fmt.Errorf("flow file %q must define at least one endpoint", name))
		}
		positions := indexYAMLPositions(document)
		offset := len(c.Endpoints)
		for j := range fragment.Endpoints {
			oldPath := fmt.Sprintf("endpoints[%d]", j)
			newPath := fmt.Sprintf("endpoints[%d]", offset+j)
			c.sources[newPath] = resolved
			for path, pos := range positions {
				if path == oldPath || strings.HasPrefix(path, oldPath+".") {
					c.positions[newPath+strings.TrimPrefix(path, oldPath)] = pos
				}
			}
		}
		c.Endpoints = append(c.Endpoints, fragment.Endpoints...)
	}
	return nil
}

func sourcePrefix(source string) string {
	if source == "" {
		return ""
	}
	return source + ": "
}

func withSourceName(source string, err error) error {
	if source == "" {
		return err
	}
	return fmt.Errorf("%s: %w", source, err)
}

func withYAMLDecodeLocation(source string, err error, document *yaml.Node) error {
	if err == nil {
		return nil
	}
	message := err.Error()
	match := yamlLineRE.FindStringSubmatch(message)
	if len(match) == 2 {
		line, _ := strconv.Atoi(match[1])
		column := yamlColumnAtLine(document, line)
		if column == 0 {
			column = 1 // yaml.v3 parser errors expose a line but not always a column.
		}
		if source != "" {
			return fmt.Errorf("%s:%d:%d: %w", source, line, column, err)
		}
		return fmt.Errorf("line %d, column %d: %w", line, column, err)
	}
	return withSourceName(source, err)
}

func yamlColumnAtLine(document *yaml.Node, line int) int {
	column := 0
	var visit func(*yaml.Node)
	visit = func(node *yaml.Node) {
		if node == nil {
			return
		}
		if node.Line == line && (column == 0 || node.Column < column) {
			column = node.Column
		}
		for _, child := range node.Content {
			visit(child)
		}
	}
	visit(document)
	return column
}

func indexYAMLPositions(document *yaml.Node) map[string]Position {
	positions := make(map[string]Position)
	if document == nil || len(document.Content) == 0 {
		return positions
	}
	var visit func(*yaml.Node, string)
	visit = func(node *yaml.Node, path string) {
		if node == nil {
			return
		}
		if path != "" && node.Line > 0 {
			positions[path] = Position{Line: node.Line, Column: node.Column}
		}
		switch node.Kind {
		case yaml.MappingNode:
			for i := 0; i+1 < len(node.Content); i += 2 {
				key, value := node.Content[i], node.Content[i+1]
				if key.Kind != yaml.ScalarNode {
					continue
				}
				childPath := key.Value
				if path != "" {
					childPath = path + "." + key.Value
				}
				positions[childPath] = Position{Line: key.Line, Column: key.Column}
				visit(value, childPath)
			}
		case yaml.SequenceNode:
			for i, child := range node.Content {
				visit(child, fmt.Sprintf("%s[%d]", path, i))
			}
		}
	}
	visit(document.Content[0], "")
	return positions
}

func expandEnvironment(value, field string) (string, error) {
	missing := ""
	expanded := os.Expand(value, func(key string) string {
		resolved, ok := os.LookupEnv(key)
		if !ok || resolved == "" {
			if missing == "" {
				missing = key
			}
			return ""
		}
		return resolved
	})
	if missing != "" {
		return "", fmt.Errorf("configuration field %s references unset environment variable %q", field, missing)
	}
	return expanded, nil
}
