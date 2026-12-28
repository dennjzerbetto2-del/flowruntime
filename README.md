# FlowRuntime — REST orchestration runtime

**FlowRuntime:** v1.12.0 · **DSL:** `flowruntime/v0.1`

FlowRuntime è un runtime Go per servizi REST descritti con una DSL YAML. Compila la configurazione in una rappresentazione intermedia e orchestra chiamate HTTP, trasformazioni JSON, condizioni CEL, script Starlark sandboxed, retry e gruppi paralleli bounded.

La piattaforma include validazione statica, contract test con mock locali, simulazione con trace sanitizzata, dry-run statico, execution inspector e persistenza/recovery opzionale. La sicurezza outbound applica controlli DNS/IP e SSRF; OAuth2 Client Credentials è opzionale per singola dependency, mentre TLS/mTLS è configurabile separatamente. L'autenticazione inbound JWT/OIDC è opzionale.

## Quick start

Requisiti: Go 1.26+ e accesso al Go module proxy per il primo download delle dipendenze, se non già in cache.

```bash
# Dalla root del repository

go run ./cmd/flowruntime version
go run ./cmd/flowruntime init --list-templates

go run ./cmd/flowruntime init \
  --template rest-proxy \
  --name catalog-api \
  --dir ./catalog-api

# Validazione e test con mock locali
go run ./cmd/flowruntime validate --config ./catalog-api/flow.yaml
go run ./cmd/flowruntime test \
  --config ./catalog-api/flow.yaml \
  --suite ./catalog-api/flow.test.yaml

# Ispezione del piano statico
go run ./cmd/flowruntime dry-run --config ./catalog-api/flow.yaml
```

I template `rest-proxy`, `multi-service` e `retry` generano `flow.yaml`, `flow.test.yaml` e `README.md`. Prima di usare il servizio con sistemi reali, sostituire i domini `example.invalid`, configurare le variabili d'ambiente e verificare le policy di rete e sicurezza.

Per eseguire un singolo scenario con trace:

```bash
go run ./cmd/flowruntime simulate \
  --config ./catalog-api/flow.yaml \
  --suite ./catalog-api/flow.test.yaml \
  --test get-product
```

Per avviare il server locale dopo aver configurato gli URL downstream:

```bash
go run ./cmd/flowruntime dev --config ./catalog-api/flow.yaml
```

## Flow modulari e monitoraggio

Per organizzare i flow in più file YAML, crea un manifest con le impostazioni
comuni e i riferimenti alle definizioni degli endpoint:

```yaml
apiVersion: flowruntime/v0.1
service:
  name: multi-flow-demo
  version: 1.0.0
flowFiles:
  - flows/products.yaml
  - flows/status.yaml
```

I file referenziati contengono `endpoints:` con la DSL esistente. Tutti i flow
vengono validati e compilati all'avvio come un unico servizio. È possibile
mantenere anche endpoint inline e usare gli stessi comandi CLI.

```bash
go run ./cmd/flowruntime validate --config examples/multi-file/flow.yaml
go run ./cmd/flowruntime test --config examples/multi-file/flow.yaml --suite examples/multi-file/flow.test.yaml

# Dopo aver impostato FLOW_MONITOR_PASSWORD nell'ambiente:
go run ./cmd/flowruntime dev --config examples/multi-file/flow.yaml --monitor-address 127.0.0.1:8081
```

La console è accessibile su `http://127.0.0.1:8081/` con l'utente
`monitor`: mostra richieste e workflow, senza payload o URL downstream.
È disabilitata di default. Configura `FLOW_CONFIG_STORE_SQLITE` oppure
`FLOW_CONFIG_STORE_DSN` per abilitare l'editor YAML, salvare bozze e attivare
flow validi senza interrompere le richieste in corso. Consulta la
[guida al monitoraggio e all'editor](docs/MONITORING-CONSOLE.md).

## Documentazione

- [Getting started](docs/GETTING-STARTED.md) — tutorial completo dal progetto generato al server locale.
- [CLI reference](docs/CLI-REFERENCE.md) — comandi, opzioni e comportamento.
- [DSL reference](docs/DSL-REFERENCE.md) — configurazione YAML, step, riferimenti e contract test.
- [Security guide](docs/SECURITY-GUIDE.md) — inbound/outbound, OAuth2 opzionale, TLS/mTLS, SSRF e Starlark.
- [Specifiche DSL storiche e semantica](docs/DSL-v0.1.md).
- [Execution engine](docs/EXECUTION-ENGINE-v0.5.md) — timeout, retry, parallelismo e osservabilità.
- [Template & scaffolding](docs/PHASE-10.5-TEMPLATES-SCAFFOLDING.md).
- [Fase 10.6 — Developer Documentation](docs/PHASE-10.6-DEVELOPER-DOCUMENTATION.md).
- [Stato test](TEST-STATUS-v1.12.0.md).

## Verifiche del repository

```bash
go mod tidy
gofmt -w ./cmd ./internal
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

## Decisioni architetturali essenziali

- Go 1.26+ e `net/http`; YAML strict; CEL-Go per condizioni; Starlark per trasformazioni controllate.
- Parallelismo bounded con budget condiviso per workflow.
- Persistenza opzionale: FileStore per singolo processo, PostgresStore per coordinamento distribuito.
- Senza `auth` la singola dependency outbound non usa OAuth2; TLS/mTLS e policy di rete restano indipendenti.
- Retry e recovery non garantiscono exactly-once per effetti esterni: il downstream deve supportare idempotenza o riconciliazione.

## Confini di deployment

Questa repository fornisce runtime, CLI, contratti e documentazione applicativa. Dockerfile/immagini e registry, IAM, VPC/rete, endpoints, CloudFormation, provisioning/configurazione EKS e Helm sono gestiti dal team Ops e non fanno parte di questa fase.
