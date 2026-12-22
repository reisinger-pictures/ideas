# Architektur

Dieses Dokument beschreibt das Zielbild von Ideas v0.1.0, die tragenden Entscheidungen und den
Stand im Baum. Es ist bewusst ehrlich: was noch nicht implementiert ist, wird als geplant
gekennzeichnet.

Siehe auch: [README](../README.md) · [Betriebsanleitung](betrieb.md) · [CHANGELOG](../CHANGELOG.md)

## Überblick

Ein Dienst, ein Container, ein Daten-Volume. Das Go-Backend liefert die API und die öffentlichen
Gastseiten aus; die angemeldete Anwendung ist eine Rune-PWA im Browser. Es gibt keine separaten
Daemons für Datenbank, Cache oder Warteschlange.

```
Android-Share-Target / Desktop-Paste / Drop
              │
     Rune-PWA (Rust/WASM)  +  schlanke Browser-Brücke
              │  HTTPS/JSON          (Manifest, Service Worker,
              │                       IndexedDB, Datei-/Audiozugriff)
              ▼
        Go-Backend (ein Prozess)
        ├── OIDC / Authentik (Authorization Code + PKCE)
        ├── SQLite (WAL, FTS5, Fremdschlüssel, Migrationen)
        ├── Medien-Dateisystem außerhalb des Webroots
        ├── persistente Jobs mit Leases und Wiederholungen
        ├── KI-Adapter (Hans oder OpenAI-kompatibel, optional)
        ├── lokale Transkription (kurzlebiger Prozess, optional)
        └── serverseitige Gastseiten (HTML) für Veröffentlichungen
```

## Komponenten

- **Go-Backend** – modular aufgebauter Dienst: `auth`, `config`, `media`, `store` und die
  HTTP-Schicht. Ein Prozess, ein Binary, keine verteilten Zustände.
- **Rune-Frontend** – die produktive Inbox als Rune-App (Rust/WASM), inklusive Fotokarten,
  Texterfassung, Touch-Scroll und Dateiauswahl.
- **Browser-Brücke** – minimales JavaScript nur für das, was WASM nicht selbst kann: Manifest,
  Service Worker, IndexedDB, Datei- und Audiozugriff, Clipboard, Navigation und native
  Eingabefelder.
- **SQLite** – alle strukturierten Daten; Medien liegen als Dateien daneben.
- **Job-Runner** – Hintergrundarbeit (Linkimport, Transkription, KI, PDF) als Zeilen in der
  Datenbank, mit Lease, Zeitlimit, begrenzten Wiederholungen und Wiederanlauf nach Neustart.
- **KI-Adapter** – optionaler Text-Adapter; ohne ihn bleiben Erfassung, Organisation, Vorlagen,
  Freigaben und PDF vollständig nutzbar.
- **Transkription** – kurzlebiger lokaler Prozess mit Modell-Cache; kein stiller Cloud-Fallback.
- **OIDC** – Anmeldung über Authentik, explizite Allowlist.
- **Gastseiten** – öffentliche, responsive HTML-Seiten aus dem veröffentlichten Stand, ohne
  Anmeldung und ohne GPU-Anforderung.

## Entscheidungen

**E1 · Rune ist auf einen Commit gepinnt.**
Rune kommt aus `anomalyco/rune`, gepinnt auf den vollständigen SHA
`594fa750d1bba3fdd0071c08f6d51f43c3ac8901` (Dev-Zweig). Der Dev-Zweig wird nie umgeschrieben;
Upgrades erfolgen bewusst durch einen neuen Pin samt Lockfile- und Toolchain-Anpassung. Ein
beweglicher Branch wäre kein reproduzierbarer Build. *Status: Pin in `Cargo.toml` und in der
Web-Shell dokumentiert; Rune-App im Baum.*

**E2 · Go als modularer Dienst, kein Microservice-Split.**
Ein Prozess mit klar getrennten Paketen ist für einen Einzelplatz-Server einfacher zu betreiben,
zu sichern und zu debuggen. *Status: Dienst mit getrennten Paketen im Baum.*

