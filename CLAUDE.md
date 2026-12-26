# CLAUDE.md

This file provides guidance to Claude Code (claude.ai/code) when working with code in this repository.

## What this is

Basalt Manager: a Windows desktop GUI (Go + Wails v2, vanilla JS/Vite frontend) that configures, starts, monitors and updates the **Basalt** inference engine (`..\bin\basalt.exe`). The manager does not run models itself. It turns a form into a Basalt serve config (JSON, config version 2) and CLI args, launches `basalt.exe serve`, streams its log and polls its telemetry. UI text and log messages exist in English and German.

For development this repository sits in a subfolder of a Basalt install, so the parent folder (`..`) holds `bin\`, `models\`, `configs\`, `docs\` and `tools\`. The manager was last checked against Basalt v0.11.0. The authority on which flags, config keys and values each model accepts is `..\docs\` (`configuration\index.md`, `running.md`, `models\<arch>.md`, `changelog\<version>.md`). Check the docs before you add or change a setting. Basalt refuses unknown or unsupported values and exits with code 78.

## Commands

Run from the repository root:

```powershell
go test ./...                                   # all tests (no basalt.exe or GPU needed)
go test -run TestKVPoolDroppedForMistral5 ./... # single test
go vet .
wails build -trimpath                           # -> build\bin\Basalt-Manager.exe
wails dev                                       # live dev with frontend hot reload
```

`wails build` regenerates `frontend\wailsjs\` (the JS bindings for exported `App` methods) and embeds `frontend\dist`. Users run `..\Basalt-Manager.exe`, a copy of `build\bin\Basalt-Manager.exe`. After a build, copy it there. Close the running manager first, because the exe is locked while it runs.

`frontend\public\.gitkeep` is copied to `frontend\dist` by Vite, so `go:embed` finds the folder before the first build and the tests run in a fresh clone. Before tagging a release (`vX.Y.Z`), move the entries from `## [Unreleased]` in `CHANGELOG.md` into a new `## [X.Y.Z] - YYYY-MM-DD` section and raise the version in both `models.go` (`AppVersion`) and `wails.json` (`productVersion`); `.github\workflows\build.yml` automatically publishes that section as the GitHub release notes via `scripts\release-notes.ps1`. Never commit `manager_state.json`: it holds the API key in plain text. Build anything you share with `-trimpath`, or the exe contains your user folder.

## Architecture

- **One bound object.** `main.go` binds a single `*App`. Every exported `func (a *App) X(...)` becomes callable from `frontend/src/main.js` through `../wailsjs/go/main/App`. Go-to-UI pushes use `runtime.EventsEmit` (logs, telemetry, download/probe/update progress).
- **Paths and state** (`app.go initPaths`): `exeDir` is the directory of the running exe. Under `wails dev` it falls back to the cwd or its parent when that holds `bin\basalt.exe`. `manager_state.json` sits in `exeDir` and stores the paths, the last form (`ServerConfigForm`), the API key and per-model probe overrides (`AppState` in `models.go`).
- **Form to config, the core path** (`process.go`):
  - `buildConfigMap(form, target)` produces `{server, engine, models[], version: 2}`.
  - Engine-wide settings go in `engine`. Per-model settings go in each `models[]` entry, merged in this order: form values, then the `ModelOverrides[fileName]` from the multi-model router UI, then the saved `basalt-probe` suggestions.
  - `StartServer` writes the result to `..\configs\gui_active.json` and runs `basalt.exe serve --config ...`. `SaveDefaultConfig` writes `..\basalt_config.json`. `PreviewConfig` only renders the config.
