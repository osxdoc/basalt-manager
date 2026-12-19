# Basalt Manager

Windows-Oberfläche für die Inferenz-Engine [Basalt](https://github.com/jesdga95/basalt): Modell wählen, starten, fertig.

*A Windows desktop app that configures, starts, monitors and updates the Basalt inference engine. The interface is in German.*

![Modellseite des Basalt Managers](docs/screenshot.png)

> Dies ist ein Community-Projekt und kein offizieller Teil von Basalt.

## Was er kann

- **Einstellungen automatisch wählen:** Du legst Kontext, gleichzeitige Gespräche und Bilder fest. Den Rest leitet der Manager aus Modell, Grafikkarte und Arbeitsspeicher ab.
- **Testlauf:** Er misst mehrere Einstellungen mit kurzen bis sehr langen Texten und behält die schnellste.
- **Vor dem Start prüfen:** Werte, die ein Modell ablehnt oder die nicht auf die Karte passen, werden angepasst und im Protokoll erklärt.
- **Modelle laden:** Der Katalog zeigt, welche Modelle zu deiner Hardware passen, und lädt sie von Hugging Face.
- **Basalt aktualisieren:** Neue Versionen werden geladen, per SHA-256 geprüft und eingebaut. Modelle und Einstellungen bleiben erhalten.
- **Chat und Live-Ansicht:** Beides öffnet sich direkt aus dem Manager.

## Voraussetzungen

- Windows 11 mit WebView2 (ist bei Windows 11 dabei)
- eine installierte [Basalt-Version für Windows x64](https://github.com/jesdga95/basalt/releases) und eine NVIDIA-Karte, die Basalt unterstützt

Zuletzt geprüft mit Basalt v0.10.0.

## Benutzen

1. `Basalt-Manager.exe` bauen (siehe unten).
2. Die Datei in den Basalt-Ordner legen, also neben `bin\`, `serve\` und `docs\`.
3. Starten, ein Modell hinzufügen und auf „Starten“ klicken.

## Selbst bauen

Nötig sind Go ab 1.26, Node.js und die Wails-CLI:

```powershell
go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.2
```

```powershell
wails build -trimpath
```

Das Ergebnis liegt in `build\bin\Basalt-Manager.exe`. `-trimpath` hält die Pfade deines PCs aus der Datei heraus.

Für die Entwicklung liegt das Repo am besten als Unterordner im Basalt-Ordner. Dann findet `wails dev` die Engine von selbst. Die Tests brauchen weder Basalt noch eine Grafikkarte:

```powershell
go test ./...
```

Wie der Code aufgebaut ist, steht in [CLAUDE.md](CLAUDE.md).

## Daten und Sicherheit

- Einstellungen liegen in `manager_state.json` neben der Exe. Darin steht auch der **API-Schlüssel im Klartext**. Gib diese Datei nicht weiter.
- Mit „Heimnetz“ ist der Server für andere Geräte in deinem Netz erreichbar. Nutze das nur mit API-Schlüssel.
- Der Manager verbindet sich mit GitHub (Updates) und Hugging Face (Modelle).

## Lizenz

[MIT](LICENSE). Schriften und Symbol stammen aus anderen Projekten, siehe [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