**E3 · SQLite mit WAL, FTS5, Fremdschlüsseln und Migrationen.**
WAL erlaubt Lesen während des Schreibens, FTS5 liefert die Volltextsuche, Fremdschlüssel halten
die Besitz- und Löschbeziehungen konsistent. Migrationen sind eingebettet und laufen
transaktional und nur vorwärts (es gibt keine Down-Migrationen). *Status: im Baum
(`store.Open`, `migrations/0001_init.sql` bis `migrations/0020_collection_asset_origin.sql`).*

**E4 · Originale liegen außerhalb des Webroots.**
Der Webserver liefert nur ausdrücklich erzeugte, bereinigte Ableitungen aus. Die einzige
Ausnahme ist das Original an seinen Eigentümer über `GET /api/assets/{id}/original`;
Leser und Gäste erhalten es nie. Private Kommentare und Metadaten bleiben unerreichbar.
*Status: im Baum (`media.Importer`, Ablage unter `media/orig` und `media/preview`).*

**E5 · Ein `compose.yaml` für alles.**
App, Volume und Healthcheck in einer Datei; TLS macht der bestehende Reverse Proxy. Kein zweiter
Dienst, kein Docker-Socket im Container. Das Testprofil ist ein Profil derselben Datei, keine
zweite Compose-Datei. *Status: `compose.yaml` mit `app`- und `test`-Service im Baum.*

**E6 · Veröffentlichungen sind unveränderliche Snapshots.**
Beim Veröffentlichen wird eine serverseitige Kopie der ausgewählten Texte und bereinigten
Bildvarianten erzeugt. Spätere Entwurfsänderungen berühren den Stand nicht; Widerruf, Ablauf und
Passwort gelten sofort. Eine nachträgliche Rot-Markierung eines Assets blockiert alle betroffenen
Stände. *Status: im Baum (`publication/service.go`, Gastseiten `/p/` und persönliche
Einladungen `/i/`, PDF); die Eigentümer-Vorschau zeigt dieselbe Seite wie die spätere Gastseite,
ohne etwas zu speichern; Rot wird bei jeder Gastseite, jedem Medium und jedem PDF erneut
geprüft.*

**E7 · Hintergrundarbeit sind Zeilen mit Lease.**
Jobs sind persistent, idempotent (Dedupe-Schlüssel), haben ein Zeitlimit und begrenzte
Wiederholungen. Mehrere Slots führen Jobs parallel aus, pro Konto nur eine begrenzte Zahl;
ein Circuit Breaker pro Job-Kind lässt einen dauerhaft fehlschlagenden Provider schnell
scheitern, statt Slots zu blockieren. Ein abgestürzter Prozess hinterlässt keine halben
Datensätze; nach dem Neustart läuft die Arbeit weiter. *Status: im Baum (`jobs/worker.go`,
`store/jobs.go`).*

**E8 · Zugriff beginnt immer beim Eigentümer.**
Jedes private Objekt trägt `owner_id`; jede Abfrage filtert darauf und prüft auch bei erratenen
IDs. Interne Freigaben sind explizite, personengebundene Zeilen in `idea_grants`, keine
Eigentumsübertragung. Jede Zeile trägt eine Fähigkeit (`capability`): `read` < `comment` <
`edit`; der Eigentümer hat immer `edit`. `edit` umfasst Inhalt und Status, nicht die
Eigentümer-Flags `favorite` und `archived`. Ein privater Personenvermerk (`person_links`) erzeugt
nie Zugriff.
*Status: serverseitig durchgesetzt (`store.RequireIdeaCapability` in Detail, Bearbeiten,
Bildnotizen und Zusammenarbeits-Kommentaren; eigentümergebundene Abfragen für alles Weitere).
Leser sehen eine schreibgeschützte Ansicht ohne Freigaben, Personenvermerke, private
Bildnotizen und Quellen; Kommentare der Zusammenarbeit sehen alle Konten mit Zugriff.
Rechte-Matrix: `TestCollaborationCapabilityMatrix`, `TestCollaborationPermissionMatrix`.*

