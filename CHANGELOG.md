# Changelog

## [Unreleased]

### Added
- Optional SQLite/PostgreSQL configuration catalog, browser YAML editor, revisioned draft/active snapshots and validated atomic workflow reload.
- Modular startup configuration via an optional `flowFiles` manifest list, with strict validation and diagnostics pointing to source files.
- Opt-in authenticated local web monitoring console with bounded, per-replica recent request history and a redacted view of compiled flow definitions.
- Example configuration and contract suite in `examples/multi-file/`.

### Compatibility and scope
- Existing single-file YAML and CLI invocation remain supported. No live reload, database migration, new Go dependencies or Ops infrastructure changes.

## [1.12.0] - 2026-11-16

### Documentation
- Added an end-to-end Getting Started tutorial for project creation, validation, contract testing, simulation, local execution and binary build.
- Added a CLI reference covering supported commands, flags, side effects and legacy invocation.
- Added an operational DSL reference for configuration, dependencies, steps, references and contract suites.
- Added a security guide covering inbound OIDC, outbound SSRF/DNS policy, optional per-dependency OAuth2, TLS/mTLS, Starlark and execution persistence.
- Reworked README as the documentation landing page with a consistent quick start.

### Compatibility and scope
- Documentation-focused release: no runtime behavior, DSL, dependencies, HTTP API, journal or PostgreSQL schema changes. The CLI version string is updated to `1.12.0`; commands and flags are unchanged.
- No Docker/image, registry, Kubernetes/EKS, AWS, CloudFormation or Helm work.
- Advanced token/credential lifecycle remains out of scope.

## [1.11.0] - 2026-11-16

### Added
- Expanded `flow init` into a project scaffolder with `rest-proxy`, `multi-service`, and `retry` templates.
- Added `--list-templates`, `--template`, `--name`, `--dir`, and explicit `--force` overwrite behavior.
- Generated projects include `flow.yaml`, `flow.test.yaml`, and a template-specific `README.md`.
- Every template is statically compiled and its contract tests are simulated against in-process mocks before files are written.
- File generation uses temporary files and refuses to overwrite symlink/non-regular targets.

### Security and compatibility
- Scaffolding validation does not contact configured downstream URLs or use configured credentials/TLS material.
- Existing `flow init` behavior remains the default `rest-proxy` template; existing CLI commands and workflow DSL are unchanged.
- No new Go dependencies. No Docker, Kubernetes, EKS, AWS or Helm work is included.

## [1.10.0] - 2026-11-15

### Added
- `flow executions list` with status/workflow filters and bounded `limit`/`offset` pagination.
- `flow executions show --id` for checkpoint and retry inspection in text or JSON.
- Optional `ExecutionQueryStore` capability implemented by `FileStore` and `PostgresStore`, preserving the existing `ExecutionStore` contract for custom implementations.
- Read-only FileStore opening and PostgreSQL SELECT-only inspection path.

### Security and compatibility
- Inspector output excludes request/response payloads, headers, cookies and credentials; only stable `FLOW_*` error codes are displayed.
- Inspection does not execute workflows, mutate checkpoints, acquire leases or run migrations.
- No DSL, HTTP API, journal format or PostgreSQL schema changes.
- No Docker, Kubernetes, EKS, AWS or Helm work is included.

## [1.9.0] - 2026-11-15

### Added
- `flow simulate` executes one named contract-suite case against in-process HTTP mocks.
- Step/workflow trace with start, completion/failure, mock dependency, method, status and duration events.
- Text and JSON trace output; `--test` is required to select exactly one fixture.
- Every configured dependency is redirected to a local `httptest` server before compilation; unmatched mocks fail locally with HTTP 501.
- Trace output omits payloads, URLs, headers and credentials; diagnostic errors are reduced to stable error codes.
- Example configuration and fixture suite under `examples/simulation/`.

### Security and limitations
- No configured downstream URL is contacted; no Execution Store or checkpoint is configured.
- OAuth2/TLS transport behavior is not simulated; this feature validates workflow logic against mock responses, not real network identity/connectivity.
- No new Go dependencies.

### Compatibility
- DSL and existing `flow test` behavior remain compatible.
- `flow dry-run` remains static and does not execute steps.
- No Docker, Kubernetes, EKS, AWS or Helm work is included.

## [1.8.0] - 2026-11-15

