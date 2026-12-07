# Fase 7.2 — OAuth2 outbound opzionale

## Obiettivo

Aggiungere OAuth2 Client Credentials alle chiamate outbound senza rendere obbligatoria l'autenticazione. La policy è configurata per singola dependency; l'assenza di `auth` mantiene il comportamento precedente e non genera header `Authorization`.

## Dependency senza autenticazione

```yaml
dependencies:
  legacy-service:
    baseURL: https://legacy.internal
    timeout: 5s
    allowedCIDRs:
      - 10.20.0.0/16
```

La raggiungibilità tramite VPN/rete privata non attiva né disattiva l'autenticazione: la scelta è esplicita nella configurazione applicativa.

## Dependency OAuth2

```yaml
dependencies:
  payment-service:
    baseURL: https://payments.example.com
    timeout: 10s
    auth:
      type: oauth2-client-credentials
      tokenURL: https://identity.example.com/oauth2/token
      clientIDEnv: PAYMENT_CLIENT_ID
      clientSecretEnv: PAYMENT_CLIENT_SECRET
      scopes:
        - payments.write
      audience: payments-api
      # Solo se l'identity provider è raggiunto su rete privata:
      # allowedCIDRs:
      #   - 10.30.0.0/16
      # caFile: /var/run/flowruntime/identity-ca/ca.pem
```

Le variabili `PAYMENT_CLIENT_ID` e `PAYMENT_CLIENT_SECRET` devono essere fornite al container tramite il secret manager / secret mount gestito dal deployment. I valori segreti non vanno inseriti nella DSL, nei ConfigMap o nei file versionati.

## Comportamento

- `auth` assente: nessuna autenticazione aggiunta.
- `oauth2-client-credentials`: token acquisito via HTTPS con `grant_type=client_credentials` e HTTP Basic client authentication.
- `scope` e `audience` sono opzionali e inviati solo se configurati.
- Token cache separata per dependency; rinnovo anticipato di 30 secondi e serializzazione delle richieste concorrenti al token endpoint.
- Il token Bearer generato sovrascrive un eventuale `Authorization` impostato dal workflow, evitando che il workflow possa sostituire l'identità configurata.
- Token endpoint con transport dedicato, TLS 1.2 minimo, DNS/IP destination policy e redirect same-origin. `auth.allowedCIDRs` autorizza solo gli eventuali range privati/special-use dell'identity provider; non disabilita la protezione metadata.
- `auth.caFile` aggiunge una CA privata al trust store di sistema dell'identity provider. È indipendente da `dependencies.<name>.tls`, che protegge il resource server.
- Gli errori non includono client secret o access token; le risposte token sono limitate a 64 KiB e gli access token a 16 KiB.
- Il token endpoint deve restituire `access_token`, `token_type: Bearer` ed `expires_in` positivo.

## Sicurezza e limiti

- OAuth2 non sostituisce TLS, mTLS, allowlist CIDR, NetworkPolicy o VPN.
- Le chiamate senza `auth` restano possibili anche su rete privata; la rete non è usata come sostituto implicito dell'identità applicativa.
- Client Credentials non supporta in questa fase refresh token, authorization code, token exchange, client assertion/private_key_jwt o `client_secret_post`.
- Le credenziali sono lette dalle variabili d'ambiente all'avvio e nuovamente al rinnovo del token; ruotare il secret nel container e riavviare il processo per garantire una rotazione deterministica.
- Nessun componente AWS viene creato o modificato: secret injection, rete/VPN e policy EKS restano contratti con Ops.
