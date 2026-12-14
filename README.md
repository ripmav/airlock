# Airlock (`al`)

`al` startet Claude Code in einem gehärteten Container. Es schützt vor zwei Dingen:

- **Unfälle:** Der Agent sieht nur das aktuelle Working Dir (read-write), die Config aus
  `~/.claude` (read-only) und Ordner, die du ausdrücklich mit `--mount` freigibst.
- **Datenabfluss durch Prompt-Injection:** Der Container hat keine Route nach draußen und kein
  externes DNS. Der einzige Weg ins Netz ist ein Proxy-Container, der nur Domains einer Allowlist
  durchlässt.

Die Entscheidungen dahinter stehen in [docs/spec.md](docs/spec.md) und [docs/adr/](docs/adr/).

## Voraussetzungen

- Linux
- Docker oder Podman (rootless)
- Go 1.27.4 oder neuer zum Bauen
- [`pass`](https://www.passwordstore.org/) für den Login-Token (empfohlen; eine Token-Datei per `token_file` nur als Notlösung, siehe [Installation](#installation))

## Installation

`al` muss statisch gebaut werden, weil das Proxy-Image `scratch` plus das al-Binary ist:

```bash
CGO_ENABLED=0 go build -trimpath -o ~/.local/bin/al ./cmd/al
```

Einmalig das Login-Token anlegen. `claude setup-token` erzeugt ein langlebiges Token, das der
Container nutzt, ohne deinen Host-Login anzufassen. Unter Linux liest `al` es aus
[`pass`](https://www.passwordstore.org/), Eintrag `airlock/claude-token` (erste Zeile):

```bash
claude setup-token                  # Token aus der Ausgabe kopieren
pass insert airlock/claude-token    # Token einfügen
```

Empfohlen ist ein Passwort-Manager wie `pass`: Der Token liegt dort verschlüsselt (GPG) und ist
erst nach dem Entsperren lesbar. Eine Token-Datei liegt dagegen im Klartext auf der Platte, jedes
Programm unter deinem Benutzer kann sie lesen, und sie landet leicht in Backups. Vermeide sie
deshalb, wo es geht. Falls es nicht anders geht, setze unter Linux `token_file` in der config.json
(siehe [Konfiguration](#konfiguration)):

```bash
mkdir -p ~/.config/airlock
$EDITOR ~/.config/airlock/token   # Token einfügen
chmod 600 ~/.config/airlock/token
```

Die Images baut `al` beim ersten Start selbst. `al build` baut sie neu und holt dabei die
neueste Claude-Code-Version.

## Benutzung

| Befehl                       | Wirkung                                                                                 |
| ---------------------------- | --------------------------------------------------------------------------------------- |
| `al run`                     | Wegwerf-Container für das aktuelle Verzeichnis starten; wird beim Beenden entfernt      |
| `al run --keep`              | Langlebigen Container für dieses Projekt nutzen oder anlegen; mehrere Sessions parallel |
| `al run -m ~/data`           | Zusätzlichen Ordner read-only einhängen (`-m ~/data:rw` für read-write)                 |
| `al run --allow example.com` | Domain zusätzlich erlauben (`*.example.com` für alle Subdomains)                        |
| `al run -e GITHUB_TOKEN`     | Host-Variable an den Container durchreichen (`--env`, mehrfach möglich)                 |
| `al run -- --resume`         | Argumente nach `--` gehen an `claude`                                                   |
| `al ls`                      | Alle airlock-Container auflisten                                                        |
| `al stop`                    | Langlebigen Container dieses Projekts anhalten                                          |
| `al rm`                      | Langlebigen Container, Proxy und Netz entfernen (das Home-Volume bleibt)                |
| `al build`                   | Images neu bauen                                                                        |

Claude startet im Planungsmodus (`--permission-mode plan`). `al run -- --permission-mode default`
startet eine Session ohne ihn, `permission_mode` in der config.json ändert den Default.

Verhalten beim langlebigen Container:

- Existiert einer und du startest `al run` ohne `--keep`, fragt `al`, ob er genutzt werden soll.
- Gibst du `--mount` oder `--allow` an und die Werte weichen vom bestehenden Container ab, fragt
  `al`: neue Flags ignorieren, Container neu erstellen oder abbrechen. Laufen noch andere
  Sessions darin, fragt es vor dem Neuerstellen noch einmal nach.
- Ohne Terminal (Scripts, CI) wird nie gefragt: Dann startet immer ein Wegwerf-Container.

Nach jeder Session zeigt `al`, welche Domains der Proxy blockiert hat, mit passender
`--allow`-Zeile. Das vollständige Log liegt unter `~/.local/state/airlock/<projekt>.log`.

## Was der Container sieht

| Pfad im Container                                                                                            | Quelle                          | Modus      |
| ------------------------------------------------------------------------------------------------------------ | ------------------------------- | ---------- |
| aktuelles Working Dir (gleicher Pfad)                                                                        | Host                            | read-write |
| `CLAUDE.md`, `AGENTS.md`, `rules/`, `skills/`, `agents/`, `commands/`, `plugins/` aus `~/.claude`            | Host (falls vorhanden)          | read-only  |
| `~/.claude/settings.json`                                                                                    | Kopie pro Container (s. u.)     | read-write |
| `~/.gitconfig`                                                                                               | Host (falls vorhanden)          | read-only  |
| `--mount`-Ordner (gleicher Pfad)                                                                             | Host                            | ro / rw    |
| restliches `~` inkl. `~/.claude`-Sessions                                                                    | Volume `airlock-home-<projekt>` | read-write |

Der Home-Pfad im Container ist derselbe wie auf dem Host, damit absolute Pfade aus deiner Config
stimmen. Sessions, History und Memory überleben im Projekt-Volume, `claude --resume` funktioniert
also über Neustarts hinweg. Der Container sieht keine Push-Credentials: Er kann committen, gepusht
wird vom Host.

`~/.claude/settings.json` bekommt jeder Container als eigene, schreibbare Kopie (unter
`~/.local/state/airlock/<container>.settings.json`). Temporäre Änderungen wie `/effort` oder `/model`
landen dort, nie auf dem Host, und die Kopie wird mit dem Container gelöscht: beim Wegwerf-Container
am Session-Ende, beim langlebigen mit `al rm`. Ist auf dem Host keine `settings.json` vorhanden,
startet die Kopie als `{}`.

Umgebungsvariablen: Alle Host-Variablen mit Prefix `AGENT_` (z. B. `AGENT_GITHUB_TOKEN`) gibt `al`
unter gleichem Namen an den Container weiter. Weitere nennst du per `env` in der config.json oder
`al run -e NAME`; ist eine davon auf dem Host nicht gesetzt, meldet `al` das als Info und startet
trotzdem. Übergeben wird nur der Name (`-e NAME`), der Wert taucht nicht in der Prozessliste auf.
Beim langlebigen Container gelten die Variablen pro Session (`exec`), Änderungen brauchen kein
Neuerstellen. `CLAUDE_CODE_OAUTH_TOKEN` und die Proxy-Variablen setzt `al` selbst, sie lassen sich
nicht durchreichen. Jede durchgereichte Variable kann der Agent lesen und über erlaubte Domains
abfließen lassen: nur reichen, was er wirklich braucht.

Härtung: keine Capabilities, `no-new-privileges`, Speicher- und Prozess-Limits, läuft mit deiner
UID (Podman: `--userns keep-id`), kein Docker-Socket. Das Root-Dateisystem ist beschreibbar, aber
ohne root lassen sich nur User-Space-Tools installieren (`go install`, `npm -g`, `~/.local/bin`).

### Fehlende Tools

Diese Tools installiert der Container beim ersten Aufruf selbst, in das Home-Volume des Projekts
(bleibt also über Neustarts erhalten):

| Tool                     | Quelle                                                          | Ziel             |
| ------------------------ | --------------------------------------------------------------- | ---------------- |
| `go`, `gofmt`            | neueste Version von go.dev, sha256 geprüft                      | `~/.local/go`    |
| `golangci-lint`          | offizielles Install-Skript (prüft die Release-Checksumme)       | `~/.local/bin`   |
| `govulncheck`            | `go install golang.org/x/vuln/cmd/govulncheck@latest`           | `~/go/bin`       |
| `uv`, `uvx`              | neuestes GitHub-Release, sha256 geprüft                         | `~/.local/bin`   |
| `python`, `python3`      | `uv python install --default`                                   | `~/.local/bin`   |

Das erledigen Shims in `/usr/local/lib/airlock/shims` (Skript `airlock-install`), die als Letztes
im `PATH` stehen: Ist das echte Tool installiert, kommt es vorher und der Shim läuft nie wieder.
Für ein Update löschst du das Tool (z. B. `rm -r ~/.local/go ~/.local/bin/go ~/.local/bin/gofmt`).
Andere Tools (etwa `npm`) brauchen weiter ein Projekt-Dockerfile.

## Netzwerk

Standardmäßig erlaubt:

```text
api.anthropic.com
go.dev, dl.google.com, proxy.golang.org, sum.golang.org, storage.googleapis.com, vuln.go.dev
registry.npmjs.org
pypi.org, files.pythonhosted.org
github.com, *.github.com, *.githubusercontent.com
```

`storage.googleapis.com` braucht `go`, weil proxy.golang.org große Modul-Zips dorthin umleitet.

Der Proxy lässt nur HTTPS (`CONNECT` auf Port 443) durch und bricht TLS nicht auf.

## Konfiguration

Optional, unter `~/.config/airlock/config.json` (oder `$XDG_CONFIG_HOME/airlock/config.json`):

```json
{
  "runtime": "docker",
  "allow": ["example.com", "*.example.org"],
  "settings": { "disableAllHooks": true },
  "memory": "8g",
  "pids": 4096,
  "token_pass": "airlock/claude-token",
  "permission_mode": "plan",
  "subnet_pool": "172.16.0.0/12",
  "env": ["GITHUB_TOKEN"]
}
```

| Feld              | Bedeutung                                                                                                          | Default                                    |
| ----------------- | ------------------------------------------------------------------------------------------------------------------ | ------------------------------------------ |
| `runtime`         | `docker` oder `podman`                                                                                             | docker, sonst podman                       |
| `allow`           | zusätzliche Domains für alle Projekte                                                                              | keine                                      |
| `settings`        | Claude-Code-Settings, die im Container zusätzlich gelten (`claude --settings`)                                     | keine                                      |
| `memory`          | Speicherlimit des Agent-Containers                                                                                 | `8g`                                       |
| `pids`            | Prozess-/Thread-Limit des Agent-Containers                                                                         | `4096`                                     |
| `token_pass`      | `pass`-Eintrag mit dem Token aus `claude setup-token` (erste Zeile)                                                | Linux: `airlock/claude-token`              |
| `token_file`      | Datei mit dem Token (Modus 0600), nicht empfohlen; schließt `token_pass` aus                                       | außerhalb Linux: `~/.config/airlock/token` |
| `permission_mode` | Start-Modus von Claude, z. B. `default`; `bypassPermissions` ist verboten                                          | `plan`                                     |
| `subnet_pool`     | IPv4-Bereich (/24 oder größer), aus dem `al` je Netz ein freies /24 nimmt; siehe [Fehlerbehebung](#fehlerbehebung) | Pools der Runtime                          |
| `env`             | Namen von Host-Variablen für den Container, zusätzlich zu allen `AGENT_*`; fehlende werden nur gemeldet            | keine                                      |

Es gibt bewusst keine Config-Datei im Projekt: Ein fremdes Repo soll sich weder Mounts noch
Domains wünschen können.

### Hooks und Plugins

Plugins und Skills sind read-only eingehängt. Das Image enthält `node` (Debian-Paket `nodejs`, ohne
`npm`), weil viele Plugin-Hooks `node script.mjs` sind. Hooks oder MCP-Server, die andere Programme
brauchen (z. B. `bun`, `python3`), schlagen im Container fehl. Abhilfe:

- im Container abschalten, über `settings` in der config.json, z. B. `{"disableAllHooks": true}`
  oder `{"enabledPlugins": {"name@marketplace": false}}`
- oder die fehlende Runtime über ein Projekt-Dockerfile nachinstallieren (siehe unten)

MCP-Server aus `~/.claude.json` werden nicht übernommen.

## Projekt-Dockerfile

Braucht ein Projekt zusätzliche Pakete, lege `.airlock/Dockerfile` an:

```dockerfile
FROM airlock-agent:latest
USER root
RUN apt-get update && apt-get install -y --no-install-recommends golang nodejs \
 && rm -rf /var/lib/apt/lists/*
USER $AIRLOCK_USER
```

Weil der Build vollen Netzzugriff hat und der Agent die Datei ändern könnte, baut `al` ein neues
oder geändertes Dockerfile erst nach deiner Bestätigung im Terminal.

## Restrisiken

- Jede erlaubte Domain, die Uploads annimmt, bleibt ein möglicher Kanal für Datenabfluss, etwa
  GitHub mit einem per Prompt-Injection eingeschleusten fremden Token, oder `storage.googleapis.com`
  (jeder GCS-Bucket ist erreichbar, nicht nur der des Go-Proxys).
- Kein Schutz vor Kernel- oder Runtime-Exploits (kein gVisor/Kata).
- Andere Dateien in `.airlock/` (Quellen für `COPY`) sind nicht Teil der Bestätigung, nur das
  Dockerfile selbst.

## Fehlerbehebung

- **Podman: `could not find free subnet from subnet pools`:** Die Subnetz-Pools aus
  `~/.config/containers/containers.conf` überlappen mit einem Netz deines Rechners (z. B. WLAN
  `10.0.0.0/8`). Dort einen freien Bereich eintragen.
- **Interne Adressen über VPN nicht mehr erreichbar, seit `al` läuft:** Ein Netz von `al` hat ein
  Subnetz bekommen, das eine VPN-Route verdeckt (z. B. `192.168.0.0/20` vor `192.168.3.6` über
  `tun0`). Prüfen mit `ip route get <ip>`: Steht dort ein `br-…`, ist es ein Container-Netz.
  Abhilfe: verwaiste Netze mit `docker network prune` entfernen und dann eine der beiden Lösungen:
  - für alle Container: in `/etc/docker/daemon.json`
    `{"default-address-pools": [{"base": "172.16.0.0/12", "size": 24}]}` setzen und Docker neu
    starten;
  - nur für `al`: `subnet_pool` in der config.json setzen, z. B. `"172.16.0.0/12"`. `al` nimmt dann
    das erste /24, das weder ein Container-Netz noch eine Route des Rechners belegt (unter Linux aus
    `/proc/net/route`, ohne die Default-Route). Das VPN muss dafür beim Start von `al` verbunden sein.
- **`docker build` hängt bei `apt-get update`:** Containern im Default-Bridge-Netz fehlt der
  Internetzugang, oft wegen eines VPN-Clients. Ohne VPN bauen oder das Image einmalig mit
  `--network host` bauen.
- **`al is dynamically linked`:** mit `CGO_ENABLED=0` neu bauen.
- **`hook failed: /bin/sh: 1: <programm>: not found`:** Nicht `sh` fehlt, sondern das Programm des
  Hooks. Bei `node` ist das Image älter als `al`: `al build`. Sonst siehe [Hooks und Plugins](#hooks-und-plugins).

## Entwicklung

```bash
go test -race ./...                              # Unit-Tests
go test ./internal/workspace/ -update            # Golden-Files neu schreiben
go test -tags integration ./cmd/al/              # gegen echtes Docker, braucht airlock-agent:latest
```

| Paket                | Inhalt                                                                  |
| -------------------- | ----------------------------------------------------------------------- |
| `cmd/al`             | Befehlsbaum `CLI`, `main`/`run`: Parsen, Signale, Exit-Code             |
| `internal/cli`       | ein `*Cmd` mit `Run` pro Datei (`run.go`, `ls.go`, …), Terminal-Prompts |
| `internal/proxy`     | Allowlist, `CONNECT`-Proxy, Deny-Log                                    |
| `internal/mounts`    | Parsen und Validieren von Host-Pfaden                                   |
| `internal/config`    | `config.json`, Token aus `pass` oder Datei                              |
| `internal/workspace` | Images, Container, Netze, Lifecycle, Drift, Prompts                     |
