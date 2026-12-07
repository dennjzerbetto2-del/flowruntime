# FlowRuntime v1.0.0 — Fase 6.5

## Workflow Reliability & Recovery

Questa release aggiunge persistenza opzionale delle esecuzioni e recovery. Senza configurare `ExecutionStore`, il percorso di esecuzione resta quello in memoria introdotto nelle versioni precedenti.

### Funzionalità

- `ExecutionStore` come contratto di persistenza e `FileStore` per singolo processo.
- Journal JSON con request, risultati completati, step corrente, stato, tentativi e `RetryAt`.
- Checkpoint dopo ogni step top-level e ripresa con `Engine.Resume`.
- Recovery automatico dei record `running` e `interrupted` tramite `Engine.Recover`.
- Il server abilita il `FileStore` con `FLOW_EXECUTION_STORE_DIR` e tenta il recovery prima di aprire il listener.
- Fingerprint di workflow, dependency e sorgenti Starlark per impedire il resume con definizioni cambiate.
- Backoff retry persistito e chiave idempotenza stabile per call HTTP non idempotenti in modalità persistente.

### Confini

Il `FileStore` non offre lock distribuiti e non è adatto a più repliche. Per HA va implementato `ExecutionStore` con transazioni e lease/CAS. I record non sono cifrati: proteggere il filesystem e usare un adapter cifrato per dati sensibili. Il recovery non fornisce exactly-once: i downstream devono applicare la deduplicazione della chiave idempotenza.

### Validazione

I test di recovery sono stati aggiunti ma non eseguiti nell'ambiente di generazione per indisponibilità DNS verso `proxy.golang.org`. Consultare `TEST-STATUS.md` ed eseguire la suite completa prima di promuovere la release.
