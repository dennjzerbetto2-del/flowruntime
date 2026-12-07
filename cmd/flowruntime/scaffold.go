package main

import (
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"github.com/flowruntime/flowruntime/internal/compiler"
	"github.com/flowruntime/flowruntime/internal/config"
	"github.com/flowruntime/flowruntime/internal/contracttest"
)

type projectTemplate struct {
	name        string
	description string
	files       map[string]string
}

func runScaffoldInit(args []string) error {
	flags := flag.NewFlagSet("flow init", flag.ContinueOnError)
	dir := flags.String("dir", ".", "directory where the project is created")
	name := flags.String("name", "", "service name (defaults to <template>-service)")
	templateName := flags.String("template", "rest-proxy", "project template: rest-proxy, multi-service, retry")
	listTemplates := flags.Bool("list-templates", false, "list available templates and exit")
	force := flags.Bool("force", false, "overwrite generated files that already exist")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected positional arguments: %s", strings.Join(flags.Args(), " "))
	}
	if *listTemplates {
		if *templateName != "rest-proxy" || *name != "" || *dir != "." || *force {
			return fmt.Errorf("--list-templates cannot be combined with project options")
		}
		return writeTemplateList(os.Stdout)
	}
	template, ok := projectTemplates()[*templateName]
	if !ok {
		return fmt.Errorf("unknown template %q (use --list-templates to see available templates)", *templateName)
	}
	serviceName := strings.TrimSpace(*name)
	if serviceName == "" {
		serviceName = *templateName + "-service"
	}
	if err := validateProjectName(serviceName); err != nil {
		return err
	}
	files := renderTemplateFiles(template, serviceName)
	if err := validateGeneratedProject(files); err != nil {
		return fmt.Errorf("template %q is invalid: %w", template.name, err)
	}
	if err := writeGeneratedProject(*dir, files, *force); err != nil {
		return err
	}
	fmt.Printf("initialized FlowRuntime project %q from template %q in %s\n", serviceName, template.name, *dir)
	fmt.Println("next steps:")
	fmt.Printf("  flow validate --config %s\n", filepath.Join(*dir, "flow.yaml"))
	fmt.Printf("  flow test --config %s --suite %s\n", filepath.Join(*dir, "flow.yaml"), filepath.Join(*dir, "flow.test.yaml"))
	fmt.Printf("  flow dev --config %s\n", filepath.Join(*dir, "flow.yaml"))
	return nil
}

func writeTemplateList(w interface{ Write([]byte) (int, error) }) error {
	templates := projectTemplates()
	names := make([]string, 0, len(templates))
	for name := range templates {
		names = append(names, name)
	}
	sort.Strings(names)
	for _, name := range names {
		t := templates[name]
		if _, err := fmt.Fprintf(w, "%-14s %s\n", name, t.description); err != nil {
			return err
		}
	}
	return nil
}

func validateProjectName(name string) error {
	if name == "" || len(name) > 63 {
		return fmt.Errorf("--name must contain between 1 and 63 characters")
	}
	for i, r := range name {
		valid := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' || r == '_'
		if !valid || i == 0 && !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z') {
			return fmt.Errorf("invalid project name %q: use letters, digits, '-' or '_' and start with a letter", name)
		}
	}
	return nil
}

func renderTemplateFiles(template projectTemplate, serviceName string) map[string]string {
	files := make(map[string]string, len(template.files))
	for path, content := range template.files {
		files[path] = strings.ReplaceAll(content, "{{SERVICE_NAME}}", serviceName)
	}
	return files
}

func validateGeneratedProject(files map[string]string) error {
	root, err := os.MkdirTemp("", "flowruntime-scaffold-check-")
	if err != nil {
		return fmt.Errorf("create validation workspace: %w", err)
	}
	defer os.RemoveAll(root)
	for name, content := range files {
		path := filepath.Join(root, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return err
		}
		if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
			return err
		}
	}
	cfg, err := config.LoadFile(filepath.Join(root, "flow.yaml"))
	if err != nil {
		return fmt.Errorf("load generated flow.yaml: %w", err)
	}
	if _, err := compiler.Compile(cfg); err != nil {
		return fmt.Errorf("compile generated flow.yaml: %w", err)
	}
	suite, err := contracttest.LoadSuite(filepath.Join(root, "flow.test.yaml"))
	if err != nil {
		return fmt.Errorf("load generated contract suite: %w", err)
	}
	if len(suite.Tests) == 0 {
		return fmt.Errorf("generated contract suite must contain at least one test")
	}
	for _, test := range suite.Tests {
		result, err := contracttest.Simulate(cfg, suite, test.Name)
		if err != nil {
			return fmt.Errorf("simulate generated test %q: %w", test.Name, err)
		}
		if !result.Passed {
			return fmt.Errorf("generated test %q failed: %s", test.Name, result.Error)
		}
	}
	return nil
}