**E9 · OIDC mit expliziter Allowlist.**
Authorization Code mit PKCE, State und Nonce, validiertem Issuer und Audience; serverseitige
Sessions, CSRF-Schutz, Logout, sichere Cookies. Ein gültiger Login eines nicht gelisteten
Kontos erzeugt weder Session noch Datenzugriff. *Status: im Baum (`auth`); die Abnahme mit einem
echten Authentik-IdP steht aus.*

**E10 · Testmodus nur auf Loopback.**
`IDEAS_TEST_MODE=1` erlaubt Test-Identitäten ohne SSO, aber nur für Loopback-Adressen;
private Container-Adressen gelten nur mit explizitem `IDEAS_TEST_ALLOW_PRIVATE=1` (nur im
Testprofil gesetzt). Im Testprofil wird der Port ausschließlich an `127.0.0.1` gebunden.
Produktivstart ohne OIDC-Konfiguration bricht mit Feldnamen ab. *Status: im Baum
(`auth.TestLogin`, `config.Validate`, `compose.yaml`).*

**E11 · Gastseiten sind serverseitiges HTML.**
Besucher brauchen weder Konto noch WebGPU. Die Seite entsteht aus demselben freigegebenen
Layoutmodell wie Vorschau und PDF. *Status: im Baum (`backend/internal/api/public.go`,
`/p/{token}`); persönliche Einladungen unter `/i/{token}` binden Favoriten und Notizen an den
eingeladenen Empfänger, nicht an den bloßen Share-Link.*

**E12 · KI ist optional und revisionsgebunden.**
Ergebnisse werden an die Ideen-Revision gebunden, aus der sie entstanden sind; eine verspätete
Antwort überschreibt keine neuere Bearbeitung. Bestätigte Vorgaben und Ausschlüsse werden nicht
überschrieben, Rot-markierte Bilder nie gesendet. Ohne KI funktioniert alles andere.
*Status: Adapter und Bedienung im Baum (`backend/internal/ai`, KI-Karte im Ideendetail); ohne
`IDEAS_AI_*`-Konfiguration bleibt die Funktion aus, alles andere läuft weiter.*

**Hans-Prüfung (I10):** Im Repository liegt keine Hans-Spezifikation oder API-Dokumentation vor.
Geprüft wurden daher keine Hans-Endpunkte, und es wird keine API-Kompatibilität angenommen. Die
einzige dokumentierte Anbindung ist der konfigurierbare OpenAI-kompatible Chat-Completions-
Adapter (`IDEAS_AI_BASE_URL`, `IDEAS_AI_MODEL`, optional `IDEAS_AI_API_KEY`) für Titel, Tags,
Zusammenfassung, Präsentationstext und Varianten. Zero Data Retention wird nicht vorausgesetzt;
es gibt keinen stillen Cloud-Fallback. Liegt später eine belastbare Hans-Spezifikation vor, wird
sie hinter demselben Adapter angebunden.

**E13 · Qualitätsschranken ab dem ersten Commit.**
`ratchet` prüft Go-, Rust- und Browser-Code gegen eine Baseline; CI läuft bei jedem PR und auf
`main`. Fehlende Abdeckung wird durch native Toolchains ergänzt. *Status: im Baum
(`ratchet.config.jsonc`, `ratchet.baseline.json`, `.github/workflows/ci.yml`, `scripts/check.sh`).*

Abdeckung und Ergänzung (Stand I01):

| Bereich | ratchet-Regel | Ergänzende native Prüfung |
| --- | --- | --- |
| Go-Backend | `todo-markers`, `go-panic` (textuell) | `gofmt`, `go vet`, `go test -tags sqlite_fts5` |
| Rust/Rune-Frontend | `todo-markers`, `rust-unsafe` (textuell) | `cargo fmt`, `cargo clippy -D warnings`, `cargo test` |
| Browser-Brücke (JS/Service Worker) | `todo-markers` | `node --check`, Playwright-E2E |
| Repository-Regeln | Preset `agent-rules` (AGENTS.md vorhanden/benannt/Zeilenlimit, Plan-Status, unverifizierte Commits, unangetastete Gates) | Review pro Änderung |

