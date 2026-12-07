# Getting started — FlowRuntime

Questa guida porta da una directory vuota a un servizio REST locale verificato con fixture mock. È riferita a FlowRuntime v1.12.0 e alla DSL `flowruntime/v0.1`.

## 1. Prerequisiti

- Go 1.26 o superiore.
- Il repository FlowRuntime e accesso al Go module proxy al primo build, salvo dipendenze già presenti nella cache.
- `curl` per provare l'endpoint HTTP.

Non sono necessari PostgreSQL, Docker, Kubernetes o servizi downstream per completare questo tutorial.

## 2. Crea un progetto

Dalla root del repository:

```bash
go run ./cmd/flowruntime version
go run ./cmd/flowruntime init --list-templates

go run ./cmd/flowruntime init \
  --template rest-proxy \
  --name catalog-api \
  --dir ./catalog-api
```

`flow init` crea `flow.yaml`, `flow.test.yaml` e `README.md`. Prima di scriverli, carica e compila la configurazione e simula ogni test della suite con mock HTTP locali. Non contatta i downstream configurati. Senza `--force`, non sovrascrive file esistenti.

Template inclusi:

- `rest-proxy`: inoltra una richiesta REST a una dependency.
- `multi-service`: interroga due dependency in parallelo e aggrega i risultati.
- `retry`: invia una POST con retry limitato e idempotency key.

## 3. Capisci la configurazione

Apri `catalog-api/flow.yaml`. I blocchi principali sono:

- `apiVersion`: versione dello schema, attualmente `flowruntime/v0.1`.
- `service`: nome e versione logica del servizio.
- `server.address`: indirizzo di ascolto; default `:8080`.
- `runtime`: limiti di concorrenza globali opzionali.
- `dependencies`: servizi HTTP chiamati dal workflow.
- `endpoints`: route HTTP pubblicate e sequenza di step.

Gli URL `*.example.invalid` dei template sono segnaposto intenzionalmente non risolvibili. Sostituiscili con URL autorizzati prima di avviare un servizio che effettua chiamate reali. Le variabili d'ambiente possono essere usate nei valori di configurazione, ad esempio `${CATALOG_SERVICE_URL}`.

## 4. Valida, ispeziona e testa

```bash
go run ./cmd/flowruntime validate --config ./catalog-api/flow.yaml
go run ./cmd/flowruntime validate --config ./catalog-api/flow.yaml --format json
go run ./cmd/flowruntime dry-run --config ./catalog-api/flow.yaml
go run ./cmd/flowruntime test \
  --config ./catalog-api/flow.yaml \
  --suite ./catalog-api/flow.test.yaml
```

Differenze:

- `validate` carica, valida e compila la configurazione; non invoca downstream.
- `dry-run` mostra il piano statico compilato; non esegue step e non scrive execution record.
- `test` esegue l'intera suite di contract test usando mock locali in-process.
- `simulate --test <nome>` esegue un singolo caso e restituisce una trace diagnostica sanitizzata.

Esempio di simulazione di un singolo caso:

```bash
go run ./cmd/flowruntime simulate \
  --config ./catalog-api/flow.yaml \
  --suite ./catalog-api/flow.test.yaml \
  --test get-product
```

Il nome del test deve corrispondere esattamente a un caso presente nella suite. In modalità test/simulate, le dependency vengono reindirizzate a mock locali: non è un test di connettività, DNS, TLS o OAuth2 verso l'ambiente reale.

## 5. Avvia il servizio in locale

Imposta le variabili richieste dalle dependency nel file YAML. Per esempio:

```bash
export CATALOG_SERVICE_URL='https://catalog.internal.example'
go run ./cmd/flowruntime dev --config ./catalog-api/flow.yaml
```

In un secondo terminale invia una richiesta coerente con il metodo e il path definiti nel file:

```bash
curl -i 'http://localhost:8080/products/42'
```

La risposta dipende dal servizio downstream reale e dalla sua disponibilità. L'endpoint di default è `:8080`; puoi cambiarlo con `server.address`.

Per fermare il processo usa `Ctrl+C`. Il runtime gestisce SIGINT/SIGTERM e tenta uno shutdown graceful.

## 6. Costruisci un eseguibile

```bash
go run ./cmd/flowruntime build \
  --config ./catalog-api/flow.yaml \
  --out ./bin/catalog-api
```

Il comando valida la configurazione e compila il binario FlowRuntime. Il file YAML e gli eventuali script Starlark restano artefatti separati e devono essere forniti al processo all'avvio. Il comando non crea un'immagine container.

Avvio del binario:

```bash
./bin/catalog-api -config ./catalog-api/flow.yaml
```

## 7. Quando serve persistenza

Per workflow con checkpoint/recovery configura uno solo dei due store:

- `FLOW_EXECUTION_STORE_DIR`: FileStore, adatto a sviluppo o singolo processo/replica.
- `FLOW_EXECUTION_STORE_DSN`: PostgreSQL Execution Store per coordinamento distribuito.

Senza entrambe le variabili il runtime non abilita la persistenza delle execution. Per PostgreSQL applica prima `migrations/001_flowruntime_executions.sql` con un'identità autorizzata alle modifiche DDL; il processo runtime dovrebbe usare privilegi minimi. L'auto-migration è opzionale tramite `FLOW_EXECUTION_STORE_AUTO_MIGRATE=true`, ma non è la scelta raccomandata in produzione.

Il FileStore non è condivisibile tra repliche. Il PostgresStore usa lease e fencing per coordinare il recovery; gli effetti esterni restano almeno-una-volta e richiedono deduplicazione downstream dove necessario.

## 8. Sicurezza prima dell'integrazione reale

- Outbound senza autenticazione è il default quando `dependencies.<name>.auth` è assente.
- OAuth2 Client Credentials si abilita esplicitamente per singola dependency. Le credenziali sono lette da variabili d'ambiente, non dalla DSL.
- TLS/mTLS è configurato separatamente tramite `dependencies.<name>.tls`.
- Le destinazioni private/special-use sono bloccate per default; eventuali eccezioni CIDR devono essere strette e concordate con il team che gestisce rete e sicurezza.
- JWT/OIDC inbound è opzionale e si abilita con `FLOW_AUTH_ENABLED=true`, `FLOW_AUTH_ISSUER` e `FLOW_AUTH_AUDIENCE`.
- Non inserire token, password o chiavi nei file YAML, nei fixture o nei log.

Leggi [Security guide](SECURITY-GUIDE.md) prima di collegare servizi reali.

## 9. Percorso di approfondimento

- [DSL reference](DSL-REFERENCE.md): struttura YAML, step, riferimenti e limiti.
- [CLI reference](CLI-REFERENCE.md): comandi, flag e modalità operative.
- [Security guide](SECURITY-GUIDE.md): inbound, outbound, TLS, OAuth2 e SSRF.
- [Execution engine](EXECUTION-ENGINE-v0.5.md): timeout, retry, parallelismo e osservabilità.
- [Execution recovery](PHASE-6.5-WORKFLOW-RECOVERY.md) e [distributed execution](PHASE-6.6-DISTRIBUTED-EXECUTION.md).
- [Template & scaffolding](PHASE-10.5-TEMPLATES-SCAFFOLDING.md).

## 10. Confini di deployment

Questa guida copre sviluppo e verifica applicativa locale. Dockerfile/immagini, registry, IAM, rete, CloudFormation, provisioning/configurazione EKS e Helm non sono prodotti da `flow init` o `flow build`: sono gestiti dal team Ops e seguono il contratto d'integrazione concordato.