func writeGeneratedProject(dir string, files map[string]string, force bool) error {
	if strings.TrimSpace(dir) == "" {
		return fmt.Errorf("project directory cannot be empty")
	}
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create project directory: %w", err)
	}
	paths := make([]string, 0, len(files))
	for name := range files {
		clean := filepath.Clean(name)
		if clean != name || filepath.IsAbs(name) || clean == "." || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
			return fmt.Errorf("invalid generated file path %q", name)
		}
		paths = append(paths, clean)
	}
	sort.Strings(paths)
	for _, name := range paths {
		path := filepath.Join(dir, name)
		info, err := os.Lstat(path)
		if err == nil {
			if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
				return fmt.Errorf("refusing to overwrite non-regular file %s", path)
			}
			if !force {
				return fmt.Errorf("%s already exists (use --force to overwrite generated files)", path)
			}
		} else if !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("check %s: %w", path, err)
		}
	}
	for _, name := range paths {
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
			return fmt.Errorf("create directory for %s: %w", path, err)
		}
		tmp, err := os.CreateTemp(filepath.Dir(path), ".flowruntime-init-*")
		if err != nil {
			return fmt.Errorf("create temporary file for %s: %w", path, err)
		}
		if _, err = tmp.WriteString(files[name]); err == nil {
			err = tmp.Sync()
		}
		if closeErr := tmp.Close(); err == nil {
			err = closeErr
		}
		if err != nil {
			os.Remove(tmp.Name())
			return fmt.Errorf("write %s: %w", path, err)
		}
		if err := os.Chmod(tmp.Name(), 0o644); err != nil {
			os.Remove(tmp.Name())
			return fmt.Errorf("set permissions on %s: %w", path, err)
		}
		if err := os.Rename(tmp.Name(), path); err != nil {
			os.Remove(tmp.Name())
			return fmt.Errorf("install %s: %w", path, err)
		}
	}
	return nil
}