Der Negativfall wurde temporär nachgewiesen: eine Datei mit einem `TODO`-Marker ließ
`ratchet check` mit `FAIL todo-markers 1 > 0` und Exit 1 scheitern; nach Entfernen war der Lauf
wieder grün (9/9 Gates). Pauschale Ausnahmen gibt es nicht.

**E14 · MCP ist lesend und eigentümergebunden.**
Der MCP-Zugang (`POST /mcp`) nutzt dieselbe Sitzung wie die App, bietet nur die zwei
Lesewerkzeuge `ideas_list` und `ideas_get` und gibt ausschließlich eine feste Feldliste zurück:
keine Medien, keine Personenvermerke, keine Kommentare, keine Freigaben, keine Quellen. Jede
Abfrage filtert auf das angemeldete Konto; eine fremde Idee antwortet wie eine fehlende, ohne
Inhalt. Schreibwerkzeuge gibt es nicht. *Status: im Baum (`backend/internal/mcp`), Details in
[mcp.md](mcp.md).*

**E15 · Portal-Verknüpfungen sind privat, Übergaben werden erneut geprüft.**
Shootings, als fertig markierte Bilder und Übergaben hängen am Eigentümer; Leser einer
geteilten Idee erhalten sie nie. Eine Übergabe an Auswahl, Website oder Instagram-Planer wird
beim Vorbereiten und beim Ausführen erneut auf Eigentum, Rot und nicht freigegebenes Gelb
geprüft; ein nachträglich gesperrtes oder gelöschtes Bild lehnt sie ab. Es gibt keinen
automatischen Upload: das Ziel erhält nur das geprüfte Paket. *Status: im Baum
(`backend/internal/portal`, `store/portal.go`); die Zielsysteme sind in dieser Fassung nicht
angebunden.*

## Datenmodell

Alle IDs sind zufällige, präfixierte Text-IDs; Zeitstempel sind RFC-3339-Strings in UTC. Private
Tabellen hängen über `owner_id` an `users`.

