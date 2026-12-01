# ADR 0003: Eigener Proxy in Go

- Status: akzeptiert
- Datum: 2026-12-01

## Kontext

Für den Sidecar aus ADR 0002 standen Squid, tinyproxy oder ein eigener Proxy zur Wahl.

## Entscheidung

Der Proxy ist das Subcommand `al proxy` im selben Binary:

- nur `CONNECT` auf Port 443; alles andere wird abgelehnt
- kein Aufbrechen von TLS; geprüft wird nur der Hostname aus `CONNECT`
- Allowlist: exakte Hosts oder `*.domain` (nur Subdomains)
- abgelehnte Anfragen landen als JSON-Zeilen im Deny-Log
- nur Standardbibliothek

Das Proxy-Image ist `scratch` plus das al-Binary. Deshalb muss `al` statisch gebaut sein
(`CGO_ENABLED=0`).

## Konsequenzen

- Kein zusätzliches Image, keine Config-Templates, kleine Angriffsfläche.
- Das Image-Tag enthält den Hash des Binaries; nach einem Update von al wird es automatisch neu
  gebaut.
- Klartext-HTTP ist nicht möglich. Das ist gewollt.
