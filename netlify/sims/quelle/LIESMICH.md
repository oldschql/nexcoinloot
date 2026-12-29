# Rechenprogramm der Upgrade-Sims

`../nxsims.gz` ist das fertige Programm (Linux, 64 Bit). Es liest einen Auftrag als JSON (Klasse, Gear, Spielweise, Kampf), tauscht nacheinander jedes Raid-Item ein und schreibt als JSON heraus, was es an DPS bringt. Namen von Spielern bekommt es nicht.

Gerechnet wird mit dem Simulator [WoWSims Forever](https://github.com/wowsims/forever) (MIT License, siehe `../LICENSE-wowsims.txt`), Stand `16d22dca51236c6cf9cfe1427679dbfe3bc907ad` vom 23.12.2026. Skills, Rotationen, Items und die Voreinstellungen der Spielweisen kommen von dort.

| Datei | Inhalt |
|---|---|
| `main.go` | das Programm |
| `builds.json` | Voreinstellungen der Spielweisen (von der WoWSims-Seite) |
| `baum.json` | höchste Punktzahl je Talent, zum Prüfen eigener Talente |
| `beispiel.json` | ein Auftrag zum Ausprobieren |
| `nx_export.test.ts`, `builds.py` | holen die Voreinstellungen aus dem WoWSims-Repo |

## Neu bauen (neues Item-Update oder neuer Patch)

1. WoWSims Forever klonen und nach dessen Anleitung einmal bauen (`make sim/core/proto/api.pb.go` erzeugt den nötigen Code).
2. `main.go`, `builds.json` und `baum.json` nach `cmd/nxsims/` kopieren.
3. Falls sich die Voreinstellungen geändert haben: `nx_export.test.ts` nach `ui/` kopieren, `NX_OUT=/tmp/export npx vitest run ui/nx_export.test.ts`, dann `python3 builds.py /tmp/export builds.json bis.json`.
4. `CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags with_db -trimpath -ldflags "-s -w" -o nxsims ./cmd/nxsims`
5. `gzip -9 -n -c nxsims > nxsims.gz` und die Datei hier ersetzen.
6. In der Datenbank die Zahl in `nexloot_sims_ver()` um eins erhöhen. Dann rechnet der nächste Lauf alle neu.

Ausprobieren: `./nxsims < beispiel.json`
