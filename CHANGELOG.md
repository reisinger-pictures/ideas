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