### Added
- `flow dry-run` static execution-plan inspection in text or JSON format.
- Optional endpoint selection through `--method` and `--path`.
- Recursive plan output for nested parallel steps, call retry limits, and dependency authentication/TLS presence.
- Explicit guarantees that static dry-run does not execute steps, send outbound requests, or persist executions.
- Sensitive dependency URLs, credential environment-variable names, and TLS file paths are excluded from the plan.

### Compatibility
- No DSL, HTTP API, execution engine, persistence, or dependency changes.
- Existing `validate`, `test`, `dev`, `build`, and `version` commands retain their behavior.
- No Docker, Kubernetes, EKS, or Helm work is included.


## v1.7.1 — Phase 10.1 patch

- Fixed stale `TestVersion` expectation: the test now compares the reported CLI version with the single `cliVersion` constant.
- Updated CLI release version and `VERSION` to 1.7.1.
- No changes to workflow DSL, runtime behavior, or JSON validation schema.

## v1.6.0 — Fase 7.5: Security Contracts & Test (candidate)

### Added
- Contratti di sicurezza documentati per inbound JWT/OIDC, outbound OAuth2, SSRF/DNS, redirect, TLS e logging.
- Validator OIDC che impone il blocco dei redirect anche quando riceve un `http.Client` personalizzato; timeout predefinito mantenuto se il client non ne specifica uno.
- Verifica DNS estratta in `validateResolvedIPs`: l'intero answer set è rifiutato se contiene un IP non consentito, indipendentemente dall'ordine delle risposte.
- Test per redirect OIDC, bearer troppo grandi, mixed DNS answers, downgrade HTTPS, errori OAuth2 senza divulgazione credenziali e redazione di attributi `slog` annidati.

### Security notes
- I test `httptest` verificano i contratti del runtime, ma non sostituiscono prove in staging con l'IdP aziendale, DNS controllato e certificati reali.
- I redirect OIDC vengono rifiutati senza seguirli; gli endpoint discovery/JWKS devono essere raggiungibili direttamente via HTTPS.
- Nessun artefatto AWS/IAM/VPC/EKS: infrastruttura e policy di rete restano gestite da Ops.

### Compatibility
- DSL e configurazione v1.5.0 invariate.
- OAuth2 outbound resta opzionale per dependency; nessuna implementazione token lifecycle.
- Nessuna modifica allo schema PostgreSQL o al formato del journal.

## v1.5.0 — Fase 7.4: Secure Logging & Error Redaction (validata)

### Added
- Package `internal/security` per identificazione dei campi sensibili e redazione di Bearer token, credenziali in testo/JSON e query URL.
- Handler `slog` JSON con redazione ricorsiva degli attributi strutturati; gli oggetti `Any` non-error vengono soppressi per evitare serializzazione accidentale di segreti annidati.
- `FlowError.Error()` non espone più la causa sottostante; `Unwrap()` continua a supportare la classificazione interna.
- Risposte HTTP di errore e messaggi dei branch parallel sottoposti a redazione.
- Journal persistenti limitati al codice errore stabile, senza testo grezzo della causa.
- Test per redazione testo/JSON, chiavi sensibili, errori e messaggi HTTP.

### Security notes
- La redazione è una difesa aggiuntiva: non inserire segreti nei payload o nei messaggi applicativi.
- I payload di successo non vengono modificati per preservare il contratto di business.
- I journal preesistenti non vengono bonificati retroattivamente; applicare retention e protezione storage.
- Nessun artefatto AWS/IAM/VPC/EKS: infrastruttura e controlli di rete restano gestiti da Ops.

### Compatibility
- DSL e configurazione v1.4.0 invariate; OAuth2 outbound resta opzionale per dependency.
- Nessuna modifica allo schema PostgreSQL o al formato del journal.

## v1.4.0 — Fase 7.2: OAuth2 outbound opzionale (validata)

### Added
- Configurazione OAuth2 Client Credentials opzionale per singola dependency.
- Nessuna autenticazione quando `dependencies.<name>.auth` è assente.
- Acquisizione token HTTPS con client authentication HTTP Basic, scope e audience opzionali.
- Cache token per dependency, rinnovo anticipato e sincronizzazione delle acquisizioni concorrenti.
- Transport separato e sicuro per token endpoint: TLS 1.2+, DNS/IP policy, CIDR private esplicite e CA privata.
- Il Bearer generato dalla policy OAuth2 prevale su un eventuale Authorization header del workflow.
- Test per chiamate anonime, token cache, scope/audience e override Authorization.

