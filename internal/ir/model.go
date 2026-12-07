// Package ir defines FlowRuntime's DSL-independent intermediate representation.
// It deliberately contains no YAML tags or parser-specific types.
package ir

import (
	"context"
	"time"
)

type Program struct {
	Service      string
	Version      string
	Address      string
	Runtime      Runtime
	Dependencies map[string]Dependency
	Endpoints    []Endpoint
}

type Runtime struct {
	MaxConcurrentCalls    int
	MaxConcurrentBranches int
}

type Dependency struct {
	BaseURL        string
	Timeout        time.Duration
	AllowedCIDRs   []string
	TLS            *TLSConfig
	Auth           *OAuth2Config
	CircuitBreaker *CircuitBreakerPolicy
}

type OAuth2Config struct {
	TokenURL        string
	ClientIDEnv     string
	ClientSecretEnv string
	Scopes          []string
	Audience        string
	AllowedCIDRs    []string
	CAFile          string
}

type TLSConfig struct {
	CAFile     string
	CertFile   string
	KeyFile    string
	ServerName string
}

type CircuitBreakerPolicy struct {
	FailureThreshold int
	OpenDuration     time.Duration
	HalfOpenMaxCalls int
}

type Endpoint struct {
	Method   string
	Path     string
	Workflow Workflow
}

type Workflow struct {
	Name     string
	Timeout  time.Duration
	Steps    []Step
	Response Response
}

type StepKind string

const (
	StepCall      StepKind = "call"
	StepTransform StepKind = "transform"
	StepParallel  StepKind = "parallel"
	StepScript    StepKind = "script"
)

type Step struct {
	ID        string
	Kind      StepKind
	When      *Condition
	Call      *Call
	Transform *Transform
	Parallel  *Parallel
	Script    *Script
	// Payload is reserved for custom executors. Alternate frontends may
	// construct it directly without coupling the engine to their DSL.
	Payload any
}

// Expression is a compiled, DSL-neutral expression executable by the engine.
// Implementations must be immutable and safe for concurrent evaluation.
type Expression interface {
	Evaluate(variables map[string]any) (any, error)
}

type Condition struct {
	Source string
	Expr   Expression
}

type Call struct {
	Dependency     string
	Retry          *RetryPolicy
	IdempotencyKey any
	Method         string
	Path           any
	Query          any
	Headers        any
	Body           any
}

type RetryPolicy struct {
	MaxAttempts     int
	InitialBackoff  time.Duration
	MaxBackoff      time.Duration
	Jitter          float64
	RetryOnStatuses []int
	RetryOnErrors   bool
}

type Transform struct {
	Value any
}

type Parallel struct {
	Timeout        time.Duration
	MaxConcurrency int
	ErrorPolicy    string
	Steps          []Step
}

type ScriptProgram interface {
	Run(context.Context, any) (any, error)
}

type Script struct {
	File       string
	SourceHash string
	Input      any
	Program    ScriptProgram
}

type Response struct {
	Status int
	Body   any
}