| Tabelle | Zweck | Bezug |
| --- | --- | --- |
| `users` | SSO-Konto (Issuer, Subject, E-Mail, Anzeigename) | Wurzel |
| `ideas` | Idee mit Titel, Text, Status, Favorit, Archiv, Client-ID | `owner_id` |
| `idea_revisions` | nachvollziehbare Fassungen einer Idee | über `idea_id` |
| `assets` | Original-Metadaten (Art, MIME, Größe, Maße, SHA-256, Rot/Gelb, Gelb-Freigabe) | `owner_id`, `idea_id` |
| `idea_assets` | Zuordnung Bild ↔ Idee mit Rohtext und Übernehmen/Ändern/Vermeiden | über beide |
| `sources` | importierte Links mit Titel, Abrufzeit, Status und Fehlerhinweis | über `idea_id` |
| `link_candidates` | abgerufene Bildkandidaten eines Links bis zur Auswahl, mit Original und bereinigter Vorschau | `owner_id`, `idea_id`, `source_id` |
| `tags`, `idea_tags` | frei vergebbare Schlagwörter | `owner_id` |
| `person_links` | privater Vermerk zu einer Person; gewährt nie Zugriff | `owner_id` |
| `idea_grants` | explizite Fähigkeit (`read`/`comment`/`edit`) für ein benanntes Konto, widerrufbar | `grantee_user_id` |
| `idea_comments` | Zusammenarbeits-Kommentare einer Idee mit Autor und Zeitpunkt | über `idea_id` |
| `prep_items` | Shootingvorbereitung einer Idee: Requisiten, Einkauf (Menge, Preis), Outfits, Farben, Locations, Licht, Kamera | über `idea_id`; Preise nur in eigentümergebundenen Abfragen |
| `boards`, `sections`, `blocks` | Moodboards mit Kapiteln und Bild-, Galerie-, Link- und Textblöcken (Darstellung und bis zu vier Galeriebilder je Block) | `owner_id` |
| `publications` | unveränderlicher Freigabestand inkl. Passwort-Hash, Ablauf, Widerruf | `owner_id` |
| `publication_assets` | bereinigte Ableitungen im Freigabestand | über `publication_id` |
| `share_links` | Links; gespeichert wird nur der Token-Hash | über `publication_id` |
| `share_recipients` | persönliche Einladungen; gespeichert wird nur der Token-Hash und die Bezeichnung des Gasts | `publication_id` |
| `selections` | Favoriten und Notizen je eingeladenem Empfänger | `recipient_id` (gehört zu genau einer Veröffentlichung) |
| `shootings`, `idea_shootings` | privater Shooting-Kontext einer Idee; die Verknüpfung gewährt niemandem Zugriff | `owner_id` |
| `idea_finished_assets` | als fertig markierte Bilder einer Idee | über `idea_id`, `asset_id` |
| `handoffs`, `handoff_assets` | geprüfte Übergabe an Auswahl/Website/Instagram mit Audit-Spur; die Materialzeile behält die Asset-ID ohne Fremdschlüssel | `owner_id` |
| `collections`, `collection_assets` | explizite Offline-Sammlung eines Archiv-Imports; die Mitgliedschaft merkt sich, ob das Bild aus diesem Import stammt | `owner_id`, `idea_id` |
| `visual_index` | wahrnehmungsbasierter Fingerabdruck teilbarer Bilder für Ähnlichkeit und Duplikate | `owner_id`, `idea_id`, `asset_id` |
| `jobs` | persistente Hintergrundarbeit mit Lease, Versuchen, Fehler | `owner_id` |
| `ai_results` | KI-Ausgabe, gebunden an Ideen-Revision und Art | über `idea_id` |
| `sessions` | serverseitige Sitzungen mit CSRF-Token und Ablauf | `user_id` |
| `idea_search` | FTS5-Index über Titel, Text, Kommentare, Transkripte | Joins prüfen Eigentümer erneut |

`0002_indexes.sql` ergänzt einen eindeutigen Index auf `sources(idea_id, url)` (idempotenter
Linkimport) und einen Index auf `publication_assets(asset_id)` für die Sperrprüfung pro
Veröffentlichung. `0003_publication_snapshot.sql` löst die Veröffentlichungs-Medien vom
Asset-Lebenszyklus. `0004_asset_identity.sql` macht Uploads idempotent: eindeutig über
`(owner_id, idea_id, sha256)`, sodass ein wiederholter Upload dieselbe Asset-Zeile trifft und
`store.CreateAsset` beide Inserts in einer Transaktion ausführt. `0006_link_candidates.sql`
legt die Kandidaten eines Linkimports ab (Bytes in der Zeile, damit ein verworfener Kandidat
nichts auf der Platte hinterlässt) und ergänzt Status und Fehlerhinweis an `sources`.
`0013_invitations.sql` ersetzt die nie beschriebene `selections`-Tabelle durch eine Fassung je
eingeladenem Empfänger und legt `share_recipients` an: zwei Gäste desselben Stands überschreiben
einander nie.
`0016_portal_handoffs.sql` legt Shootings, fertige Bilder und Übergaben an; `handoff_assets`
behält die Asset-ID bewusst ohne Fremdschlüssel, damit ein gelöschtes Bild die Übergabe weiter
blockiert statt sie zu verstecken. `0017_collections.sql` legt die Offline-Sammlungen an;
`0018_visual_index.sql` legt den wahrnehmungsbasierten Bildindex an; er enthält nur teilbare
Bilder und wird bei jeder Mark-Änderung mitgepflegt. `0019_shooting_prep.sql` legt die
Vorbereitungslisten einer Idee an; die Preis-Spalte wird nur von eigentümergebundenen Abfragen
gelesen, geteilte Stände wählen sie nie aus. `0020_collection_asset_origin.sql` merkt je
Sammlungs-Mitglied, ob der Import das Bild selbst angelegt hat, damit das Löschen einer Sammlung
keine geteilten oder vorher hochgeladenen Dateien entfernt.