- **Model capabilities** (`models.go`): `LocalModel.Arch` comes from the pack and drives everything model-specific. `ComputeCapabilities`, `archKVOptions`, `archMaxCtx` and `BestKV` decide the KV types, context cap, vision, multi-slot, PLE and drafter.
- **Model fit rules** (`modelfit.go`): this is the one place that drops or adapts form settings a given arch refuses, for example a `kv-pool` floor or `gpu-mode split` on `mistral5`, or `gpu-mode peer` on `museglimmer`. The config writer, the `--gpu-plan` dry run and the preflight all call it. Before every start, `fitFormToHardware` logs the adjustments and runs `basalt --gpu-plan`. If a KV floor does not fit the card, it drops the floor for that start. Add new per-model refusals here, not inline in `process.go`.
- **KV floor fit** (`kvfit.go`): `--gpu-plan` does not refuse a `kv-pool` floor that is too large (Basalt v0.9.0). Before a start, the manager compares the floor (`full` = context × slots) with the plan's `largest_context.<kv>.starts`; it also reads the limit from the engine's refusal. The limit is kept per model file as `kv-pool-limit` in `fit_overrides`, and larger floors are not written.
- **Context format** (`BestKVForContext`, `kvfit.go switchToCompactKV`): `kv: auto` prefers `int8` and moves to `nvfp4` when the plan's `starts` for `int8` is below the chosen context. The plan can be a few hundred MiB too optimistic, so a refused `--max-context` also switches to `nvfp4` and restarts. `ScanLocalModels` runs one at a time (`scanMu`), because parallel `--gpu-plan` calls take graphics memory from each other and then report too little.
- **Learned hardware fit** (`vramfit.go`): when the engine warns `prompt path: N MiB short after 0 lends (K experts a layer off the card)`, the manager lowers `expert-cache` for that model file, using the per-arch layout table `archExpertLayout`. It stores the value in `manager_state.json` (`fit_overrides`) and restarts the server, at most twice per user-initiated start. Raising `vram-reserve-mib` or `resident-budget-gib` does not fix this, as the comment at the top of the file explains. Since v0.10.0 the engine can also read a long prompt in small windows instead of failing (`no room for prompt buffers and staging`); that line carries no figures, so the manager only logs a hint once per start. `fit_overrides` can also hold a hand-set `ram-reserve-mib` per model, which replaces the form's engine-wide value (presets reset that one). The learned values are written into the model entry, and `ClearProbeOverrides` also clears them.
- **Interface** (`frontend/src/main.js`): one screen per model (start/stop, context, conversations, pictures), plus "Add model", "Settings" and the embedded live view. `render()` rebuilds areas as strings and `draw()` replaces only what changed; clicks go through `data-act` to the `actions` table. Expert options from `optionsSchema.js` are reached by search and listed only when set. One model runs at a time. The model page must fit without a scrollbar from 960×640 up: details open in a dialog and the log replaces the page. `accessHTML` (bind address via `lan`, API key) shows on the model page and in the settings. `metersHTML` (sidebar, every view) shows VRAM, GPU power and RAM from `hw:update` (every 2.5 s); the writing speed comes from `/status` while busy, and both speeds from the engine's `done pp=… tg=…` log line.
- **Languages** (`lang.go`, `frontend/src/lang.js`): every text the user sees is written as `tr("English", "Deutsch")`, in Go and in JS. Always add both. The choice is kept as `language` in `manager_state.json`; without one, the Windows language decides. `lang.js` asks for it before any other module runs, so texts may stand in constants; a switch reloads the page and keeps the log. In Go, do not use `tr` in package-level variables, because they are set before the language is known. `lang_test.go` checks that both texts hold the same format verbs. Tests run in English.
- **Animation** (`frontend/src/field.js`, `activity.go`): the cells around the start button. `followActivity` reads the engine page's `/api/state/stream` and emits `engine:activity`. While the model writes, the cells follow the real expert lookups (`experts_map.routed`); models without that map (Mistral in v0.9.0) get sparks paced by the measured speed. The cell colour says where the experts are held (VRAM, RAM, SSD): per cell from `experts_map.tier`, else as shares from `expert_slots`, `spill` and `expert_total`. Drawn by the CPU on purpose, so it takes no graphics card time from the model. The user can pause it (kept in `localStorage`).
- **Auto configuration** (`autoconfig.go`): the interface always sends `preset: "auto"`. `autoForm` then works out every base setting from the model and the hardware. The user's choices per model (context, slots, vision) live in `ModelOverrides[fileName]`; base settings the user fixed by hand are listed in `Pins` and left alone. `GetAutoInfo` describes the rendered config in plain words for the "Details" list.
- **Test run** (`tune.go`): starts its own server (port 8190 and up, config in a temp folder, no disk cache) with up to four `expert-cache` values (a stored limit is also tried without any limit, because v0.10.0 keeps prompt room by itself; if that wins, the stored limit is removed), reads a short, a long and a very long text, and takes the speeds from the engine's `done pp=… tg=…` line. The fastest value goes to `fit_overrides`, the figures to `measurements` in `manager_state.json`. Another value must be at least 5 % faster, and win again in a second round, to replace the current one (single runs of a model with experts on the SSD varied by more than a factor of two). Each variant answers one uncounted warm-up request first: without it the first variant looks slower than it is. A stored `resident-budget-gib` is also tried without (removed only if it wins twice and at least the RAM guard + 1.5 GiB stays free). Each variant records the least free RAM and the GiB of experts on the SSD (from the engine's `N experts on SSD (X GiB)` line). If up to 4 GiB are missing with pictures on, one more run without pictures measures the difference; it is a hint only and never chosen, because vision is the user's choice.
- **Setup check** (`setup.go`): `CheckSetup` runs `basalt doctor --json` when the manager opens and after a failed start. The interface lists missing pieces (driver, card, cuBLAS, Python packages, Visual C++ runtime) with a remedy each, before the user downloads a model. `useBasaltDir` refuses a folder without `bin\basalt.exe`, and `noBasaltHTML` replaces the pages while none is set. The updater keeps `cublas*.dll` in `bin\`.
- **Start failures** (`startfail.go`): keeps the last server lines and turns an unexpected exit into a sentence and a remedy (event `server:failed`).
- **Edits from Basalt's web console** (`profiles.go keepConsoleEdits`): since v0.11.0 the console can edit the config the server was started with, here `gui_active.json`, which `startServer` writes anew every time. `active_config_sha` in `manager_state.json` holds the hash of the last file the manager wrote. If the file differs at the next start, a copy is kept as `configs\web-console-<time>.json` and the user is told; the manager's settings apply.
- **Preflight** (`preflight.go RunPreflightCheck`): consistency checks, `basalt config check` on a temp config, `basalt doctor --json`, and a per-model `--gpu-plan` memory dry run. When the binary is missing (as in tests), it falls back to port and cuBLAS checks and a RAM estimate.
- **Profiles** (`profiles.go`): this is the reverse direction. `LoadConfigProfile` parses any serve config in `..\configs\*.json` (line comments allowed, legacy values migrated, for example `kv-pool off` becomes `full` and `--kv q4_0` becomes `nvfp4`) back into a `ServerConfigForm`. `gui_active.json` and `*.totals.json` are excluded from the profile list.
- **Other pieces:**
  - `live_control.go`: calls the running server's HTTP routes (load/unload, VRAM, trace, cache clear, sleep).
  - `webui_proxy.go`: a local proxy for the embedded WebUI that injects the API key.
  - `catalog.go`: the model catalog and Hugging Face downloads, with hardware-fit hints. `CatalogHint.Pack` fills in a download page that `docs\models\models.json` leaves empty (Muse Glimmer in v0.10.0).
  - `delete_model.go`: deletes a model from the models folder, all parts or none (rename first, then remove). The interface asks before.
  - `background_apps.go`: lists programs with a tray icon (`HKCU\Control Panel\NotifyIconSettings`, Windows 11) or at least 20 MiB of graphics memory (Windows performance counters, because `nvidia-smi` names no amount per program), and ends the chosen ones: first `WM_QUERYENDSESSION`/`WM_ENDSESSION` as at a shutdown, then `TerminateProcess`. `protectedApp` holds what is never offered, `keepAppReason` what is not chosen in advance. The choice is kept as `end_apps` in `manager_state.json`.
  - `hardware.go`: GPU and RAM detection via `nvidia-smi`, plus server telemetry polling.
  - `updater.go`: installs GitHub releases in place and keeps the protected files under `tools\`.

### Adding or changing an option

An option crosses several files. Keep them in sync:
1. `frontend/src/optionsSchema.js`: field `key`, `--flag`, label and hint in both languages (the option search in the settings uses this file).
2. `ServerConfigForm` in `models.go`: the JSON tag must equal the schema `key`.
3. `process.go`: write it into `buildConfigMap` (engine or model entry), and into `buildServeCLIArgs` if it is a CLI-only flag.
4. `profiles.go`: read it back in `LoadConfigProfile`.
5. If a model refuses it: `modelfit.go`.
6. Rebuild with `wails build`, so the bindings and dist are regenerated.

Tests (`app_test.go`, `modelfit_test.go`) build an `&App{basaltDir: tmp, localModels: ...}` directly and assert on the map that `buildConfigMap` returns. Follow that pattern.
