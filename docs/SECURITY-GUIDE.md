# Security guide

Questa guida riassume i controlli applicativi presenti in FlowRuntime v1.12.0. Non sostituisce threat modeling, revisione delle policy di rete o test di integrazione con l'Identity Provider e i sistemi downstream.

## Inbound JWT/OIDC

L'autenticazione inbound è opzionale per compatibilità. Per abilitarla:

```bash
export FLOW_AUTH_ENABLED=true
export FLOW_AUTH_ISSUER='https://identity.example.com/realms/platform'
export FLOW_AUTH_AUDIENCE='flowruntime-api'
export FLOW_AUTH_REQUIRED_SCOPES='flow.invoke'
```

Il runtime esegue discovery OIDC e verifica JWT RS256 con chiave RSA di almeno 2048 bit, issuer, audience, subject e claim temporali; gli scope richiesti sono opzionali. La cache JWKS gestisce scadenza e rotazione/refresh. I token Bearer hanno limite di dimensione; l'header Authorization viene rimosso prima che la richiesta raggiunga il workflow. `/health/live` e `/health/ready` restano pubblici; endpoint applicativi, `/metrics` e `/debug/executions` sono protetti quando l'autenticazione è attiva.

Non considerare l'autenticazione disabilitata come una scelta sicura per un servizio esposto: abilitarla o collocare il servizio dietro un gateway con controlli equivalenti.

## Outbound HTTP, DNS e SSRF

Ogni dependency usa una policy outbound. Il runtime risolve il nome, verifica l'intero insieme di IP e connette all'IP verificato per ridurre DNS rebinding. Loopback, link-local, unspecified, multicast, reti private e range special-use sono bloccati per default. Endpoint metadata cloud e destinazioni protette non sono derogabili.

Le eccezioni devono essere esplicite e ristrette:

```yaml
dependencies:
  legacy:
    baseURL: https://legacy.internal
    allowedCIDRs:
      - 10.20.4.0/24
```

I CIDR devono rappresentare solo la destinazione privata necessaria ed essere forniti/concordati con il team Ops. Non autorizzare intere reti per comodità. Applicare anche firewall e policy di rete: la policy applicativa non sostituisce i controlli infrastrutturali.

Redirect cross-origin e downgrade HTTPS sono bloccati; i redirect consentiti restano same-origin. Il client non eredita automaticamente proxy HTTP ambientali.

## Autenticazione outbound opzionale

L'assenza di `auth` su una dependency significa chiamata senza OAuth2. Questo è utile, ad esempio, per servizi interni raggiunti su VPN che non richiedono autenticazione applicativa. La rete privata non implica però che la chiamata sia automaticamente autorizzata.

Quando necessario, configurare OAuth2 Client Credentials per la singola dependency:

```yaml
dependencies:
  payment:
    baseURL: https://payments.example.com
    auth:
      type: oauth2-client-credentials
      tokenURL: https://identity.example.com/oauth2/token
      clientIDEnv: PAYMENT_CLIENT_ID
      clientSecretEnv: PAYMENT_CLIENT_SECRET
      scopes: [payments.write]
      audience: payments-api
```

Impostare `PAYMENT_CLIENT_ID` e `PAYMENT_CLIENT_SECRET` nell'ambiente di processo tramite il sistema di secret injection approvato. Non inserire i valori nei file YAML, negli script o nel repository. Non inoltrare manualmente il token a dependency diverse.

Il ciclo di vita avanzato/rotazione hot delle credenziali non è incluso come fase dedicata in questa release: gestire la rotazione tramite il processo operativo e riavvio/aggiornamento controllato del workload secondo le policy del deployment.

## TLS e mTLS

TLS è indipendente da OAuth2 e dalle allowlist CIDR:

```yaml
dependencies:
  partner:
    baseURL: https://partner.example.com
    tls:
      caFile: /run/secrets/partner-ca.pem
      certFile: /run/secrets/client.pem
      keyFile: /run/secrets/client-key.pem
      serverName: partner.example.com
```

TLS 1.2 è il minimo. `certFile` e `keyFile` devono essere configurati insieme per mTLS. Montare i file con permessi minimi e non includerli nell'archivio sorgente.

## Starlark

Gli script Starlark sono codice eseguito nel processo runtime. L'interprete non espone filesystem, rete, environment, clock o `load` e applica limiti di sorgente/input/output/istruzioni. Non dispone però di hard memory limit per thread. Distribuire solo script controllati e revisionati. Per script forniti da tenant o utenti non fidati usare un worker separato con isolamento di processo e limiti OS/cgroup.

## Logging, errori e dati

FlowRuntime redige Bearer token, password, client secret, API key e token in stringhe/URL e attributi log strutturati. Gli errori esterni vengono ridotti a codici stabili; i journal non conservano il testo grezzo della causa.

La redazione è una difesa aggiuntiva, non un motivo per registrare segreti. Evitare dati sensibili nei payload applicativi e nei messaggi custom. Proteggere storage e log con access control e retention appropriati.

## Execution Store e recovery

- FileStore: singolo processo/replica; JSON journal non cifrato. Proteggere il volume e limitarne accesso e retention.
- PostgresStore: coordinamento distribuito tramite lease e fencing. Usare TLS per la connessione DB e privilegi runtime minimi.
- Migrazioni: applicare `migrations/001_flowruntime_executions.sql` con identità DDL separata. `FLOW_EXECUTION_STORE_AUTO_MIGRATE=true` è disponibile ma non raccomandato come default in produzione.
- Fencing impedisce a worker obsoleti di aggiornare checkpoint protetti; non annulla una richiesta HTTP già inviata. Effetti downstream possono essere almeno-una-volta: implementare idempotenza/riconciliazione lato servizio chiamato.

## Checklist prima di staging/produzione

- [ ] Sostituire tutti gli URL `example.invalid` con destinazioni approvate.
- [ ] Definire allowlist CIDR minime con Ops; mantenere firewall/network policy.
- [ ] Abilitare JWT/OIDC inbound o usare un gateway equivalente.
- [ ] Configurare OAuth2 solo sulle dependency che lo richiedono; verificare le chiamate anonime autorizzate.
- [ ] Montare CA/certificati/chiavi e secret tramite secret manager/injection, mai nel repository.
- [ ] Verificare DNS, TLS/mTLS e token endpoint nell'ambiente di staging.
- [ ] Definire idempotency key e deduplicazione downstream per operazioni ritentabili.
- [ ] Proteggere journal, PostgreSQL, log, metriche e endpoint diagnostici.
- [ ] Eseguire test di integrazione e recovery con i sistemi reali.

## Responsabilità infrastrutturali

Dockerfile/immagini, registry, IAM, VPC/rete, endpoints, CloudFormation, provisioning e configurazione EKS sono gestiti da Ops. Questa guida descrive i contratti e i requisiti applicativi FlowRuntime; non fornisce manifest di deployment, Helm chart o provisioning infrastrutturale.
