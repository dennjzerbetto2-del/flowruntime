# FlowRuntime Execution Engine — design and implementation v0.2

Status: **implemented core refactor**. This document distinguishes the implemented execution contract from extension points reserved for later releases.

> Historical baseline document. CEL conditions and Parallel Executor were implemented in v0.3; see [Execution Engine v0.3](EXECUTION-ENGINE-v0.3.md).

## 1. Goal

The execution engine must not depend on YAML structs, YAML tags, parser libraries, or the DSL compiler. A workflow is compiled once at startup into a DSL-neutral intermediate representation (IR). The HTTP server dispatches requests to the corresponding IR workflow; the engine executes that workflow using registered step executors.

```text
flow.yaml -> config.Load/Validate -> compiler.Compile -> ir.Program
                                                    |
HTTP request -> router -----------------------------+
                    -> engine.Execute(ir.Workflow)
                         -> StepExecutor registry
                         -> response
```

The compiler is the only package that knows both `config` and `ir`. `engine`, `httpserver`, and step executors consume IR only.

## 2. IR contract

Package: `internal/ir`.

- `Program`: service metadata, listen address, dependencies, endpoints.
- `Endpoint`: HTTP method, path template, compiled workflow.
- `Workflow`: name, total timeout, ordered steps, final response.
- `Step`: stable ID, kind, and exactly one typed action payload.
- `Dependency`: normalized base URL and parsed timeout.

IR deliberately has no YAML struct tags and imports no config, YAML, HTTP-server, or parser package. The compiler resolves duration strings and endpoint defaults before constructing IR. A terminal DSL `return` is normalized into `Workflow.Response`; it is not an executable step. `endpoint.response` and a terminal `return` are mutually exclusive.

The IR reserves `parallel` and `script` payload types, but the v0.2 compiler rejects these actions until their execution semantics and security limits are implemented.

## 3. Executor contract

```go
type StepExecutor interface {
    Kind() ir.StepKind
    Execute(context.Context, *ExecutionContext, ir.Step) (expr.StepResult, error)
}
```

`Engine.Register` registers one executor per kind. Duplicate kinds are rejected. Registration happens during startup; executors must be concurrency-safe because a single instance is reused across simultaneous requests.

Built-in executors in this release:

- `call`: performs one outbound HTTP request through the `HTTPDoer` interface.
- `transform`: resolves the existing v0.1 reference syntax and builds a JSON-compatible value.

Custom executors can be registered without changing the engine. An alternate frontend can construct an IR step with an opaque `Payload`; the YAML frontend does not expose custom step declarations in this release. The registry is an in-process extension seam, not a public SDK or dynamic plugin loader yet.

## 4. Execution semantics

1. `Engine.Execute` creates a request-scoped context with the workflow deadline (default 30 seconds).
2. It creates a fresh `ExecutionContext` and empty step-result map for this request.
3. Steps execute in declaration order.
4. Before each step, cancellation/deadline is checked.
5. The engine resolves the executor by `Step.Kind` and invokes it.
6. A successful result is stored under `Steps[step.ID]`.
7. The first error stops the workflow; subsequent steps do not execute.
8. After all steps, the final response body is resolved against the request and completed step results.
9. The workflow context is cancelled on return.

The compiled workflow and executor registry are shared read-only across requests. Request, deadline, request ID, and step results are request-local. Step results are not shared between requests.

## 5. Timeout and cancellation

- Workflow timeout: parsed by the compiler, default 30 seconds.
- Dependency timeout: parsed by the compiler, default 5 seconds.
- The dependency timeout is nested under the workflow context, so the effective deadline is the earlier of the two.
- Cancellation propagates through Go `context.Context` into the outbound HTTP request.
- No retry is performed in this release. This avoids unsafe automatic repetition of non-idempotent requests.

## 6. Error contract

The engine returns `*engine.FlowError` for expected execution failures. Fields include stable code, safe message, step ID, dependency name, upstream HTTP status when relevant, and wrapped cause for internal diagnostics.

Current codes include:

- `FLOW_CONFIG_ERROR`
- `FLOW_EXPRESSION_ERROR`
- `FLOW_INVALID_UPSTREAM_PATH`
- `FLOW_UPSTREAM_ERROR`
- `FLOW_UPSTREAM_TIMEOUT`
- `FLOW_UPSTREAM_HTTP_ERROR`
- `FLOW_EXECUTION_TIMEOUT`
- `FLOW_STEP_EXECUTION_ERROR`
- `FLOW_UNSUPPORTED_STEP`

The HTTP adapter maps upstream failures to 502 and execution/upstream deadlines to 504. Internal causes are not returned to clients.

## 7. Compiler and lifecycle

`compiler.Compile` validates the config and creates the IR once during process startup. `-validate` performs both validation and compilation, so unsupported step kinds fail before the server starts. The runtime does not parse YAML on the request path.

The compiler is intentionally a separate package. Alternative frontends (for example, a future JSON API, generated workflow, or another DSL) can construct the same IR without changing the engine.

## 8. Implemented vs. deferred

| Capability | v0.2 status |
|---|---|
| DSL-neutral IR | Implemented |
| Compile config to IR at startup | Implemented |
| Executor registry | Implemented |
| Call executor | Implemented |
| Transform executor | Implemented |
| Request-scoped state | Implemented |
| Workflow/dependency timeout | Implemented |
| HTTP route dispatch using IR | Implemented |
| Custom executor registration API | Implemented |
| CEL conditions (`when`) | Deferred; rejected by v0.1 validator |
| Parallel executor | Deferred; IR shape reserved |
| Starlark executor | Deferred; IR shape reserved |
| Retry/idempotency policy | Deferred |
| Circuit breaker | Deferred |
| OAuth2/JWT/mTLS policies | Deferred |
| Durable workflow state | Out of scope |
| Dynamic hot reload | Deferred |

## 9. Testing strategy

- Compiler tests prove DSL config is converted into IR and terminal return is normalized.
- Engine tests execute a workflow built directly from IR, proving the engine does not need config structs.
- A custom test executor proves the registry can execute an IR step unknown to the YAML frontend.
- HTTP server tests dispatch through `ir.Program` and validate request ID and path parameters.
- Upstream calls use `httptest.Server`; no external service is required.
