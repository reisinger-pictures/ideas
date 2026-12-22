# Ideas

Fotoideen festhalten, ordnen und als Moodboard weitergeben – eine installierbare PWA mit
Rune-Frontend (Rust/WASM) und einem Go-Backend.

> **Status: In Entwicklung, kein Release.** Der Branch enthält Repository-Grundlage,
> Datenmodell, Backend-Pakete, die Rune-App (Inbox, Ideendetail mit Kommentaren, Bildnotizen,
> Diktat und KI-Varianten, Moodboards, Freigeben/Widerrufen und PDF), die Web-Shell
> (PWA-Manifest, Service Worker, Share Target) sowie `compose.yaml`, Dockerfile und
> `.env.example`. Der v0.1.0-Umfang ist noch nicht vollständig; die Detailstände führt der
> Milestone. Dieses README und die verlinkten Dokumente beschreiben den **Zielumfang von
> v0.1.0** und kennzeichnen, was davon bereits vorhanden ist. Die endgültigen Release Notes
> werden mit Issue I17 abgeschlossen.

Architektur: [`docs/architecture.md`](docs/architecture.md) · Betrieb und Installation:
[`docs/betrieb.md`](docs/betrieb.md) · Änderungen: [`CHANGELOG.md`](CHANGELOG.md)

## Was ist Ideas

Ideas ist ein privater Ideen-Eingang für Fotografinnen und Fotografen. Fundstücke –
Texte, Links, Bilder, Sprachaufnahmen – landen schnell in einer Inbox, werden zu ausgearbeiteten
Ideen weiterentwickelt und lassen sich zu Moodboards und freigegebenen Präsentationen
zusammenstellen. Der Dienst läuft selbst gehostet auf dem eigenen Server: SQLite mit WAL und
FTS5, Medien im lokalen Dateisystem, Hintergrundjobs in der Datenbank. Ein einziges
`compose.yaml` startet alles; TLS endet am bestehenden Reverse Proxy (Caddy).

## Funktionsumfang

Der folgende Überblick ist der v0.1.0-Umfang. „Im Baum“ heißt: der Code oder das Schema ist in
diesem Branch nachweisbar vorhanden. „Geplant“ heißt: beschrieben, aber noch nicht vollständig
umgesetzt.

