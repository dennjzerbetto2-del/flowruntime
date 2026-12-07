# Fase 10.5 — Template & Scaffolding

## Scopo

`flow init` crea un progetto FlowRuntime iniziale completo, con configurazione DSL, contract test e istruzioni locali. Il comando rimane un generatore di artefatti applicativi: non crea Dockerfile, immagini, manifest Kubernetes, chart Helm o risorse AWS/EKS.

## Uso

```bash
flow init --list-templates
flow init --name catalog-api --dir ./catalog-api
flow init --template multi-service --name order-aggregator --dir ./order-aggregator
flow init --template retry --name payment-api --dir ./payment-api
```

Opzioni:

- `--template`: `rest-proxy` (default), `multi-service`, `retry`.
- `--name`: nome del servizio inserito in `service.name`; da 1 a 63 caratteri, inizia con una lettera e contiene solo lettere, cifre, `-` e `_`.
- `--dir`: directory di destinazione, creata se assente.
- `--force`: autorizza la sostituzione dei file generati già esistenti. Non consente di sostituire symlink o file non regolari.
- `--list-templates`: mostra i template e termina.

## File generati

Ogni template crea:

- `flow.yaml`: configurazione eseguibile del servizio.
- `flow.test.yaml`: suite di contract test con fixture mock locali.
- `README.md`: descrizione del flusso, placeholder da sostituire e comandi per l'avvio.

## Template

### `rest-proxy`

Espone `GET /products/{id}` e inoltra la richiesta a una dependency `catalog`.

### `multi-service`

Espone `POST /aggregate`, esegue in parallelo una richiesta al servizio customer e una al servizio inventory, quindi aggrega i risultati.

### `retry`

Espone `POST /payments` e invia una richiesta POST al servizio payment con massimo tre tentativi per gli status 502/503/504 e gli errori di trasporto. La idempotency key viene letta dall'header inbound `Idempotency-Key`.

Il downstream deve implementare la deduplicazione della idempotency key. Retry e fencing del runtime non garantiscono exactly-once sugli effetti esterni.

## Validazione prima della scrittura

Il comando esegue in una directory temporanea:

1. caricamento di `flow.yaml` con parser YAML strict;
2. compilazione della configurazione in IR;
3. caricamento della suite `flow.test.yaml`;
4. simulazione di tutti i test con mock HTTP in-process.

La simulazione riscrive le dependency verso mock locali e non invia richieste agli URL `.example.invalid` presenti nei template. Non usa credenziali OAuth2 o file TLS downstream.

Solo dopo il superamento di questi controlli vengono scritti i file di progetto. La scrittura utilizza file temporanei e rename atomico per ciascun artefatto. Prima della scrittura viene verificata la presenza di tutti i file di destinazione, così da evitare sovrascritture parziali dovute a conflitti preesistenti.

## Personalizzazione

Gli URL `*.example.invalid` sono placeholder non risolvibili e devono essere sostituiti con gli endpoint autorizzati. OAuth2 outbound resta opzionale per dependency: i template non impongono autenticazione globale. Le credenziali non devono essere inserite nella DSL; utilizzare i riferimenti a variabili d'ambiente già supportati dal runtime.
