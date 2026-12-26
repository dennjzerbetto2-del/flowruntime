package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/contracttest"
	"github.com/flowruntime/flowruntime/internal/ir"
)

func runCommand(command string, args []string) error {
	switch command {
	case "init":
		return runInit(args)
	case "dev":
		return runDev(args)
	case "test":
		return runContractTests(args)
	case "build":
		return runBuild(args)
	case "validate":
		return runValidate(args)
	case "dry-run":
		return runDryRun(args)
	case "simulate":
		return runSimulate(args)
	case "executions":
		return runExecutions(args)
	case "version":
		if len(args) != 0 {
			return fmt.Errorf("flow version does not accept arguments")
		}
		fmt.Println("FlowRuntime", version())
		return nil
	default:
		return fmt.Errorf("unknown command %q", command)
	}
}

func runInit(args []string) error {
	return runScaffoldInit(args)
}

func runDev(args []string) error {
	flags := flag.NewFlagSet("flow dev", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	monitorAddress := flags.String("monitor-address", os.Getenv("FLOW_MONITOR_ADDRESS"), "optional loopback address for the monitoring console")
	if err := flags.Parse(args); err != nil {
		return err
	}
	return runServer([]string{"-config", *configPath, "-monitor-address", *monitorAddress})
}

func runContractTests(args []string) error {
	flags := flag.NewFlagSet("flow test", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	suitePath := flags.String("suite", "flow.test.yaml", "path to declarative contract suite")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return fmt.Errorf("load FlowRuntime config: %w", err)
	}
	suite, err := contracttest.LoadSuite(*suitePath)
	if err != nil {
		return err
	}
	results, err := contracttest.Run(cfg, suite)
	if err != nil {
		return err
	}
	failed := 0
	for _, result := range results {
		if result.Passed {
			fmt.Printf("PASS %s\n", result.Name)
		} else {
			failed++
			fmt.Printf("FAIL %s: %s\n", result.Name, result.Error)
		}
	}
	fmt.Printf("contract tests: %d passed, %d failed\n", len(results)-failed, failed)
	if failed > 0 {
		return fmt.Errorf("%d contract test(s) failed", failed)
	}
	return nil
}

func runValidate(args []string) error {
	flags := flag.NewFlagSet("flow validate", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	outputFormat := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *outputFormat != "text" && *outputFormat != "json" {
		return fmt.Errorf("unsupported output format %q (expected text or json)", *outputFormat)
	}
	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return err
	}
	program, err := compiler.Compile(cfg)
	if err != nil {
		return fmt.Errorf("workflow compilation error: %w", err)
	}
	return writeValidationSummary(os.Stdout, program, *outputFormat)
}

func runDryRun(args []string) error {
	flags := flag.NewFlagSet("flow dry-run", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	method := flags.String("method", "", "include only the endpoint with this HTTP method")
	path := flags.String("path", "", "include only the endpoint with this route path")
	outputFormat := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *outputFormat != "text" && *outputFormat != "json" {
		return fmt.Errorf("unsupported output format %q (expected text or json)", *outputFormat)
	}
	if (*method == "") != (*path == "") {
		return fmt.Errorf("--method and --path must be provided together")
	}
	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return fmt.Errorf("load FlowRuntime config: %w", err)
	}
	program, err := compiler.Compile(cfg)
	if err != nil {
		return fmt.Errorf("workflow compilation error: %w", err)
	}
	plan, err := buildDryRunPlan(program, *method, *path)
	if err != nil {
		return err
	}
	return writeDryRunPlan(os.Stdout, plan, *outputFormat)
}

func runSimulate(args []string) error {
	flags := flag.NewFlagSet("flow simulate", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file")
	suitePath := flags.String("suite", "flow.test.yaml", "path to declarative mock and request fixtures")
	testName := flags.String("test", "", "name of the single test case to simulate (required)")
	outputFormat := flags.String("format", "text", "output format: text or json")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if *outputFormat != "text" && *outputFormat != "json" {
		return fmt.Errorf("unsupported output format %q (expected text or json)", *outputFormat)
	}
	if strings.TrimSpace(*testName) == "" {
		return fmt.Errorf("--test is required; choose one test case from the contract suite")
	}
	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return fmt.Errorf("load FlowRuntime config: %w", err)
	}
	suite, err := contracttest.LoadSuite(*suitePath)
	if err != nil {
		return err
	}
	result, err := contracttest.Simulate(cfg, suite, *testName)
	if err != nil {
		return err
	}
	if err := writeSimulationResult(os.Stdout, result, *outputFormat); err != nil {
		return err
	}
	if !result.Passed {
		return fmt.Errorf("simulation %q did not satisfy its expectations", result.Name)
	}
	return nil
}

type dryRunPlan struct {
	Mode         string             `json:"mode"`
	Service      string             `json:"service"`
	Version      string             `json:"version,omitempty"`
	Endpoints    []dryRunEndpoint   `json:"endpoints"`
	Dependencies []dryRunDependency `json:"dependencies"`
	Guarantees   []string           `json:"guarantees"`
}

type dryRunEndpoint struct {
	Method   string       `json:"method"`
	Path     string       `json:"path"`
	Workflow string       `json:"workflow"`
	Timeout  string       `json:"timeout"`
	Steps    []dryRunStep `json:"steps"`
}

type dryRunStep struct {
	ID          string       `json:"id"`
	Kind        string       `json:"kind"`
	Conditional bool         `json:"conditional,omitempty"`
	Dependency  string       `json:"dependency,omitempty"`
	Method      string       `json:"method,omitempty"`
	Path        string       `json:"path,omitempty"`
	MaxAttempts int          `json:"maxAttempts,omitempty"`
	Parallel    *dryRunGroup `json:"parallel,omitempty"`
}

type dryRunGroup struct {
	MaxConcurrency int          `json:"maxConcurrency"`
	ErrorPolicy    string       `json:"errorPolicy"`
	Timeout        string       `json:"timeout,omitempty"`
	Steps          []dryRunStep `json:"steps"`
}

type dryRunDependency struct {
	Name    string `json:"name"`
	Timeout string `json:"timeout"`
	Auth    string `json:"auth"`
	TLS     bool   `json:"tls"`
}

func buildDryRunPlan(program *ir.Program, method, path string) (dryRunPlan, error) {
	if program == nil {
		return dryRunPlan{}, fmt.Errorf("dry-run requires a compiled program")
	}
	plan := dryRunPlan{
		Mode: "static", Service: program.Service, Version: program.Version,
		Endpoints:    make([]dryRunEndpoint, 0, len(program.Endpoints)),
		Dependencies: make([]dryRunDependency, 0, len(program.Dependencies)),
		Guarantees: []string{
			"no outbound HTTP requests are sent",
			"no workflow steps are executed",
			"no execution records or checkpoints are written",
			"dependency URLs, credentials and TLS file paths are not included",
		},
	}
	for _, endpoint := range program.Endpoints {
		if method != "" && (!strings.EqualFold(endpoint.Method, method) || endpoint.Path != path) {
			continue
		}
		plan.Endpoints = append(plan.Endpoints, dryRunEndpoint{
			Method: endpoint.Method, Path: endpoint.Path, Workflow: endpoint.Workflow.Name,
			Timeout: endpoint.Workflow.Timeout.String(), Steps: describeDryRunSteps(endpoint.Workflow.Steps),
		})
	}
	if method != "" && len(plan.Endpoints) == 0 {
		return dryRunPlan{}, fmt.Errorf("no endpoint matches %s %s", strings.ToUpper(method), path)
	}
	sort.Slice(plan.Endpoints, func(i, j int) bool {
		if plan.Endpoints[i].Path == plan.Endpoints[j].Path {
			return plan.Endpoints[i].Method < plan.Endpoints[j].Method
		}
		return plan.Endpoints[i].Path < plan.Endpoints[j].Path
	})
	for name, dependency := range program.Dependencies {
		auth := "none"
		if dependency.Auth != nil {
			auth = "oauth2-client-credentials"
		}
		plan.Dependencies = append(plan.Dependencies, dryRunDependency{
			Name: name, Timeout: dependency.Timeout.String(), Auth: auth, TLS: strings.EqualFold(strings.SplitN(dependency.BaseURL, ":", 2)[0], "https") || dependency.TLS != nil,
		})
	}
	sort.Slice(plan.Dependencies, func(i, j int) bool { return plan.Dependencies[i].Name < plan.Dependencies[j].Name })
	return plan, nil
}

type simulationOutput struct {
	Mode   string                        `json:"mode"`
	Result contracttest.SimulationResult `json:"result"`
	Safety []string                      `json:"safety"`
}

func writeSimulationResult(w io.Writer, result contracttest.SimulationResult, format string) error {
	output := simulationOutput{Mode: "mocked", Result: result, Safety: []string{
		"all configured dependencies are redirected to in-process mock servers",
		"no configured downstream URL is contacted",
		"no execution store is configured and no checkpoints are written",
		"trace excludes request and response values, URLs, headers and credentials",
	}}
	if format == "json" {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(output)
	}
	status := "FAIL"
	if result.Passed {
		status = "PASS"
	}
	if _, err := fmt.Fprintf(w, "simulation %s: %s (HTTP %d; expected %d)\n", status, result.Name, result.ActualStatus, result.ExpectedStatus); err != nil {
		return err
	}
	for _, event := range result.Trace {
		line := fmt.Sprintf("  #%d %s", event.Sequence, event.Type)
		if event.Step != "" {
			line += " step=" + event.Step
		}
		if event.Kind != "" {
			line += " kind=" + event.Kind
		}
		if event.Dependency != "" {
			line += " dependency=" + event.Dependency
		}
		if event.Method != "" {
			line += " method=" + event.Method
		}
		if event.Status != 0 {
			line += fmt.Sprintf(" status=%d", event.Status)
		}
		if event.DurationMS != 0 {
			line += fmt.Sprintf(" duration=%dms", event.DurationMS)
		}
		if event.Error != "" {
			line += " error=" + event.Error
		}
		if _, err := fmt.Fprintln(w, line); err != nil {
			return err
		}
	}
	if result.Error != "" {
		if _, err := fmt.Fprintln(w, "error:", result.Error); err != nil {
			return err
		}
	}
	if _, err := fmt.Fprintln(w, "safety: dependencies are mocked in-process; no real downstream calls"); err != nil {
		return err
	}
	return nil
}

func describeDryRunSteps(steps []ir.Step) []dryRunStep {
	result := make([]dryRunStep, 0, len(steps))
	for _, step := range steps {
		item := dryRunStep{ID: step.ID, Kind: string(step.Kind), Conditional: step.When != nil}
		switch step.Kind {
		case ir.StepCall:
			if step.Call != nil {
				item.Dependency = step.Call.Dependency
				item.Method = step.Call.Method
				if path, ok := step.Call.Path.(string); ok {
					item.Path = path
				}
				item.MaxAttempts = 1
				if step.Call.Retry != nil {
					item.MaxAttempts = step.Call.Retry.MaxAttempts
				}
			}
		case ir.StepParallel:
			if step.Parallel != nil {
				item.Parallel = &dryRunGroup{
					MaxConcurrency: step.Parallel.MaxConcurrency,
					ErrorPolicy:    step.Parallel.ErrorPolicy,
					Steps:          describeDryRunSteps(step.Parallel.Steps),
				}
				if step.Parallel.Timeout > 0 {
					item.Parallel.Timeout = step.Parallel.Timeout.String()
				}
			}
		}
		result = append(result, item)
	}
	return result
}

func writeDryRunPlan(w io.Writer, plan dryRunPlan, format string) error {
	if format == "json" {
		encoder := json.NewEncoder(w)
		encoder.SetIndent("", "  ")
		return encoder.Encode(plan)
	}
	if _, err := fmt.Fprintf(w, "dry-run plan: service=%s endpoints=%d dependencies=%d (static; no execution)\n", plan.Service, len(plan.Endpoints), len(plan.Dependencies)); err != nil {
		return err
	}
	for _, endpoint := range plan.Endpoints {
		if _, err := fmt.Fprintf(w, "\n%s %s -> %s (timeout %s)\n", endpoint.Method, endpoint.Path, endpoint.Workflow, endpoint.Timeout); err != nil {
			return err
		}
		if err := writeDryRunSteps(w, endpoint.Steps, "  "); err != nil {
			return err
		}
	}
	if len(plan.Dependencies) > 0 {
		if _, err := fmt.Fprintln(w, "\nDependencies:"); err != nil {
			return err
		}
		for _, dependency := range plan.Dependencies {
			if _, err := fmt.Fprintf(w, "  - %s (timeout=%s auth=%s tls=%t)\n", dependency.Name, dependency.Timeout, dependency.Auth, dependency.TLS); err != nil {
				return err
			}
		}
	}
	return nil
}

func writeDryRunSteps(w io.Writer, steps []dryRunStep, indent string) error {
	for _, step := range steps {
		detail := ""
		if step.Kind == string(ir.StepCall) {
			detail = fmt.Sprintf(" -> %s %s (%s)", step.Method, step.Path, step.Dependency)
		}
		if step.Conditional {
			detail += " [conditional]"
		}
		if _, err := fmt.Fprintf(w, "%s- %s: %s%s\n", indent, step.ID, step.Kind, detail); err != nil {
			return err
		}
		if step.Parallel != nil {
			if _, err := fmt.Fprintf(w, "%s  parallel: concurrency=%d errorPolicy=%s\n", indent, step.Parallel.MaxConcurrency, step.Parallel.ErrorPolicy); err != nil {
				return err
			}
			if err := writeDryRunSteps(w, step.Parallel.Steps, indent+"    "); err != nil {
				return err
			}
		}
	}
	return nil
}

func runBuild(args []string) error {
	flags := flag.NewFlagSet("flow build", flag.ContinueOnError)
	configPath := flags.String("config", "flow.yaml", "path to FlowRuntime YAML file to validate")
	output := flags.String("out", "flow", "output executable path")
	if err := flags.Parse(args); err != nil {
		return err
	}
	cfg, err := config.LoadFile(*configPath)
	if err != nil {
		return fmt.Errorf("load FlowRuntime config: %w", err)
	}
	if _, err := compiler.Compile(cfg); err != nil {
		return fmt.Errorf("compile FlowRuntime config: %w", err)
	}
	if dir := filepath.Dir(*output); dir != "." && dir != "" {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return fmt.Errorf("create build output directory: %w", err)
		}
	}
	cmd := exec.Command("go", "build", "-trimpath", "-ldflags=-s -w", "-o", *output, "./cmd/flowruntime")
	cmd.Stdout = os.Stdout
	cmd.Stderr = os.Stderr
	if err := cmd.Run(); err != nil {
		return fmt.Errorf("build FlowRuntime executable: %w", err)
	}
	fmt.Printf("built %s (configuration validated; supply flow.yaml at runtime)\n", *output)
	return nil
}

