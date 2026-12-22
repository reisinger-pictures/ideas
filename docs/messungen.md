# Messungen und Datenschutz-Nachweise (I16)

Stand: 20.12.2026, Test-Stack der compose-Datei (`--profile test`) auf dem
Entwicklungs-Host, Image `ideas:local` aus `main` (`f31fa4f`).

## Methode

- **Prozess-RAM:** `VmRSS`/`VmHWM` aus `/proc/1/status` im App-Container,
  ausgelesen mit `docker exec`. `VmHWM` ist der Spitzenwert seit dem Start;
  durch einen Container-Neustart wird er zurückgesetzt.
- **Warum nicht `memory.current`:** Das cgroup-Konto enthält zusätzlich den
  Dateicache (1–1,5 GiB nach den E2E-Läufen) und noch nicht zurückgegebene
  anon-Seiten früherer Prozesse. Beides ist nicht der Bedarf des Dienstes
  (der Dateicache ist rückgewinnbar), deshalb ist der Prozess-RSS die
  belastbare Zahl für das Speicherziel.
- **Lastszenarien** laufen über die echte HTTP-API (`measure.mjs`, temporär):
  Test-Login, Idee anlegen, Datei hochladen, Board veröffentlichen, PDF laden.

## Ergebnisse

| Szenario | Spitzen-RSS | Bewertung |
| --- | --- | --- |
| Leerlauf nach Neustart (Healthcheck ruhig) | 16,7 MiB | Ziel unter 100 MiB deutlich erreicht |
| Großes Bild: PNG 14,3 MB, 3000×2000 (6 MP) hochladen und Vorschau erzeugen | 145 MiB | kurzzeitig; danach wieder Leerlaufniveau |
| PDF-Export einer Veröffentlichung mit Bild | 26 MiB | 115 KB PDF erzeugt |
| Transkription | nicht messbar | kein Sprachmodell auf dem Host, `IDEAS_TRANSCRIBE_CMD` nicht gesetzt |

- **Browser/WASM:** Das gebaute Frontend ist 17.165.289 B roh und 6.465.302 B
  gzip (`app_bg.wasm`), `app.js` 127 KB (19 KB gzip). Start bis zum ersten
  bedienbaren Bild dauert im Headless-Chromium dieses Hosts etwa 2–3 s
  (Dauer der Screenshot-Läufe inklusive Anmeldung).
- **Browser-RAM:** Headless-Chromium mit drei Specs: Container-Spitze ca.
  1,85 GiB (Node + Browser + Seite zusammen, `docker stats`), nicht getrennt
  nach Browser und Seite gemessen.

## Datenschutz- und Isolationsmatrix

| Pfad | Eigentümer | Leser (Grant) | Gast (Token) | Fremdes Konto | Nachweis |
| --- | --- | --- | --- | --- | --- |
| Idee lesen/ändern/löschen | ja | lesen; ändern mit `edit` (Favorit/Archiv nur Eigentümer) | nein | 404 | `TestCrossAccountDenial`, `TestGrantListingAndRevocation`, `TestCollaborationPermissionMatrix` |
| Zusammenarbeits-Kommentare | ja | lesen; schreiben mit `comment` | nein | 404 | `TestCollaborationPermissionMatrix`, `TestCollaborationCapabilityMatrix` |
| Suche | ja | nein | nein | kein Treffer | `TestCrossAccountDenial` |
| Original-Vorschau | ja | nur freigegebene | nur veröffentlicht | 404 | `TestCrossAccountDenial`, E2E `03-isolation`, `05-privacy` |
| Gelb ohne Freigabe | ja | nein | nein | nein | E2E `08-yellow-approval` |
| Rot | ja (Original und Vorschau) | nein | nein | nein | E2E `05-privacy`, `TestPublishRaceRedMark` |
| Bildnotizen, Tags, Grants, Person-Links | ja | nein | nein | 404 | `TestCrossAccountDenial` |
| Board/öffentliche Seite/PDF | ja | nein | mit Token | 404 | `TestCrossAccountDenial`, `publication_test.go` |
| KI-Aufruf | ja, nur Text (Titel, Notiz, Tags) | nein | nein | nein | `backend/internal/ai` Tests, `TestAIRequestIsOwnerBoundAndRevisionBound` |
| Logs | keine Dateinamen, kein GPS | | | | `media` Tests, `TestCrossAccountDenial` ohne Leck |

Der Leser-Blick enthält bewusst weder `original_name`, `sha256`,
`stored_name`, `owner_id` noch `grants`, `person_links`, `comments` (private
Bildnotizen), `sources` oder `ai_results` (`TestCrossAccountDenial`). Die
Zusammenarbeits-Kommentare (`idea_comments`) sehen alle Konten mit Zugriff;
ein Personenvermerk ohne Grant ändert daran nichts.

## Neustart und Wiederherstellung

- Neustart: Container neu gestartet; der Dienst kam mit demselben Daten-Volume
  wieder hoch (Healthcheck 200, danach Anmeldung, Upload und PDF-Export über
  die API erfolgreich).
- Restore: `TestBackupRestoreIntoEmptyDirectory` sichert das Verzeichnis,
  spielt es in ein leeres Verzeichnis zurück und prüft Inhalt und Integrität;
  die Prozedur steht in `docs/betrieb.md`.

## offene Punkte

- Transkriptions-RAM braucht ein bereitgestelltes Modell (siehe I09).
- Browser-RAM getrennt nach Browser und Seite wäre mit einem Profiler
  genauer; die Container-Spitze ist hier nur eine Obergrenze.