Backup und Restore des Daten-Volumes sind in [betrieb.md](betrieb.md) beschrieben und durch
`TestBackupRestoreIntoEmptyDirectory` (Wiederherstellung in ein leeres Verzeichnis mit
`PRAGMA integrity_check`) nachgewiesen.

## API-Oberfläche

Der Router ist im Baum (`backend/internal/api/api.go`); die folgende Übersicht ist der Stand der
registrierten Pfade:

| Gruppe | Inhalt | Zugang |
| --- | --- | --- |
| Anmeldung | Login-Start, `/auth/callback`, Logout, Test-Login | Browser; Test-Login nur Loopback im Testmodus |
| Ideen | Anlegen, Lesen, Ändern, Löschen, Status, Archiv, Tags, Favoriten, Suche | angemeldetes Konto, eigentümergebunden |
| Medien | Upload, bereinigte Vorschau (`/media/`), Bildnotizen, Gelb-Freigabe | Eigentümer; Leser nur freigegebene Felder |
| Sammlungen | Archiv importieren, Sammlungen auflisten und löschen (`/api/ideas/{id}/collections`, `/api/collections/{id}`) | Eigentümer |
| Visuelle Recherche | Bildindex, Textsuche mit Bildtreffern, ähnliche Bilder, Duplikatvorschläge (`/api/visual-index`, `/api/visual-search`, `/api/duplicates`) | Eigentümer; der Index enthält nur teilbare Bilder |
| Linkimport | Link abrufen, Status, Bildkandidaten ansehen, auswählen, verwerfen | Eigentümer |
| Diktat/Jobs | Audio-Upload, Transkription anfordern, Job-Status | Eigentümer |
| KI | Vorschläge und Varianten anfordern (`POST /api/ideas/{id}/ai`), Job-Status (`GET /api/jobs/{id}`), Ergebnis im Detail übernehmen | Eigentümer, nur zulässige Assets |
| Regie | Regieplan aus mehreren Ideen mit Reihenfolge, Beschreibungen, Fragen und Checkliste (`POST /api/directing-plans`) | angemeldetes Konto, eigentümer- oder freigabebegrenzt |
| Boards | Boards, Kapitel, Blöcke, Vorlagen, Neugestaltung | Eigentümer |
| Interne Freigabe | Rechte vergeben/ändern, auflisten und widerrufen (`/api/ideas/{id}/grants`); freigegebene Ideen lesen (`GET /api/ideas/shared`); Zusammenarbeits-Kommentare (`/api/ideas/{id}/comments`) | Eigentümer vergibt; Leser liest; Kommentieren/Bearbeiten nur mit passender Fähigkeit |
| Shootingvorbereitung | Listen lesen und ändern (`/api/ideas/{id}/prep`), Einkaufsliste als PDF (`/api/ideas/{id}/prep/shopping.pdf`) | Eigentümer ändert und druckt; Leser liest ohne Kosten |
| Veröffentlichung | Eigentümer-Vorschau (HTML/PDF), veröffentlichen, Link widerrufen, Ablauf, Passwort | Eigentümer |
| Persönliche Einladung | Einladungen anlegen (`/api/publications/{id}/invitations`), Rückmeldungen lesen (`/api/publications/{id}/feedback`) | Eigentümer; Gast über seinen Einladungs-Token |
| Portal | Shootings anlegen/verknüpfen, fertige Bilder markieren, Übergabe vorbereiten und ausführen (`/api/ideas/{id}/handoffs`, `/api/handoffs/{id}/deliver`) | Eigentümer; Leser sehen nichts davon |
| PDF | Download aus dem freigegebenen Stand | Eigentümer oder gültiger Link |
| Öffentlich | Gastseite (`/p/`), Bildvarianten, PDF | Link-Token (optional Passwort) |
| Persönliche Gastseite | Stand mit eigener Auswahl (`/i/{token}`), Bildvarianten, Favoriten/Notizen speichern | Einladungs-Token (optional Passwort) |
| Share Target | POST multipart von Android (`/share`) | Web-Shell puffert lokal, konto-gebunden und dedupliziert; ohne aktiven Service Worker ein kurzlebiger Server-Stash (`/share/resume/`) mit Eigentümer-Kennung |
| MCP | JSON-RPC über HTTP (`POST /mcp`): Ideen auflisten und lesen, nur erlaubte Textfelder | angemeldetes Konto, eigentümergebunden, ohne Schreibwerkzeuge |
| Schnellerfassung | `/capture` (deutsches Formular) für Browser-Erweiterung und Desktop-Share-Helfer | angemeldetes Konto, CSRF im Formular |
| Betrieb | `/healthz` | intern (Compose-Healthcheck) |

