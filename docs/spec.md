# Airlock (`al`): Spezifikation

## Context

`idea.md`: Claude Code isoliert in einem Container betreiben. Host-Ordner nur auf expliziten Wunsch,
`~/.claude` immer read-only, aktuelles Working Dir immer read-write. Das Verzeichnis enthält bisher nur
`idea.md` und ist kein Git-Repo. Ziel: Schutz vor versehentlichem Host-Schaden **und** vor
Datenabfluss durch Prompt-Injection.

## Entscheidungen

| #   | Thema             | Entscheidung                                                                                                                                                                                                           |
|-----|-------------------|------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------|
| D1  | Bedrohungsmodell  | Unfall + Exfiltration → Netz nur per Allowlist                                                                                                                                                                         |
| D2  | Launcher          | Go-CLI `al`, ruft docker/podman-CLI auf (kein SDK)                                                                                                                                                                     |
| D3  | Runtime           | Docker + Podman; automatisch: docker, sonst podman; übersteuerbar per `--runtime`, `AIRLOCK_RUNTIME` oder config.json                                                                                                  |
| D4  | `~/.claude`       | nur Config-Teile ro mounten, Rest container-lokal                                                                                                                                                                      |
| D5  | Auth              | `claude setup-token` auf dem Host → `CLAUDE_CODE_OAUTH_TOKEN` per Env; Token unter Linux aus `pass` (`airlock/claude-token`), sonst Token-Datei 0600 unter `~/.config/airlock/`                                        |
| D6  | ro-Mounts         | CLAUDE.md, AGENTS.md, rules/, skills/, agents/, commands/, plugins/; settings.json als schreibbare Kopie pro Container (StateDir), wird mit dem Container gelöscht                                                     |
| D7  | Persistenz        | Named Volume pro Projekt (aus Workdir-Pfad abgeleitet) als container-lokales `~/.claude` + eigenes `~/.claude.json`                                                                                                    |
| D8  | Netzwerk          | internes Netz ohne Default-Route; einziger Ausgang ist ein Egress-Proxy-Sidecar mit Domain-Allowlist                                                                                                                   |
| D9  | Permission-Mode   | Start im Planungsmodus (`--permission-mode plan`), per config.json `permission_mode` oder `al run -- --permission-mode …` änderbar; kein bypass                                                                        |
| D10 | Zusatz-Mounts     | nur `--mount PATH[:rw]` beim Start, Default ro; `/`, `~`, Systempfade abgelehnt; Symlinks aufgelöst                                                                                                                    |
| D11 | Image             | `debian:trixie-…-slim`, per Tag + Digest gepinnt, + nodejs für Plugin-Hooks (bewusste Abweichung von der Alpine-Regel: glibc); optional `.airlock/Dockerfile` mit `FROM airlock-agent`                                 |
| D12 | Git               | keine Push-Creds; nur `~/.gitconfig` ro → commit im Container, push vom Host                                                                                                                                           |
| D13 | Allowlist-Default | Anthropic-Endpunkte, go.dev + dl.google.com, proxy/sum.golang.org + storage.googleapis.com (Modul-Zips) + vuln.go.dev, npm, PyPI, GitHub; Erweiterung per `--allow` oder config.json. Restrisiko GitHub/GCS akzeptiert |
| D14 | Hooks/MCP         | `--settings`-Overlay aus config.json (Plugins/Hooks abschaltbar); `~/.claude.json` und User-MCP-Server werden nicht übernommen                                                                                         |
| D15 | Hardening         | cap-drop ALL, no-new-privileges, pids/Memory-Limit, Host-UID (Podman `--userns=keep-id`), kein Docker-Socket, keine Devices, Root-FS rw                                                                                |
| D16 | Proxy             | `al proxy`-Subcommand: HTTP CONNECT + Host-Allowlist, kein TLS-MITM, nur stdlib; Image = scratch + al-Binary                                                                                                           |
| D17 | User              | non-root; Laufzeit-Installs nur im User-Space (fehlende Tools installiert ein Shim beim ersten Aufruf), System-Pakete per `.airlock/Dockerfile`                                                                        |
| D18 | Config            | `$XDG_CONFIG_HOME/airlock/config.json`; keine Projekt-Config (fremde Repos können keine Mounts/Domains anfordern)                                                                                                      |
| D19 | Plattform         | nur Linux                                                                                                                                                                                                              |
| D20 | Repo              | erstmal alles lokal in diesem Ordner: keine Branches, kein git init, kein Remote                                                                                                                                       |
| D21 | Image-Build       | Dockerfiles per go:embed, Build beim ersten Start; Claude Code = neueste Version beim Build; `al build` baut neu                                                                                                       |
| D22 | Lifecycle         | Default: Wegwerf-Container pro `al run` (--rm, inkl. Proxy + Netz). `--keep` = langlebig pro Projekt. Ohne Flag + langlebiger existiert → fragen                                                                       |
| D23 | Workdir-Pfad      | gleicher absoluter Pfad wie auf dem Host                                                                                                                                                                               |
| D24 | Denials           | Log `~/.local/state/airlock/<projekt>.log` + Exit-Zusammenfassung mit `--allow`-Vorschlag                                                                                                                              |
| D25 | Flag-Drift        | immer fragen: neue Flags ignorieren / neu erstellen / abbrechen                                                                                                                                                        |
| D26 | Befehle           | `al run [--keep] [--mount] [--allow]`, `al ls`, `al stop`, `al rm` (Volume bleibt), `al build`, `al proxy` (intern)                                                                                                    |
| D27 | Kein TTY          | langlebiger Container wird ignoriert → Wegwerf-Container + Hinweis auf stderr (gilt auch bei Drift)                                                                                                                    |
| D28 | Parallelität      | mehrere Sessions per exec erlaubt; Denial-Zusammenfassung pro Session ab Startzeit                                                                                                                                     |
| D29 | Neu erstellen     | bei aktiven Sessions: Warnung „N Sessions werden beendet“ + erneute Bestätigung                                                                                                                                        |
| D30 | Drift-Definition  | nur explizit übergebene Flags, die vom Container abweichen; nacktes `al run` nutzt den Container wie er ist                                                                                                            |
| D31 | Env-Variablen     | Host-`AGENT_*` immer, weitere per config.json `env` / `al run --env NAME`; nur `-e NAME` (Wert aus al's Env), fehlende → Info; Token-/Proxy-Variablen gesperrt; pro Session                                            |

## Umsetzungsdetails

Festgelegt bei der Umsetzung, ohne eigene Frage im Grilling:

- **Proxy:** nur `CONNECT` auf Port 443, kein Klartext-HTTP (ADR 0003). Der Agent bekommt `HTTPS_PROXY`/`HTTP_PROXY` (groß und klein) auf `http://<proxy-container>:3128`.
- **DNS:** interne Netze lösen bei Docker und Podman keine externen Namen auf (geprüft, ADR 0002); nur der Proxy-Containername ist auflösbar.
- **Home im Container:** gleicher Pfad wie auf dem Host. Das Named Volume `airlock-home-<projekt>` liegt auf `$HOME`; darin liegen das container-lokale `~/.claude`, `~/.claude.json` und User-Space-Installs. Absolute Pfade aus der Host-Config (z. B. Plugin-Installationspfade) stimmen dadurch.
- **Image:** wird mit Host-UID/-GID/-Home gebaut, damit das Volume dem User gehört. Claude Code läuft mit `DISABLE_AUTOUPDATER=1` und `CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC=1` (kein Telemetrie-Traffic, der die Allowlist erweitern müsste).
- **Token:** wird nur per Umgebungsvariable an die Container-CLI gegeben, nie als Kommandozeilenargument; bei `--keep` erst beim `exec`, nicht beim Anlegen des Containers.
- **Projekt-Dockerfile:** `.airlock/Dockerfile` wird nur gebaut, wenn sein Hash interaktiv bestätigt wurde (der Build hat vollen Netzzugriff, und der Agent könnte die Datei ändern). Gebaut wird eine Kopie genau des bestätigten Inhalts.
- **Mount-Validierung:** abgelehnt werden `/`, Systemordner, `~` und seine Elternordner sowie Ordner mit Credentials oder airlock-State (`~/.ssh`, `~/.claude`, `~/.config/airlock`, …), auch über Symlinks. Das Working Dir durchläuft dieselbe Prüfung.
- **Labels:** `airlock.key`, `airlock.role`, `airlock.keep`, `airlock.project`, `airlock.mounts`, `airlock.allow` sind die Grundlage für `ls`, `stop`, `rm` und den Drift-Vergleich.
- **`al rm`:** entfernt den langlebigen Satz und Reste abgebrochener Wegwerf-Sessions; laufende Wegwerf-Sessions und das Home-Volume bleiben.

## Verifikation

- Unit-Tests: Allowlist, Domain-Parser (inkl. Fuzz), Proxy-Tunnel und -Ablehnungen, Deny-Log, Mount-Validierung (inkl. Fuzz und Symlink-Ausbruch), Config, Token-Rechte, Container-Argumente (Golden-Files je Runtime), Drift-, TTY- und Session-Entscheidungen.
- Integrationstest `go test -tags integration ./cmd/al/` gegen Docker: keine Capabilities, `NoNewPrivs`, kein externes DNS, keine direkte Route, Proxy blockt fremde Hosts und Klartext-HTTP, kein Docker-Socket, Workdir-Dateien gehören der Host-UID, `settings.json` im Container schreibbar, Host-Datei unverändert, Kopie nach `al rm` gelöscht, Deny-Log wird geschrieben.
- Manuell geprüft (2026-12-01, Docker 29.9.3): Claude im Container erreicht `api.anthropic.com` über den Proxy (401 mit Dummy-Token), erlaubter `CONNECT` liefert `200`, `stop`/Neustart/`rm` und Drift ohne TTY verhalten sich wie spezifiziert.
- Nicht automatisiert geprüft: Podman-Pfad (auf dem Entwicklungsrechner kollidieren die Podman-Subnetz-Pools mit dem WLAN-Netz `10.0.0.0/8`) und die interaktiven Prompts im echten Terminal.
