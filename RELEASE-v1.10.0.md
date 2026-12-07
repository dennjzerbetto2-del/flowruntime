# FlowRuntime v1.10.0 — Fase 10.4: Execution Inspector

## Novità

La CLI introduce `flow executions list` e `flow executions show` per consultare il journal persistente.

```bash
flow executions list
flow executions list --status failed --limit 20
flow executions list --workflow create-order --format json
flow executions show --id <execution-id>
flow executions show --id <execution-id> --format json
```

L'Inspector supporta `FileStore` e `PostgresStore`, filtri per stato/workflow e paginazione `limit`/`offset`. L'ordinamento è dal record più recente al più vecchio.

## Sicurezza e operatività

- Output limitato a metadati, stato step, status HTTP, tentativi, retryAt e codici errore stabili.
- Request, header, body, risultati degli step, cookie e credenziali non vengono esposti.
- Comandi read-only: nessun workflow viene eseguito, nessun checkpoint viene modificato, nessuna lease viene acquisita e nessuna migrazione viene applicata.
- Per PostgreSQL sono usate query `SELECT`; per FileStore la directory deve esistere e non viene creata o modificata nei permessi.

## Compatibilità

- `ExecutionStore` e formato journal invariati; introdotta l'interfaccia opzionale `ExecutionQueryStore`.
- Nessuna modifica DSL, API HTTP o schema PostgreSQL.
- Nessun lavoro Docker, immagini, AWS, EKS, Kubernetes o Helm.

## Stato

Release candidate: eseguire i test Go completi, incluso il test PostgreSQL con `FLOW_TEST_POSTGRES_DSN` se disponibile, e i comandi CLI documentati prima di dichiarare la release validata.
