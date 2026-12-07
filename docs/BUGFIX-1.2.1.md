# Bugfix v1.2.1 — Fase 6.7

- Sostituita la chiamata inesistente `net.IP.Unmap()` con una normalizzazione compatibile basata su `net.IP.To4()`.
- Corretto il test mTLS: il certificato server PEM e la chiave privata vengono convertiti in `tls.Certificate` tramite `tls.X509KeyPair`.
- Nessuna modifica alle policy di sicurezza o al comportamento del runtime prevista.

La verifica di compilazione/test deve essere completata nell'ambiente Go con dipendenze disponibili; in fase di preparazione il download da `proxy.golang.org` non è riuscito per un errore DNS/rete.
