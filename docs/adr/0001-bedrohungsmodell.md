# ADR 0001: Bedrohungsmodell

- Status: akzeptiert
- Datum: 2026-12-01

## Kontext

Claude Code soll isoliert vom Host laufen. Offen war, wovor die Isolation schützt: nur vor
versehentlichem Schaden oder auch vor gezieltem Datenabfluss.

## Entscheidung

`al` schützt vor zwei Dingen:

1. **Unfälle:** Der Agent kann außerhalb des Working Dirs und explizit angeforderter Mounts nichts
   auf dem Host verändern.
2. **Exfiltration durch Prompt-Injection:** Inhalte, die der Agent liest (README, Issues,
   Abhängigkeiten), dürfen ihn nicht dazu bringen, Daten an beliebige Ziele zu senden. Ausgehender
   Verkehr ist nur zu Domains einer Allowlist möglich.

Nicht im Scope: bösartiger Code, der Kernel- oder Runtime-Lücken ausnutzt (kein gVisor/Kata).

## Konsequenzen

- Netzwerk nur über Egress-Proxy mit Allowlist (ADR 0002).
- Keine Push-Credentials im Container; der Agent kann committen, aber nicht pushen.
- Restrisiko: Jede erlaubte Domain, die Uploads annimmt (z. B. GitHub mit einem per Injection
  eingeschleusten fremden Token), bleibt ein Exfil-Kanal. Das ist bewusst akzeptiert.
