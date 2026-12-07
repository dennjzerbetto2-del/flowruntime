# Fase 10.4 — Execution Inspector

## Obiettivo

Consultare le esecuzioni già persistite da FlowRuntime per supportare diagnosi e recovery, senza avviare workflow, modificare checkpoint o richiedere una configurazione applicativa DSL.

## Comandi

L'Inspector usa lo stesso store configurato per il runtime. Configurare esattamente una delle seguenti variabili:

```bash
# FileStore: sviluppo e single replica
export FLOW_EXECUTION_STORE_DIR=/var/lib/flowruntime/executions

# Oppure PostgreSQL: deployment multi replica
export FLOW_EXECUTION_STORE_DSN='postgres://flowruntime:password@postgres:5432/flowruntime?sslmode=require'
```

Elencare le esecuzioni, ordinate dalla più recente:

```bash
flow executions list
flow executions list --status failed
flow executions list --workflow create-order --limit 20
flow executions list --status interrupted --limit 100 --offset 100 --format json
```

Consultare un'esecuzione specifica:

```bash
flow executions show --id <execution-id>
flow executions show --id <execution-id> --format json
```

Stati ammessi: `running`, `interrupted`, `failed`, `completed`. Il limite predefinito è 50 record; il massimo è 500. `--offset` è zero-based.

## Dati esposti

- ID, workflow, stato, hash del workflow e timestamp di creazione/aggiornamento.
- Step completati, step corrente, stato skipped, status HTTP, numero tentativo e `retryAt` persistito.
- Codice errore stabile, se presente.

## Confine di sicurezza

L'Inspector non stampa request, body, header, cookie, response body, risultati degli step o credenziali. Il testo dell'errore viene esposto solo se corrisponde a un codice stabile `FLOW_*`; valori non conformi diventano `FLOW_INTERNAL_ERROR`.

Il comando è read-only: non acquisisce lease, non chiama `Resume`/`Recover`, non modifica record e non applica migrazioni. Con PostgreSQL usa solo query `SELECT`; l'utente DB può quindi essere limitato ai privilegi di lettura. Per `FileStore` viene aperta una directory esistente senza crearla né cambiarne i permessi.

## Persistenza e compatibilità

`ExecutionQueryStore` è un'interfaccia opzionale che estende `ExecutionStore`. `FileStore` e `PostgresStore` la implementano; i custom store preesistenti non sono obbligati a implementarla. Non vengono modificati schema PostgreSQL, formato JSON dei journal, DSL o API HTTP.

## Limiti

- La lista è paginata con `limit`/`offset`; non è previsto un conteggio globale separato.
- Il journal conserva checkpoint top-level: l'Inspector non ricostruisce una timeline evento-per-evento né mostra il contenuto dei risultati.
- I dettagli di lease/fencing non fanno parte di `ExecutionRecord` e non vengono esposti.
- Per `FileStore`, la lista richiede la scansione dei file JSON presenti nella directory; per grandi volumi è preferibile PostgreSQL.
- L'Inspector non sostituisce retention, backup, cifratura del volume o controllo degli accessi al database.

## Test

La suite include test su filtri, ordinamento, paginazione, limiti, directory mancante e redazione dei dati. Il test d'integrazione PostgreSQL verifica anche la query di lista quando `FLOW_TEST_POSTGRES_DSN` è configurata.