## Stand im Baum

Vorhanden:

- `backend/internal/config` – vollständige Umgebungskonfiguration inkl. Startvalidierung.
- `backend/internal/store` – SQLite-Verbindung (WAL, Fremdschlüssel), Migrationen
  (`0001_init.sql` bis `0020_collection_asset_origin.sql`) und Abfragen für Ideen, Assets, Boards, Jobs,
  Sessions, Benutzer, Linkkandidaten, Portal-Übergaben und Extras.
- `backend/internal/auth` – OIDC-Code-Flow mit PKCE, State und Nonce, Allowlist, serverseitige
  Sessions, CSRF-Prüfung, Loopback-Test-Login.
- `backend/internal/media` – Inhaltsprüfung, Größen-/Pixelgrenzen, EXIF-Orientierung, bereinigte
  JPEG-Vorschauen, Rot/Gelb-Erkennung aus Dateiname und XMP-Label.
- `backend/internal/api` – HTTP-Router (`cmd/server`), eigentümergebundene Endpunkte für Ideen,
  Assets, Boards, Freigaben, KI und Diktat, Gastseiten unter `/p/` und `/i/`, PDF und
  Share-Target-Fallback.
- `backend/internal/publication`, `portal`, `pdf`, `ai`, `directing`, `transcribe`, `linkimport`,
  `jobs` – unveränderliche Veröffentlichungen, die erneut geprüfte Übergabe an Folgeprozesse,
  PDF-Erzeugung, optionaler KI-Adapter, Regiepläne aus mehreren Ideen, lokale Transkription,
  SSRF-sicherer Linkimport und der Lease-basierte Job-Runner.
- `backend/internal/mcp` – lesender MCP-Vertrag (JSON-RPC über HTTP) mit zwei Werkzeugen und
  expliziter Feldliste; erreichbar über `POST /mcp`.
- `extension/`, `scripts/ideas-share.mjs` – Manifest-V3-Browser-Erweiterung ohne Host-Rechte und
  Desktop-Share-Helfer; beide öffnen nur die konto-gebundene Erfassungsseite `/capture`.
- `frontend/` – Rune-PWA (Inbox, Ideenerfassung, Detail mit Kommentaren, Bildnotizen,
  Linkimport-Auswahl und Portal-Übergabe, Moodboards, Regieplan aus der Auswahl,
  Freigeben/Widerrufen, PDF) mit nativen Headless-Tests und Anbindung an die API.
- `web/` – Web-Shell mit deutschem Manifest, Share Target, Service Worker (nur öffentliche
  App-Shell im Cache) und Offline-Seite.
- `compose.yaml`, `Dockerfile`, `.env.example` – App- und Testprofil, Healthcheck, mehrstufiger
  Build.
- `tests/e2e` – Playwright-Suite (Anmeldung, Erfassung, Isolation, Teilen, Datenschutz, PDF,
  No-GPU-Pfad); `tests/screenshots` – Playwright-Harness für den UI-Review.
- Repository-Grundlage – `AGENTS.md`, `ratchet.config.jsonc`, `ratchet.baseline.json`,
  `scripts/check.sh`, CI-Workflow.

