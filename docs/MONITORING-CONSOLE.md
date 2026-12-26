# Console di monitoraggio

La console integrata nel binario Go è un'interfaccia web di sola lettura
per osservare un'istanza del runtime e conoscere i flow caricati. Non
richiede un frontend, un database o un collector aggiuntivo.

## Avvio

La console è disabilitata per impostazione predefinita. Imposta una
password robusta tramite il gestore dei segreti o, in sviluppo, leggila
senza scriverla nella cronologia della shell:

```bash
read -rsp 'Password console: ' FLOW_MONITOR_PASSWORD; echo
export FLOW_MONITOR_PASSWORD
go run ./cmd/flowruntime dev --config flow.yaml --monitor-address 127.0.0.1:8081
```

Apri `http://127.0.0.1:8081/` e accedi con nome utente `monitor` e la
password configurata. Il listener delle API applicative rimane separato.

| Impostazione | Default | Significato |
|---|---|---|
| `--monitor-address` / `FLOW_MONITOR_ADDRESS` | vuoto | Abilita la console sul listener di loopback specificato |
| `FLOW_MONITOR_PASSWORD` | nessuno | Password obbligatoria, da 12 a 1024 byte, se abilitata |
| `FLOW_MONITOR_CAPACITY` | `1000` | Numero massimo di richieste conservate in memoria (1–5000) |

Il flag prevale sulla variabile d'ambiente. Configurazioni di monitoraggio
non valide impediscono l'avvio quando la console è abilitata.
Anche l'avvio diretto del binario supporta `--monitor-address`.

## Dati e riservatezza

La console mostra le richieste recenti e quelle in corso con data, metodo,
route parametrizzata, identificativo, stato HTTP e durata, oltre alle
definizioni compilate dei flow, inclusi endpoint, workflow, step annidati e riferimenti relativi ai file del manifest.
Le informazioni strutturali non includono il contenuto delle richieste
e risposte, URL downstream, altri header o credenziali. Il request ID è
quello associato dal runtime alla richiesta (può provenire da `X-Request-ID`):
non inserirvi informazioni sensibili.

Il monitor registra il traffico arrivato al router applicativo, non le
richieste rifiutate dal middleware OIDC prima del router, né sonde
di salute/metriche o traffico prodotto dalla console stessa.

I dati sono locali alla replica, conservati in memoria con un limite
configurabile, e si azzerano al riavvio. Quando il buffer è pieno,
i record più vecchi vengono sostituiti; anche una richiesta ancora in corso
può uscire dal buffer se il traffico supera il limite. Non è un audit log
né un aggregatore per tutte le repliche; per storicizzazione e monitoraggio
distribuito restano disponibili gli strumenti di osservabilità già integrati.

## Accesso

Il listener accetta solo un indirizzo numerico di loopback, indipendentemente
dall'eventuale OIDC del servizio. Tutti gli endpoint della console richiedono
autenticazione Basic. La password è verificata con PBKDF2-HMAC-SHA256,
salt casuale e 600.000 iterazioni; sono ammesse al massimo quattro verifiche
contemporanee (HTTP 503 in caso di saturazione). Le API JSON read-only sono `GET /api/requests`
e `GET /api/flows`. Non pubblicarla direttamente su HTTP: per accesso da
un'altra macchina è necessario un tunnel autenticato oppure un proxy HTTPS
gestito da Ops. Nessun segreto va salvato nel repository.
