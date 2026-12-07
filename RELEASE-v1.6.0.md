# FlowRuntime v1.6.0 — Fase 7.5 Security Contracts & Test

## Stato

**Candidate da validare nell'ambiente di sviluppo.** Baseline: FlowRuntime v1.5.0, validata dall'utente. In questo ambiente sono passati `go test ./internal/auth ./internal/security -count=1` e `gofmt` sui file modificati. I test che compilano `internal/httpclient` e `internal/observability` non sono stati completati perché alcune dipendenze Go non sono in cache e `proxy.golang.org` non è raggiungibile per errore DNS/rete.

## Modifiche

- Contratti di sicurezza esplicitati e mappati ai test automatici.
- OIDC discovery/JWKS non seguono redirect, anche con un client HTTP personalizzato; il client viene copiato per non modificare l'istanza del chiamante.
- La validazione DNS rifiuta l'intero answer set se anche un solo IP è proibito, evitando bypass tramite risposte miste o ordine delle risposte.
- Test di regressione per redirect OIDC, bearer oltre il limite, DNS mixed-answer, downgrade HTTPS, errori OAuth2 e redazione di attributi strutturati.

## Compatibilità e limiti

- DSL e configurazione v1.5.0 invariate.
- OAuth2 outbound rimane opzionale per dependency; la fase Token & Credential Lifecycle resta saltata.
- I test simulati non certificano un provider OIDC/OAuth2 reale né l'infrastruttura di rete aziendale.
- Nessuna modifica AWS/IAM/VPC/EKS: infrastruttura e policy di rete restano gestite da Ops.

## Documentazione

- `docs/PHASE-7.5-SECURITY-CONTRACTS-TESTS.md`
- `docs/PHASE-7.4-SECURE-LOGGING-ERROR-REDACTION.md`
- `README.md`
- `CHANGELOG.md`
