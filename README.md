# Ideas

Fotoideen festhalten, ordnen und als Moodboard weitergeben – eine installierbare PWA mit
Rune-Frontend (Rust/WASM) und einem Go-Backend.

Der Dienst läuft lokal auf dem eigenen Server: SQLite mit WAL und FTS5, Medien im lokalen
Dateisystem, Hintergrundjobs in der Datenbank. Ein `compose.yaml` startet alles.

## Schnellstart

Voraussetzungen: Docker mit Compose, ein konfiguriertes OIDC-Client-Register (Authentik) für den
Produktivbetrieb.

```sh
cp .env.example .env     # Werte eintragen
docker compose up -d --build
```

Die Dokumentation für Betrieb, Konfiguration, Backup und Restore liegt in
[`docs/betrieb.md`](docs/betrieb.md), sobald der Release-Kandidat sie enthält.

## Status

In Entwicklung – Ziel ist Release v0.1.0 (Milestone: siehe GitHub).

## Mitwirken

- Ein Issue pro Aufgabe, Branch `<type>/<slug>`, PR mit `Closes #N`, Squash-Merge.
- `scripts/check.sh` vor jedem Push.
- Keine echten Kundendaten und keine privaten Originalbilder in Tests.
