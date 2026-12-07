# Test status — FlowRuntime v1.10.0

## Stato: release candidate, non ancora validata

La v1.10.0 introduce l'Execution Inspector. In questo ambiente `gofmt -w ./cmd ./internal` è stato eseguito e `gofmt -l ./cmd ./internal` non segnala file non formattati.

L'esecuzione dei test Go non è stata completata: il Go module proxy (`proxy.golang.org`) non è raggiungibile da questo ambiente e diverse dipendenze non sono presenti nella cache locale. Non vengono quindi dichiarati superati test, build, vet o race detector.

## Verifiche da eseguire

```bash
go mod tidy
gofmt -w ./cmd ./internal

go test ./internal/engine ./cmd/flowruntime -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...

go run ./cmd/flowruntime version
```

Output atteso della versione: `FlowRuntime 1.10.0`.

## Verifica CLI con FileStore

Usare una directory già esistente contenente execution record prodotti da un runtime configurato con lo stesso `FLOW_EXECUTION_STORE_DIR`:

```bash
export FLOW_EXECUTION_STORE_DIR=/var/lib/flowruntime/executions
unset FLOW_EXECUTION_STORE_DSN

flow executions list
flow executions list --status failed --limit 20
flow executions list --workflow <workflow-name> --format json
flow executions show --id <execution-id>
flow executions show --id <execution-id> --format json
```

## Verifica CLI con PostgreSQL

Configurare il DSN già usato dal runtime. L'Inspector non esegue migrazioni e richiede solo accesso in lettura alla tabella esistente:

```bash
export FLOW_EXECUTION_STORE_DSN='postgres://flowruntime_reader:password@postgres:5432/flowruntime?sslmode=require'
unset FLOW_EXECUTION_STORE_DIR

flow executions list --limit 20 --format json
flow executions show --id <execution-id> --format json
```

Il test d'integrazione `TestPostgresStoreLeaseProtocolIntegration` verifica anche la query `List` quando `FLOW_TEST_POSTGRES_DSN` è configurata.
