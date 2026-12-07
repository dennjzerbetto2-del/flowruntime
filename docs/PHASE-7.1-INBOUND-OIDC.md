# FlowRuntime v1.3.0 — Fase 7.1: Inbound JWT/OIDC Authentication

## Obiettivo

Autenticare le richieste REST dirette agli endpoint applicativi di FlowRuntime tramite access token JWT emessi da un provider OIDC. L'autenticazione avviene prima dell'esecuzione del workflow. La fase non introduce ancora autorizzazione per singolo endpoint o policy basate su ruoli: quelle richiedono una fase successiva.

## Configurazione

L'autenticazione è opzionale per mantenere la compatibilità dei deployment esistenti. Abilitarla con variabili d'ambiente:

```bash
FLOW_AUTH_ENABLED=true
FLOW_AUTH_ISSUER=https://identity.example.com/realms/platform
FLOW_AUTH_AUDIENCE=flowruntime-api
FLOW_AUTH_REQUIRED_SCOPES=flow.invoke,orders.write
```

`FLOW_AUTH_ENABLED` accetta soltanto `true` o `false` (case-insensitive); un valore diverso interrompe l'avvio. Quando abilitata, issuer e audience sono obbligatori. L'issuer deve essere HTTPS. FlowRuntime carica `/.well-known/openid-configuration`, verifica che l'issuer pubblicato corrisponda esattamente a quello configurato e scarica il JWKS da un `jwks_uri` HTTPS.

`FLOW_AUTH_REQUIRED_SCOPES` è opzionale; accetta scope separati da virgola o spazi. Se configurati, tutti gli scope richiesti devono essere presenti nel claim `scope` o `scp`.

## Validazione JWT

- Accetta esclusivamente firma `RS256` con chiave RSA pubblicata nel JWKS.
- Richiede `kid`, `iss`, `sub`, `aud` ed `exp`.
- Verifica issuer, audience (stringa o array), scadenza, `nbf` e `iat` quando presenti.
- Applica 30 secondi di clock skew.
- Accetta chiavi RSA con modulus di almeno 2048 bit.
- Cache JWKS per 15 minuti; se arriva un `kid` sconosciuto, aggiorna il JWKS prima di rifiutare il token, con cooldown di 30 secondi per limitare refresh indotti da richieste malevole.
- Discovery/JWKS usano HTTPS, timeout HTTP di 5 secondi, redirect disabilitati e risposta massima di 1 MiB.
- Il token Bearer è limitato a 16 KiB.

Il runtime fallisce all'avvio se discovery o caricamento iniziale JWKS non riescono. Un token non valido produce HTTP 401 con `WWW-Authenticate: Bearer`; non vengono esposti dettagli crittografici al chiamante.

## Middleware e confini

- Sono protetti gli endpoint applicativi, le route non trovate, `/metrics` e `/debug/executions`.
- Soltanto `/health/live` e `/health/ready` restano pubblici per le probe Kubernetes.
- Il principal autenticato (subject, scope e claims) è disponibile nel context Go tramite `auth.FromContext`.
- L'header `Authorization` viene rimosso dalla copia della request passata al router: il bearer token non è disponibile alle espressioni DSL e non può essere inoltrato accidentalmente alle dependency tramite header mapping.
- L'identità non è ancora esposta alle espressioni CEL e non esiste ancora autorizzazione RBAC/ABAC per endpoint. La presenza di scope richiesti applica un requisito comune a tutte le route protette.

## Compatibilità e rollout

- Default `FLOW_AUTH_ENABLED` vuoto/false: comportamento legacy senza autenticazione.
- Per attivare in produzione, configurare issuer e audience sul deployment e coordinare con Ops la reachability HTTPS verso discovery/JWKS. Nessuna policy IAM, rete, VPC, EKS o CloudFormation è aggiunta al repository applicativo.
- Per rollout progressivo usare prima un ambiente di test e verificare token di servizio, audience, scope, rotazione chiavi e probe health.
- In produzione usare issuer HTTPS attendibile, audience dedicata all'API, scope minimi e sincronizzazione NTP dei nodi.

## Limiti

- Solo RSA/RS256 in questa tranche; ES256/EdDSA e introspection OAuth2 non sono inclusi.
- Il runtime non implementa login, emissione token, refresh token o gestione utenti: questi restano responsabilità dell'Identity Provider.
- Nessuna autorizzazione per route/ruolo/tenant; autenticazione e autorizzazione sono concetti distinti.
- JWKS viene caricato all'avvio e aggiornato su scadenza cache o `kid` sconosciuto; se l'IdP non è raggiungibile all'avvio, il processo non parte.
- Con autenticazione disabilitata, il runtime mantiene il comportamento preesistente: la protezione deve essere attivata esplicitamente nel deployment.

## Test e criteri di accettazione

- Firma RS256 valida e issuer/audience/exp/nbf/iat verificati.
- Rifiuto di token malformati, scaduti, con firma errata, audience errata, `kid` sconosciuto o scope richiesti mancanti.
- Middleware risponde 401 senza Bearer e accetta token valido.
- Health live/ready restano accessibili senza token; metrics/debug richiedono autenticazione.
- Bearer rimosso dalla request inoltrata al router.
- `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...` e CLI validate da eseguire nell'ambiente di sviluppo.
