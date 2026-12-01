# ADR 0002: Netzwerk über Egress-Proxy-Sidecar

- Status: akzeptiert
- Datum: 2026-12-01

## Kontext

Aus ADR 0001 folgt eine Domain-Allowlist. Optionen waren iptables im Container (wie Anthropics
devcontainer), Regeln in der Host-Firewall oder ein Proxy-Sidecar.

## Entscheidung

- Der Agent-Container hängt nur in einem `--internal`-Netz ohne Default-Route.
- Ein Proxy-Container hängt zusätzlich im Netz `airlock-egress` und ist der einzige Weg nach draußen.
- Der Agent bekommt `HTTPS_PROXY`/`HTTP_PROXY` auf den Proxy gesetzt.
- Interne Netze lösen bei Docker und Podman keine externen Namen auf (geprüft am 2026-12-01:
  Docker antwortet mit SERVFAIL, Podman mit NXDOMAIN). DNS ist damit kein Exfil-Kanal.

## Konsequenzen

- Der Agent kann die Regeln nicht ändern; sie liegen außerhalb seines Containers.
- Domain-basiert statt IP-basiert: keine veralteten IP-Listen bei CDNs.
- Werkzeuge, die `HTTPS_PROXY` ignorieren, haben keinen Netzzugang.
- iptables-Ansatz verworfen: braucht `NET_ADMIN` und IP-Listen aus DNS-Auflösung beim Start.
- Host-Firewall verworfen: braucht root auf dem Host.
