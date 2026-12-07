# FlowRuntime DSL — specifica v0.1

Stato: documento di specifica originario, mantenuto per contesto storico. È stato scritto durante le prime release e alcune sezioni riportano lo stato di implementazione di versioni precedenti. Per l'uso con FlowRuntime v1.12.0 consultare prima [DSL reference](DSL-REFERENCE.md), che descrive il comportamento corrente. La versione `apiVersion` supportata resta `flowruntime/v0.1`.

## 1. Obiettivi e non-obiettivi

### Obiettivi

- Definire servizi HTTP/JSON tramite un documento YAML versionato.
- Dichiarare endpoint REST, dipendenze HTTP e sequenze di chiamate.
- Riutilizzare risultati precedenti tramite riferimenti `${...}`.
- Eseguire mapping JSON senza scrivere codice applicativo.
- Applicare deadline per endpoint e timeout per dipendenza.
- Produrre errori coerenti e correlabili.
- Validare la configurazione prima di aprire la porta HTTP.
- Rendere i servizi containerizzabili e stateless.

### Non-obiettivi v0.1

- Motore BPM/workflow durevole, stato persistente o ripresa dopo restart.
- Code, eventi, saga, compensazioni o scheduling.
- Gateway multi-tenant o service mesh.
- Autenticazione/autorizzazione integrata.
- La grammatica core v0.1 non incorpora uno scripting general purpose; lo step opzionale `script` è disponibile nel runtime dalla v0.8. La deduplicazione persistente resta fuori scope; retry e circuit breaker sono disponibili nel runtime v0.4 con policy esplicite.
- Trasporto gRPC, SOAP, GraphQL, WebSocket o streaming.

## 2. Documento radice e versionamento

Ogni file contiene un solo documento YAML e deve dichiarare:

```yaml
apiVersion: flowruntime/v0.1
service:
  name: order-service
  version: 0.1.0
server:
  address: ":8080"
```

`apiVersion` identifica la versione della grammatica e della semantica, non la versione del binario. Un runtime deve rifiutare una versione non supportata. Le modifiche incompatibili richiedono una nuova versione API; aggiunte opzionali compatibili possono essere introdotte nella stessa linea solo se il comportamento predefinito resta invariato.

## 3. Struttura di alto livello

### Grammatica strutturale (schema v0.1)

La grammatica YAML completa è quella dei campi descritti qui; in forma EBNF semplificata:

```text
Document    ::= apiVersion service server? runtime? dependencies? endpoints
Endpoint    ::= method path timeout? steps? response?
Step        ::= id when? Action
Action      ::= Call | Transform | Parallel | Script | Return
Call        ::= call: { dependency, method, path, query?, headers?, body? }
Transform   ::= transform: { value }
Parallel    ::= parallel: { timeout?, maxConcurrency?, errorPolicy?, steps: [Step+] }  # annidabile fino a 4 livelli
Script      ::= script: { file, input? }
Return      ::= return: { status?, body? }
```

Vincoli semantici: `apiVersion`, `service.name`, `endpoints`, `endpoint.method`, `endpoint.path` e `step.id` sono obbligatori; ogni step contiene una sola `Action`; gli ID sono univoci per endpoint; `return` è terminale. Il decoder v0.1 rifiuta campi non riconosciuti (`KnownFields`) per evitare typo silenziosi.


```yaml
apiVersion: flowruntime/v0.1
service: { name: order-service, version: 0.1.0 }
server: { address: ":8080" }
dependencies:
  customer:
    baseURL: "${CUSTOMER_SERVICE_URL}"
    timeout: 2s
endpoints:
  - method: POST
    path: /orders/{id}/process
    timeout: 5s
    steps: []
    response: { status: 200, body: {} }
```

### `service`

- `name` (obbligatorio): identificatore logico del servizio.
- `version` (opzionale): versione applicativa informativa.

### `server`

- `address` (opzionale): indirizzo passato a `net/http`; default `:8080`.
- TLS, limiti configurabili e trusted proxies sono demandati al deployment/ingress in v0.1.

### `dependencies`

Mappa da nome logico a destinazione HTTP:

