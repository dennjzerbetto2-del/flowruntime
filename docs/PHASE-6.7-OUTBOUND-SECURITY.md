# FlowRuntime v1.2.0 — Fase 6.7: Outbound Security Baseline

## Obiettivo

Ridurre il rischio SSRF e rendere configurabile la fiducia TLS verso i servizi downstream, senza modificare DSL di esecuzione, semantica dei retry o protocollo di persistenza distribuita introdotti in v1.1.0.

## Perimetro

### Incluso

1. Validazione rigorosa dei `baseURL` dependency: solo HTTP(S), senza userinfo, query o fragment.
2. Transport HTTP dedicato per dependency, con origin vincolato al `baseURL` compilato.
3. DNS resolution al momento della connessione, verifica dell'intero answer set e connessione diretta all'IP verificato per ridurre DNS rebinding.
4. Blocco per default di loopback, link-local, unspecified, multicast, reti private RFC1918/ULA, CGNAT e range special-use/documentazione; endpoint metadata cloud bloccati in modo non derogabile.
5. `allowedCIDRs` per autorizzare subnet private/special-use stretti; CIDR pubblici o supernet generici rifiutati.
6. Redirect same-origin only, massimo 10, senza cross-origin e downgrade HTTPS.
7. TLS 1.2 minimo, trust store di sistema, CA private e mTLS per dependency.
8. Espansione environment variables nei percorsi CA/certificato/chiave e serverName.
9. Test unitari per destination policy, origin mismatch, validazione CIDR e configurazione TLS.

### Escluso intenzionalmente

- Inbound JWT/OIDC e autorizzazione per endpoint.
- Outbound OAuth2 client credentials e token cache.
- Redaction configurabile di header e campi JSON.
- Proxy outbound configurabile: il transport non eredita `HTTP_PROXY` / `HTTPS_PROXY` perché il proxy aggirerebbe la verifica locale dell'IP.
- Provisioning AWS, IAM, VPC, security group, NetworkPolicy EKS o CloudFormation: restano responsabilità Ops. Il runtime offre solo controlli applicativi e richiede che Ops applichi egress policy coerenti.

## Modello di configurazione

```yaml
dependencies:
  catalog:
    baseURL: "https://catalog.internal.example"
    timeout: 3s
    allowedCIDRs:
      - "10.20.0.0/16" # esempio: CIDR del servizio downstream fornito da Ops
    tls:
      caFile: "${FLOW_CATALOG_CA_FILE}"
      certFile: "${FLOW_CATALOG_CLIENT_CERT}"
      keyFile: "${FLOW_CATALOG_CLIENT_KEY}"
      serverName: "catalog.internal.example"
  local-mock:
    baseURL: "http://127.0.0.1:9081"
    allowedCIDRs:
      - "127.0.0.0/8"
      - "::1/128"
```

`allowedCIDRs` è una allowlist ristretta di eccezioni per reti private o special-use; non consente CIDR pubblici o supernet generici. Gli IP privati RFC1918 e IPv6 ULA sono bloccati per default: aggiungere in `allowedCIDRs` solo i CIDR di servizio forniti da Ops. Gli endpoint metadata cloud restano bloccati anche se ricadono in una rete autorizzata. Limitare comunque l'egress con le policy di rete del cluster.

## Implementazione

- `internal/config`: `allowedCIDRs` e `tls` nella configurazione dependency, con diagnostica CIDR e vincolo cert/key.
- `internal/ir`: conserva la policy di rete e TLS indipendentemente dal parser YAML.
- `internal/compiler`: trasferisce i parametri al modello IR.
- `internal/httpclient`: transport dedicato, DNS resolution/pinning, destination IP policy, TLS e mTLS.
- `cmd/flowruntime`: crea il client sicuro all'avvio e fallisce immediatamente se CA/cert/key non sono leggibili o validi.

Il client `httpclient.New()` resta un helper di sviluppo/test che consente loopback. Il server CLI usa `NewWithPolicies` e non consente loopback senza eccezione CIDR esplicita.

## Contratto con Ops (senza provisioning nel repository applicativo)

Per ogni dependency che risolve verso reti private o special-use, Ops deve comunicare al team applicativo i CIDR IPv4/IPv6 minimi da autorizzare e mantenere le regole egress del cluster coerenti con gli stessi target. Il team FlowRuntime inserisce tali subnet in `dependencies.<name>.allowedCIDRs`; non vengono aggiunti stack IAM, VPC, security group, endpoint AWS, CloudFormation o manifest di provisioning EKS in questa fase. Ops distribuisce inoltre CA/certificati come file montati in sola lettura; FlowRuntime riceve solo i path tramite variabili d'ambiente.

## Limiti e considerazioni operative

- La policy runtime blocca RFC1918/ULA e gli indirizzi special-use per default. Per i servizi interni configurare `allowedCIDRs` con le subnet downstream comunicate da Ops. Non sostituisce firewall, security group o Kubernetes NetworkPolicy.
- Il transport non usa proxy ambientali. Se l'ambiente richiede un proxy egress, occorre progettare un adapter che possa applicare una policy equivalente sul proxy; non impostare semplicemente `HTTP_PROXY` aspettandosi che venga usato.
- Il cambio di IP DNS non interrompe connessioni keep-alive già stabilite; le nuove connessioni ripetono la risoluzione e la validazione.
- I file TLS devono essere montati in sola lettura e ruotati dal deployment. La rotazione dei file richiede il riavvio controllato del processo per ricostruire i transport.
- L'autenticazione inbound resta demandata a ingress/API gateway fino alla fase JWT/OIDC.

## Criteri di accettazione

- [ ] `baseURL` con userinfo/query/fragment rifiutato dalla validazione.
- [ ] Loopback/link-local/metadata, reti private RFC1918/ULA e range special-use bloccati senza eccezione.
- [ ] CIDR eccezionale esplicito consente la destinazione richiesta; CIDR troppo ampio rifiutato.
- [ ] Tutti gli IP DNS vengono verificati prima del dial e la connessione usa l'IP verificato.
- [ ] Origin mismatch e redirect cross-origin non vengono seguiti.
- [ ] TLS < 1.2 non viene negoziato.
- [ ] CA privata e mTLS funzionano con certificati di test.
- [ ] Cert/key incompleti o file non validi fanno fallire l'avvio.
- [ ] `go test ./...`, `go test -race ./...`, `go vet ./...`, `go build ./...` e CLI validate superati.

## Compatibilità

- La DSL mantiene `apiVersion: flowruntime/v0.1`.
- Le nuove proprietà sono opzionali e le configurazioni esistenti continuano a compilare; tuttavia, le dependency che risolvono verso IP privati/loopback/special-use ora richiedono `allowedCIDRs` esplicito.
- Il server CLI applica la policy outbound in modo predefinito. Per destinazioni private/loopback/special-use configurare `allowedCIDRs` con il subnet ristretto fornito o approvato da Ops.
- Nessuna modifica a schema PostgreSQL, lease, fencing token o formato del journal.