const starterFlowYAML = `apiVersion: flowruntime/v0.1
service:
  name: hello-flow
  version: 1.0.0
server:
  address: ":8080"
dependencies: {}
endpoints:
  - method: POST
    path: /hello
    response:
      status: 200
      body:
        message: "hello from FlowRuntime"
`

const starterContractYAML = `apiVersion: flowruntime.test/v1
mocks: {}
tests:
  - name: hello returns greeting
    request:
      method: POST
      path: /hello
    expect:
      status: 200
      bodyEquals:
        message: "hello from FlowRuntime"
`

const cliVersion = "1.12.0"

func version() string { return cliVersion }

type validationSummary struct {
	Valid        bool              `json:"valid"`
	Service      string            `json:"service"`
	Version      string            `json:"version,omitempty"`
	Endpoints    int               `json:"endpoints"`
	Dependencies int               `json:"dependencies"`
	Routes       []validationRoute `json:"routes"`
}

type validationRoute struct {
	Method   string `json:"method"`
	Path     string `json:"path"`
	Workflow string `json:"workflow"`
	Steps    int    `json:"steps"`
}

func writeValidationSummary(w io.Writer, p *ir.Program, format string) error {
	if p == nil {
		return fmt.Errorf("validation summary requires a compiled program")
	}
	summary := validationSummary{Valid: true, Service: p.Service, Version: p.Version, Endpoints: len(p.Endpoints), Dependencies: len(p.Dependencies), Routes: make([]validationRoute, 0, len(p.Endpoints))}
	for _, endpoint := range p.Endpoints {
		summary.Routes = append(summary.Routes, validationRoute{Method: endpoint.Method, Path: endpoint.Path, Workflow: endpoint.Workflow.Name, Steps: len(endpoint.Workflow.Steps)})
	}
	// Sort routes to keep machine-readable output deterministic.
	sort.Slice(summary.Routes, func(i, j int) bool {
		if summary.Routes[i].Path == summary.Routes[j].Path {
			return summary.Routes[i].Method < summary.Routes[j].Method
		}
		return summary.Routes[i].Path < summary.Routes[j].Path
	})
	if format == "json" {
		return json.NewEncoder(w).Encode(summary)
	}
	_, err := fmt.Fprintf(w, "configuration valid: service=%s endpoints=%d dependencies=%d\n", p.Service, len(p.Endpoints), len(p.Dependencies))
	return err
}
