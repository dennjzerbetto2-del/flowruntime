# FlowRuntime v1.3.0 — Release candidate

## Scope

Fase 7.1 — autenticazione inbound JWT/OIDC RS256.

## Principali modifiche

- Nuovo package `internal/auth` per OIDC discovery, JWKS e validazione JWT RS256.
- Middleware HTTP attivabile tramite variabili d'ambiente.
- Controllo issuer, audience, subject, expiration, not-before, issued-at e scope configurati.
- Cache JWKS, refresh per scadenza e `kid` sconosciuto con cooldown anti-refresh abuse.
- Health live/ready pubbliche; endpoint applicativi, metrics e debug protetti.
- Bearer rimosso dagli header prima che la request raggiunga il runtime workflow.

## Configurazione

```bash
FLOW_AUTH_ENABLED=true
FLOW_AUTH_ISSUER=https://identity.example.com/realms/platform
FLOW_AUTH_AUDIENCE=flowruntime-api
FLOW_AUTH_REQUIRED_SCOPES=flow.invoke
```

L'autenticazione è disabilitata per default per compatibilità con i deployment esistenti. Vedere `PHASE-7.1-INBOUND-OIDC.md`.

## Stato della validazione

Test package `internal/auth`, race test, vet e build del package auth superati nell'ambiente di preparazione. La suite completa e la compilazione del comando `flowruntime` non sono state eseguite perché il Go module proxy non è raggiungibile nell'ambiente di preparazione. Questa release candidate non è da considerare validata finché non sono superati i test completi nell'ambiente di sviluppo.

## Compatibilità

- DSL `flowruntime/v0.1` invariata.
- Nessuna migrazione DB.
- Nessun cambiamento a ExecutionStore, checkpoint, lease o fencing.
- Nessuna risorsa AWS/IAM/VPC/EKS/CloudFormation: perimetro Ops invariato.