- `baseURL` (obbligatorio): URL assoluto `http` o `https`, normalmente valorizzato da environment variable.
- `timeout` (opzionale): durata Go, per esempio `1500ms`, `2s`.
- `allowedCIDRs` (opzionale): subnet private/special-use autorizzate per quella dependency; non è una allowlist di host pubblici.
- `tls` (opzionale): `caFile`, `certFile`, `keyFile`, `serverName`; cert/key vanno configurati insieme.

Il runtime espande `${ENV_VAR}` solo nei campi di configurazione di deployment (`baseURL`, i path TLS e `server.address`). Se una variabile referenziata non è definita, il caricamento fallisce. Non espande variabili di ambiente nel workflow, per non confonderle con `${request...}`.

### `endpoints`

- `method`: metodo HTTP.
- `path`: pattern assoluto, con segmenti dinamici `{nome}`.
- `timeout`: deadline totale del workflow; include tutte le chiamate e trasformazioni.
- `steps`: lista ordinata di azioni.
- `response`: risposta finale opzionale. Se assente, l'ultimo step deve essere `return`.

La selezione route usa metodo + path. I nomi dei parametri path sono case-sensitive. Query parameters e header in ingresso sono disponibili nel contesto.

## 4. Modello degli step e grammatica concettuale

Uno step ha `id` univoco nell'endpoint e **una sola** azione tra `call`, `transform`, `parallel`, `script`, `return`. `when` è un modificatore condizionale.

```yaml
steps:
  - id: customer
    call:
      dependency: customer
      method: GET
      path: "/customers/${request.body.customerId}"
      query: { include: profile }
      headers: { X-Correlation-ID: "${request.header.X-Correlation-ID}" }

  - id: normalized
    transform:
      value:
        customerId: "${steps.customer.body.id}"
        active: true

  - id: result
    return:
      status: 200
      body: "${steps.normalized.body}"
```

### `call`

Campi:

- `dependency`: chiave presente in `dependencies`.
- `method`: metodo HTTP.
- `path`: path relativo alla base URL; deve iniziare con `/`. URL assoluti e host forniti dal chiamante sono vietati.
- `query`: mappa di valori risolvibili.
- `headers`: mappa di header risolvibili.
- `body`: valore JSON risolvibile, omesso per richieste senza body.

Il risultato dello step è disponibile in `steps.<id>.status`, `steps.<id>.headers` e `steps.<id>.body`. In v0.1 una risposta upstream non-2xx è un errore dell'orchestrazione; non è memorizzata come risultato ordinario.

### `transform`

`transform.value` è un oggetto/array/scalare JSON i cui valori possono contenere riferimenti `${...}`. Il risultato diventa `steps.<id>.body`. Non è un linguaggio di calcolo: operazioni aritmetiche, funzioni e condizioni non sono supportate nel resolver v0.1.

### `when` (implementato in FlowRuntime v0.3)

La forma prevista è un'espressione CEL booleana, per esempio:

```yaml
- id: reserve
  when: steps.product.body.available == true
  call: { dependency: inventory, method: POST, path: /reservations }
```

Semantica: valutazione dopo il completamento degli step precedenti; `true` esegue l'azione, `false` la salta e registra `skipped: true` nel risultato dello step (status `0`, body `null`). Errori di compilazione bloccano l'avvio; errori di valutazione interrompono il workflow con `FLOW_EXPRESSION_ERROR`. Le espressioni sono compilate una volta dal compiler e riutilizzate in modo thread-safe per le richieste.

### `parallel` (implementato in FlowRuntime v0.3)

Forma prevista:

```yaml
- id: lookups
  parallel:
    timeout: 3s
    maxConcurrency: 2
    steps:
      - id: customer
        call: { dependency: customer, method: GET, path: "/customers/${request.body.customerId}" }
      - id: product
        call: { dependency: inventory, method: GET, path: "/products/${request.body.productId}" }
```

Semantica implementata: fan-out concorrente; tutti i rami condividono una fotografia in sola lettura dei risultati precedenti e scrivono in namespace separati. Il join è all-complete: il gruppo restituisce solo quando tutti i rami sono terminati. Al primo errore il gruppo cancella i rami ancora attivi, attende la loro terminazione e fallisce; non pubblica risultati parziali. I risultati dei figli sono resi disponibili sia come `steps.<childId>` sia in `steps.<parallelId>.body.<childId>`. I figli non possono leggere i risultati dei fratelli: ogni ramo vede solo lo snapshot precedente al gruppo. In v0.3 i gruppi annidati non sono supportati e i rami possono contenere solo `call` e `transform` (eventualmente con `when`). La cancellazione HTTP non garantisce rollback di effetti già accettati da un upstream: usare il fan-out per operazioni indipendenti.

