# FlowRuntime Execution Engine — v0.3

Stato: **CEL `when` e Parallel Executor implementati nel percorso verticale YAML → compiler → IR → engine**.

## 1. Confini architetturali

```text
flow.yaml
  -> config.Load / config.Validate
  -> compiler.Compile
       -> CEL parse + check + program build
       -> config model -> DSL-neutral IR
  -> ir.Program (immutabile, condiviso)

HTTP request
  -> httpserver dispatch
  -> engine.Execute(ir.Workflow)
       -> condition evaluator (CEL)
       -> StepExecutor registry
            -> call
            -> transform
            -> parallel
       -> response
```

`internal/engine` non importa `config`, YAML o il parser CEL. L'IR espone soltanto l'interfaccia `ir.Expression`; l'implementazione CEL è isolata in `internal/celx`. Un frontend alternativo può produrre un'altra implementazione di `ir.Expression` senza modificare il motore.

## 2. CEL

- Libreria: `cel.dev/cel-go v0.33.2`.
- Variabili: `request` e `steps`, entrambe dinamiche per supportare JSON arbitrario.
- `request`: `path`, `query`, `header`, `body`.
- `steps`: mappa step ID → `status`, `headers`, `body`, `skipped`.
- Nessuna funzione host custom, clock, I/O, environment o accesso a filesystem.
- Le funzioni standard CEL sono disponibili.
- Il compiler costruisce l'ambiente, compila/type-checka ogni `when`, richiede output `bool` e inserisce il programma compilato nell'IR.
- Il programma CEL è immutabile/thread-safe e viene riutilizzato fra richieste.

Limiti applicati:

| Limite | Valore |
|---|---:|
| Lunghezza sorgente | 2.048 byte |
| Profondità espressione | 64 |
| Nodi AST | 256 |
| Costo runtime CEL | 10.000 unità |

`when: false` non invoca l'executor e memorizza `StepResult{Skipped:true, Status:0, Body:nil}`. Un errore di valutazione è `FLOW_EXPRESSION_ERROR`, non viene convertito in `false`.

## 3. Parallel Executor

Forma DSL:

```yaml
- id: lookups
  parallel:
    timeout: 3s           # opzionale; sempre subordinato al workflow timeout
    maxConcurrency: 2     # default 8, massimo 32
    steps:
      - id: customer
        call: { dependency: customer, method: GET, path: "/customers/${request.body.customerId}" }
      - id: product
        call: { dependency: inventory, method: GET, path: "/products/${request.body.productId}" }
```

Semantica:

1. Il parent `when`, se presente, viene valutato prima di avviare il gruppo.
2. Il motore crea un context figlio cancellabile; se configurato, applica un timeout specifico del gruppo.
3. Ogni branch riceve una copia dello snapshot dei risultati precedenti al gruppo. Le map dei risultati non sono condivise fra goroutine.
4. I branch sono schedulati con un semaphore bounded. `maxConcurrency` vale per singolo gruppo e per singola richiesta.
5. Il primo errore cancella il context del gruppo. Gli altri branch ricevono la cancellazione attraverso `context.Context`; il motore attende comunque tutti i goroutine (join all-complete).
6. Se un branch fallisce, il gruppo fallisce e non pubblica risultati parziali. Errori di cancellazione causati dal fail-fast non sostituiscono l'errore originario.
7. In caso di successo, i risultati figli vengono pubblicati in `steps.<childId>` e in `steps.<groupId>.body.<childId>`, con campi `status`, `headers`, `body`, `skipped`.

Vincoli v0.3:

- massimo 64 branch per gruppo;
- `maxConcurrency` da 1 a 32; 0/omesso significa 8;
- nested parallel non supportato;
- dentro i branch sono ammessi solo `call` e `transform`, con `when` opzionale;
- `return` e `script` non sono ammessi nei branch;
- gli ID dei figli condividono il namespace dell'intero endpoint;
- i branch non possono leggere risultati di altri branch dello stesso gruppo.

Il parallelismo è per operazioni indipendenti. La cancellazione di una richiesta HTTP non garantisce che il server upstream non abbia già applicato l'operazione: non esiste rollback o compensazione. Evitare fan-out paralleli di scritture che richiedono atomicità.

## 4. Timeout e errori

- Il workflow conserva la deadline endpoint (default 30s).
- Il timeout gruppo, se specificato, è annidato sotto il workflow.
- Ogni `call` mantiene il timeout dependency (default 5s), subordinato alla deadline più restrittiva.
- Timeout gruppo: `FLOW_PARALLEL_TIMEOUT`.
- Errore branch: `FLOW_PARALLEL_EXECUTION_ERROR` con ID branch nella causa interna.
- Cancellazione workflow: `FLOW_EXECUTION_CANCELLED`.
- Deadline workflow: `FLOW_EXECUTION_TIMEOUT`.

## 5. Executor registry

`StepExecutor` resta il confine per l'esecuzione di un'azione. Gli executor sono registrati allo startup, devono essere concurrency-safe e devono rispettare la cancellazione del context: il join aspetta ogni executor e non può terminare forzatamente un executor non cooperativo. Il Parallel Executor usa lo stesso registry e invoca i child step in contesti indipendenti. L'IR non contiene tipi YAML né import di CEL-Go.

## 6. Test

Copertura aggiunta:

- compile CEL e rifiuto di condizioni non booleane/invalid;
- compilazione `when` in IR, anche nei branch;
- skip quando condizione falsa;
- valutazione CEL con dati request e risultati step precedenti;
- bounded concurrency e merge dei risultati;
- cancellazione di un branch fratello dopo errore e join del gruppo;
- validazione ID duplicati tra top-level e branch.

Comandi previsti in ambiente con accesso al proxy Go:

```bash
gofmt -w ./cmd ./internal
go mod tidy
go test ./...
go vet ./...
go build ./...
```

I risultati effettivamente ottenuti in questo ambiente sono registrati in `docs/TEST-STATUS.md`.

## 7. Non incluso

Starlark, retry/idempotency, circuit breaker, authn/authz, global concurrency budget fra richieste, durable execution, distributed tracing/metrics, nested parallel e static reference/type analysis completa restano fuori da v0.3.
