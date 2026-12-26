# DSL reference — `flowruntime/v0.1`

Questa pagina è il riferimento operativo sintetico per la DSL supportata da FlowRuntime v1.12.0. La specifica dettagliata e il modello semantico storico sono in [DSL-v0.1.md](DSL-v0.1.md); quando un esempio storico contrasta con il comportamento descritto qui o con il validator corrente, fa fede il codice e la suite di test della release.

## Documento radice

```yaml
apiVersion: flowruntime/v0.1
service:
  name: inventory-api
  version: 1.0.0
server:
  address: ":8080"
runtime:
  maxConcurrentCalls: 128
  maxConcurrentBranches: 64
dependencies: {}
endpoints:
  - method: GET
    path: /healthz-business
    response:
      status: 200
      body: { status: ok }
```

| Campo | Significato |
|---|---|
| `apiVersion` | Obbligatorio: `flowruntime/v0.1` |
| `service.name` | Obbligatorio; nome logico del servizio |
| `service.version` | Versione applicativa opzionale |
| `server.address` | Indirizzo HTTP; default `:8080` |
| `runtime.maxConcurrentCalls` | Budget globale chiamate upstream per replica; default 256, massimo 4096 |
| `runtime.maxConcurrentBranches` | Budget condiviso dei branch parallel per workflow; default 64, massimo 1024 |
| `dependencies` | Mappa delle dependency HTTP nominate |
| `endpoints` | Elenco di route HTTP inline; almeno una route complessiva fra inline e file |
| `flowFiles` | Elenco opzionale di file YAML contenenti ulteriori endpoint |

Le route operative `/health/live`, `/health/ready`, `/metrics` e `/debug/executions` sono riservate e non possono essere dichiarate come endpoint applicativi.

## Flow in file separati

Il documento radice può agire da manifest mantenendo servizio, server, runtime
e dependency condivise. Elenca in modo esplicito i file dei flow:

```yaml
apiVersion: flowruntime/v0.1
service: { name: multi-flow-demo }
dependencies: {}
flowFiles:
  - flows/products.yaml
  - flows/status.yaml
```

Ogni file referenziato contiene una sola definizione YAML con la chiave
`endpoints` e la stessa sintassi delle route inline:

```yaml
# flows/status.yaml
endpoints:
  - method: GET
    path: /status
    response: { status: 200, body: { status: ready } }
```

I file sono caricati all'avvio o quando si invoca un comando CLI, non durante
la gestione delle richieste. Non sono presenti hot reload, glob o inclusioni
ricorsive. I percorsi di `flowFiles` sono relativi alla directory del manifest;
percorsi assoluti, risalite all'esterno, symlink esterni e duplicati sono
rifiutati. I file dei flow non possono ridefinire il servizio o le dependency.
Le route inline precedono quelle dei file, nell'ordine dichiarato. Il
validator tratta l'insieme come un solo servizio; duplicati metodo/path,
errori YAML, riferimenti e script non validi impediscono l'avvio. Ogni
script usa una path relativa al file YAML che lo dichiara, con i consueti
limiti di sicurezza.

Esempio completo: [examples/multi-file](../examples/multi-file/flow.yaml).

```sh
go run ./cmd/flowruntime validate --config examples/multi-file/flow.yaml
go run ./cmd/flowruntime dev --config examples/multi-file/flow.yaml
curl http://localhost:8080/status
```

## Dependency

```yaml
dependencies:
  catalog:
    baseURL: "${CATALOG_SERVICE_URL}"
    timeout: 5s
    circuitBreaker:
      failureThreshold: 5
      openDuration: 10s
      halfOpenMaxCalls: 1
```

- `baseURL`: URL assoluto HTTP o HTTPS, senza userinfo, query o fragment.
- `timeout`: durata Go positiva, ad esempio `500ms`, `5s`, `1m`.
- `allowedCIDRs`: eccezioni CIDR strette per destinazioni private/special-use altrimenti bloccate. Non usare reti ampie come scorciatoia.
- `circuitBreaker`: `failureThreshold`, `openDuration`, `halfOpenMaxCalls`.
- `tls`: `caFile`, `certFile` e `keyFile` (coppia per mTLS), `serverName`.
- `auth`: OAuth2 Client Credentials opzionale per quella dependency. Se assente, la chiamata non aggiunge autenticazione OAuth2.

Esempio OAuth2:

```yaml
dependencies:
  payment:
    baseURL: "https://payments.example.com"
    timeout: 10s
    auth:
      type: oauth2-client-credentials
      tokenURL: "https://identity.example.com/oauth2/token"
      clientIDEnv: PAYMENT_CLIENT_ID
      clientSecretEnv: PAYMENT_CLIENT_SECRET
      scopes: [payments.write]
      audience: payments-api
```

Non inserire valori segreti nella DSL. `clientIDEnv` e `clientSecretEnv` sono nomi di variabili d'ambiente. OAuth2, TLS/mTLS e autorizzazione di rete sono livelli separati.

## Endpoint e workflow

```yaml
endpoints:
  - method: POST
    path: /orders/{id}/process
    timeout: 8s
    steps:
      - id: fetch-order
        call:
          dependency: orders
          method: GET
          path: "/orders/${request.path.id}"
      - id: result
        return:
          status: 200
          body: "${steps.fetch-order.body}"
```

Un endpoint richiede almeno uno step o `response`. Se usa `return`, non deve anche dichiarare `endpoint.response`; `return` termina il workflow. Ogni step ha un `id` univoco nello scope pertinente e una sola azione fra `call`, `transform`, `script`, `parallel`, `return`.