### `script` (implementato in FlowRuntime v0.8.1)

Esempio eseguibile:

```yaml
- id: policy
  script:
    file: scripts/policy.star
    input:
      customer: "${steps.customer.body}"
```

Il file deve definire `def run(input):` e restituire un valore JSON-serializzabile:

```python
# scripts/policy.star
def run(input):
    customer = input["customer"]
    return {
        "customerId": customer["id"],
        "eligible": customer["status"] == "ACTIVE",
    }
```

Lo script viene letto e compilato in startup; `flow validate` segnala errori sintattici e l'assenza di `run(input)` prima di avviare il server. Il percorso è relativo alla directory del file YAML; path assoluti, traversal e symlink che escano da tale directory sono rifiutati. Ogni invocazione crea un thread e un ambiente globale isolati. L'input è ricorsivamente immutabile; l'output deve essere composto da `None`, booleani, numeri finiti, stringhe, liste/tuple e dizionari con chiavi stringa.

Il runtime non registra capability host: niente filesystem, rete, environment, clock o moduli `load`; `print` è silenziato. Limiti per default: sorgente 256 KiB, input 1 MiB, output 1 MiB e 1.000.000 di istruzioni Starlark per esecuzione. Il contesto Go può interrompere un'esecuzione in corso. Gli step `script` non sono ammessi dentro `parallel` in questa release.

**Confine di sicurezza:** Starlark limita le capability e il costo computazionale, ma l'interprete non offre un hard memory limit per singolo thread. Gli script devono essere codice controllato/revisionato dal team che distribuisce il servizio. Per eseguire script forniti da tenant o utenti non fidati occorre un worker separato con limiti OS/cgroup e isolamento di processo.

### `return`

Termina immediatamente l'endpoint. `status` default 200; `body` è opzionale. Nessuno step può seguire `return`. Se non esiste `return`, si usa `endpoint.response` al termine degli step.

## 5. Espressioni e risoluzione dei riferimenti

### Riferimenti supportati dal runtime v0.1

- `${request.path.<name>}`
- `${request.query.<name>}`
- `${request.header.<name>}` (lookup header case-insensitive)
- `${request.body.<field>[.<nestedField>]}`
- `${steps.<stepId>.body[.<field>]}`
- `${steps.<stepId>.status}`
- `${steps.<stepId>.headers.<name>}`
- `${steps.<stepId>.skipped}`

Un riferimento che occupa l'intera stringa conserva il tipo JSON originale (numero, booleano, oggetto, array). Un riferimento interpolato dentro testo diventa stringa. Un riferimento mancante genera `FLOW_EXPRESSION_ERROR`; non viene convertito silenziosamente in `null`.

Esempio:

```yaml
body:
  id: "${steps.customer.body.id}" # conserva il tipo originale
  label: "customer-${steps.customer.body.id}" # produce una stringa
```

### CEL (implementato per `when`)

Il runtime usa CEL-Go. L'ambiente espone soltanto due variabili dinamiche:

- `request.path`, `request.query`, `request.header`, `request.body`;
- `steps.<id>.status`, `steps.<id>.headers`, `steps.<id>.body`, `steps.<id>.skipped`.

Esempi:

```yaml
when: request.body.enabled == true && steps.product.body.available == true
when: request.header["x-feature"] == "enabled"
when: steps.customer.status >= 200 && steps.customer.status < 300
```

Il nome `request.header` mantiene il singolare usato dal resolver `${request.header.<name>}`; le chiavi header sono normalizzate in minuscolo, quindi usare `request.header["x-correlation-id"]`. Gli ID step con trattino vanno referenziati con l'indicizzazione, per esempio `steps["customer-profile"].body.id`.

Le espressioni sono compilate e type-checked in startup; l'output deve essere `bool`. Il runtime applica limiti di sorgente (2.048 byte), profondità (64), nodi AST (256) e costo di valutazione (10.000 unità). Non sono registrate funzioni host custom; restano disponibili le funzioni standard CEL. Un campo mancante o un errore di valutazione non equivale a `false`: interrompe lo step con errore.

