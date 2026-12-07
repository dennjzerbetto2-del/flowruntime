# FlowRuntime v1.4.0 — Fase 7.2 OAuth2 outbound opzionale

## Stato

**Validata dall'utente il 15 novembre 2026.** Sono stati eseguiti con esito positivo `go mod tidy`, `gofmt`, test mirati, `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...` e la validazione CLI su `examples/nested-parallel/flow.yaml`. Non è stato dichiarato un test end-to-end contro un identity provider OAuth2 reale.

## Contenuto

- Configurazione OAuth2 Client Credentials opzionale a livello di singola dependency.
- Nessun header Authorization generato quando `auth` è omesso.
- Credenziali lette da variabili d'ambiente referenziate in YAML.
- Token endpoint HTTPS con transport dedicato, TLS 1.2+, policy DNS/IP, allowlist CIDR e CA privata opzionale.
- Cache per dependency e rinnovo anticipato di 30 secondi.
- Bearer generato dalla policy OAuth2 prioritario rispetto all'Authorization header definito dal workflow.
- Test unitari per chiamata anonima, acquisizione/cache token e configurazione.

## Compatibilità

- DSL `flowruntime/v0.1` invariata.
- Dependency senza `auth` mantengono il comportamento anonimo precedente.
- Nessuna modifica allo schema PostgreSQL o ai checkpoint.
- Nessun artefatto AWS/IAM/VPC/EKS: rete, secret injection e infrastruttura restano gestite da Ops.

## Documentazione

- `docs/PHASE-7.2-OAUTH2-OUTBOUND.md`
- `README.md`
- `CHANGELOG.md`
