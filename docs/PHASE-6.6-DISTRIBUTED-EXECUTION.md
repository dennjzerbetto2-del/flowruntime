# FlowRuntime v1.1.0 — Fase 6.6: Distributed Execution & Coordination

## Obiettivo

Portare le esecuzioni persistenti da un singolo processo a più repliche che condividono un journal PostgreSQL. Il coordinamento non dipende dalla memoria locale del pod.

## Componenti

- `ExecutionStore`: contratto base già introdotto in v1.0.0.
- `CoordinatedExecutionStore`: estensione con `CreateAndClaim`, `Claim`, `Renew`, `Release` e `SaveWithLease`.
- `PostgresStore`: implementazione PostgreSQL su `database/sql`, con driver pgx registrato nel binario.
- Lease: proprietario, scadenza e fencing token monotono per ogni esecuzione.
- Recovery worker: scansione periodica delle esecuzioni `running`/`interrupted` con lease assente o scaduto.

## Semantica di coordinamento

1. `Execute` crea il record e acquisisce il primo lease in un singolo `INSERT` atomico.
2. `Resume` carica il record, verifica workflow fingerprint e acquisisce il lease con un `UPDATE` atomico che richiede record non completato e lease assente/scaduto.
3. Il worker rinnova il lease ogni terzo della durata configurata.
4. Ogni checkpoint passa da `SaveWithLease`, che verifica ID, owner, fencing token e lease non scaduto nella stessa istruzione SQL.
5. Un worker che perde il lease cancella il contesto dell'esecuzione e non può più scrivere checkpoint.
6. Al termine, il worker rilascia il lease. In caso di crash il lease scade e un'altra replica può acquisire un token superiore.

Il fencing protegge il journal: un worker vecchio non può sovrascrivere lo stato persistito dopo che un worker nuovo ha acquisito un token più alto. Non può annullare una chiamata HTTP già inviata a un servizio downstream. Per evitare duplicazioni degli effetti esterni restano necessarie le chiavi `Idempotency-Key` e la deduplicazione downstream.

## Schema PostgreSQL

La migrazione è in `migrations/001_flowruntime_executions.sql`. `PostgresStore.Migrate` esegue le stesse istruzioni, ma è preferibile applicare la migrazione con un'identità deployment dotata di DDL e mantenere il ruolo runtime limitato a `SELECT`, `INSERT`, `UPDATE` sulla tabella.

Campi principali:

- `execution_id`: chiave primaria.
- `record`: journal JSONB completo.
- `lease_owner`, `lease_until`: proprietà e scadenza.
- `fencing_token`: generazione monotona dell'ownership.
- `status`, `created_at`, `updated_at`: indicizzazione e diagnostica.

## Configurazione server

```bash
export FLOW_EXECUTION_STORE_DSN='postgres://flowruntime:password@postgres:5432/flowruntime?sslmode=require'
export FLOW_EXECUTION_WORKER_ID='flowruntime-worker-unique-id' # opzionale
export FLOW_EXECUTION_LEASE_DURATION=30s
export FLOW_EXECUTION_RECOVERY_INTERVAL=5s

# Solo se il processo dispone dei privilegi DDL:
export FLOW_EXECUTION_STORE_AUTO_MIGRATE=true
```

Variabili:

| Variabile | Default | Significato |
|---|---:|---|
| `FLOW_EXECUTION_STORE_DSN` | vuoto | DSN PostgreSQL; abilita il journal distribuito |
| `FLOW_EXECUTION_STORE_DIR` | vuoto | Journal FileStore locale; mutuamente esclusivo con DSN |
| `FLOW_EXECUTION_STORE_AUTO_MIGRATE` | `false` | Esegue schema migration all'avvio |
| `FLOW_EXECUTION_WORKER_ID` | generato | Identità del processo worker |
| `FLOW_EXECUTION_LEASE_DURATION` | `30s` | Durata lease, minimo `1s` |
| `FLOW_EXECUTION_RECOVERY_INTERVAL` | `5s` | Frequenza di scansione recovery, deve essere positiva |
| `FLOW_EXECUTION_RECOVERY_CONCURRENCY` | `8` | Numero massimo di resume simultanei per replica (1–256) |

Il binario include il driver `pgx` per `database/sql`. Il server verifica la connessione all'avvio. Se auto-migrate è disabilitato, lo schema deve essere già stato applicato.

## Recovery worker

Ogni replica esegue una scansione iniziale e poi periodica. La query di recovery restituisce solo record `running`/`interrupted` senza lease attivo. Più worker possono leggere la stessa riga durante una race; l'`UPDATE` atomico di `Claim` garantisce che un solo worker acquisisca il lease. Gli altri saltano l'esecuzione già reclamata.

Le esecuzioni `failed` non vengono riavviate automaticamente. Restano disponibili per un'azione esplicita tramite `Engine.Resume`.

## Compatibilità e limiti

- `FileStore` resta compatibile, ma è single-process e non implementa lease distribuiti.
- `PostgresStore` è il backend da usare quando più repliche condividono esecuzioni.
- Il lease è per execution ID, non è un lock globale del workflow: esecuzioni diverse procedono in parallelo.
- I checkpoint restano a granularità top-level; un gruppo `parallel` incompleto viene rieseguito come unità, come in v1.0.0.
- `RetryAt` e contatori persistenti sopravvivono al riavvio; il worker riprende rispettando il backoff salvato.
- `record` contiene request, headers e risultati: usare TLS, credenziali least-privilege, cifratura storage e retention coerente con i dati trattati.
- La garanzia è *at-least-once* verso i servizi esterni, non exactly-once.

## Test aggiunti

- Esclusività di claim tra worker.
- Incremento del fencing token dopo la scadenza.
- Rifiuto di checkpoint da parte del worker con token obsoleto.
- Due istanze Engine che tentano di riprendere la stessa execution: la seconda non può acquisire il lease.

I test d'integrazione con PostgreSQL reale devono essere eseguiti in ambiente CI/deployment dotato di PostgreSQL. La suite locale senza database verifica il coordinamento tramite store concorrente in memoria.
