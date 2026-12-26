package config

import (
	"fmt"
	"net"
	"net/url"
	"regexp"
	"strings"
	"time"
)

const APIVersion = "flowruntime/v0.1"

var identifierRE = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_-]*$`)

const maxParallelDepth = 4

type Diagnostic struct {
	Code    string `json:"code"`
	Path    string `json:"path"`
	Message string `json:"message"`
	File    string `json:"file,omitempty"`
	Line    int    `json:"line,omitempty"`
	Column  int    `json:"column,omitempty"`
}

func (d Diagnostic) Error() string {
	location := ""
	if d.Line > 0 {
		if d.File != "" {
			location = fmt.Sprintf("%s:%d:%d: ", d.File, d.Line, d.Column)
		} else {
			location = fmt.Sprintf("line %d, column %d: ", d.Line, d.Column)
		}
	}
	return fmt.Sprintf("%s%s at %s: %s", location, d.Code, d.Path, d.Message)
}

func Validate(cfg *Config) error {
	var ds []Diagnostic
	add := func(code, path, msg string) { ds = append(ds, Diagnostic{Code: code, Path: path, Message: msg}) }
	if cfg.APIVersion != APIVersion {
		add("FLOW-CFG-001", "apiVersion", "expected "+APIVersion)
	}
	if strings.TrimSpace(cfg.Service.Name) == "" {
		add("FLOW-CFG-002", "service.name", "must not be empty")
	}
	if cfg.Server.Address == "" {
		cfg.Server.Address = ":8080"
	}
	if cfg.Runtime.MaxConcurrentCalls < 0 || cfg.Runtime.MaxConcurrentCalls > 4096 {
		add("FLOW-CFG-029", "runtime.maxConcurrentCalls", "must be between 0 (default 256) and 4096")
	}
	if cfg.Runtime.MaxConcurrentBranches < 0 || cfg.Runtime.MaxConcurrentBranches > 1024 {
		add("FLOW-CFG-045", "runtime.maxConcurrentBranches", "must be between 0 (default 64) and 1024")
	}
	for name, dep := range cfg.Dependencies {
		p := "dependencies." + name
		if !identifierRE.MatchString(name) {
			add("FLOW-CFG-003", p, "name must match [A-Za-z_][A-Za-z0-9_-]*")
		}
		u, err := url.Parse(dep.BaseURL)
		validURL := err == nil && (u.Scheme == "http" || u.Scheme == "https") && u.Host != "" && u.Hostname() != "" && u.Opaque == "" && u.User == nil && u.RawQuery == "" && !u.ForceQuery && u.Fragment == "" && !strings.Contains(dep.BaseURL, "#")
		if !validURL {
			add("FLOW-CFG-004", p+".baseURL", "must be an absolute http(s) URL without userinfo, query or fragment; check environment-variable expansion")
		}
		seenCIDRs := map[string]bool{}
		for i, rawCIDR := range dep.AllowedCIDRs {
			if _, network, parseErr := net.ParseCIDR(strings.TrimSpace(rawCIDR)); parseErr != nil {
				add("FLOW-CFG-048", fmt.Sprintf("%s.allowedCIDRs[%d]", p, i), "must be a valid CIDR network")
			} else if seenCIDRs[strings.TrimSpace(rawCIDR)] {
				add("FLOW-CFG-049", fmt.Sprintf("%s.allowedCIDRs[%d]", p, i), "duplicate CIDR entry")
			} else {
				seenCIDRs[strings.TrimSpace(rawCIDR)] = true
				if !isNarrowDestinationException(network) {
					add("FLOW-CFG-053", fmt.Sprintf("%s.allowedCIDRs[%d]", p, i), "must be a subnet of a blocked private or special-use range; broad or public CIDRs are not allowed")
				}
			}
		}
		if auth := dep.Auth; auth != nil {
			ap := p + ".auth"
			if auth.Type != "oauth2-client-credentials" {
				add("FLOW-CFG-054", ap+".type", "must be oauth2-client-credentials")
			}
			tu, tokenErr := url.Parse(auth.TokenURL)
			if tokenErr != nil || tu.Scheme != "https" || tu.Host == "" || tu.User != nil || tu.RawQuery != "" || tu.ForceQuery || tu.Fragment != "" || tu.Opaque != "" || strings.Contains(auth.TokenURL, "#") {
				add("FLOW-CFG-055", ap+".tokenURL", "must be an absolute HTTPS URL without userinfo or fragment")
			}
			if strings.TrimSpace(auth.ClientIDEnv) == "" || strings.TrimSpace(auth.ClientSecretEnv) == "" {
				add("FLOW-CFG-056", ap, "clientIDEnv and clientSecretEnv must name non-empty environment variables")
			}
			seenAuthCIDRs := map[string]bool{}
			for i, raw := range auth.AllowedCIDRs {
				if _, network, parseErr := net.ParseCIDR(strings.TrimSpace(raw)); parseErr != nil {
					add("FLOW-CFG-057", fmt.Sprintf("%s.allowedCIDRs[%d]", ap, i), "must be a valid CIDR network")
				} else if seenAuthCIDRs[strings.TrimSpace(raw)] {
					add("FLOW-CFG-058", fmt.Sprintf("%s.allowedCIDRs[%d]", ap, i), "duplicate CIDR entry")
				} else {
					seenAuthCIDRs[strings.TrimSpace(raw)] = true
					if !isNarrowDestinationException(network) {
						add("FLOW-CFG-059", fmt.Sprintf("%s.allowedCIDRs[%d]", ap, i), "must be a subnet of a blocked private or special-use range")
					}
				}
			}
			if auth.CAFile != "" && (tokenErr != nil || tu.Scheme != "https") {
				add("FLOW-CFG-060", ap+".caFile", "custom CA requires an HTTPS tokenURL")
			}
			for i, scope := range auth.Scopes {
				if strings.TrimSpace(scope) == "" || strings.ContainsAny(scope, "\r\n") {
					add("FLOW-CFG-061", fmt.Sprintf("%s.scopes[%d]", ap, i), "scope must not be empty or contain line breaks")
				}
			}
		}
		if dep.TLS != nil {
			if validURL && u.Scheme != "https" {
				add("FLOW-CFG-050", p+".tls", "TLS options require an https baseURL")
			}
			if (strings.TrimSpace(dep.TLS.CertFile) == "") != (strings.TrimSpace(dep.TLS.KeyFile) == "") {
				add("FLOW-CFG-051", p+".tls", "certFile and keyFile must be configured together for mutual TLS")
			}
			if strings.ContainsAny(dep.TLS.ServerName, "\r\n") {
				add("FLOW-CFG-052", p+".tls.serverName", "must not contain CR or LF")
			}
		}
		if dep.Timeout != "" {
			if d, err := time.ParseDuration(dep.Timeout); err != nil || d <= 0 {
				add("FLOW-CFG-005", p+".timeout", "must be a positive Go duration: "+dep.Timeout)
			}
		}
		if cb := dep.CircuitBreaker; cb != nil {
			if cb.FailureThreshold < 0 || cb.FailureThreshold > 1000 {
				add("FLOW-CFG-030", p+".circuitBreaker.failureThreshold", "must be between 0 (default 5) and 1000")
			}
			if cb.OpenDuration != "" {
				if d, err := time.ParseDuration(cb.OpenDuration); err != nil || d <= 0 {
					add("FLOW-CFG-031", p+".circuitBreaker.openDuration", "must be a positive Go duration")
				}
			}
			if cb.HalfOpenMaxCalls < 0 || cb.HalfOpenMaxCalls > 32 {
				add("FLOW-CFG-032", p+".circuitBreaker.halfOpenMaxCalls", "must be between 0 (default 1) and 32")
			}
		}
	}
	if len(cfg.Endpoints) == 0 {
		add("FLOW-CFG-019", "endpoints", "at least one endpoint is required")
	}
	seenEndpoints := map[string]bool{}
	for i, ep := range cfg.Endpoints {
		p := fmt.Sprintf("endpoints[%d]", i)
		method := strings.ToUpper(strings.TrimSpace(ep.Method))
		if method == "" {
			add("FLOW-CFG-006", p+".method", "must not be empty")
		}
		if !strings.HasPrefix(ep.Path, "/") {
			add("FLOW-CFG-007", p+".path", "must start with /")
		}
		switch ep.Path {
		case "/health/live", "/health/ready", "/metrics", "/debug/executions":
			add("FLOW-CFG-044", p+".path", "path is reserved for FlowRuntime operational endpoints")
		}
		key := method + " " + ep.Path
		if seenEndpoints[key] {
			add("FLOW-CFG-008", p, "duplicate method/path endpoint")
		}
		seenEndpoints[key] = true
		if ep.Timeout != "" {
			if d, err := time.ParseDuration(ep.Timeout); err != nil || d <= 0 {
				add("FLOW-CFG-009", p+".timeout", "must be a positive Go duration: "+ep.Timeout)
			}
		}
		if len(ep.Steps) == 0 && ep.Response == nil {
			add("FLOW-CFG-010", p, "must define at least one step or a response")
		}
		seenSteps := map[string]bool{}
		returnSeen := validateStepList(cfg, ep.Steps, p+".steps", 0, seenSteps, add)
		if ep.Response != nil && ep.Response.Status != 0 && (ep.Response.Status < 100 || ep.Response.Status > 599) {
			add("FLOW-CFG-020", p+".response.status", "must be an HTTP status from 100 to 599")
		}
		if ep.Response == nil && !returnSeen {
			add("FLOW-CFG-018", p+".response", "an endpoint without response must end with a return step")
		}
		if ep.Response != nil && returnSeen {
			add("FLOW-CFG-021", p, "endpoint.response and a return step are mutually exclusive")
		}
	}
	ds = append(ds, analyzeStepReferences(cfg)...)
	for index := range ds {
		if ds[index].Line == 0 {
			position := cfg.SourcePosition(ds[index].Path)
			ds[index].File = cfg.SourceFile(ds[index].Path)
			ds[index].Line = position.Line
			ds[index].Column = position.Column
		}
	}
	if len(ds) > 0 {
		lines := make([]string, 0, len(ds))
		for _, d := range ds {
			lines = append(lines, d.Error())
		}
		return fmt.Errorf("configuration has %d error(s):\n - %s", len(ds), strings.Join(lines, "\n - "))
	}
	return nil
}

func validateCallResilience(call *CallSpec, path string, add func(string, string, string)) {
	if call.Retry == nil {
		return
	}
	r := call.Retry
	maxAttempts := r.MaxAttempts
	if maxAttempts == 0 {
		maxAttempts = 3
	}
	if maxAttempts < 1 || maxAttempts > 5 {
		add("FLOW-CFG-033", path+".retry.maxAttempts", "must be between 1 and 5 (default 3)")
	}
	initial := 100 * time.Millisecond
	if r.InitialBackoff != "" {
		if d, err := time.ParseDuration(r.InitialBackoff); err != nil || d <= 0 {
			add("FLOW-CFG-034", path+".retry.initialBackoff", "must be a positive Go duration")
		} else {
			initial = d
		}
	}
	maximum := 2 * time.Second
	if r.MaxBackoff != "" {
		if d, err := time.ParseDuration(r.MaxBackoff); err != nil || d <= 0 {
			add("FLOW-CFG-035", path+".retry.maxBackoff", "must be a positive Go duration")
		} else {
			maximum = d
		}
	}
	if maximum < initial {
		add("FLOW-CFG-036", path+".retry.maxBackoff", "must be greater than or equal to initialBackoff")
	}
	if r.Jitter != nil && (*r.Jitter < 0 || *r.Jitter > 1) {
		add("FLOW-CFG-037", path+".retry.jitter", "must be between 0 and 1")
	}
	seen := map[int]bool{}
	for _, status := range r.RetryOn {
		if status < 400 || status > 599 {
			add("FLOW-CFG-038", path+".retry.retryOn", "HTTP statuses must be between 400 and 599")
		}
		if seen[status] {
			add("FLOW-CFG-039", path+".retry.retryOn", fmt.Sprintf("duplicate HTTP status %d", status))
		}
		seen[status] = true
	}
	if maxAttempts > 1 && len(r.RetryOn) == 0 && !r.RetryOnErrors {
		add("FLOW-CFG-040", path+".retry", "configure retryOn statuses and/or retryOnErrors: true")
	}
	method := strings.ToUpper(strings.TrimSpace(call.Method))
	if maxAttempts > 1 && !isIdempotentMethod(method) && strings.TrimSpace(call.IdempotencyKey) == "" {
		add("FLOW-CFG-041", path+".idempotencyKey", "is required when retrying non-idempotent methods such as POST or PATCH")
	}
}

func isIdempotentMethod(method string) bool {
	switch strings.ToUpper(method) {
	case "GET", "HEAD", "OPTIONS", "PUT", "DELETE":
		return true
	default:
		return false
	}
}

// validateStepList validates parallel branches recursively and enforces one ID namespace
// per endpoint. Scripts remain excluded from parallel branches in this release.
func validateStepList(cfg *Config, steps []Step, path string, depth int, seen map[string]bool, add func(string, string, string)) bool {
	nested := depth > 0
	returnSeen := false
	for i, step := range steps {
		sp := fmt.Sprintf("%s[%d]", path, i)
		if step.ID == "" {
			add("FLOW-CFG-011", sp+".id", "must not be empty")
		} else if !identifierRE.MatchString(step.ID) {
			add("FLOW-CFG-011", sp+".id", "must match [A-Za-z_][A-Za-z0-9_-]*")
		} else if seen[step.ID] {
			add("FLOW-CFG-012", sp+".id", "duplicate step id: "+step.ID)
		}
		seen[step.ID] = true

		actions := 0
		if step.Call != nil {
			actions++
		}
		if step.Transform != nil {
			actions++
		}
		if step.Parallel != nil {
			actions++
		}
		if step.Script != nil {
			actions++
		}
		if step.Return != nil {
			actions++
		}
		if actions != 1 {
			add("FLOW-CFG-013", sp, "exactly one of call, transform, parallel, script or return is required")
		}
		if returnSeen {
			add("FLOW-CFG-017", sp, "no step may follow a return step")
		}
		if nested && step.Return != nil {
			add("FLOW-CFG-022", sp+".return", "return is not allowed inside a parallel branch")
		}
		if step.Return != nil && strings.TrimSpace(step.When) != "" {
			add("FLOW-CFG-027", sp+".when", "when is not allowed on a terminal return step")
		}
		if step.Return != nil && !nested {
			if step.Return.Status != 0 && (step.Return.Status < 100 || step.Return.Status > 599) {
				add("FLOW-CFG-020", sp+".return.status", "must be an HTTP status from 100 to 599")
			}
			returnSeen = true
		}

		if step.Script != nil {
			if strings.TrimSpace(step.Script.File) == "" {
				add("FLOW-SCRIPT-001", sp+".script.file", "must not be empty")
			}
			if nested {
				add("FLOW-SCRIPT-002", sp+".script", "script steps are not supported inside parallel branches")
			}
		}
		if step.Call != nil {
			if _, ok := cfg.Dependencies[step.Call.Dependency]; !ok {
				add("FLOW-CFG-014", sp+".call.dependency", "unknown dependency: "+step.Call.Dependency)
			}
			if step.Call.Method == "" {
				add("FLOW-CFG-015", sp+".call.method", "must not be empty")
			}
			if !strings.HasPrefix(step.Call.Path, "/") {
				add("FLOW-CFG-016", sp+".call.path", "must be a relative path beginning with /")
			}
			validateCallResilience(step.Call, sp+".call", add)
		}
		if step.Parallel != nil {
			tooDeep := depth >= maxParallelDepth
			if tooDeep {
				add("FLOW-CFG-046", sp+".parallel", fmt.Sprintf("maximum nested parallel depth is %d", maxParallelDepth))
			}
			if step.Parallel.ErrorPolicy != "" && step.Parallel.ErrorPolicy != "fail-fast" && step.Parallel.ErrorPolicy != "continue-on-error" {
				add("FLOW-CFG-047", sp+".parallel.errorPolicy", "must be fail-fast or continue-on-error")
			}
			if len(step.Parallel.Steps) == 0 {
				add("FLOW-CFG-024", sp+".parallel.steps", "must contain at least one branch step")
			}
			if len(step.Parallel.Steps) > 64 {
				add("FLOW-CFG-028", sp+".parallel.steps", "must contain no more than 64 branch steps")
			}
			if step.Parallel.Timeout != "" {
				if d, err := time.ParseDuration(step.Parallel.Timeout); err != nil || d <= 0 {
					add("FLOW-CFG-025", sp+".parallel.timeout", "must be a positive Go duration: "+step.Parallel.Timeout)
				}
			}
			if step.Parallel.MaxConcurrency < 0 || step.Parallel.MaxConcurrency > 32 {
				add("FLOW-CFG-026", sp+".parallel.maxConcurrency", "must be between 0 (default 8) and 32")
			}
			if !tooDeep {
				validateStepList(cfg, step.Parallel.Steps, sp+".parallel.steps", depth+1, seen, add)
			}
		}
	}
	return returnSeen
}

func isNarrowDestinationException(candidate *net.IPNet) bool {
	if candidate == nil {
		return false
	}
	parents := []string{
		"0.0.0.0/8", "10.0.0.0/8", "127.0.0.0/8", "169.254.0.0/16",
		"172.16.0.0/12", "192.0.0.0/24", "192.0.2.0/24", "192.168.0.0/16",
		"198.18.0.0/15", "198.51.100.0/24", "203.0.113.0/24", "224.0.0.0/4",
		"240.0.0.0/4", "100.64.0.0/10", "::/128", "::1/128", "fc00::/7",
		"fe80::/10", "ff00::/8", "2001:db8::/32",
	}
	candidatePrefix, candidateBits := candidate.Mask.Size()
	for _, raw := range parents {
		_, parent, _ := net.ParseCIDR(raw)
		parentPrefix, parentBits := parent.Mask.Size()
		if candidateBits == parentBits && candidatePrefix >= parentPrefix && parent.Contains(candidate.IP) {
			return true
		}
	}
	return false
}
