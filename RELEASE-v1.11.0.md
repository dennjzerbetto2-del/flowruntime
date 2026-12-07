# FlowRuntime v1.11.0 — Fase 10.5: Template & Scaffolding

**Stato:** candidate, in attesa della validazione completa da parte dell'utente.  
**Baseline:** v1.10.0 validata.  
**CLI:** `FlowRuntime 1.11.0`.

## Obiettivo

Ridurre il tempo necessario per iniziare un nuovo progetto FlowRuntime con template eseguibili e contract test pronti.

## Funzionalità

- `flow init --list-templates`: elenca i template.
- `flow init --template rest-proxy --name catalog-api --dir ./catalog-api`.
- `flow init --template multi-service --name order-aggregator --dir ./order-aggregator`.
- `flow init --template retry --name payment-api --dir ./payment-api`.
- `--force` sovrascrive esplicitamente i file generati; senza questa opzione la generazione si interrompe se uno dei file esiste.
- Tutti i progetti includono `flow.yaml`, `flow.test.yaml` e `README.md`.

## Validazione della generazione

Prima della scrittura, FlowRuntime carica e compila `flow.yaml`, carica la suite e simula ciascun test con i mock in-process. La simulazione non contatta gli URL downstream dichiarati e non usa credenziali o materiale TLS configurato.

La scrittura usa file temporanei e rifiuta target già esistenti che siano symlink o file non regolari.

## Template inclusi

| Template | Scopo |
|---|---|
| `rest-proxy` | Endpoint REST che inoltra una richiesta a un downstream |
| `multi-service` | Fan-out parallelo verso due downstream e aggregazione della risposta |
| `retry` | Chiamata POST con retry limitato e idempotency key |

## Compatibilità e limiti

- Il comando `flow init` senza opzioni continua a generare il template `rest-proxy` nella directory corrente.
- DSL, runtime HTTP, execution store, autenticazione e schema PostgreSQL non cambiano.
- Nel template `retry`, l'idempotency key deve essere deduplicata dal servizio downstream: non è garantito exactly-once sugli effetti esterni.
- Gli URL `.example.invalid` sono segnaposto e devono essere sostituiti prima dell'esercizio reale.
- Nessuna modifica a Docker, immagini, Kubernetes, EKS, AWS o Helm: restano fuori perimetro.

## Verifiche da eseguire

```bash
go mod tidy
gofmt -w ./cmd ./internal

go test ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...

go run ./cmd/flowruntime version
go run ./cmd/flowruntime init --list-templates

rm -rf /tmp/flowruntime-scaffold-rest /tmp/flowruntime-scaffold-parallel /tmp/flowruntime-scaffold-retry
go run ./cmd/flowruntime init --template rest-proxy --name catalog-api --dir /tmp/flowruntime-scaffold-rest
go run ./cmd/flowruntime init --template multi-service --name order-aggregator --dir /tmp/flowruntime-scaffold-parallel
go run ./cmd/flowruntime init --template retry --name payment-api --dir /tmp/flowruntime-scaffold-retry

for d in /tmp/flowruntime-scaffold-rest /tmp/flowruntime-scaffold-parallel /tmp/flowruntime-scaffold-retry; do
  go run ./cmd/flowruntime validate --config "$d/flow.yaml"
  go run ./cmd/flowruntime test --config "$d/flow.yaml" --suite "$d/flow.test.yaml"
done
```

## Stato dei test

L'esecuzione dei test di release deve essere confermata dall'utente nell'ambiente Go del progetto. La build distribuita è una candidate e non va considerata validata fino al completamento dei controlli sopra.