## Azioni

### `call`

```yaml
- id: create-payment
  call:
    dependency: payment
    method: POST
    path: /payments
    headers:
      X-Request-Source: flowruntime
    body:
      orderId: "${request.path.id}"
    idempotencyKey: "${request.header.Idempotency-Key}"
    retry:
      maxAttempts: 3
      initialBackoff: 100ms
      maxBackoff: 2s
      jitter: 0.2
      retryOn: [502, 503, 504]
      retryOnErrors: true
```

`dependency` deve esistere nella mappa `dependencies`. `method` e `path` definiscono la richiesta downstream; `headers`, `query` e `body` supportano riferimenti risolvibili. Il retry è limitato a 1–5 tentativi; per metodi non idempotenti con più tentativi è obbligatoria una `idempotencyKey`. La deduplicazione effettiva deve essere implementata dal downstream: il runtime non garantisce exactly-once sugli effetti esterni.

### `transform`

```yaml
- id: public-view
  transform:
    value:
      orderId: "${steps.fetch-order.body.id}"
      state: ready
```

Costruisce un valore JSON da literal e placeholder. Non è un linguaggio di calcolo.

### `when` con CEL

```yaml
- id: reserve
  when: steps.product.body.available == true
  call:
    dependency: inventory
    method: POST
    path: /reservations
```

`when` è un'espressione CEL booleana. `false` salta l'azione; errori di compilazione o valutazione non equivalgono a `false` e interrompono il workflow. Non inserire CEL dentro `${...}`.

### `parallel`

```yaml
- id: lookups
  parallel:
    timeout: 3s
    maxConcurrency: 2
    errorPolicy: fail-fast
    steps:
      - id: customer
        call: { dependency: customer, method: GET, path: "/customers/${request.body.customerId}" }
      - id: stock
        call: { dependency: inventory, method: GET, path: "/stock/${request.body.sku}" }
```

I branch condividono uno snapshot dei risultati disponibili prima del gruppo; non leggono i risultati dei branch fratelli. Il gruppo attende la terminazione dei branch e non pubblica risultati parziali in caso di errore. I gruppi possono essere annidati fino alla profondità massima 4. Il budget di concorrenza è condiviso nel workflow. La cancellazione di una richiesta non annulla un effetto già accettato dal downstream.

### `script` con Starlark

```yaml
- id: normalize
  script:
    file: scripts/normalize.star
    input:
      order: "${steps.fetch-order.body}"
```

Il file deve definire `run(input)` e restituire dati JSON-serializzabili. Il path è relativo alla directory del file YAML; traversal, path assoluti e symlink esterni sono rifiutati. Starlark non ha accesso a filesystem, rete, environment o clock. Limiti predefiniti: sorgente 256 KiB, input/output 1 MiB, profondità 64, 1.000.000 istruzioni. Non c'è hard memory limit per thread: usare solo script controllati e revisionati; codice non fidato richiede isolamento di processo/OS esterno.

Gli step `script` non sono supportati dentro `parallel` in questa release.

### `return` e `response`

```yaml
- id: respond
  return:
    status: 201
    body: { created: true }
```

In alternativa, `endpoint.response` definisce la risposta dopo tutti gli step. I due meccanismi sono mutuamente esclusivi.

## Riferimenti e scope

Placeholder principali:

- `${request.path.<name>}`
- `${request.query.<name>}`
- `${request.header.<name>}`
- `${request.body.<field>}`
- `${steps.<stepId>.body[.<field>]}`
- `${steps.<stepId>.status}`
- `${steps.<stepId>.headers.<name>}`
- `${steps.<stepId>.skipped}`

Un placeholder che occupa l'intero valore YAML conserva il tipo JSON; interpolato in una stringa diventa testo. Un riferimento mancante è un errore, non viene convertito in `null`. Per gli ID con trattino nelle espressioni CEL usare l'indicizzazione, ad esempio `steps["customer-profile"].body.id`.

## Retry, timeout e concorrenza

- I timeout sono durate Go positive.
- Retry è configurato per singola `call`; indicare esplicitamente status e/o errori trasporto da ritentare.
- Le richieste non idempotenti ritentate richiedono una idempotency key.
- Circuit breaker è configurato per dependency.
- `maxConcurrentCalls` limita le chiamate upstream per replica; `maxConcurrentBranches` limita il fan-out condiviso per workflow.
- Retry, lease e fencing proteggono l'orchestrazione e il journal, non possono annullare side effect già inviati a sistemi esterni.

## Contract test

File suite con `apiVersion: flowruntime.test/v1`:

```yaml
apiVersion: flowruntime.test/v1
mocks:
  catalog:
    - method: GET
      path: /products/42
      response:
        status: 200
        body: { id: "42", name: Keyboard }
tests:
  - name: get-product
    request:
      method: GET
      path: /products/42
    expect:
      status: 200
      bodyEquals: { id: "42", label: Keyboard }
```

La suite dichiara risposte mock per dependency e richieste/aspettative inbound. `flow test` esegue tutti i casi; `flow simulate --test <name>` ne esegue uno e mostra la trace. Le dependency sono reindirizzate a mock locali: non è consentito alcun fallback verso URL reali.

## Validazione e diagnostica

```bash
flow validate --config flow.yaml
flow validate --config flow.yaml --format json
flow dry-run --config flow.yaml --format json
```

La validazione usa YAML strict, controlla struttura e riferimenti e compila CEL/Starlark. I diagnostici includono codice, percorso di configurazione e, quando disponibile, file/riga/colonna. `dry-run` è un piano statico e non esegue step.