| Bereich | Ziel | Stand |
| --- | --- | --- |
| Erfassung | Text, URL, Bilder und Audio per Android-Share-Target oder Einfügen/Ablegen am Desktop | Share-Target mit kontogebundener Warteschlange und Duplikat-Erkennung (I07), Text-, URL- und Bildimport im Baum; Link-Kandidatenauswahl offen (#46), Browser-Abnahme läuft (I06) |
| Organisation | Inbox, ausgearbeitet, geplant, umgesetzt, pausiert, verworfen, Archiv, Tags, Favoriten, Volltextsuche | API und Rune-Inbox mit Status, Archiv, Suche, Filtern, Tags und Favoriten im Baum (I06) |
| Bildnotizen | Pro Bild drei Felder: Übernehmen, Ändern, Vermeiden | API und Editor im Ideendetail im Baum; Retry, Transkript-Zuordnung und gespeicherte KI-Ergebnisse offen (#47) |
| Diktat | Lokale Transkription, kein stiller Cloud-Fallback | Bedienung im Ideendetail im Baum (#33); Transkription über `IDEAS_TRANSCRIBE_CMD`, Zuordnung zu Bildnotizen offen (#47) |
| KI-Unterstützung | Titel, Tags, Zusammenfassung und kreative Varianten über Hans oder einen OpenAI-kompatiblen Adapter | Adapter, Jobs, KI-Karte und Variantenvergleich/-übernahme im Ideendetail im Baum (#44); Hans-Anbindung offen mangels Spezifikation (I10) |
| Moodboards | Automatische Boards in Rune mit vier Vorlagen | Boards, Kapitel, Blöcke und die vier Vorlagen (Leitbild, Bildpaare, Ruhige Serie, Mosaik) im Baum (I11) |
| Internes Teilen | Feingranulare Rechte an benannte SSO-Konten (Lesen, Kommentieren, Bearbeiten), widerrufbar; Zusammenarbeits-Kommentare | Backend: Vergabe/Änderung, Widerruf, Rechte-Matrix und Kommentare im Baum (I12/F06); Rune-Ansicht für Leser, Kommentatoren und Editoren im Baum; Personenvermerke vergeben nie Zugriff |
| Veröffentlichungen | Unveränderlicher Stand, widerrufbarer Link mit Ablauf und optionalem Passwort, serverseitige Gastseiten | Im Baum: Eigentümer-Vorschau (HTML/PDF), Snapshot, Widerruf, Ablauf, Passwort, Gastseiten `/p/` und persönliche Einladungen `/i/` (I13) |
| PDF-Export | PDF aus dem freigegebenen Stand, Schriften eingebettet | Im Baum, Download aus App und Gastseite; Layoutreihenfolge, Absätze und Bildumbrüche getestet (I14) |
| Bildschutz | Rot = nie teilen/KI/Export; Gelb = nur anonymisierte Vorschau nach ausdrücklicher Freigabe durch den Eigentümer | Zentrale Durchsetzung in Import, KI, Gastseiten, Medien und PDF im Baum (I05); Gelb-Freigabe per API im Baum, Bedienoberfläche offen (#48) |
| Anmeldung | Authentik per OIDC, getrennte Benutzerkonten, Allowlist | OIDC-Code mit PKCE, Sessions und CSRF im Baum (I04); Abnahme mit echtem Authentik offen |
| Betrieb | Ein `compose.yaml`, Healthcheck, Backup und Restore | App- und Testprofil mit Healthcheck im Baum; Backup/Restore in ein leeres Volume mit Integritätsprüfung nachgewiesen (I03) |

Der künftige Backlog F01–F09 (persönliche Auswahl, visuelle Recherche, Shootingvorbereitung,
Regie, weitere Gestaltung, Zusammenarbeit, Portal, MCP, weitere Datenquellen) gehört **nicht** zu
v0.1.0. Aus F08 liegt eine Vorarbeit im Baum: ein lesender MCP-Zugang, eine
Browser-Erweiterung und ein Desktop-Share-Helfer für die Schnellerfassung
(siehe [`docs/mcp.md`](docs/mcp.md)).

## Schnellstart

Voraussetzungen: Docker mit Compose, für den Produktivbetrieb ein OIDC-Client bei Authentik
(siehe [`docs/betrieb.md`](docs/betrieb.md)), ein Domainname und der bestehende Reverse Proxy.

```sh
cp .env.example .env     # Werte eintragen, siehe Konfiguration
docker compose up -d --build
```

**Testprofil** – ohne echtes SSO, nur auf Loopback erreichbar (der `test`-Service setzt
`IDEAS_TEST_MODE=1` selbst):

```sh
docker compose --profile test up -d --build test
# Testserver auf http://127.0.0.1:8081, eigenes anonymes /data-Volume
docker compose --profile test down -v     # Testdaten verwerfen
```

Im Testmodus stellt das Backend Test-Identitäten bereit (POST mit `name` und `email`). Es
akzeptiert sie nur von Loopback; private Container-Adressen nur mit
`IDEAS_TEST_ALLOW_PRIVATE=1` (setzt nur das Testprofil). Der Port darf deshalb niemals
öffentlich erreichbar sein. Ein Produktivstart ohne OIDC-Konfiguration bricht mit einer klaren
Fehlermeldung ab; der `app`-Service braucht zusätzlich einen beim Start erreichbaren OIDC-Issuer.

> **Stand:** `compose.yaml`, Dockerfile und `.env.example` sind vorhanden, ebenso ein
> Healthcheck auf `/healthz`. Das Testprofil startet und läuft; der `app`-Service braucht die
> OIDC-Werte aus `.env`. CI prüft Ratchet, Go, Rune und den Compose-Stack mit Browsertests.

## Konfiguration

Alle Backend-Variablen werden in `backend/internal/config/config.go` gelesen (`IDEAS_PORT`
ausgenommen, das nur Compose liest). Unbekannte Werte fallen auf den Standard zurück;
Pflichtfelder werden beim Start geprüft.

| Variable | Standard | Pflicht | Bedeutung |
| --- | --- | --- | --- |
| `IDEAS_ADDR` | `:8080` | nein | Listen-Adresse des HTTP-Servers im Container. |
| `IDEAS_DATA_DIR` | `/data` | nein | Datenverzeichnis mit `ideas.db`, `media/`, `models/` und dem Schlüssel für verschlüsselte Cookies. Persistentes Volume. |
| `IDEAS_WEB_DIR` | `/srv/web` | nein | Verzeichnis mit den gebauten Rune- und Web-Shell-Dateien (im Image gesetzt). |
| `IDEAS_PUBLIC_URL` | `http://localhost:8080` | ja | Öffentliche Basis-URL ohne abschließenden Slash. Bei `https` werden Cookies mit `Secure` gesetzt. Der OIDC-Callback ist `${IDEAS_PUBLIC_URL}/auth/callback`. |
| `IDEAS_SESSION_TTL` | `168h` (7 Tage) | nein | Gültigkeit einer Anmeldesitzung (Go-Dauerformat, z. B. `24h`). |
| `IDEAS_MAX_UPLOAD_BYTES` | `52428800` (50 MiB) | nein | Maximale Uploadgröße. Der Reverse Proxy muss mindestens denselben Wert zulassen. |
| `IDEAS_MAX_PIXELS` | `50000000` | nein | Maximale Bildfläche (Breite × Höhe) vor der Verarbeitung. |
| `IDEAS_TEST_MODE` | `0` | nein | `1` aktiviert Test-Identitäten ohne SSO. Nur auf Loopback zulässig, niemals produktiv. |
| `IDEAS_OIDC_ISSUER` | – | ja (außer Testmodus) | Issuer-URL des Authentik-OIDC-Providers. |
| `IDEAS_OIDC_CLIENT_ID` | – | ja (außer Testmodus) | Client-ID der OIDC-Anwendung. |
| `IDEAS_OIDC_CLIENT_SECRET` | – | ja (außer Testmodus) | Client-Secret. Geheim halten, nur über `.env`/Secrets setzen. |
| `IDEAS_OIDC_SCOPES` | `openid profile email` | nein | Angeforderte Scopes, durch Leerzeichen getrennt. |
| `IDEAS_ALLOWED_EMAILS` | – | praktisch ja | Kommagetrennte Allowlist einzelner E-Mail-Adressen (klein geschrieben). |
| `IDEAS_ALLOWED_DOMAINS` | – | praktisch ja | Kommagetrennte Allowlist von Domains; jede Adresse dieser Domain wird zugelassen. |
| `IDEAS_AI_BASE_URL` | – | nein | Basis-URL des OpenAI-kompatiblen Text-Adapters. KI ist nur aktiv, wenn auch `IDEAS_AI_MODEL` gesetzt ist. |
| `IDEAS_AI_API_KEY` | – | nein | API-Schlüssel für den Text-Adapter. Geheim halten. |
| `IDEAS_AI_MODEL` | – | nein | Modellname für Titel, Tags, Zusammenfassungen und Varianten. |
| `IDEAS_AI_MAX_PENDING_PER_USER` | `3` | nein | Maximale Zahl gleichzeitig offener KI-Jobs pro Konto; darüber HTTP 429 mit `Retry-After`. `0` oder negativ deaktiviert die Grenze. |
| `IDEAS_AI_REQUESTS_PER_HOUR` | `30` | nein | Maximale Zahl gestarteter KI-Jobs pro Konto und Stunde; darüber HTTP 429 mit `Retry-After`. `0` oder negativ deaktiviert die Grenze. |
| `IDEAS_TRANSCRIBE_CMD` | – | nein | Kommandozeile der lokalen Transkription; `{input}` und `{output}` werden ersetzt. Ohne Eintrag ist Diktat deaktiviert. |
| `IDEAS_WHISPER_MODEL` | `/data/models/ggml-base.bin` | nein | Pfad zum lokalen Whisper-Modell. Das Modell wird **nicht** mitgeliefert. |
| `IDEAS_JOB_SLOTS` | `3` | nein | Gleichzeitig laufende Hintergrundjobs (1..16). |
| `IDEAS_JOB_PER_OWNER` | `1` | nein | Höchstens gleichzeitige Jobs pro Konto (1..`IDEAS_JOB_SLOTS`); unterhalb der Slot-Zahl kann ein Konto die Queue nicht monopolisieren. |
| `IDEAS_JOB_RETENTION` | `168h` | nein | Aufbewahrung erledigter und fehlgeschlagener Jobs; der Worker löscht ältere Zeilen. Offene Jobs bleiben immer erhalten, `0` hebt die Aufbewahrung auf. |
| `IDEAS_OBJECT_STORAGE_ENDPOINT` | – | nein | S3-kompatibler Endpoint für Originale. Alle `IDEAS_OBJECT_STORAGE_*` leer = nur lokales Dateisystem (Standard). |
| `IDEAS_OBJECT_STORAGE_BUCKET` | – | nein | Bucket im Objektspeicher. |
| `IDEAS_OBJECT_STORAGE_REGION` | `us-east-1` | nein | Region für die Signatur. |
| `IDEAS_OBJECT_STORAGE_PREFIX` | `ideas` | nein | Namensraum innerhalb des Buckets. |
| `IDEAS_OBJECT_STORAGE_ACCESS_KEY` | – | nein | Access Key. Geheim halten. |
| `IDEAS_OBJECT_STORAGE_SECRET_KEY` | – | nein | Secret Key. Geheim halten. |

Hinweise:

- `IDEAS_PORT` (Standard `8080`) wird nicht vom Backend gelesen, sondern nur von
  `compose.yaml` für das Host-Port-Mapping; im Container lauscht der Server immer auf `:8080`.
- Ist keine Allowlist gesetzt, lässt `auth.allowed` im Produktivbetrieb niemanden zu – der Start
  prüft das nicht, die Anmeldung wird aber abgewiesen. Mindestens `IDEAS_ALLOWED_EMAILS` oder
  `IDEAS_ALLOWED_DOMAINS` setzen (`.env.example` sagt dasselbe).
- Ohne KI-Konfiguration bleibt das Produkt vollständig benutzbar; nur automatische Vorschläge
  entfallen.
- Ohne Transkriptions-Kommando und Modell bleibt Text- und Bildimport möglich; Diktat entfällt.

## Entwicklung

Alles baut und testet in Docker – Go, Rust, Node und wasm-bindgen werden auf dem Host nicht
benötigt. Der lokale Prüfeinstieg ist:

```sh
scripts/check.sh
```

Das Skript führt `ratchet check` sowie die Go- und Rust-Gates aus und überspringt Schritte laut,
wenn eine Toolchain fehlt. Die Gates sind in
`ratchet.config.jsonc` definiert, die Baseline in `ratchet.baseline.json`; CI führt dieselben
Prüfungen bei jedem Pull Request und auf `main` aus.

- Go: `gofmt -l`, `go vet ./...`, `go test ./...` (Modul `backend/`).
- Rust/WASM: `cargo fmt --check`, `cargo clippy --all-targets -- -D warnings`, `cargo test` (`frontend/`).
- Browser: Playwright-E2E gegen die gebaute App (Suite unter `tests/e2e`; der Browser-Lauf ist Teil der CI-Abnahme).

## Repository-Layout

```
backend/
  cmd/server/        HTTP-Einstieg und Router
  internal/api/      HTTP-Endpunkte, Gastseiten, PDF und Share-Target
  internal/auth/      OIDC-Login (PKCE, State, Nonce), Sessions, CSRF, Testmodus
  internal/config/    Umgebungskonfiguration und Startvalidierung
  internal/media/     Upload-Prüfung, Originale, bereinigte Vorschauen, Rot/Gelb-Marker
  internal/publication/  unveränderliche Freigabestände, Vorschau und PDF-Vorlage
  internal/ai/        optionaler OpenAI-kompatibler Textadapter
  internal/linkimport/  SSRF-sicherer Linkimport
  internal/jobs/      Lease-basierter Job-Runner
  internal/store/     SQLite (WAL, FTS5, Fremdschlüssel), Migrationen, Abfragen
frontend/             Rune-App (Rust/WASM): Inbox, Detail, Boards, Freigaben, PDF
web/                  Web-Shell: Manifest, Service Worker, Share Target, Offline-Seite
scripts/              check.sh, web-build.sh, Loader, Icon-Generator
tests/e2e/            Playwright-Suite für Browser-Tests
tests/screenshots/    Playwright-Harness für den UI-Review
docs/                 Architektur und Betrieb
.github/workflows/    CI-Gates
compose.yaml          App und Testprofil, ein Daten-Volume
Dockerfile            mehrstufig: Rune/WASM, Go, Laufzeit
.env.example          Beispielkonfiguration
```

## Datenschutz

- Originale liegen außerhalb des Webroots; ausgeliefert werden nur ausdrücklich erzeugte,
  bereinigte Vorschauen ohne Originaldateinamen, GPS- oder Kamerametadaten. Das Original selbst
  erreicht nur der Eigentümer über die authentifizierte Original-Route.
- Rot markierte Bilder (Dateiname `-Rot` oder rotes XMP-Label) werden niemals geteilt, an die KI
  geschickt oder exportiert. Gelb markierte Bilder dürfen nur als anonymisierte Vorschau
  weitergegeben werden. Die zentrale Durchsetzung in allen Ausgabepfaden ist im Baum (I05); die
  Gelb-Freigabe per Oberfläche ist noch offen (#48).
- Jedes private Objekt gehört genau einem Eigentümer; Zugriffsprüfungen beginnen immer bei
  diesem Feld. Interne Rechte sind explizit, personen- und objektgebunden, gestuft
  (Lesen, Kommentieren, Bearbeiten) und widerrufbar. Ein Personenvermerk allein öffnet nichts.
- Öffentliche Gastseiten zeigen ausschließlich den veröffentlichten, unveränderlichen Stand.
  Bereits heruntergeladene PDFs oder Screenshots lassen sich nicht zurückholen.
- Tokens, Dateinamen und GPS-Daten erscheinen nicht in Logs. Secrets gehören in `.env` oder
  Secrets, niemals ins Repository, Image oder in Issues.
- In Tests, Screenshots und Issues werden ausschließlich synthetische Daten verwendet.

## Mitwirken

- Ein Issue pro Aufgabe, Branch `<type>/<slug>`, niemals direkt auf `main`.
- PR mit `Closes #N` im Text, Squash-Merge.
- Conventional Commits, ein Commit pro Aufgabe, nur explizite Pfade.
- Jeder Commit trägt einen `Verify:`-Footer mit den ausgeführten Befehlen und ihrem Ergebnis.
- Oberfläche und Benutzerhilfe sind deutsch; Code, Kommentare, Tests und Repository-Dokumente
  englisch.
- Keine echten Kundendaten, privaten Originalbilder oder echten Konten in Tests, Screenshots
  oder Issues.
