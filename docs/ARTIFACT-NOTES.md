# Artifact notes — FlowRuntime v1.0.0

## Fase 6.5

- Baseline di partenza: v0.9.1, validata dall'utente con `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...` e CLI `validate`.
- Implementati journal delle esecuzioni, checkpoint top-level, resume, recovery all'avvio e retry con backoff persistito.
- `FileStore` è limitato a singolo processo/singola replica; HA/multi-replica recovery resta fuori scope.
- Il perimetro AWS/IAM/VPC/EKS resta in carico a Ops; il pacchetto contiene solo runtime, CLI, configurazione, test ed esempi applicativi.
- La nuova suite v1.0.0 non è stata eseguita in questo ambiente perché il DNS verso `proxy.golang.org` non è disponibile. Consultare `docs/TEST-STATUS.md`.

## Storico Fase 6.4

- La baseline v0.9.1 corregge la propagazione di `FLOW_PARALLEL_DEPTH_EXCEEDED` attraverso i gruppi parallel annidati.
- La v0.9.1 è stata confermata dall'utente con test engine, `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...` e `flow validate` sull'esempio nested parallel.
