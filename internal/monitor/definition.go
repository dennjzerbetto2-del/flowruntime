package monitor

import (
	"path"
	"sort"
	"strings"

	"github.com/flowruntime/flowruntime/internal/ir"
)

// Definition is an allow-listed view, not a serialization of the IR. The
// original YAML, URLs, credentials, script source, headers, expressions and
// request/response payloads must never be exposed here.
type Definition struct {
	SourceFiles  []string     `json:"sourceFiles,omitempty"`
	Service      string       `json:"service"`
	Version      string       `json:"version"`
	Runtime      Runtime      `json:"runtime"`
	Dependencies []Dependency `json:"dependencies"`
	Flows        []Flow       `json:"flows"`
}
type Runtime struct {
	MaxConcurrentCalls    int `json:"maxConcurrentCalls"`
	MaxConcurrentBranches int `json:"maxConcurrentBranches"`
}
type Dependency struct {
	Name           string `json:"name"`
	TimeoutMS      int64  `json:"timeoutMs"`
	OAuth2         bool   `json:"oauth2"`
	TLS            bool   `json:"tls"`
	CircuitBreaker bool   `json:"circuitBreaker"`
}
type Flow struct {
	Name           string `json:"name"`
	Method         string `json:"method"`
	Route          string `json:"route"`
	TimeoutMS      int64  `json:"timeoutMs"`
	ResponseStatus int    `json:"responseStatus"`
	Steps          []Step `json:"steps"`
}
type Step struct {
	ID             string `json:"id"`
	Kind           string `json:"kind"`
	Conditional    bool   `json:"conditional"`
	Dependency     string `json:"dependency,omitempty"`
	Method         string `json:"method,omitempty"`
	MaxAttempts    int    `json:"maxAttempts,omitempty"`
	TimeoutMS      int64  `json:"timeoutMs,omitempty"`
	MaxConcurrency int    `json:"maxConcurrency,omitempty"`
	ErrorPolicy    string `json:"errorPolicy,omitempty"`
	Steps          []Step `json:"steps,omitempty"`
}

func describe(p *ir.Program) Definition {
	out := Definition{
		Service: p.Service, Version: p.Version,
		Runtime:      Runtime{p.Runtime.MaxConcurrentCalls, p.Runtime.MaxConcurrentBranches},
		Dependencies: make([]Dependency, 0, len(p.Dependencies)),
		Flows:        make([]Flow, 0, len(p.Endpoints)),
	}
	for name, dep := range p.Dependencies {
		out.Dependencies = append(out.Dependencies, Dependency{
			Name:           name,
			TimeoutMS:      dep.Timeout.Milliseconds(),
			OAuth2:         dep.Auth != nil,
			TLS:            dep.TLS != nil,
			CircuitBreaker: dep.CircuitBreaker != nil,
		})
	}
	sort.Slice(out.Dependencies, func(i, j int) bool { return out.Dependencies[i].Name < out.Dependencies[j].Name })
	for _, ep := range p.Endpoints {
		out.Flows = append(out.Flows, Flow{
			Name:           ep.Workflow.Name,
			Method:         ep.Method,
			Route:          ep.Path,
			TimeoutMS:      ep.Workflow.Timeout.Milliseconds(),
			ResponseStatus: ep.Workflow.Response.Status,
			Steps:          describeSteps(ep.Workflow.Steps),
		})
	}
	return out
}

func describeSteps(steps []ir.Step) []Step {
	out := make([]Step, 0, len(steps))
	for _, step := range steps {
		detail := Step{ID: step.ID, Kind: string(step.Kind), Conditional: step.When != nil}
		if call := step.Call; call != nil {
			detail.Dependency = call.Dependency
			detail.Method = call.Method
			if retry := call.Retry; retry != nil {
				detail.MaxAttempts = retry.MaxAttempts
			}
		}
		if parallel := step.Parallel; parallel != nil {
			detail.TimeoutMS = parallel.Timeout.Milliseconds()
			detail.MaxConcurrency = parallel.MaxConcurrency
			detail.ErrorPolicy = parallel.ErrorPolicy
			detail.Steps = describeSteps(parallel.Steps)
		}
		out = append(out, detail)
	}
	return out
}

func safeSources(files []string) []string {
	var out []string
	seen := map[string]bool{}
	for _, file := range files {
		if file == "" || path.IsAbs(file) || strings.ContainsAny(file, "\\:\r\n\t\x00") {
			continue
		}
		safe := true
		for _, part := range strings.Split(file, "/") {
			if part == ".." {
				safe = false
				break
			}
		}
		file = path.Clean(file)
		if safe && file != "." && !seen[file] {
			out = append(out, file)
			seen[file] = true
		}
	}
	return out
}
