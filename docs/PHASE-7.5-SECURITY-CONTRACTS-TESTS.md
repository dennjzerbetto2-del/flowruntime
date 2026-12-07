# Fase 7.5 – Security Contracts & Test

## Obiettivo

Rendere verificabili i confini di sicurezza introdotti nelle fasi 6.7, 7.1, 7.2 e 7.4 attraverso contratti e test di regressione. La fase non aggiunge nuovi meccanismi di autenticazione, non introduce token lifecycle e non modifica il perimetro AWS gestito da Ops.

## Contratti verificati

| Area | Contratto | Verifica automatica |
|---|---|---|
| Inbound JWT/OIDC | Solo RS256 con chiave RSA di almeno 2048 bit; issuer, audience, scadenza e scope devono corrispondere | Test validazione JWT positivi e negativi |
| Inbound JWT/OIDC | Token malformati, scaduti, con audience errata o scope mancante sono rifiutati senza riflettere il token nella risposta | Test validator e middleware |
| Inbound JWT/OIDC | Authorization Bearer viene rimosso prima dell'handler applicativo; liveness/readiness restano pubblici | Test middleware |
| OIDC discovery/JWKS | Redirect HTTP non vengono seguiti, anche se il chiamante fornisce un `http.Client` con redirect permissivi | Test redirect discovery |
| OAuth2 outbound | L'autenticazione è per dependency; se `auth` manca, FlowRuntime non aggiunge un token | Test dependency senza auth |
| OAuth2 outbound | Client ID, client secret e body diagnostico del provider non sono inclusi negli errori restituiti | Test errore provider |
| Outbound SSRF | Loopback, private, link-local, reserved e metadata sono bloccati salvo eccezioni CIDR ammesse; tutti gli IP DNS devono rispettare la policy | Test IP, DNS e mixed-answer |
| Outbound redirect | Redirect cross-origin e downgrade HTTPS→HTTP non vengono seguiti | Test redirect |
| TLS outbound | TLS minimo 1.2; CA private e mTLS sono configurabili | Test transport TLS/mTLS |
| Logging | Chiavi sensibili, bearer, segreti in stringhe e attributi strutturati sono redatti | Test redacting handler |
| Errori HTTP | Errori applicativi non riflettono credenziali | Test risposta HTTP |

## Regole operative

- La rete VPN o privata non sostituisce l'autenticazione applicativa: la scelta resta esplicita per dependency.
- Nessun segreto deve essere inserito nella DSL o nei messaggi d'errore.
- Gli errori OAuth2 e OIDC devono esporre codici/stati generici, mai il body diagnostico grezzo del provider.
- Le eccezioni CIDR devono essere specifiche e approvate dal team Ops; FlowRuntime non crea né modifica rete, IAM, endpoint o risorse AWS.
- I test con `httptest` verificano il comportamento del runtime, non attestano la conformità o la disponibilità di un identity provider reale.

## Test locali

```bash
go test ./internal/auth ./internal/httpclient ./internal/httpserver ./internal/observability ./internal/security -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
```

I test di integrazione con un identity provider reale, con DNS controllato e con certificati aziendali devono essere eseguiti nell'ambiente di staging prima della promozione in produzione.
