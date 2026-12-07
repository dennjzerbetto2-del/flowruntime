# Test status — v1.3.0 candidate / Fase 7.1

## Eseguiti in questo ambiente

- `gofmt -w internal/auth/oidc.go internal/auth/oidc_test.go cmd/flowruntime/main.go`: completato.
- `go test ./internal/auth -count=1`: PASS.
- `go vet ./internal/auth`: PASS.

## Non eseguiti

I test che coinvolgono l'intero modulo non sono stati eseguiti: questo ambiente non riesce a risolvere `proxy.golang.org` e non dispone in cache delle dipendenze del progetto (CEL, YAML, Starlark, OpenTelemetry e altre). Non considerare la candidate validata fino all'esecuzione dei comandi seguenti nell'ambiente di sviluppo.

## Test richiesti

```bash
go mod tidy
gofmt -w ./cmd ./internal
go test ./internal/auth ./internal/config ./internal/httpserver -count=1
go test ./...
go test -race ./...
go vet ./...
go build ./...
go run ./cmd/flowruntime validate --config examples/nested-parallel/flow.yaml
```

## Test d'integrazione OIDC consigliati

1. Configurare un IdP di test HTTPS con discovery e JWKS RSA >= 2048 bit.
2. Token valido con issuer/audience/scope corretti: endpoint applicativo accetta la richiesta.
3. Assenza di Bearer, firma errata, token scaduto, issuer/audience errati o scope mancante: HTTP 401.
4. Verificare che `/health/live` e `/health/ready` rispondano senza token.
5. Verificare che `/metrics` e `/debug/executions` richiedano token.
6. Verificare rotazione JWKS con un nuovo `kid` e che il Bearer non sia visibile nelle request/headers delle espressioni workflow.
7. Verificare discovery/JWKS non raggiungibili all'avvio: il processo deve fallire in modo esplicito.