CEL è un linguaggio per espressioni, non un linguaggio di orchestrazione: non effettua I/O e non modifica il contesto. Non inserire espressioni CEL dentro `${...}`: i placeholder restano il resolver tipizzato per mapping e call, mentre CEL è usato dal campo `when`.

## 6. ExecutionContext e scope

Ogni richiesta crea un `ExecutionContext` indipendente:

- `context.Context` Go con cancellazione e deadline;
- request ID;
- dati request (path, query, header, body);
- risultati degli step completati.

Gli step top-level sono eseguiti nell'ordine dichiarato. Un risultato è visibile solo dopo il completamento dello step. Un `when: false` produce un risultato skipped. Per `parallel`, ogni ramo riceve una copia profonda read-only dello snapshot precedente; il motore non condivide la map dei risultati fra goroutine e pubblica i risultati dopo il join. Con `fail-fast` un errore cancella i fratelli; con `continue-on-error` il gruppo restituisce risultati parziali e status 207. Non esiste stato globale mutabile condiviso tra richieste. Il runtime non conserva contesto dopo la risposta. Il body JSON è decodificato in valori dinamici Go; i riferimenti non devono esporre puntatori mutabili a strutture condivise.

## 7. Timeout, deadline e resilienza (Execution Engine v0.4)

### 7.1 Deadline e timeout

- Deadline workflow: default 30s, configurabile per endpoint.
- Timeout dependency: default 5s; copre l'intera call logica, inclusi attesa del budget globale, tentativi e backoff.
- Timeout parallel: resta subordinato alla deadline workflow.
- Ogni tentativo usa la stessa deadline dependency; il backoff non può estendere il budget.
- Se la deadline workflow scade, il risultato è `FLOW_EXECUTION_TIMEOUT`. Se scade il budget dependency mentre il workflow è ancora attivo, il risultato è `FLOW_UPSTREAM_TIMEOUT`.

### 7.2 Retry per call

I retry sono disabilitati per default. La policy appartiene alla singola call e `maxAttempts` include il primo tentativo (quindi `3` significa al massimo due retry).

```yaml
call:
  dependency: payment
  method: POST
  path: /payments
  idempotencyKey: "${request.header.Idempotency-Key}"
  retry:
    maxAttempts: 3
    initialBackoff: 100ms
    maxBackoff: 1s
    jitter: 0.2
    retryOn: [502, 503, 504]
    retryOnErrors: true
```

Semantica:

- `maxAttempts`: da 1 a 5; default 3 quando è presente `retry`.
- `initialBackoff`: default 100ms; `maxBackoff`: default 2s.
- Backoff esponenziale con fattore 2 e cap a `maxBackoff`.
- `jitter`: fattore relativo simmetrico tra `1-jitter` e `1+jitter`, default 0.2; intervallo ammesso `[0,1]`.
- `retryOn`: allowlist di status HTTP 400–599. Nessuno status viene ritentato implicitamente.
- `retryOnErrors`: abilita il retry esclusivamente per errori del trasporto HTTP (ad esempio connessione rifiutata/reset). Errori locali di serializzazione, costruzione request o decodifica response non vengono ritentati.
- I retry avvengono solo se resta tempo nella deadline dependency e il contesto non è cancellato.
- Il budget globale di concorrenza viene acquisito per ogni tentativo e rilasciato durante il backoff.

I metodi `GET`, `HEAD`, `OPTIONS`, `PUT` e `DELETE` sono trattati come idempotenti. Per `POST`, `PATCH` e altri metodi non idempotenti, `maxAttempts > 1` richiede `idempotencyKey`. La chiave viene risolta una sola volta, validata (stringa non vuota, massimo 256 caratteri) e propagata invariata come header `Idempotency-Key` a ogni tentativo.

FlowRuntime non mantiene uno store di deduplicazione: la garanzia effettiva richiede che il downstream implementi la semantica di idempotenza per quella chiave. Non usare retry su operazioni non idempotenti se il downstream ignora la chiave.

### 7.3 Circuit Breaker per dependency

