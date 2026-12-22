# Ideas Schnellerfassung (Browser-Erweiterung)

Minimale Manifest-V3-Erweiterung für Chrome und Edge. Sie fügt drei
Kontextmenü-Einträge hinzu und öffnet damit die Erfassungsseite der eigenen
Ideas-Instanz:

- **Auswahl in Ideas erfassen** – markierter Text, mit der Seiten-URL.
- **Link in Ideas erfassen** – Linktext und Linkziel.
- **Seite in Ideas erfassen** – die aktuelle Seiten-URL.

## Was sie bewusst nicht tut

- Sie liest weder Cookies noch Sitzungen und speichert keine Kontodaten: gespeichert
  wird auf der Erfassungsseite mit dem Konto, das im Browser angemeldet ist.
- Sie überträgt keine Medien: keine Screenshots, keine Seitenbilder, keine
  Dateien. Nur Text, Titel und Link gehen an die Erfassungsseite.
- Sie hat keine Host-Berechtigung und keinen programmatischen Zugriff auf
  Seiteninhalte; sie bekommt nur, was der Kontextmenü-Klick liefert.

Der übergebene Text steht in der Adresse der geöffneten Erfassungsseite und
damit in der Chronik des Browserprofils. Wer dasselbe Profil mit einem anderen
Konto nutzt, kann ihn dort sehen; die gespeicherte Idee gehört aber immer dem
Konto, das beim Speichern angemeldet ist.

## Installieren

1. `chrome://extensions` öffnen und den Entwicklermodus einschalten.
2. „Entpackte Erweiterung laden" wählen und diesen Ordner (`extension/`) angeben.
3. Auf das Erweiterungssymbol klicken und die Adresse der eigenen Instanz
   eintragen, zum Beispiel `https://ideas.example.org`.

## Testen

```sh
node --test extension/lib.test.mjs
```