func projectTemplates() map[string]projectTemplate {
	return map[string]projectTemplate{
		"rest-proxy": {
			name: "rest-proxy", description: "single REST endpoint forwarding to one downstream service",
			files: map[string]string{
				"flow.yaml": `apiVersion: flowruntime/v0.1
service:
  name: {{SERVICE_NAME}}
  version: 1.0.0
server:
  address: ":8080"
dependencies:
  catalog:
    baseURL: https://catalog.example.invalid
    timeout: 5s
endpoints:
  - method: GET
    path: /products/{id}
    timeout: 10s
    steps:
      - id: fetch-product
        call:
          dependency: catalog
          method: GET
          path: "/products/${request.path.id}"
    response:
      status: 200
      body: "${steps.fetch-product.body}"
`,
				"flow.test.yaml": `apiVersion: flowruntime.test/v1
mocks:
  catalog:
    - method: GET
      path: /products/42
      response:
        status: 200
        body:
          id: "42"
          name: Example product
tests:
  - name: get-product
    request:
      method: GET
      path: /products/42
    expect:
      status: 200
      bodyEquals:
        id: "42"
        name: Example product
`,
				"README.md": `# {{SERVICE_NAME}}

Progetto FlowRuntime generato dal template **rest-proxy**.

## Avvio rapido

1. Sostituisci ` + "`https://catalog.example.invalid`" + ` con l'URL del servizio catalog reale.
2. Valida la configurazione: ` + "`flow validate --config flow.yaml`" + `.
3. Esegui i contract test: ` + "`flow test --config flow.yaml --suite flow.test.yaml`" + `.
4. Avvia il runtime: ` + "`flow dev --config flow.yaml`" + `.

Endpoint generato: ` + "`GET /products/{id}`" + `.

Il contract test usa mock locali e non contatta il servizio downstream configurato.
`,
			},
		},
		"multi-service": {
			name: "multi-service", description: "parallel fan-out to multiple downstream services",
			files: map[string]string{
				"flow.yaml": `apiVersion: flowruntime/v0.1
service:
  name: {{SERVICE_NAME}}
  version: 1.0.0
server:
  address: ":8080"
runtime:
  maxConcurrentCalls: 64
  maxConcurrentBranches: 16
dependencies:
  customer:
    baseURL: https://customer.example.invalid
    timeout: 5s
  inventory:
    baseURL: https://inventory.example.invalid
    timeout: 5s
endpoints:
  - method: POST
    path: /aggregate
    timeout: 15s
    steps:
      - id: lookups
        parallel:
          maxConcurrency: 2
          errorPolicy: fail-fast
          steps:
            - id: customer
              call:
                dependency: customer
                method: GET
                path: "/customers/${request.body.customerId}"
            - id: inventory
              call:
                dependency: inventory
                method: GET
                path: "/products/${request.body.productId}"
      - id: response
        return:
          status: 200
          body:
            customer: "${steps.lookups.body.customer.body}"
            inventory: "${steps.lookups.body.inventory.body}"
`,
				"flow.test.yaml": `apiVersion: flowruntime.test/v1
mocks:
  customer:
    - method: GET
      path: /customers/42
      response:
        status: 200
        body:
          id: "42"
          name: Ada
  inventory:
    - method: GET
      path: /products/sku-1
      response:
        status: 200
        body:
          productId: sku-1
          available: true
tests:
  - name: aggregate-customer-and-inventory
    request:
      method: POST
      path: /aggregate
      body:
        customerId: "42"
        productId: sku-1
    expect:
      status: 200
      bodyEquals:
        customer:
          id: "42"
          name: Ada
        inventory:
          productId: sku-1
          available: true
`,
				"README.md": `# {{SERVICE_NAME}}

Progetto FlowRuntime generato dal template **multi-service**.

## Flusso

` + "`POST /aggregate`" + ` esegue in parallelo due chiamate indipendenti: customer e inventory. La risposta combina i due risultati.

## Avvio rapido

1. Sostituisci i due URL ` + "`*.example.invalid`" + ` con gli endpoint reali.
2. Esegui ` + "`flow validate --config flow.yaml`" + `.
3. Esegui ` + "`flow test --config flow.yaml --suite flow.test.yaml`" + `.
4. Avvia con ` + "`flow dev --config flow.yaml`" + `.

I contract test utilizzano mock in-process e non contattano i servizi reali.
`,
			},
		},
		"retry": {
			name: "retry", description: "downstream command with bounded retry and idempotency key",
			files: map[string]string{
				"flow.yaml": `apiVersion: flowruntime/v0.1
service:
  name: {{SERVICE_NAME}}
  version: 1.0.0
server:
  address: ":8080"
dependencies:
  payment:
    baseURL: https://payment.example.invalid
    timeout: 8s
endpoints:
  - method: POST
    path: /payments
    timeout: 20s
    steps:
      - id: submit-payment
        call:
          dependency: payment
          method: POST
          path: /payments
          idempotencyKey: "${request.header.Idempotency-Key}"
          body: "${request.body}"
          retry:
            maxAttempts: 3
            initialBackoff: 100ms
            maxBackoff: 1s
            jitter: 0.2
            retryOn: [502, 503, 504]
            retryOnErrors: true
    response:
      status: 200
      body: "${steps.submit-payment.body}"
`,
				"flow.test.yaml": `apiVersion: flowruntime.test/v1
mocks:
  payment:
    - method: POST
      path: /payments
      response:
        status: 200
        body:
          paymentId: pay-123
          status: accepted
tests:
  - name: submits-payment
    request:
      method: POST
      path: /payments
      headers:
        Idempotency-Key: scaffold-test-001
      body:
        orderId: order-42
        amount: 1250
    expect:
      status: 200
      bodyEquals:
        paymentId: pay-123
        status: accepted
`,
				"README.md": `# {{SERVICE_NAME}}

Progetto FlowRuntime generato dal template **retry**.

## Sicurezza e retry

- La chiamata POST usa una idempotency key proveniente dall'header inbound ` + "`Idempotency-Key`" + `.
- I retry sono limitati a tre tentativi e agli status 502, 503 e 504, oltre agli errori di trasporto.
- Il servizio downstream deve supportare la deduplicazione tramite idempotency key: il runtime non può garantire exactly-once sugli effetti esterni.

## Avvio rapido

1. Configura l'URL reale di payment in ` + "`flow.yaml`" + `.
2. Invia sempre ` + "`Idempotency-Key`" + ` nelle richieste a ` + "`POST /payments`" + `.
3. Esegui ` + "`flow validate --config flow.yaml`" + ` e ` + "`flow test --config flow.yaml --suite flow.test.yaml`" + `.
4. Avvia con ` + "`flow dev --config flow.yaml`" + `.

I contract test usano un mock locale e non inviano pagamenti reali.
`,
			},
		},
	}
}