Il circuit breaker è configurato sulla dependency, così tutte le call verso lo stesso servizio condividono lo stesso stato nella replica:

```yaml
dependencies:
  payment:
    baseURL: "${PAYMENT_SERVICE_URL}"
    timeout: 3s
    circuitBreaker:
      failureThreshold: 5
      openDuration: 10s
      halfOpenMaxCalls: 1
```

- `failureThreshold`: default 5; conteggio massimo 1000. Conta i failure consecutivi rilevanti; un successo li azzera, un 4xx è neutrale.
- `openDuration`: default 10s.
- `halfOpenMaxCalls`: default 1; massimo 32 probe concorrenti.
- Stati: `CLOSED` → `OPEN` al raggiungimento della soglia; dopo `openDuration`, il primo accesso passa a `HALF_OPEN`.
- In `HALF_OPEN` sono ammessi al massimo `halfOpenMaxCalls` probe contemporanei. Il primo successo richiude il breaker; un fallimento lo riapre.
- Sono failure: errori di trasporto, timeout dependency e risposte HTTP 5xx finali dopo gli eventuali retry. I 4xx sono neutrali e non incrementano né azzerano il contatore.
- Un retry logico conta una sola volta: gli errori intermedi non incrementano la soglia se il tentativo finale riesce.
- Le richieste rifiutate in `OPEN` o per saturazione dei probe ricevono `FLOW_CIRCUIT_OPEN` (HTTP 503).

Lo stato è in memoria e per replica: non esiste coordinamento tra istanze. Per un breaker condiviso tra repliche servirà un backend distribuito in una fase successiva.

### 7.4 Budget globale di concorrenza

```yaml
runtime:
  maxConcurrentCalls: 256
  maxConcurrentBranches: 64
```

- Default 256 chiamate upstream contemporanee per processo.
- Intervallo configurabile 1–4096.
- Il limite è condiviso da tutte le richieste e da tutti i gruppi `parallel` dell'istanza.
- La coda è context-aware: deadline/cancellazione interrompono l'attesa.
- Il budget limita le chiamate HTTP attive, non le goroutine del workflow.
- `runtime.maxConcurrentBranches`: default 64, massimo 1024 per workflow; budget condiviso dai branch foglia a tutti i livelli nested.
- `parallel.maxConcurrency`: default 8, massimo 32 per gruppo; massimo 64 branch per gruppo e profondità nested massima 4.

### 7.5 Esempio completo

```yaml
runtime:
  maxConcurrentCalls: 128

dependencies:
  payment:
    baseURL: "${PAYMENT_SERVICE_URL}"
    timeout: 3s
    circuitBreaker:
      failureThreshold: 5
      openDuration: 10s
      halfOpenMaxCalls: 1

# dentro uno step call:
call:
  dependency: payment
  method: POST
  path: /payments
  idempotencyKey: "${request.header.Idempotency-Key}"
  retry:
    maxAttempts: 3
    initialBackoff: 100ms
    maxBackoff: 1s
    retryOn: [502, 503, 504]
```

I campi sono additivi rispetto alla DSL v0.1: i workflow precedenti restano validi e, in assenza di policy, non eseguono retry e non attivano circuit breaker.

## 8. Error model

Formato HTTP pubblico:

```json
{
  "error": {
    "code": "FLOW_UPSTREAM_TIMEOUT",
    "message": "upstream request failed",
    "requestId": "flow-17",
    "step": "customer",
    "dependency": "customer"
  }
}
```

Campi `step` e `dependency` sono opzionali. Non includere stack trace, URL con query sensibili, token o body upstream nel messaggio pubblico.

Codici principali previsti:

- `FLOW_INVALID_JSON`, `FLOW_REQUEST_TOO_LARGE`
- `FLOW_EXPRESSION_ERROR`, `FLOW_INVALID_UPSTREAM_PATH`
- `FLOW_UPSTREAM_ERROR`, `FLOW_UPSTREAM_TIMEOUT`, `FLOW_UPSTREAM_HTTP_ERROR`
- `FLOW_CIRCUIT_OPEN`, `FLOW_CONCURRENCY_TIMEOUT`, `FLOW_IDEMPOTENCY_KEY_INVALID`
- `FLOW_EXECUTION_TIMEOUT`, `FLOW_EXECUTION_CANCELLED`, `FLOW_PARALLEL_TIMEOUT`, `FLOW_PARALLEL_EXECUTION_ERROR`, `FLOW_CONFIG_ERROR`, `FLOW_INTERNAL_ERROR`

