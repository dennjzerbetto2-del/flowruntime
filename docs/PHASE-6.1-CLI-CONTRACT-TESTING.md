# Fase 6.1 — CLI e contract testing

Questa prima tranche della Fase 6 aggiunge strumenti di sviluppo senza cambiare la semantica della DSL v0.1 o l'IR v0.5.

## CLI

Il binario può essere chiamato `flow` (nome consigliato) oppure `flowruntime`:

```bash
flow init [--dir DIR] [--force]
flow dev [--config flow.yaml]
flow test [--config flow.yaml] [--suite flow.test.yaml]
flow build [--config flow.yaml] [--out flow]
```

Da repository è possibile usare `go run ./cmd/flowruntime <command>`.

- `init`: genera `flow.yaml` e `flow.test.yaml` senza sovrascrivere file esistenti, a meno di `--force`.
- `dev`: avvia il server usando la configurazione indicata. In questa tranche non è previsto hot reload.
- `test`: esegue una suite YAML in-process contro un server `httptest` e mock server per ogni dependency.
- `build`: valida e compila la configurazione, poi invoca `go build` per produrre il binario. La configurazione resta un file esterno da fornire a runtime.

## Contract suite

Schema minimo:

```yaml
apiVersion: flowruntime.test/v1
mocks:
  customer:
    - method: GET
      path: /customers/42
      response:
        status: 200
        body: { id: "42", active: true }
tests:
  - name: customer lookup
    request:
      method: GET
      path: /customers/42
    expect:
      status: 200
      bodyEquals: { id: "42", active: true }
```

Campi supportati:

- `mocks.<dependency>[]`: `method`, `path`, `requestBody` opzionale, `response.status`, `response.headers`, `response.body`.
- `tests[]`: `name`, `request.method`, `request.path`, `request.headers`, `request.body`, `expect.status`, `expect.headers`, `expect.bodyEquals`.
- `bodyEquals` confronta l'intero JSON dopo normalizzazione; non è un confronto parziale.
- `requestBody`, quando presente nel mock, deve corrispondere all'intero JSON ricevuto.
- Ogni dependency configurata viene sempre sostituita con un mock server locale. I `baseURL` originali devono comunque superare la validazione sintattica della configurazione; nel sample si possono usare URL placeholder locali. Se manca un fixture corrispondente, il mock restituisce HTTP 501: il contract test non effettua chiamate verso i servizi reali.
- I mock sono deterministici e riutilizzabili; non sono ancora previsti delay, fault injection, sequenze di risposta o asserzioni sul numero di invocazioni.

Esecuzione:

```bash
CUSTOMER_SERVICE_URL=http://127.0.0.1:1 \
INVENTORY_SERVICE_URL=http://127.0.0.1:1 \
PAYMENT_SERVICE_URL=http://127.0.0.1:1 \
flow test --config examples/order-service/flow-v0.5.yaml \
  --suite examples/order-service/flow.test.yaml
```

## Limiti intenzionali della tranche

- Nessun file watcher/hot reload in `flow dev`.
- `flow build` produce il binario Go; non crea un'immagine Docker né incorpora la configurazione.
- Il contract runner supporta confronti JSON esatti e header attesi; non implementa JSONPath, snapshot dinamici o OpenAPI.
- La suite usa server HTTP in-process e non sostituisce test end-to-end su Kubernetes.
- La sicurezza inbound/outbound resta nella tranche Security Hardening 5B, ancora aperta.

## Prossime tranche della Fase 6

1. Diagnostica DSL con line/column e analisi statica dei riferimenti agli step.
2. Starlark sandboxed con limiti espliciti di tempo/istruzioni/memoria e API host minimali.
3. Parallelismo annidato con budget globale e semantica di cancellazione/join definita.
4. Workflow asincroni/durabili solo dopo aver chiarito il modello di persistenza, retry, deduplicazione e recovery.

## Stato successivo

La Fase 6.2 è stata implementata nella release v0.7.0. Per dettagli su source map YAML, codici `FLOW-REF-*`, regole di visibilità e comando `flow validate`, consultare [Fase 6.2 — Diagnostica DSL e analisi statica](PHASE-6.2-DIAGNOSTICS-STATIC-ANALYSIS.md).
