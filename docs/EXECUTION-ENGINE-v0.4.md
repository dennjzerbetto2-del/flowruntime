# FlowRuntime Execution Engine v0.4 — Resilience

## Obiettivo

La v0.4 aggiunge resilienza alle chiamate HTTP senza legare il motore alla DSL. Il compiler converte i campi YAML in policy IR; il `callExecutor` applica retry, idempotency, circuit breaker e budget di concorrenza. Gli executor custom registrati continuano a ricevere `context.Context`, `ExecutionContext` e `ir.Step` senza dipendere da queste policy.

## Pipeline call

```text
IR StepCall
  -> resolve path/query/headers/body/idempotency key
  -> create dependency deadline (whole logical call)
  -> acquire global per-replica call slot
  -> circuit breaker admission
  -> HTTP attempt
       -> success: close/reset breaker outcome
       -> retryable status/transport error: release slot, context-aware backoff, next attempt
       -> final error: record one breaker outcome
  -> release slot and return StepResult / FlowError
```

Il budget globale viene acquisito per ogni tentativo, non durante il backoff. La deadline dependency copre attesa del budget, richieste e backoff; la deadline workflow resta quella più esterna e ha precedenza.

## IR

Le nuove strutture IR sono indipendenti da YAML:

- `Program.Runtime.MaxConcurrentCalls`
- `Dependency.CircuitBreaker *CircuitBreakerPolicy`
- `Call.Retry *RetryPolicy`
- `Call.IdempotencyKey any` (valore/placeholder già rappresentato nel mapping IR)

`RetryPolicy` contiene tentativi, durate, jitter, status ammessi e flag per gli errori di trasporto. `CircuitBreakerPolicy` è associata alla dependency, così le call condividono il medesimo stato.

## Retry

- Disabilitato per default; policy esplicita per call.
- `maxAttempts` include il primo tentativo; range 1–5, default 3 se il blocco `retry` esiste.
- Backoff esponenziale x2, cap configurabile, jitter relativo simmetrico.
- Retry HTTP solo per status elencati in `retryOn`.
- `retryOnErrors` riguarda solo `httpclient.TransportError`, non errori di serializzazione/decodifica.
- Non vengono avviati nuovi tentativi dopo cancellazione o scadenza del budget.
- `FlowError.Attempts` contiene il numero di tentativi eseguiti.

### Idempotency

I metodi `GET`, `HEAD`, `OPTIONS`, `PUT`, `DELETE` sono considerati idempotenti. Per gli altri metodi, retry oltre il primo tentativo richiede una chiave esplicita. La chiave viene risolta una volta e inviata come `Idempotency-Key` invariato su tutti i tentativi. Il runtime non persiste chiavi né risposte: la deduplicazione è responsabilità del downstream.

## Circuit breaker

Stato per dependency e per replica; nessuna dipendenza esterna. Stati `CLOSED`, `OPEN`, `HALF_OPEN`.

- In `CLOSED`, vengono contati errori di trasporto, timeout dependency e 5xx finali.
- I 4xx sono neutrali.
- I retry intermedi non contano separatamente; viene registrato un solo esito per call logica.
- In `OPEN`, le richieste vengono rifiutate fino al cooldown.
- Alla scadenza si passa a `HALF_OPEN`; al massimo `halfOpenMaxCalls` probe sono ammessi contemporaneamente.
- Un successo chiude il breaker; un fallimento lo riapre.
- Il rifiuto produce `FLOW_CIRCUIT_OPEN`, HTTP 503.

## Global concurrency budget

`runtime.maxConcurrentCalls` configura un semaforo per istanza, default 256, range 1–4096. È condiviso da tutte le richieste, le dependency e i gruppi parallel. L'acquisizione rispetta il context e non lascia goroutine di attesa dopo cancellazione.

## Errori

| Codice | Significato | HTTP |
|---|---|---:|
| `FLOW_CIRCUIT_OPEN` | Breaker aperto o probe half-open saturi | 503 |
| `FLOW_CONCURRENCY_TIMEOUT` | Deadline dependency scaduta in attesa di uno slot globale | 503 |
| `FLOW_UPSTREAM_TIMEOUT` | Timeout dependency durante richiesta/backoff | 504 |
| `FLOW_UPSTREAM_ERROR` | Errore trasporto upstream finale | 502 |
| `FLOW_UPSTREAM_HTTP_ERROR` | Status upstream non 2xx non ritentato o tentativi esauriti | 502 |
| `FLOW_IDEMPOTENCY_KEY_INVALID` | Chiave non risolta o non valida | 400 |

Gli errori pubblici non espongono il valore della chiave, gli header, i body downstream o gli URL completi.

## Limiti della v0.4

- Circuit breaker locale alla replica; nessuno storage distribuito.
- Nessuna deduplicazione server-side; la chiave è solo propagata.
- Nessuna policy di retry per executor custom: la policy è applicata al `callExecutor` HTTP.
- Nessuna adaptive concurrency o fairness per tenant/dependency.
- Nessun metric exporter/tracing; stato e conteggi saranno esposti in una milestone di osservabilità.
- Il runtime continua a essere sincrono e non durevole: non esegue resume dopo restart.

## Verifiche

Vedere `docs/TEST-STATUS.md`. Prima del rilascio v0.4 eseguire con le dipendenze reali:

```bash
gofmt -w ./cmd ./internal
go test ./...
go test -race ./internal/engine ./internal/compiler ./internal/celx
go vet ./...
go build ./...
```

## Roadmap successiva

### Fase 5 — Sicurezza e osservabilità

- Outbound OAuth2 client credentials, token cache e mTLS.
- Hardening SSRF: allowlist host/DNS, blocco metadata/link-local, redirect policy e validazione post-DNS.
- Header forwarding allowlist e redaction dei dati sensibili.
- Log JSON strutturati con request ID, endpoint, step, dependency e outcome.
- OpenTelemetry tracing e metriche Prometheus per retry, breaker, timeout e saturazione del budget.

### Fase 6 — Developer Experience

- CLI `flow init`, `flow dev`, `flow test`, `flow build`.
- Mock/contract test dichiarativi e validazione statica dei riferimenti IR.
- Diagnostica config/CEL con posizione sorgente.

### Fase 7 — Estensioni runtime

- Starlark sandboxed, solo con limiti di CPU/memoria.
- Nested parallel e budget gerarchici.
- Durable execution/async workflow solo se richiesti dai casi d'uso, con persistenza e semantica di recovery esplicite.