Mapping HTTP implementato nel prototipo: errori upstream → 502; timeout → 504; breaker aperto e budget concorrenza esaurito → 503; idempotency key richiesta ma non valida → 400; errori input → 400; route assente → 404; errori interni → 500. Il dettaglio dell'errore upstream è nei log, non nella risposta pubblica.

## 9. Sicurezza

### Implementato in v1.2.0 (Fase 6.7)

- Le dependency sono configurate staticamente: la request non può scegliere host o schema upstream.
- `baseURL` deve essere un URL assoluto HTTP(S), senza userinfo, query o fragment. `call.path` resta relativo e non può cambiare host, schema, query o fragment.
- Ogni dependency riceve un transport dedicato. Il runtime risolve il DNS durante il dial, valida tutti gli IP restituiti e apre la connessione direttamente verso un IP validato, mantenendo hostname e SNI originali per HTTP/TLS.
- Sono bloccati loopback, link-local, unspecified, multicast, reti private RFC1918/IPv6 ULA, CGNAT e range special-use/documentazione, incluso il metadata IPv4 `169.254.169.254` e l'endpoint metadata IPv6 AWS `fd00:ec2::254`.
- `allowedCIDRs` autorizza eccezioni esplicite per subnet private o special-use. Il CIDR deve essere contenuto in un range bloccato noto; CIDR pubblici o supernet ampi sono rifiutati. Gli IP metadata cloud sono bloccati in modo non derogabile anche se inclusi in un CIDR. Per servizi interni, inserire soltanto i CIDR specifici comunicati da Ops.
- Redirect seguiti solo sullo stesso schema e host; limite massimo 10. Non sono seguiti redirect cross-origin o downgrade HTTPS→HTTP.
- Il transport non usa automaticamente `HTTP_PROXY` / `HTTPS_PROXY`, perché il proxy renderebbe opaca la destinazione effettiva rispetto alla policy IP.
- TLS usa il trust store di sistema e impone TLS 1.2 minimo. `tls.caFile` aggiunge CA private; `tls.certFile` + `tls.keyFile` abilitano mTLS; `tls.serverName` permette di specificare il nome atteso. `InsecureSkipVerify` non è esposto.
- Le variabili d'ambiente sono espanse in `baseURL` e nei path TLS; montare i certificati e le chiavi come file tramite il sistema di deployment e non committarli nel repository.

Esempio:

```yaml
dependencies:
  catalog:
    baseURL: "https://catalog.internal.example"
    timeout: 3s
    allowedCIDRs:
      - "10.20.0.0/16" # subnet downstream di esempio, da concordare con Ops
    tls:
      caFile: "${FLOW_CATALOG_CA_FILE}"
      certFile: "${FLOW_CATALOG_CLIENT_CERT}"
      keyFile: "${FLOW_CATALOG_CLIENT_KEY}"
      serverName: "catalog.internal.example"
  local-mock:
    baseURL: "http://127.0.0.1:9081"
    allowedCIDRs:
      - "127.0.0.0/8"
      - "::1/128"
```

### Non ancora implementato

- Inbound JWT/OIDC: issuer, audience, JWKS cache, clock skew e policy per endpoint. Fino ad allora proteggere il listener con ingress/API gateway autenticato e policy di rete.
- Outbound OAuth2 client credentials: token cache, refresh single-flight, scope/audience.
- Propagazione token esplicita e allowlist di header; evitare inoltro indiscriminato di credenziali inbound.
- Redaction configurabile di header e campi JSON sensibili nei log e nei dati diagnostici.

Le reti private RFC1918/ULA sono bloccate per default. Per i servizi interni, configurare in `allowedCIDRs` soltanto i CIDR specifici comunicati da Ops. La policy del runtime è una difesa aggiuntiva, non sostituisce l'egress control del cluster.

## 10. Validazione statica e diagnostica

Il runtime valida prima di avviare il listener:

