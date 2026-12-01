# Hardened AI Workspace

Der hardened AI Workspace soll es möglich machen isoliert mit Claude Code zu arbeiten.
Hierzu soll ein container via z.b. Docker genutzt werden.
Zugriff auf host-folder gibt es nur wenn speziell angefragt.
Der default claude folder wird immer als readonly eingebunden.
Das aktuelle working dir in dem man den agent container startet wird immer als rw eingebunden.
