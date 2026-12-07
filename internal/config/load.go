package config

import (
	"bytes"
	"fmt"
	"io"
	"os"
	"regexp"
	"strconv"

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

func load(r io.Reader, sourceName string) (*Config, error) {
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
	var cfg Config
	if err := dec.Decode(&cfg); err != nil {
		return nil, withYAMLDecodeLocation(sourceName, err, &document)
	}
	var extra any
	if err := dec.Decode(&extra); err == nil {
		return nil, fmt.Errorf("%sconfiguration must contain exactly one YAML document", sourcePrefix(sourceName))
	} else if err != io.EOF {
		return nil, withYAMLDecodeLocation(sourceName, err, &document)
	}

	cfg.sourceName = sourceName
	cfg.positions = indexYAMLPositions(&document)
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