- `apiVersion`, service name, indirizzo;
- URL e timeout delle dipendenze;
- endpoint duplicati, metodo, path e timeout;
- ID step univoci nell'intero endpoint, inclusi i branch paralleli;
- esattamente un'azione per step;
- sintassi CEL, type-check e output booleano; limiti di dimensione/complessità;
- timeout e limiti di concorrenza per gruppo parallelo;
- retry attempts, backoff, jitter, status, idempotency key e policy circuit breaker;
- budget globale di concorrenza per replica;
- riferimenti a dependency esistenti;
- path call relativi;
- `return` terminale;
- rifiuto esplicito delle feature non implementate.

I diagnostici usano codici `FLOW-CFG-*`, `FLOW-UNSUPPORTED-*` e `FLOW-REF-*`, path nel documento e, quando la configurazione proviene da YAML, file/riga/colonna. La static analysis verifica ID, ordine e scope dei riferimenti a step, inclusi i branch paralleli annidati e i percorsi nei risultati dei gruppi. Non inferisce lo schema dei payload JSON dinamici: la forma dei campi di `body` e delle request resta verificata a runtime. Usare `flow validate --config flow.yaml` per eseguire i controlli senza avviare il listener.

## 11. Test e mock

I test Go simulano request inbound e dependency HTTP con `httptest.Server` / `httptest.ResponseRecorder`; i mock executor verificano bounded concurrency, cancellazione e join senza rete esterna. Non esiste ancora un DSL test YAML.

## 12. Osservabilità

### Implementato in v0.5

- `X-Request-ID` validato e propagato; se assente o non valido viene generato un ID locale.
- Log JSON tramite `log/slog`; i body, gli header arbitrari, i cookie e le query string non vengono registrati.
- OpenTelemetry: span inbound HTTP, workflow, step e chiamate HTTP downstream; propagazione W3C Trace Context.
- OTLP/HTTP attivabile tramite `OTEL_EXPORTER_OTLP_ENDPOINT` o `OTEL_EXPORTER_OTLP_TRACES_ENDPOINT`.
- Metriche Prometheus su richieste, workflow, step, tentativi upstream e stato dei circuit breaker.
- Health/readiness e storico diagnostico in memoria, limitato e privo di payload.
- Graceful shutdown con ritiro della readiness e cancellazione dei workflow solo se scade il timeout di drain.

### Limiti / evoluzione

- Lo storico non è persistente e non costituisce un audit ledger.
- `/debug/executions` è disabilitato per default; abilitarlo solo su rete operativa fidata.
- Metriche e health condividono il listener applicativo: proteggerli tramite ingress o network policy.
- Redaction configurabile, metrics OTel e management listener separato restano evoluzioni.
- Evitare label ad alta cardinalità (request ID, path param, URL completa).

## 13. Matrice di implementazione

| Funzionalità | Specificata | Implementata nel kit | Note |
|---|---:|---:|---|
| YAML + apiVersion | Sì | Sì | `yaml.v3`, KnownFields |
| HTTP inbound + path params | Sì | Sì | Router minimale |
| Dependency HTTP | Sì | Sì | GET/POST/altro metodo standard |
| Sequenza `call` | Sì | Sì | Solo sincrona |
| `transform` + riferimenti | Sì | Sì | Mapping via placeholder tipizzati |
| `return` | Sì | Sì | Termina il flusso |
| `when` + CEL | Sì | Sì | Compilazione startup, output bool, limiti costo |
| `parallel` | Sì | Sì | Join all-complete, fail-fast cancel, concorrenza bounded per gruppo |
| `script` + Starlark | Sì | Sì (v0.8.1) | File locale, `run(input)`, capability limitate e budget istruzioni |
| Deadline/timeout/cancel | Sì | Sì | Endpoint + dependency + parallel group |
| Retry/idempotency/circuit breaker | Sì | Sì | Implementati in Execution Engine v0.4 |
| JWT/OAuth2/mTLS | Sì | No | Protezione esterna obbligatoria |
| Metrics/tracing | Sì | Sì | OpenTelemetry + Prometheus in v0.5 |
| Health/readiness + graceful shutdown | Sì | Sì | `/health/live`, `/health/ready`, drain controllato |
| Execution history | Sì | Parziale | Ring buffer in memoria; endpoint opt-in; non persistente |
| Test con mock HTTP | Sì | Sì | `httptest` |