In Arbeit bzw. noch nicht vollständig: Linkimport-Bedienung mit Kandidatenauswahl (#46),
erweiterte Bildnotiz-Bearbeitung und Diktat-Zuordnung (#47), Gelb-Freigabe- und
Leserechtsverwaltung in der Oberfläche (#48), die Abnahme mit einem echten Authentik-IdP, das
Share-Target auf einem Android-Gerät, der GPU-Renderpfad, der UI-Review (der Screenshot-Harness
liegt unter `tests/screenshots`) sowie Messungen zu Speicher und Laufzeit (I16). Backup und
Restore des Daten-Volumes sind dagegen im Betrieb dokumentiert und im Test nachgewiesen. Der
Milestone v0.1.0 führt den Detailstand.

## Offene Risiken

| Risiko | Wirkung | Umgang |
| --- | --- | --- |
| Rune ist eine Vorabversion vom Dev-Zweig | API-Änderungen beim Upgrade | Fester SHA-Pin, bewusste Upgrades, Lockfiles, CI-Build |
| Kein WebGPU im Browser | Nur WebGL2-Pfad oder CPU-Boot für erste Frames | Dual-Build (WebGPU + WebGL2); ohne GPU eine deutsche Erklärung statt einer weißen Seite. Der echte GPU-Pfad ist in der Browser-Suite nicht abgedeckt (I15) |
| Transkriptionsmodell wird nicht mitgeliefert | Diktat ohne Modell nicht nutzbar | Klare Fehlermeldung, dokumentierte Modellbereitstellung (I09) |
| Speicherziel unter 100 MiB im Leerlauf | Ressourcenverbrauch auf dem Server | Erst in I16 gemessen; bei Überschreitung Ursache dokumentieren statt beschönigen |
| SQLite ist ein Einzelinstanz-System | Kein horizontales Skalieren | Ein Container, ein Volume; Backup statt Parallelbetrieb |
| SSRF beim Linkimport | Zugriff auf interne Netze | Öffentliche Ziele, DNS- und Verbindungsprüfung, jede Weiterleitung erneut prüfen (I08) |
| Race zwischen Freigabeprüfung und Veröffentlichung | Gesperrtes Bild könnte im Snapshot landen | Die Snapshot-Erzeugung prüft Rot in derselben Transaktion erneut; `TestPublishRaceRedMark` deckt den Rot-Fall ab (I13) |
| Leere Allowlist im Produktivbetrieb | Niemand kann sich anmelden | Bewusster sicherer Default: Code lässt niemanden zu, `.env.example` verlangt mindestens einen Eintrag |
| Ressourcen- und Zeitlimits | Große Bilder, PDF, Transkription | Grenzen in Konfiguration und Jobs; Messungen in I16 |

## Sicherheitsmodell

- Authentifizierung über OIDC, Autorisierung über `owner_id` und explizite Grants.
- Cookies `HttpOnly` und `SameSite=Lax`, `Secure` bei HTTPS; CSRF-Token für schreibende
  Anfragen; zusätzliche Origin-Prüfung.
- Uploads werden am tatsächlichen Inhalt geprüft, nicht an der Endung; Größe, Pixelzahl und
  Format sind begrenzt.
- Metadaten werden vor jeder Ausgabe an Dritte entfernt; Rot/Gelb wird vor dem Entfernen gelesen.
- Gelb markierte Bilder werden erst nach ausdrücklicher Freigabe durch den Eigentümer geteilt. Die
  Vorschau ist dabei bereits anonymisiert (ohne Originaldateiname, GPS- oder Kamerametadaten);
  die Freigabe bestätigt genau diese bereinigte Vorschau. Ohne Freigabe gelten sie wie gesperrt
  (keine Leseransicht, keine Vorschau für Dritte, keine Veröffentlichung, kein PDF).
- Rot markierte Bilder bleiben gesperrt, auch wenn zusätzlich ein Gelb-Marker gesetzt ist.
- Secrets werden nie geloggt (`config.String()` gibt nur Ja/Nein-Zustände aus).
- Keine Fremdtracker auf Gastseiten, keine Tokens in Logs, keine öffentlichen Caches.

Betrieb, Backup und Fehlerbehebung: [betrieb.md](betrieb.md).
