package config

import (
	"fmt"
	"strings"
)

type Config struct {
	sourceName   string
	scriptBase   string
	positions    map[string]Position
	sources      map[string]string
	APIVersion   string                      `yaml:"apiVersion"`
	Service      ServiceConfig               `yaml:"service"`
	Server       ServerConfig                `yaml:"server"`
	Runtime      RuntimeConfig               `yaml:"runtime,omitempty"`
	Dependencies map[string]DependencyConfig `yaml:"dependencies"`
	Endpoints    []Endpoint                  `yaml:"endpoints"`
	FlowFiles    []string                    `yaml:"flowFiles,omitempty"`
}
type ServiceConfig struct {
	Name    string `yaml:"name"`
	Version string `yaml:"version,omitempty"`
}
type ServerConfig struct {
	Address string `yaml:"address,omitempty"`
}
type RuntimeConfig struct {
	MaxConcurrentCalls    int `yaml:"maxConcurrentCalls,omitempty"`
	MaxConcurrentBranches int `yaml:"maxConcurrentBranches,omitempty"`
}
type DependencyConfig struct {
	BaseURL        string                `yaml:"baseURL"`
	Timeout        string                `yaml:"timeout,omitempty"`
	AllowedCIDRs   []string              `yaml:"allowedCIDRs,omitempty"`
	TLS            *TLSConfig            `yaml:"tls,omitempty"`
	CircuitBreaker *CircuitBreakerConfig `yaml:"circuitBreaker,omitempty"`
	Auth           *OAuth2Config         `yaml:"auth,omitempty"`
}

type OAuth2Config struct {
	Type            string   `yaml:"type"`
	TokenURL        string   `yaml:"tokenURL"`
	ClientIDEnv     string   `yaml:"clientIDEnv"`
	ClientSecretEnv string   `yaml:"clientSecretEnv"`
	Scopes          []string `yaml:"scopes,omitempty"`
	Audience        string   `yaml:"audience,omitempty"`
	AllowedCIDRs    []string `yaml:"allowedCIDRs,omitempty"`
	CAFile          string   `yaml:"caFile,omitempty"`
}

type TLSConfig struct {
	CAFile     string `yaml:"caFile,omitempty"`
	CertFile   string `yaml:"certFile,omitempty"`
	KeyFile    string `yaml:"keyFile,omitempty"`
	ServerName string `yaml:"serverName,omitempty"`
}
type CircuitBreakerConfig struct {
	FailureThreshold int    `yaml:"failureThreshold,omitempty"`
	OpenDuration     string `yaml:"openDuration,omitempty"`
	HalfOpenMaxCalls int    `yaml:"halfOpenMaxCalls,omitempty"`
}
type Endpoint struct {
	Method   string        `yaml:"method"`
	Path     string        `yaml:"path"`
	Timeout  string        `yaml:"timeout,omitempty"`
	Steps    []Step        `yaml:"steps,omitempty"`
	Response *ResponseSpec `yaml:"response,omitempty"`
}

// Step is a tagged union. Exactly one action field must be set.
type Step struct {
	ID        string         `yaml:"id"`
	When      string         `yaml:"when,omitempty"`
	Call      *CallSpec      `yaml:"call,omitempty"`
	Transform *TransformSpec `yaml:"transform,omitempty"`
	Parallel  *ParallelSpec  `yaml:"parallel,omitempty"`
	Script    *ScriptSpec    `yaml:"script,omitempty"`
	Return    *ResponseSpec  `yaml:"return,omitempty"`
}
type CallSpec struct {
	Dependency     string         `yaml:"dependency"`
	IdempotencyKey string         `yaml:"idempotencyKey,omitempty"`
	Retry          *RetryConfig   `yaml:"retry,omitempty"`
	Method         string         `yaml:"method"`
	Path           string         `yaml:"path"`
	Headers        map[string]any `yaml:"headers,omitempty"`
	Query          map[string]any `yaml:"query,omitempty"`
	Body           any            `yaml:"body,omitempty"`
}
type RetryConfig struct {
	MaxAttempts    int      `yaml:"maxAttempts,omitempty"`
	InitialBackoff string   `yaml:"initialBackoff,omitempty"`
	MaxBackoff     string   `yaml:"maxBackoff,omitempty"`
	Jitter         *float64 `yaml:"jitter,omitempty"`
	RetryOn        []int    `yaml:"retryOn,omitempty"`
	RetryOnErrors  bool     `yaml:"retryOnErrors,omitempty"`
}
type TransformSpec struct {
	Value any `yaml:"value"`
}
type ParallelSpec struct {
	Timeout        string `yaml:"timeout,omitempty"`
	MaxConcurrency int    `yaml:"maxConcurrency,omitempty"`
	ErrorPolicy    string `yaml:"errorPolicy,omitempty"`
	Steps          []Step `yaml:"steps"`
}
type ScriptSpec struct {
	File  string `yaml:"file"`
	Input any    `yaml:"input,omitempty"`
}
type ResponseSpec struct {
	Status int `yaml:"status,omitempty"`
	Body   any `yaml:"body,omitempty"`
}

// Position identifies a value in the source YAML document.
type Position struct {
	Line   int
	Column int
}

// SourceName returns the source file associated with a loaded configuration.
func (c *Config) SourceName() string {
	if c == nil {
		return ""
	}
	return c.sourceName
}

// SourceFile returns the YAML file that owns a configuration path.
// Included endpoint definitions may have a different file than the manifest.
func (c *Config) SourceFile(path string) string {
	if c == nil {
		return ""
	}
	for candidate := path; candidate != ""; candidate = parentConfigPath(candidate) {
		if source, ok := c.sources[candidate]; ok {
			return source
		}
	}
	return c.sourceName
}

// SourcePosition returns the YAML key/value position for a configuration path.
// If an exact path is unavailable, it falls back to the nearest parent node.
func (c *Config) SourcePosition(path string) Position {
	if c == nil {
		return Position{}
	}
	for candidate := path; candidate != ""; candidate = parentConfigPath(candidate) {
		if pos, ok := c.positions[candidate]; ok {
			return pos
		}
	}
	return Position{}
}

// LocateError adds the source location associated with path to err when known.
func (c *Config) LocateError(path string, err error) error {
	if err == nil {
		return nil
	}
	pos := c.SourcePosition(path)
	if pos.Line == 0 {
		return err
	}
	if source := c.SourceFile(path); source != "" {
		return fmt.Errorf("%s:%d:%d: %w", source, pos.Line, pos.Column, err)
	}
	return fmt.Errorf("line %d, column %d: %w", pos.Line, pos.Column, err)
}

func parentConfigPath(path string) string {
	if i := strings.LastIndex(path, "."); i >= 0 {
		return path[:i]
	}
	if i := strings.LastIndex(path, "["); i >= 0 {
		return path[:i]
	}
	return ""
}
