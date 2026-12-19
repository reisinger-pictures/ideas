# Changelog

Alle nennenswerten Änderungen an Ideas. Das Format ist an
[Keep a Changelog](https://keepachangelog.com/de/1.1.0/) angelehnt, die Versionierung folgt
[Semantic Versioning](https://semver.org/lang/de/). Oberfläche und Benutzerhilfe sind deutsch,
Code und Tests englisch.

## [Unreleased]

> **Kein Release.** Dieser Eintrag sammelt den Umfang von v0.1.0. Der Branch enthält die
> Repository-Grundlage, das Datenmodell, Backend-Pakete, eine erste Rune-Inbox und die Web-Shell;
> der v0.1.0-Umfang ist noch nicht vollständig. Die endgültigen Release Notes werden mit Issue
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
- OIDC-Anmeldung (Authorization Code mit PKCE, State, Nonce), Allowlist, serverseitige
  Sitzungen, CSRF-Schutz, Logout und ein ausschließlich auf Loopback/private Adressen
  begrenzter Test-Login.
- Medienimport mit Inhaltsprüfung, Größen- und Pixelgrenzen, EXIF-Orientierung, bereinigten
  JPEG-Vorschauen sowie Erkennung der Rot-/Gelb-Marker aus Dateiname und XMP-Label.
- Erste Rune-Inbox (Rust/WASM): Texterfassung, lokale Kartenliste, Neu/Gesehen, leerer Zustand
  und ein nativer Headless-Test; Rune gepinnt auf
  `594fa750d1bba3fdd0071c08f6d51f43c3ac8901`.
- Web-Shell mit deutschem PWA-Manifest, Share Target (`/share`), Service Worker (nur öffentliche
  App-Shell im Cache), Offline-Seite und generierten Icons.
- `compose.yaml` mit App- und Testprofil, Healthcheck (`/healthz`), persistentem Volume,
  mehrstufigem Dockerfile und `.env.example`.
- Playwright-Gerüst unter `tests/e2e`.

**Für v0.1.0 vorgesehen (in Umsetzung)**

- Ausbau der Rune-PWA zur produktiven Inbox mit Fotokarten, Serveranbindung, Touch-Scroll und
  Dateiauswahl.
- Erfassung per Android-Share-Target sowie Einfügen/Ablegen am Desktop, offline gepufferte
  Entwürfe und Synchronisation beim nächsten Öffnen.
- Ideenarchiv mit Status, Karten- und Listenansicht, Volltextsuche, Filtern, Tags, Favoriten und
  Archiv.
- Linkimport mit Bildkandidaten und SSRF-Schutz.
- Diktat mit lokaler Transkription und bildbezogenen Notizen (Übernehmen, Ändern, Vermeiden).
- KI-Unterstützung für Titel, Tags, Zusammenfassung und kreative Varianten über Hans oder einen
  OpenAI-kompatiblen Adapter – optional und revisionsgebunden.
- Automatische Moodboards in Rune mit drei Vorlagen.
- Interne Leserechte an benannte SSO-Konten, widerrufbar.
- Veröffentlichungen als unveränderliche Snapshots mit widerrufbarem Link, Ablauf und optionalem
  Passwort sowie serverseitig gerenderten Gastseiten.
- PDF-Export aus dem freigegebenen Stand.
- Ende-zu-Ende-Tests, Messungen zu Speicher und Laufzeit sowie die vollständige
  Betriebsdokumentation.

### Changed

- Das Frontend wird als Rune-App (Rust/WASM) umgesetzt, nicht als klassisches Web-Framework.
- Die Dokumentation wurde gegliedert: [README](README.md) für den Einstieg,
  [docs/architecture.md](docs/architecture.md) für Entscheidungen und Datenmodell,
  [docs/betrieb.md](docs/betrieb.md) für Installation und Betrieb.
- Qualitätsverschlechterung wird durch eine Baseline-basierte Ratchet-Prüfung statt durch
  punktuelle Ad-hoc-Prüfungen blockiert.

### Security

- OIDC Authorization Code mit PKCE, State und Nonce; Issuer und Audience werden validiert. Ein
  gültiger Login eines nicht allowlisteten Kontos erzeugt keine Sitzung.
- Cookies `HttpOnly` und `SameSite=Lax`, `Secure` bei HTTPS; CSRF-Token für schreibende
  Anfragen und zusätzliche Origin-Prüfung.
- Produktivstart ohne SSO-Konfiguration bricht mit Feldnamen ab; der Testmodus ist auf
  Loopback/private Adressen begrenzt und nicht für den Produktivbetrieb gedacht.
- Uploads werden am tatsächlichen Inhalt geprüft und begrenzt; Vorschauen werden ohne
  Originalmetadaten neu erzeugt, Rot/Gelb wird davor gelesen.
- Private Objekte tragen `owner_id`; die Abfragen filtern darauf. Interne Leserechte sind
  explizit und widerrufbar, Personenvermerke gewähren keinen Zugriff. Die vollständige
  Durchsetzung in allen Endpunkten wird in I16 geprüft.
- Veröffentlichungen speichern nur den Hash des Share-Tokens; Secrets erscheinen nicht in Logs.
- Tests und Dokumentation verwenden ausschließlich synthetische Daten.
- Noch geplant: zentrale Durchsetzung der Rot/Gelb-Regeln in allen Ausgabepfaden, SSRF-Schutz
  beim Linkimport, Race-Prüfung bei Veröffentlichungen und die Datenschutz-Regression in I16.
