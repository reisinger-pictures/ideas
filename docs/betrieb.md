# Betrieb

Installation, Konfiguration, Backup, Upgrade und Fehlerbehebung für Ideas. Das Dokument
beschreibt den Zielbetrieb von v0.1.0. Wo Bausteine noch fehlen, steht es ausdrücklich dabei.

Siehe auch: [Architektur](architecture.md) · [README](../README.md) · [CHANGELOG](../CHANGELOG.md)

> **Stand:** `compose.yaml` (Projektname `ideas`, Dienste `app` und `test`, Volume
> `ideas-data`), Dockerfile und `.env.example` sind im Baum. Der v0.1.0-Umfang ist noch nicht
> vollständig; Details führt der Milestone. Offen sind vor allem einzelne Bedienoberflächen
> (#46–#48), die Abnahme mit einem echten Authentik-IdP, das Share-Target auf einem
> Android-Gerät, der GPU-Renderpfad und der UI-Review. Dienst- und Volume-Namen unten
> entsprechen der aktuellen Compose-Datei und werden mit ihr gepflegt (I17).

## Voraussetzungen

- Docker Engine mit Compose v2 (mindestens 2.24 wegen der `env_file`-Langform in
  `compose.yaml`) auf einem Linux-Server.
- Ein Domainname, der auf den Server zeigt, und der bestehende Caddy als Reverse Proxy.
- Ein Authentik-System mit der Möglichkeit, eine OIDC-Anwendung anzulegen.
- Ein dauerhaftes Daten-Volume mit Platz für Originale, Vorschauen und Modelle.
- Für die Bedienung: ein aktueller Browser mit WebGPU oder WebGL2; für das Teilen-Menü ein
  Android-Gerät mit installierter PWA.
- Für Diktat: ein lokales Whisper-Modell (wird nicht mitgeliefert). Für KI: ein erreichbarer
  OpenAI-kompatibler Text-Adapter oder Hans. Eine Hans-Spezifikation liegt dem Projekt nicht
  vor; geprüft und getestet ist der OpenAI-kompatible Chat-Completions-Adapter.

Der Dienst zielt auf unter 100 MiB RAM im Leerlauf ohne geladene Sprachmodelle. Dieser Wert wird
erst in I16 gemessen; Transkription und große PDF-Exporte brauchen zusätzlich Speicher.

## OIDC-Client bei Authentik

1. In Authentik eine Anwendung und einen Provider vom Typ **OAuth2/OpenID** anlegen
   (vertraulicher Client).
2. **Redirect-URI:** `${IDEAS_PUBLIC_URL}/auth/callback`, also z. B.
   `https://ideas.example.org/auth/callback`. Die URI muss exakt passen.
3. Scopes `openid`, `profile` und `email` zulassen (Standard von Ideas:
   `openid profile email`).
4. Signaturschlüssel des Providers wählen, dann Issuer-URL, Client-ID und Client-Secret
   übernehmen.

In Ideas eintragen:

```sh
IDEAS_PUBLIC_URL=https://ideas.example.org
IDEAS_OIDC_ISSUER=https://authentik.example.org/application/o/ideas/
IDEAS_OIDC_CLIENT_ID=<client-id>
IDEAS_OIDC_CLIENT_SECRET=<client-secret>   # Secret, niemals committen
IDEAS_ALLOWED_EMAILS=fotografin@example.org
# oder: IDEAS_ALLOWED_DOMAINS=example.org
# oder: IDEAS_ALLOWED_GROUPS=ideas-users
```

Ideas prüft zusätzlich zur Authentik-Anmeldung eine eigene Allowlist. Ist keine Allowlist
gesetzt, wird jede Anmeldung abgewiesen – der Start bricht deshalb nicht ab, aber niemand kommt
hinein (`.env.example` sagt dasselbe).

Mit `IDEAS_ALLOWED_GROUPS` prüft Ideas statt einer Adresse die Gruppen aus dem ID-Token
(`groups`-Claim, typischerweise im Scope `profile`): Dann verwaltet der Identity-Provider die
Menschen in einer Gruppe, und Ideas muss bei jeder Aufnahme nichts nachpflegen.

## Installation

```sh
git clone https://github.com/reisinger-pictures/ideas.git
cd ideas
cp .env.example .env          # vorhanden; Werte anpassen
$EDITOR .env                 # Pflichtwerte eintragen, siehe unten
docker compose up -d --build
```

Pflicht für den Produktivbetrieb:

- `IDEAS_PUBLIC_URL` (öffentliche Basis-URL),
- `IDEAS_OIDC_ISSUER`, `IDEAS_OIDC_CLIENT_ID`, `IDEAS_OIDC_CLIENT_SECRET`,
- mindestens eine Allowlist.

Optional: `IDEAS_AI_BASE_URL` + `IDEAS_AI_MODEL` (+ `IDEAS_AI_API_KEY`) für KI,
`IDEAS_TRANSCRIBE_CMD` + `IDEAS_WHISPER_MODEL` für Diktat.

`IDEAS_AI_BASE_URL` muss eine absolute `https`-URL sein, sonst bricht der Start mit einem
Fehler zum Feld ab: Ideentext und API-Key gingen sonst im Klartext über das Netz. Nur im
Testmodus (`IDEAS_TEST_MODE=1`) ist `http` auf Loopback (`127.0.0.1`, `::1`, `localhost`)
oder privaten IP-Adressen erlaubt. Hostnamen werden bewusst nicht aufgelöst: eine
DNS-Antwort könnte sich zwischen Prüfung und Aufruf ändern (TOCTOU). Zugangsdaten in der URL
(`https://user:pass@host`) werden immer abgelehnt, ebenso Query und Fragment
(`?token=…`, `#token=…`): die Basis-URL kann über Fehlermeldungen in Logs und den für
Eigentümer sichtbaren Job-Status gelangen. Der API-Key gehört in `IDEAS_AI_API_KEY`.

`IDEAS_PORT` wird nur von Compose für das Host-Port-Mapping gelesen (Standard `8080`); das
Backend selbst lauscht im Container auf `IDEAS_ADDR` (`:8080`).

**Testprofil** ohne SSO (der `test`-Service setzt `IDEAS_TEST_MODE=1` selbst):

```sh
docker compose --profile test up -d --build test
# Testserver auf http://127.0.0.1:8081 mit anonymem /data-Volume
docker compose --profile test down -v     # Testdaten verwerfen
```

Im Testmodus erscheinen Test-Identitäten (POST mit `name` und `email`), die nur von Loopback
akzeptiert werden; private Container-Adressen nur mit `IDEAS_TEST_ALLOW_PRIVATE=1`, das allein
das Testprofil setzt. Der Testdienst ist ausschließlich an `127.0.0.1` gebunden.
`IDEAS_TEST_MODE` ist kein Produktivmodus.

## Datenablage

Alles Persistente liegt unter `IDEAS_DATA_DIR` (im Container `/data`):

| Pfad | Inhalt |
| --- | --- |
| `ideas.db`, `ideas.db-wal`, `ideas.db-shm` | SQLite-Datenbank im WAL-Modus |
| `media/orig/` | Originale, unverändert, außerhalb des Webroots |
| `media/preview/` | bereinigte, metadatenfreie Vorschauen |
| `models/` | lokale Sprachmodelle (nicht mitgeliefert) |
| `secret.key` | Schlüssel für verschlüsselte Login-Cookies (Dateirechte 0600) |

Das Volume muss über Updates hinweg bestehen bleiben. `secret.key` gehört ins Backup: ohne ihn
werden laufende Login-Vorgänge ungültig (Sitzungen selbst liegen in der Datenbank). Das
Backend läuft als unprivilegierter Benutzer; das Volume muss ihm gehören und beschreibbar sein.
Die Web-Assets liegen im Image unter `IDEAS_WEB_DIR` (`/srv/web`) und gehören nicht ins Backup.

### Optionaler Objektspeicher

Ohne `IDEAS_OBJECT_STORAGE_*` bleibt alles wie beschrieben lokal: Der Start und der Betrieb
brauchen keinen Objektspeicher. Wer Originale zusätzlich in einem S3-kompatiblen Speicher
halten will, setzt Endpoint, Bucket, Access Key und Secret Key (Region und Prefix haben
Standardwerte). Dann schreibt der Import jedes Original zusätzlich dorthin und liest es von
dort, wenn die lokale Kopie fehlt; Vorschauen bleiben lokal. Ein unvollständig gesetzter
Block ist ein Startfehler statt eines stillen Rückfalls. Die Zugangsdaten sind Secrets und
gehören nur in `.env` oder in einen Secret-Store.

Für Tests gibt es das Compose-Overlay `tests/compose/object-storage.yaml` und
`tests/compose-variants.sh`: Es prüft die Standard- und die Objektspeicher-Variante, ohne
Container zu starten (`COMPOSE_VARIANTS_UP=1` startet sie zusätzlich).

## Backup und Restore

Datenbank und Medien müssen aus **demselben** Zeitpunkt stammen, sonst verweisen Zeilen auf
fehlende Dateien. Die einfachste konsistente Sicherung ist ein kurzer Stopp:

```sh
# 1. Dienst stoppen (kurze Ausfallzeit)
docker compose stop app

# 2. Daten-Volume sichern (Dienst- und Volume-Namen gemäß compose.yaml)
docker run --rm \
  -v ideas_ideas-data:/data:ro \
  -v "$PWD/backup:/backup" \
  alpine sh -c 'tar -C /data -czf /backup/ideas-$(date +%F-%H%M).tgz .'

# 3. Dienst starten
docker compose start app
```

Ohne Ausfallzeit lässt sich die Datenbank mit `sqlite3 .backup` sichern, während die Medien
danach kopiert werden; das ist konsistent, solange nichts zwischendurch gelöscht wird. Die
einfachere Variante ist der kurze Stopp. Backups sind hochsensibel (private Ideen, Bilder,
Personenvermerke) und sollten verschlüsselt und außerhalb des Servers aufbewahrt werden.

**Restore in ein leeres Volume:**

```sh
docker compose down
docker volume rm ideas_ideas-data          # destruktiv: nur für Restore
docker volume create ideas_ideas-data

docker run --rm \
  -v ideas_ideas-data:/data \
  -v "$PWD/backup:/backup:ro" \
  alpine sh -c 'tar -C /data -xzf /backup/ideas-YYYY-MM-DD-HHMM.tgz'

# Integritätsprüfung (Container mit sqlite3-CLI)
docker run --rm -v ideas_ideas-data:/data alpine \
  sh -c 'apk add --no-cache sqlite && sqlite3 /data/ideas.db "PRAGMA integrity_check;"'
# erwartet: ok

docker compose up -d
```

Zusätzlich stichprobenartig prüfen, dass die Zahl der Dateien unter `media/orig/` zur Tabelle
`assets` passt (`SELECT COUNT(*) FROM assets;`). Nach dem Restore einmal anmelden und eine Idee
mit Bild öffnen.

## Upgrade und Rollback

- Releases werden als versioniertes Installationspaket mit Compose-Datei, Buildquellen,
  Lockfiles, Beispielkonfiguration und Anleitung veröffentlicht (I18). Das Laufzeit-Image wird
  über Tag **und Digest** gepinnt.
- Vor jedem Upgrade ein Backup ziehen.
- Upgrade: neuen Stand einspielen und `docker compose up -d --build` (aus Quellen) bzw.
  `docker compose pull && docker compose up -d` (mit veröffentlichtem Image).
- Migrationen laufen beim Start automatisch und **nur vorwärts**; es gibt keine
  Down-Migrationen. Ein Rollback auf ein älteres Image ist deshalb nur mit einem passenden
  Datenbank-Backup sicher.
- Rollback: vorherigen Image-Digest in der Compose-Datei setzen, Backup zurückspielen, starten.
- Logs: `docker compose logs -f app`.

## TLS und Reverse Proxy

TLS endet am bestehenden Caddy; Ideas selbst spricht nur HTTP. Beispiel:

```caddyfile
ideas.example.org {
    encode zstd gzip
    request_body {
        max_size 64MB
    }
    reverse_proxy 127.0.0.1:8080
}
```

`IDEAS_PUBLIC_URL=https://ideas.example.org` setzen: daraus leitet das Backend den Callback-Pfad
ab und setzt `Secure`-Cookies. Der Origin-Schutz vergleicht den `Origin`-Header mit diesem Host.
`reverse_proxy` zeigt auf den veröffentlichten Host-Port (`IDEAS_PORT`, Standard `8080`); im
Container lauscht der Server immer auf `:8080`.

## Secrets

- `.env` enthält OIDC-Secret und ggf. KI-Schlüssel, Dateirechte `0600`, niemals im Git.
- `secret.key` liegt im Daten-Volume (`0600`) und wird im Backup mitgesichert.
- Secrets erscheinen nicht in Logs (`config.String()` gibt nur Zustände wie `oidc=true` aus).
- Rotation: neues Secret in Authentik setzen, `.env` anpassen, Container neu starten. Alte
  Sitzungen in der Datenbank bei Bedarf löschen.
- Keine Secrets in Issues, Chat, Screenshots oder Commit-Nachrichten.

## HTTP-Grenzen und Timeouts

| Grenze | Ort | Bedeutung |
| --- | --- | --- |
| `IDEAS_MAX_UPLOAD_BYTES` | App | maximaler Upload (Standard 50 MiB); Proxy-Limit muss mindestens so groß sein |
| `IDEAS_MAX_PIXELS` | App | maximale Bildfläche vor der Verarbeitung |
| `IDEAS_SESSION_TTL` | App | Gültigkeit der Sitzung (Standard 7 Tage) |
| `IDEAS_AI_MAX_PENDING_PER_USER` | App | maximal gleichzeitig offene KI-Jobs pro Konto (Standard 3); darüber HTTP 429 mit `Retry-After` |
| `IDEAS_AI_REQUESTS_PER_HOUR` | App | maximal gestartete KI-Jobs pro Konto und Stunde (Standard 30); darüber HTTP 429 mit `Retry-After` |
| `IDEAS_JOB_SLOTS` | App | parallel laufende Hintergrund-Jobs (Standard 3, erlaubt 1–16) |
| `IDEAS_JOB_PER_OWNER` | App | gleichzeitige Jobs eines Kontos (Standard 1, erlaubt 1–`IDEAS_JOB_SLOTS`); hält ein Konto davon ab, alle Slots zu belegen |
| `IDEAS_JOB_RETENTION` | App | Aufbewahrung erledigter und fehlgeschlagener Jobs (Standard `168h`); der Worker löscht ältere Zeilen, offene Jobs bleiben immer erhalten. `0` hebt die Aufbewahrung auf |
| Body-Limit des Proxys | Caddy | mindestens Upload-Limit plus Multipart-Overhead |
| Lese-/Schreib-Timeouts | Caddy | großzügig für große Bilder und PDF; lange Arbeit läuft als Job |

Es gibt in v0.1.0 kein allgemeines Rate-Limiting in der App; begrenzt sind Passwortversuche auf
Gastseiten und KI-Jobs pro Konto (HTTP 429, Fehlercode `ai_quota_exceeded`, `Retry-After` in
Sekunden). Beide KI-Grenzen zählen nur KI-Jobs des Kontos: `0` oder ein negativer Wert deaktiviert die jeweilige Grenze,
die Standards sind bewusst knapp, weil alle Konten denselben Provider-Key nutzen. Der Proxy kann
weiteres Rate-Limiting übernehmen. Hintergrundarbeit (Links, Transkription, KI, PDF) läuft als
Job und soll Anfragen kurz halten.

## Monitoring und Healthcheck

- `compose.yaml` definiert einen Healthcheck: `wget http://127.0.0.1:8080/healthz`, alle 30 s,
  5 s Timeout, 3 Versuche, 20 s Startphase. `docker compose ps` zeigt `healthy`/`unhealthy`.
- `docker compose logs -f app` zeigt die Ausgabe.
- Akzeptierte KI-Anfragen stehen als strukturierte Logzeile `ai job accepted` mit `owner_id`,
  `job_id` und `kind` im Log; Prompt und Ideentext werden nie geloggt.
- Kein Metrik- oder Tracing-Endpunkt in v0.1.0. Zu beobachten sind: Container-Status, freier
  Plattenplatz (Medien wachsen), Größe der SQLite-Datei, Job-Fehler in der Datenbank
  (`SELECT status, COUNT(*) FROM jobs GROUP BY status;`).
- Erledigte und fehlgeschlagene Jobs löscht der Worker nach `IDEAS_JOB_RETENTION`
  (Standard 7 Tage); wartende und laufende Jobs bleiben immer erhalten.

## Datenschutz im Betrieb

- Originale sind über den Webserver nur für ihren Eigentümer erreichbar (authentifizierte
  Original-Route); für alle anderen werden nur bereinigte Vorschauen ausgeliefert.
- Rot markierte Bilder verlassen den Dienst nie (keine Freigabe, KI, Export).
- Gelbe Bilder nur als anonymisierte Vorschau weitergeben, und erst nachdem der Eigentümer diese
  Vorschau ausdrücklich freigegeben hat (ohne Freigabe gelten sie wie gesperrt).
- Gastseiten zeigen ausschließlich den veröffentlichten Stand; keine Fremdtracker.
- Ein konfigurierter KI-Adapter ist ein externer Dienst. Übertragen werden ausschließlich Text: Titel (maximal 300 Zeichen), Notiztext (maximal 4000 Zeichen) und Tags der Idee. Bilder, Dateien, Kommentare und Quellen gehen nicht an den Adapter. Betreiberin oder Betreiber entscheidet über die Nutzung.
- Backups und Logs wie private Daten behandeln.

## Fehlerbehebung

| Symptom | Wahrscheinliche Ursache | Abhilfe |
| --- | --- | --- |
| Start bricht ab: „IDEAS_OIDC_ISSUER is required …“ | Produktivmodus ohne OIDC-Konfiguration | OIDC-Werte setzen oder bewusst Testmodus auf Loopback verwenden |
| Start bricht ab: „IDEAS_PUBLIC_URL is empty“ | leere öffentliche URL | `IDEAS_PUBLIC_URL` setzen |
| `bind: address already in use` | Host-Port belegt | `IDEAS_PORT` ändern |
| Healthcheck bleibt `unhealthy` | Server startet nicht oder `/healthz` fehlt | `docker compose logs app` prüfen, Konfiguration und Port-Mapping kontrollieren |
| Anmeldung endet mit „account not allowed“ | Konto fehlt in der Allowlist | `IDEAS_ALLOWED_EMAILS`/`IDEAS_ALLOWED_DOMAINS` prüfen |
| Callback meldet „invalid login flow“ oder „state mismatch“ | Cookies blockiert, PUBLIC_URL passt nicht, Uhr falsch | URL exakt prüfen, Cookies zulassen, Systemzeit prüfen |
| Kein `Secure`-Cookie hinter HTTPS | `IDEAS_PUBLIC_URL` beginnt nicht mit `https` | URL korrigieren |
| Upload wird abgewiesen | Datei zu groß, zu viele Pixel, beschädigtes Format | Grenzen prüfen; JPEG/PNG/GIF/WebP werden für Vorschauen unterstützt |
| Diktat nicht verfügbar | `IDEAS_TRANSCRIBE_CMD` oder Modell fehlt | Kommando und `IDEAS_WHISPER_MODEL` setzen |
| KI-Vorschläge fehlen | kein Adapter konfiguriert | `IDEAS_AI_BASE_URL` und `IDEAS_AI_MODEL` setzen |
| Start bricht ab: „IDEAS_AI_BASE_URL must use https …“ | KI-Basis-URL ohne https | URL korrigieren; http nur auf Loopback/privaten IP-Adressen im Testmodus |
| Start bricht ab: „IDEAS_AI_BASE_URL must not contain a query or fragment …“ | KI-Basis-URL mit Query/Fragment | Query/Fragment entfernen; Zugangsdaten in `IDEAS_AI_API_KEY` |
| KI-Anfrage antwortet 429 | Konto hat das Limit offener oder stündlicher KI-Jobs erreicht | `Retry-After` abwarten; offene Jobs prüfen (`SELECT status, COUNT(*) FROM jobs GROUP BY status;`) oder die `IDEAS_AI_*`-Grenzen bewusst anpassen |
| Leere oder erklärende Seite statt UI | Browser ohne WebGPU/WebGL2 | unterstützten Browser verwenden |
| Teilen-Menü fehlt | PWA nicht installiert | Ideas auf Android installieren |
| „database is locked“ | zweite Instanz oder Sicherung im laufenden Betrieb | nur ein Container; Backup mit `.backup` oder Stopp |
| „permission denied“ unter `/data` | Volume gehört einem anderen Benutzer | Volume-Besitz auf den Container-Benutzer korrigieren |
| Gastlink führt ins Leere | Link widerrufen, abgelaufen oder falsch | neuen Link erzeugen |

## Bekannte Plattformgrenzen

- **GPU im Browser:** Die vollständige Grafikdarstellung braucht WebGPU oder WebGL2. Ohne GPU zeichnet Rune die ersten Frames über den CPU-Pfad oder zeigt eine deutsche Erklärung; der echte GPU-Pfad ist nicht in der Browser-Suite abgedeckt (I15).
- **Android-Share-Target:** Funktioniert nur mit installierter PWA auf Android; iOS bietet kein vergleichbares Teilen-Ziel.
- **Kein Background Sync als Garantie:** Ausdrücklich abgegebene Erfassungen werden beim nächsten Verbinden genau einmal gesendet (der Idempotenz-Schlüssel verhindert Dubletten); reine Entwürfe werden nur angeboten. Lokale Entwürfe haben Ablauf und Löschoption, Dateien werden offline nicht gesichert.
- **PDF und Screenshot sind endgültig:** Ein einmal heruntergeladenes PDF oder ein Screenshot lässt sich nach Widerruf nicht zurückholen. Widerruf wirkt nur auf künftige Abrufe über den Dienst.
- **Ein Dienst, eine Datenbank:** SQLite ist nicht für mehrere parallele Instanzen gedacht.
- **Modelle werden nicht mitgeliefert:** Transkription braucht ein lokales Whisper-Modell; KI braucht einen erreichbaren Adapter.
- **Kein TLS in der App:** Immer hinter dem Reverse Proxy betreiben.
- **Bildmarker:** Rot/Gelb wird aus Dateiname und XMP-Label gelesen. Eine Markierung, die beim Export bereits verloren ging, kann die App nicht rekonstruieren.
