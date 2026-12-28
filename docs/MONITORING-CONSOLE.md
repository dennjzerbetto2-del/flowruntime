# Console di monitoraggio

La console web integrata nel binario Go permette di osservare un'istanza del
runtime e conoscere i flow caricati. In modalità base è di sola lettura e
non richiede un database. Configurando il catalogo SQLite o PostgreSQL,
abilita anche l'editor YAML amministrativo e l'attivazione delle bozze.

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
autenticazione Basic. Con il catalogo abilitato la password concede anche
accesso amministrativo al testo YAML e alla pubblicazione dei flow: non
condividerla con utenti che devono solo monitorare. La password è verificata con PBKDF2-HMAC-SHA256,
salt casuale e 600.000 iterazioni; sono ammesse al massimo quattro verifiche
contemporanee (HTTP 503 in caso di saturazione). Le API JSON read-only sono `GET /api/requests`
e `GET /api/flows`. Non pubblicarla direttamente su HTTP: per accesso da
un'altra macchina è necessario un tunnel autenticato oppure un proxy HTTPS
gestito da Ops. Nessun segreto va salvato nel repository.


## Editor YAML, catalogo e reload

### Configurazione

Scegli un solo database dedicato al catalogo delle configurazioni:

```bash
# SQLite persistente: directory privata già esistente
export FLOW_CONFIG_STORE_SQLITE=./flow-config.sqlite
export FLOW_CONFIG_STORE_KEY=catalog-demo

# In alternativa PostgreSQL (DSN fornito dal gestore dei segreti):
# export FLOW_CONFIG_STORE_DSN=...
# export FLOW_CONFIG_STORE_KEY=catalog-demo

# Impostare FLOW_MONITOR_PASSWORD, quindi avviare:
go run ./cmd/flowruntime dev --config examples/multi-file/flow.yaml --monitor-address 127.0.0.1:8081
```

| Variabile | Uso |
|---|---|
| `FLOW_CONFIG_STORE_SQLITE` | Percorso del DB SQLite (non usare `:memory:` per persistenza) |
| `FLOW_CONFIG_STORE_DSN` | Connessione PostgreSQL; alternativa a SQLite |
| `FLOW_CONFIG_STORE_KEY` | Chiave catalogo, default `default`; usare una chiave separata per ogni servizio |

La tabella `flowruntime_config_catalog` è creata se assente. Su PostgreSQL
Ops può predisporla con `migrations/002_flowruntime_config_catalog.sql`.
Il ruolo applicativo necessita di SELECT, INSERT e UPDATE. Usare TLS con
verifica del certificato su connessioni remote. Non salvare i DSN nel codice.
I file SQLite nuovi hanno permessi 0600; usare una directory privata e
verificare i permessi di file esistenti. Il catalogo è indipendente dallo
store delle execution.

Al primo avvio, il runtime importa il manifest e i file in `flowFiles` come
revisione 1 (bozza e attiva), dopo validazione/compilazione. Successivamente
carica **la revisione attiva dal DB**, anche se il file YAML iniziale non è
più presente; la directory configurata deve restare accessibile per eventuali
script Starlark, che rimangono file esterni. I file YAML originali non vengono
modificati. Un diverso catalogo parte da una nuova importazione. I comandi CLI
`validate`, `dry-run`, `test`, `simulate` continuano a usare i file locali.

### Salvataggio e attivazione

1. Aprire la console e scegliere il file YAML nell'editor. Aggiungere/rimuovere
   frammenti se necessario, aggiornando i riferimenti `flowFiles` nella radice.
2. **Salva bozza** mantiene il testo esatto (commenti inclusi) nel database
   senza modificare il runtime. Anche YAML ancora incompleti possono essere
   salvati. Dimensioni massime: 64 file, 1 MiB per file, 4 MiB complessivi.
3. **Valida e attiva bozza** compila l'intero bundle e, solo se valido e
   compatibile con le risorse di avvio, aggiorna atomicamente la revisione
   attiva e il router. Le nuove chiamate usano il nuovo flow, quelle già
   partite conservano la versione precedente.
4. Se la validazione fallisce, la bozza rimane nel database e la revisione
   attiva non cambia. Le modifiche concorrenti sono protette confrontando
   il numero di revisione (HTTP 409 in caso di conflitto).

La console mostra la revisione della bozza, quella attiva nel database e
quella applicata dalla replica locale. Non è previsto il broadcast automatico
alle altre repliche. Usare un singolo runtime amministrativo per catalogo;
eventuali repliche devono applicare la stessa revisione in modo coordinato.
Il catalogo conserva bozza e snapshot attivo, non uno storico illimitato.

**Limiti:** questa prima versione ricarica endpoint/workflow, mantenendo
invariati service, version, listener, runtime e dipendenze/trasporti.
Le modifiche a queste impostazioni richiedono una configurazione di avvio
separata (ad esempio importare il manifest aggiornato in una nuova chiave).
Se la persistenza delle execution è attiva, il reload viene rifiutato per
non alterare il registro dei workflow usato dalla recovery. È possibile
salvare la bozza anche in questo caso, ma non attivarla a caldo. Gli script
Starlark non sono inclusi nel catalogo; conservarli separatamente.

### API e sicurezza

Tutte le API richiedono le credenziali Basic del monitor:

- `GET /api/config`: bozza, attiva e revisione applicata.
- `PUT /api/config`: `{"expectedRevision":1,"bundle":{"root":"flow.yaml","files":{"flow.yaml":"..."}}}`
- `POST /api/config/reload`: `{"expectedRevision":2}`

Le mutazioni richiedono JSON, intestazione `X-FlowRuntime-Editor: 1` e
origini browser same-origin (nessun CORS, nessuna fiducia negli header
forwarded). Usare preferibilmente il listener di loopback tramite tunnel
autenticato; un proxy che termina TLS deve mantenere compatibile l'origine.
Le risposte non sono memorizzabili nella cache. Il testo YAML grezzo è
accessibile solo alle credenziali del monitor amministrativo. Usare
variabili d'ambiente/riferimenti a segreti; non inserire credenziali letterali
nei file YAML che verranno salvati nel database e nei backup.
