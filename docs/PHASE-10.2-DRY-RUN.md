# FlowRuntime – Fase 10.2: Static Dry-run

## Obiettivo

Ispezionare il piano di un workflow prima dell'esecuzione, dalla CLI, senza avviare il runtime e senza contattare i sistemi downstream.

## Utilizzo

Mostra il piano di tutti gli endpoint:

```bash
flow dry-run --config flow.yaml
```

Output JSON, adatto a editor e pipeline CI:

```bash
flow dry-run --config flow.yaml --format json
```

Filtra un endpoint specifico (i due argomenti sono obbligatori insieme):

```bash
flow dry-run --config flow.yaml --method POST --path /orders
```

## Informazioni incluse

- servizio e versione della configurazione;
- endpoint, workflow e timeout;
- step e tipo di azione, anche nei gruppi parallel annidati;
- indicazione di condizioni `when`;
- per le chiamate: dependency, metodo, path DSL e numero massimo di tentativi;
- per i gruppi parallel: concorrenza, error policy e step figli;
- per le dependency: timeout, presenza/assenza OAuth2 e presenza di HTTPS o di una configurazione TLS esplicita.

Le route sono ordinate per path e method; le dependency per nome. L'output JSON è indentato e deterministico.

## Garanzie e limiti

`dry-run` è una modalità **statica**: carica e compila la configurazione e descrive l'IR risultante. Non esegue trasformazioni, script, condizioni CEL o step; non risolve espressioni con dati di richiesta; non invia chiamate HTTP; non inizializza client OAuth2/TLS; non apre l'Execution Store e non crea checkpoint.

Per evitare divulgazioni accidentali, il piano non include URL downstream, valori di credenziali, nomi delle variabili d'ambiente delle credenziali, path di certificati/chiavi, header, body o valori runtime. Il path di una call è il template dichiarato nella DSL, non un URL risolto.

Questa modalità non simula risposte downstream. La simulazione con stub resta distinta dal dry-run statico e non è inclusa in questa release. Per testare risposte mock e aspettative HTTP usare `flow test` con una suite `flow.test.yaml`.

## Compatibilità e perimetro

- Nessuna modifica al DSL, IR, HTTP API, execution engine o persistence store.
- Nessuna nuova dipendenza Go.
- Nessuna modifica a Docker, immagini container, EKS, Kubernetes o Helm: restano nel perimetro Ops o nelle fasi future concordate.

## Test

```bash
gofmt -w ./cmd ./internal
go test ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime dry-run --config examples/nested-parallel/flow.yaml
go run ./cmd/flowruntime dry-run --config examples/nested-parallel/flow.yaml --format json
```
