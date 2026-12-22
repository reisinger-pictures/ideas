# Changelog

Alle nennenswerten Änderungen an Ideas. Das Format ist an
[Keep a Changelog](https://keepachangelog.com/de/1.1.0/) angelehnt, die Versionierung folgt
[Semantic Versioning](https://semver.org/lang/de/). Oberfläche und Benutzerhilfe sind deutsch,
Code und Tests englisch.

## [0.2.0] - 2026-12-22

### Added

- Zusammenarbeit: Ideen können mit Fähigkeiten (Lesen, Kommentieren, Bearbeiten) für einzelne Konten freigegeben werden; Kommentare an einer Idee sind für alle mit Leserecht sichtbar, Bearbeiten und Kommentieren nur mit passender Fähigkeit (#24).
- Portal und Folgeprozesse: private Shooting-Verknüpfungen, als fertig markierte Bilder und geprüfte Übergaben an Auswahl, Website oder Instagram-Planer; Eigentum, Rot und nicht freigegebenes Gelb werden beim Vorbereiten und beim Ausliefern erneut geprüft (#25).
- Sammlungen und visuelle Recherche: Archiv-Import als Offline-Sammlung, optionaler Objektspeicher, wahrnehmungsbasierter Bildindex mit Ähnlichkeitssuche und Duplikat-Hinweisen; nur teilbare Bilder landen im Index (#27, #20).
- Regie und Ablauf: Regieplan aus mehreren ausgewählten Ideen mit Reihenfolge, Beschreibungen, offenen Fragen und Checkliste, optional als KI-Entwurf nur aus eigenen Ideen (#22).
- Shootingvorbereitung: sieben ideengebundene Listen (Requisiten, Einkauf, Outfits, Farben, Locations, Licht, Kamera) mit Einkaufslisten-PDF; Preise sieht nur der Eigentümer (#21).
- MCP-Zugang (nur lesend) und Schnellerfassung über `/capture`, Share-Helfer und Browser-Erweiterung (#26).
- Offline-Härtung der PWA: doppelsicherer Reconnect-Versand, private Routen aus allen Caches entfernt, ehrliche Offline-Texte.
- Gestaltung: Branding je Organisation (Name, Zusatzzeile, Akzentfarbe), Druckvarianten A4/A5/Letter in Hoch- und Querformat sowie die Vorlage „Mosaik“ (#23).
- Moodboard-Block-Editor: gemischte Bild-, Text-, Galerie- und Linkblöcke, Reihenfolge per Drag oder Tastatur, Datei-Drop aus dem Dateimanager (#118).
- Persönliche Auswahl und Einladungen: Favoriten und Notizen je eingeladenem Gast, verifizierte Einladungen (#19).
- Sicherheit und Dateiverwaltung: KI-Basis-URLs werden gehärtet, gespeicherte Dateien lassen sich verwalten (#116, #126); Ideenauswahl mit Tastaturbedienung (#111).

### Security

- Freigaben sind fähigkeitsgebunden und widerrufbar; fremde Ideen antworten wie fehlende.
- Übergaben an Folgeprozesse sind at-most-once beansprucht und werden bei Fehlern freigegeben, nicht doppelt ausgeliefert.
- Das Löschen einer Sammlung erhält vorher hochgeladene oder in anderen Sammlungen geteilte Dateien.
- Ein abgelehntes Linkziel beendet den Abruf sofort statt nach Minuten erneut zu versuchen.
- Der Objektspeicher bleibt optional; Druckvarianten und Branding werden an HTML- und PDF-Senke erneut validiert.

## [Unreleased]

> **Kein Release.** Dieser Eintrag sammelt den Umfang von v0.1.0. Der Branch enthält die
> Repository-Grundlage, das Datenmodell, die Backend-Pakete, die Rune-App (Inbox, Detail,
> Moodboards, Freigeben/Widerrufen, PDF, Diktat, KI-Varianten) und die Web-Shell; der
> v0.1.0-Umfang ist noch nicht vollständig. Die endgültigen Release Notes werden mit Issue
> I17 abgeschlossen und mit I18 als GitHub Release veröffentlicht – bewusst ohne
> vorweggenommenes Datum.

### Added

**Im Baum vorhanden**

- Repository-Grundlage: `AGENTS.md`, `ratchet.config.jsonc`, `ratchet.baseline.json`,
  CI-Gate (ratchet 0.8.1) und `scripts/check.sh` als lokaler Prüfeinstieg.
- SQLite-Schema mit WAL, FTS5 und Fremdschlüsseln (`0001_init.sql`, `0002_indexes.sql`):
  Benutzer, Ideen und Revisionen, Assets und bildbezogene Notizen, Quellen, Tags, private
  Personenvermerke, interne Leserechte, Boards mit Kapiteln und Blöcken, Veröffentlichungen,
  Share-Links, Auswahlen sowie persistente Jobs, KI-Ergebnisse und Sitzungen.
- Eingebettete, transaktionale Migrationen und Abfragen für Ideen, Assets, Boards, Jobs,
  Sessions und Benutzer.
- Konfigurationspaket für alle `IDEAS_*`-Variablen mit Startvalidierung.
- OIDC-Anmeldung (Authorization Code mit PKCE, State, Nonce), Allowlist inklusive
  `email_verified`-Prüfung, serverseitige Sitzungen, CSRF-Schutz, Logout und ein auf Loopback
  begrenzter Test-Login (private Container-Adressen nur mit explizitem Opt-in).
- Medienimport mit Inhaltsprüfung, Größen- und Pixelgrenzen, EXIF-Orientierung, bereinigten
  JPEG-Vorschauen sowie Erkennung der Rot-/Gelb-Marker aus Dateiname und XMP-Label.
- Zusätzlicher Importadapter für ZIP-Archive: Einträge laufen durch dieselbe Prüfkette wie
  ein Upload (Inhalt, Größen-/Pixelgrenzen, EXIF-Orientierung, Rot/Gelb-Marker), mit
  Budgets gegen Archive-Bomben und Pfad-Flattierung.
- Offline-Sammlungen (`collections`): ein expliziter Archivimport wird als löschbare,
  eigentümergebundene Sammlung geführt; beim Löschen werden nur Dateien entfernt, die keine
  Veröffentlichung, kein Board und keine Auswahl mehr braucht.
- Optionaler S3-kompatibler Objektspeicher (Standard aus, lokales Dateisystem bleibt
  primär): Originale werden gespiegelt und bei fehlender lokaler Kopie von dort gelesen.
- Rune-PWA (Rust/WASM, CPU-Boot für Browser ohne WebGPU): Inbox mit Fotokarten,
  Texterfassung, Filter/Suche, Ideendetail mit Kommentaren, Bildnotizen, Diktat und
  KI-Varianten, Moodboard-Editor mit drei Vorlagen, Freigeben/Widerrufen und PDF; nativ
  headless getestet, Rune gepinnt auf `594fa750d1bba3fdd0071c08f6d51f43c3ac8901`.
- KI-Bedienung im Ideendetail: Titel-, Zusammenfassungs- und Variantenvorschläge anfordern,
  Varianten vergleichen und übernehmen (mit Rückgängig), sichtbarer Nicht-eingerichtet-Zustand
  ohne stillen Cloud-Fallback; revisionsgebundene Jobs über `POST /api/ideas/{id}/ai` und
  `GET /api/jobs/{id}`.
- Interne Freigaben mit Fähigkeiten: Vergabe/Änderung, Auflistung und Widerruf über
  `GET/POST /api/ideas/{id}/grants` und `DELETE …/grants/{userID}`; jede Freigabe trägt
  `read`, `comment` oder `edit` (Migration `0015_collaboration.sql`). Freigegebene Ideen
  finden Konten unter „Mit mir geteilt“ (`GET /api/ideas/shared`). Zusammenarbeits-Kommentare
  (`GET/POST /api/ideas/{id}/comments`) sehen alle Konten mit Zugriff; schreiben darf nur
  `comment` oder `edit`. Die Rune-Ansicht bietet Lesen, Kommentieren und Bearbeiten getrennt an;
  ein Personenvermerk gewährt weiterhin keinen Zugriff. Rechte-Matrix:
  `TestCollaborationCapabilityMatrix`, `TestCollaborationPermissionMatrix`.
- Eigentümer-Vorschau vor dem Veröffentlichen: dieselbe Gastseite und ein PDF-Download unter
  `/api/boards/{id}/publication-preview(.pdf)`, ohne Publication oder Share-Link anzulegen
  (`TestPreviewMatchesPublishedPage`); die Snapshot-Erzeugung prüft Rot in derselben
  Transaktion erneut (`TestPublishRaceRedMark`), gelöschte Assets blockieren veröffentlichte
  Stände (`TestPublicPageAndMediaStopAfterAssetDeletion`).
- PDF-Layout für den freigegebenen Stand: Blockreihenfolge, Absätze und Bildumbrüche
  (`TestElementsPreserveOrderAndParagraphs`, `TestLongChapterWithManyImagesPaginates`).
- PWA-Teilen kontogebunden: Warteschlangen-Einträge gehören genau einem Konto, doppelte
  Zustellungen werden verworfen, je Konto ein Offline-Entwurf mit Ablauf und Löschoption
  (`frontend/src/shares.rs`, `web/sw.js`).
- Offline-Erfassung wird beim nächsten Verbinden genau einmal gesendet: der Entwurf merkt sich
  die ausdrückliche Abgabe und ihren Idempotenz-Schlüssel, ein bloßes Autosave wird nicht
  automatisch gesendet, und der Kaltstart kennt den Verbindungszustand
  (`frontend/src/state.rs`, `frontend/src/shares.rs`).
- UI-Review-Screenshot-Harness unter `tests/screenshots`: manifestgetriebene Page-Matrix,
  abschnittsweise PNGs und Abdeckungs-JSON (Playwright, getrennt von den E2E-Tests).
- Go-API mit eigentümergebundenen Endpunkten, Leserechten, Linkimport (SSRF-sicher), Diktat-
  Haken, KI-Adapter, unveränderlichen Veröffentlichungen mit widerrufbaren Gastseiten und
  PDF-Erzeugung.
- Web-Shell mit deutschem PWA-Manifest, Share Target (`/share`), Service Worker (nur öffentliche
  App-Shell im Cache, Build-ID für Updates), Offline-Seite und generierten Icons.
- Lesender MCP-Zugang (`POST /mcp`, `backend/internal/mcp`): zwei Lesewerkzeuge, feste
  Feldliste ohne Medien, Personenvermerke, Kommentare, Freigaben oder Quellen,
  eigentümergebundene Abfragen und keine Schreibwerkzeuge; eine fremde Idee liefert keinen
  Inhalt (`TestMCPContractIsReadOnlyAndOwnerScoped`).
- Schnellerfassung `/capture` für eine Manifest-V3-Browser-Erweiterung (`extension/`, ohne
  Host-Rechte) und einen Desktop-Share-Helfer (`scripts/ideas-share.mjs`); beide übertragen
  nur Text, Titel und Link und speichern über die Sitzung des angemeldeten Kontos.
- `compose.yaml` mit App- und Testprofil, Healthcheck (`/healthz`), persistentem Volume,
  mehrstufigem Dockerfile und `.env.example`.
- Backup und Restore des Daten-Volumes: konsistente Sicherung von Datenbank und Medien,
  Wiederherstellung in ein leeres Volume mit `PRAGMA integrity_check`
  (`TestBackupRestoreIntoEmptyDirectory`, Ablauf in [docs/betrieb.md](docs/betrieb.md)).
- Atomare, idempotente Asset-Ablage: ein wiederholter Upload trifft dasselbe Asset statt einer
  zweiten Zeile, und ein abgebrochener Upload hinterlässt keine halben Datensätze.
- Playwright-Suite unter `tests/e2e` (Anmeldung, Erfassung, Isolation, Teilen, Datenschutz, PDF,
  No-GPU-Pfad).

- Linkimport-Bedienung mit Kandidatenauswahl, erweiterte Bildnotiz-Bearbeitung mit
  Transkript-Zuordnung, Gelb-Freigabe und Leserechtsverwaltung in der Oberfläche (#49).

**Für v0.1.0 vorgesehen (noch offen)**

- Abnahme mit einem echten Authentik-IdP, Share-Target auf einem Android-Gerät und GPU-Pfad
  (auf diesem Host und in CI ohne GPU nicht ausführbar).
- Abschließende Release Notes und die Veröffentlichung (I18).

### Changed

- Das Frontend wird als Rune-App (Rust/WASM) umgesetzt, nicht als klassisches Web-Framework.
- Die Dokumentation wurde gegliedert: [README](README.md) für den Einstieg,
  [docs/architecture.md](docs/architecture.md) für Entscheidungen und Datenmodell,
  [docs/betrieb.md](docs/betrieb.md) für Installation und Betrieb.
- README, Architektur und Betrieb beschreiben den Stand im Baum statt nur des Zielbilds;
  offene Bedienoberflächen und Abnahmen sind ausdrücklich gekennzeichnet.
- Qualitätsverschlechterung wird durch eine Baseline-basierte Ratchet-Prüfung statt durch
  punktuelle Ad-hoc-Prüfungen blockiert.

### Security

- OIDC Authorization Code mit PKCE, State und Nonce; Issuer und Audience werden validiert. Ein
  gültiger Login eines nicht allowlisteten Kontos erzeugt keine Sitzung.
- Cookies `HttpOnly` und `SameSite=Lax`, `Secure` bei HTTPS; CSRF-Token für schreibende
  Anfragen und zusätzliche Origin-Prüfung.
- Produktivstart ohne SSO-Konfiguration bricht mit Feldnamen ab; außerhalb des Testmodus
  muss `IDEAS_PUBLIC_URL` ein echter öffentlicher Origin sein. Der Testmodus ist auf Loopback
  begrenzt (private Adressen nur mit explizitem Opt-in) und nicht für den Produktivbetrieb
  gedacht.
- Uploads werden am tatsächlichen Inhalt geprüft und begrenzt; Vorschauen werden ohne
  Originalmetadaten neu erzeugt, Rot/Gelb wird davor gelesen.
- Private Objekte tragen `owner_id`; die Abfragen filtern darauf. Interne Leserechte sind
  explizit, widerrufbar und liefern nur eine minimale Bildansicht ohne Originalnamen oder
  Hashes; Personenvermerke gewähren keinen Zugriff.
- Veröffentlichungen speichern nur den Hash des Share-Tokens, sind unveränderliche Snapshots
  (Löschen eines Assets entfernt den veröffentlichten Stand nicht) und prüfen Rot bei jeder
  Gastseite, jedem Medium, jedem PDF und beim Eigentümer-Export erneut. Share-Tokens werden in
  Logs redigiert; API-Antworten sind `no-store`.
- Der Service Worker cached nur öffentliche Shell-Dateien: private Pfade (`/api`, `/p`, `/i`,
  `/s`, `/share`, `/auth`, `/media`) werden als ganze Segmente erkannt, Antworten mit
  `Cache-Control: no-store/private` oder `Set-Cookie` nie gespeichert und alte private
  Einträge beim Aktivieren gelöscht (`web/sw.js`).
- Passwortgeschützte Gastseiten begrenzen Rateversuche; Formulare mit `Origin: null` (durch
  `Referrer-Policy: no-referrer`) werden über `Sec-Fetch-Site` statt über den fehlenden Origin
  geprüft.
- Tests und Dokumentation verwenden ausschließlich synthetische Daten.
- Die Isolationsmatrix mit zwei Eigentümern, Leser und Gast ist in
  [docs/messungen.md](docs/messungen.md) dokumentiert.