### Security notes
- Credenziali referenziate tramite variabili d'ambiente; nessun segreto nella DSL.
- OAuth2, TLS/mTLS e autorizzazione di rete sono livelli indipendenti.
- L'identity provider privato richiede `auth.allowedCIDRs` specifici; la protezione metadata non è derogabile.
- Nessun artefatto AWS/IAM/rete/EKS: secret injection e connettività restano responsabilità Ops.

### Compatibility
- `apiVersion: flowruntime/v0.1` invariata.
- Dependency senza `auth` mantengono il comportamento precedente.
- Nessuna modifica a PostgreSQL, checkpoint o execution recovery.


## v1.3.0 — Fase 7.1: Inbound JWT/OIDC (candidate)

### Added
- Middleware OIDC inbound con discovery e caricamento JWKS HTTPS all'avvio.
- Validazione JWT RS256, issuer, audience, subject, exp, nbf, iat e scope opzionali.
- Cache JWKS con refresh su scadenza e `kid` sconosciuto.
- Protezione delle route applicative, metrics e debug; health live/ready pubbliche.
- Rimozione dell'header Authorization prima che la request raggiunga il workflow.
- Configurazione tramite `FLOW_AUTH_ENABLED`, `FLOW_AUTH_ISSUER`, `FLOW_AUTH_AUDIENCE` e `FLOW_AUTH_REQUIRED_SCOPES`.

### Security notes
- Autenticazione disabilitata per default per compatibilità: abilitarla esplicitamente nel deployment.
- Questa fase non implementa ancora RBAC/ABAC per singolo endpoint, né OAuth2 outbound.
- Supportato RS256 con RSA >= 2048 bit; l'IdP resta responsabile di emissione e gestione token.
- La suite completa deve essere eseguita nell'ambiente di sviluppo prima di dichiarare la release validata.

### Compatibility
- DSL `apiVersion: flowruntime/v0.1` invariata.
- Nessuna modifica allo schema PostgreSQL o al formato dei checkpoint.
- Nessun artefatto AWS/IAM/rete/EKS: infrastruttura gestita da Ops.

## v1.2.0 — 2026-11-14

### Added
- Outbound HTTP transport dedicato per ogni dependency configurata.
- DNS resolution con verifica dell'intero answer set e connessione diretta all'IP validato per ridurre DNS rebinding.
- Destination policy per bloccare loopback, link-local, unspecified, multicast, reti private RFC1918/ULA, CGNAT e range special-use/documentazione; endpoint metadata cloud bloccati in modo non derogabile.
- `dependencies.<name>.allowedCIDRs` per eccezioni esplicite con prefissi minimi.
- Redirect same-origin only e blocco dei redirect cross-origin/downgrade HTTPS.
- TLS 1.2 minimo, CA private, serverName e mTLS tramite certFile/keyFile.
- Espansione environment variables nei percorsi TLS.
- Test per destination policy, CIDR, origin mismatch e configurazione TLS.

### Security notes
- Gli IP privati RFC1918/ULA sono bloccati per default e vanno autorizzati con CIDR specifici forniti da Ops; applicare anche NetworkPolicy/firewall.
- Il server CLI non eredita HTTP_PROXY/HTTPS_PROXY.
- Inbound JWT/OIDC, outbound OAuth2 e redaction configurabile restano fuori scope.

### Compatibility
- `apiVersion: flowruntime/v0.1` invariata.
- Nessuna modifica al journal PostgreSQL, lease o fencing token.
- Nessun artefatto AWS/IAM/rete/EKS: infrastruttura gestita da Ops.

## v1.2.1 — 2026-11-14

- Fix compatibilità `net.IP` nella normalizzazione IPv4-mapped IPv6.
- Fix conversione della coppia certificato/chiave nel test mTLS.
- Nessuna modifica funzionale intenzionale rispetto a v1.2.0.

## [1.7.0] - Phase 10.1 Developer Experience (superseded by v1.7.1 patch)

- Added `flow version` to report the CLI release version.
- Added `flow validate --format json` for deterministic, machine-readable validation summaries.
- JSON summaries include service/version, endpoint and dependency counts, and sorted route/workflow metadata.
- Validation output deliberately excludes dependency URLs, authentication configuration, credentials, and environment variable names.
- Preserved the existing text output as the default for backward compatibility.
