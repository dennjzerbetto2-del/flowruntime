# Release v1.2.0

Fase 6.7 — Outbound Security Baseline.

- Validazione rigorosa dei baseURL dependency.
- Transport dedicato per dependency e origin vincolato alla configurazione.
- DNS resolution, validazione di tutti gli IP e connessione diretta all'IP validato.
- Blocco loopback, link-local, metadata cloud non derogabile, unspecified, multicast, reti private RFC1918/ULA, CGNAT e range special-use; eccezioni CIDR esplicite per le altre reti bloccate.
- Redirect same-origin only e nessun downgrade HTTPS.
- TLS 1.2 minimo, CA private e mTLS configurabili per dependency.
- Nessun uso implicito di HTTP_PROXY/HTTPS_PROXY.
- Le reti private RFC1918/ULA sono bloccate per default; per i servizi interni autorizzare solo subnet specifiche con `allowedCIDRs`, concordate con Ops.
- Nessuna modifica alla persistenza PostgreSQL e al protocollo lease/fencing v1.1.0.
- Inbound JWT/OIDC, outbound OAuth2 e redaction configurabile restano fasi successive.
- AWS/IAM/rete/EKS e provisioning restano nel perimetro Ops.

La validazione automatica completa deve essere eseguita nell'ambiente Go dell'utente: l'ambiente di preparazione non ha accesso al DNS di proxy.golang.org.
