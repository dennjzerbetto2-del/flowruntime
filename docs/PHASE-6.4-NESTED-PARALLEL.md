# FlowRuntime v0.9.1 — Fase 6.4: Nested Parallel

## Obiettivi

La fase introduce gruppi `parallel` annidabili, un budget di concorrenza condiviso per richiesta e una politica esplicita di gestione degli errori. CEL, Starlark, gli step sequenziali e i workflow senza parallel restano invariati.

## DSL

```yaml
runtime:
  maxConcurrentBranches: 64 # default 64, massimo 1024 per workflow

steps:
  - id: fanout
    parallel:
      maxConcurrency: 4       # limite locale del gruppo (default 8, massimo 32)
      errorPolicy: fail-fast  # default; alternativa continue-on-error
      timeout: 3s
      steps:
        - id: inventory
          parallel:
            maxConcurrency: 2
            steps:
              - id: availability
                transform:
                  value: { available: true }
              - id: price
                transform:
                  value: { amount: 19.5 }
```

La profondità massima è quattro gruppi `parallel` annidati. Ogni gruppo può avere al massimo 64 branch. Gli step `script` e `return` continuano a non essere ammessi all'interno dei gruppi parallel; gli step `call`, `transform` e `parallel` sono supportati.

## Budget condiviso

`runtime.maxConcurrentBranches` è un limite per singola esecuzione del workflow, condiviso da tutti i gruppi e livelli annidati. Il valore predefinito è 64 e il massimo configurabile è 1024. `parallel.maxConcurrency` resta un limite locale per gruppo.

Il token globale viene acquisito soltanto dai branch foglia. Un branch che contiene un gruppo annidato non trattiene un token mentre attende i propri figli: questa scelta evita il deadlock quando i gruppi padre saturano il budget condiviso.

Il budget dei branch è distinto da `runtime.maxConcurrentCalls`, che continua a limitare globalmente le chiamate HTTP upstream attraverso l'engine.

## Politiche di errore

- `fail-fast` (default): al primo errore di branch il gruppo cancella i branch fratelli e attende la loro terminazione. Il gruppo restituisce `FLOW_PARALLEL_EXECUTION_ERROR`.
- `continue-on-error`: il gruppo attende tutti i branch e restituisce un risultato parziale. Il risultato del gruppo ha status `207`; ciascun branch fallito ha status `500` e una proprietà `error` con `code` e `message`. Il risultato del branch fallito è disponibile anche tramite `${steps.<branch>.body.error.code}`.

Timeout del gruppo e cancellazione del workflow prevalgono su entrambe le politiche. Ogni branch deve rispettare il `context.Context`; il runtime attende la terminazione dei branch prima di completare il gruppo.

## Riferimenti ai risultati

I risultati dei gruppi annidati sono raggiungibili attraversando la struttura del body:

```text
${steps.fanout.body.inventory.body.availability.body.available}
```

I riferimenti tra branch fratelli restano vietati: tutti i branch dello stesso gruppo leggono lo snapshot precedente all'avvio del gruppo. L'analisi statica verifica i percorsi noti dei gruppi e dei branch annidati.

## Sicurezza e limiti

- Profondità massima: 4 gruppi parallel.
- Branch per gruppo: massimo 64.
- Concorrenza locale per gruppo: massimo 32.
- Budget condiviso per workflow: default 64, massimo 1024.
- Le cancellazioni sono propagate e il gruppo effettua sempre il join di tutti i branch avviati.
- Non viene introdotto alcun componente AWS o requisito infrastrutturale: il budget è gestito in memoria dal processo runtime.

## Verifica

```bash
go mod tidy
gofmt -w ./cmd ./internal
go test ./internal/config ./internal/compiler ./internal/engine -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime validate --config examples/nested-parallel/flow.yaml
```
