# Changelog

All notable changes to Basalt Manager are documented in this file.

## [Unreleased]

## [2.16.0] - 2026-12-29

- **Checked with Basalt v0.12.0:** Replaced the five removed control-vector flags (`--control-vector*`, `--cvec-*`) with `--adapter` (`adapter`, `adapterScale`, `adapterLayers`, `adapterMode`, `adapterDecodeOnly`), written per model for supported architectures and migrated automatically when loading older profiles. Adapter alias entries (`base`) in configs are skipped cleanly.
- **New v0.12.0 options:** Added `--terse` (Qwen4), `--late-edit-checkpoint` (Mistral 5 Nano & Muse Glimmer 1.5), `--log-colors`, and `basalt-bench --notes`. Expanded `--kv-resident` to support `host` (Mistral 5 Nano, Muse Glimmer 1.5) and `auto` (Muse Glimmer 1.5) per model, and allowed `--kv fp16` with `--kv-disk`.
- **New model & hardware support:** Added **Hy4.1-flash** and community **Hy4.1-flash STQ-Trellis** packs to the catalog (with DeepSeek 1214 deduplication for v0.12.0 `models.json`). Added `nvfp4` KV for Gemma 4, experimental `int8`/`nvfp4` KV for Hy4-flash/Hy4.1-flash (`auto` stays `fp8`), `--expert-profile-save` for DeepSeek V4.1, `--vision dynamic` in Mistral 5 Nano tensor mode, `drafter=dmtp` guard on `split`/`tensor`, and updated per-arch support flags (`mmap-experts`, `ple-row-cache`, `prompt-cache-every`, `suffix-draft`, `glm5next` split).
- **Qwen3.6-35B-A3B deprecation:** Marked as deprecated in the catalog (pointing to `Qwen4-35B-A3B`), added a preflight warning, and explained missing `qwen35moe` start failures.

## [2.15.1] - 2026-12-26

- **End background apps:** Remembered end/keep choices are now stored per full program path instead of exe file name, so two programs with the same exe name in different folders no longer overwrite each other's preselection. Legacy exe-name entries from v2.15.0 are cleaned up on load.

## [2.15.0] - 2026-12-26

- **End background apps:** A new button above **Settings** lists programs that run beside the clock or use graphics memory, with the amount each one uses. You choose which ones end, and the manager remembers your choice. Windows, drivers, security software and Basalt are never listed. Programs with an open window are not chosen in advance.
- **Compact context format when space is tight:** If the context does not fit on the card in `int8`, the manager now always switches to `nvfp4`. Before, it could fall back to the larger `int8` when both looked too tight. If Basalt refuses a context although its memory plan allowed it, the manager starts once more with `nvfp4`. A format you set yourself is kept.
- **Memory plan no longer disturbed:** When the manager opened, it asked for the plan several times at once, and these requests took graphics memory from each other.
- **Missing graphics memory is named:** If a model does not fit because of its context, the message now says how many MiB are missing and offers to end background apps.
- **Browsable & searchable expert settings:** Category tabs (`Modified`, `Base & startup`, all 10 Basalt option sections, `All`), `--flag` and version badges, live effective auto values, pinnable `media-cache`, one-click reset of all expert options, and a direct **Expert** link on the model page.
- **Changes & optimizations inspector:** **Details** now opens a structured diff view comparing every active setting against Basalt's defaults (`default → effective`) with source filters (`App optimization`, `Learned`, `Manual`, `Adapted`) and plain-language reasons.
- **Visible & copyable start command line:** Live preview of the exact `basalt.exe serve --config ...` start command in Expert Settings, plus a **Start command & JSON** tab with copyable start command, expanded architecture-aware direct CLI command, and `gui_active.json` (API key masked).
- **Live multi-slot memory check & change-impact explanations:** Changing context, parallel conversations, pictures, or speed runs a cached background `--gpu-plan` for that exact setup, applies multi-slot KV auto-switching (e.g. `nvfp4` for Muse Glimmer with 4 slots), warns before start when a combination does not fit in VRAM, and explains both why the app recommended its default and the impact of deviating from it.
- **Clean form persistence & stabilized RAM check:** Automatic settings no longer overwrite `saved_form` as manual overrides, and `isTightRAM` compares against total system RAM capacity rather than a momentary boot-time dip.

## [2.14.0] - 2026-12-23

- **Delete models:** The model page has a new **Delete model** link. After a question it deletes the model for good, with all its parts, measured speeds and learned values. A running model, or one that another program uses, is not deleted.

## [2.13.1] - 2026-12-23

- **Dense models:** For models without experts, such as Muse Glimmer 1.5, the test run only measures the speed. It no longer tries CPU threads there, and the texts no longer mention an expert split.

## [2.13.0] - 2026-12-23

- **Muse Glimmer 1.5 STQ in the recommendations:** Smaller packs that fit on one 12, 16 or 24 GB card. The manager picks the pack for your card.
- **Drafter for Muse Glimmer:** If Basalt's memory plan leaves too little context beside the drafter, the manager turns the drafter off and says so under **Details**.
- **Download sizes corrected:** Qwen4 35B STQ (all three sizes), Qwen3.8 27B and Qwen3.6 35B were shown too small.

## [2.12.0] - 2026-12-23

- **Long-text test checks the RAM:** If a RAM budget is stored for the model, the test also runs without it. The budget is removed only if the model is clearly faster twice and enough RAM stays free.
- **Missing RAM is shown:** The test reads from Basalt's log how many experts are on the SSD and says how much RAM is missing.
- **Pictures as a hint:** If the picture encoder is what keeps experts out of RAM, the test measures the model without pictures and shows the difference. It never turns pictures off.
- **Free RAM is measured:** Each tried setting shows how much RAM stayed free. Settings that leave too little are not used.
- **No hopeless tries:** Once Basalt refuses an `expert-cache` value because it does not fit on the card, larger values are skipped.

## [2.11.0] - 2026-12-23

- **Checked with Basalt v0.11.0:** New expert options `kv-disk`, `vision-cache-mib`, `conversation-cache-park-mode` and `conversation-cache-page-lock`. `prompt-cache-every` now shows its new default, 0 (off).
- **Web console edits are kept:** Basalt's web console can now change the config file, which the manager writes anew at every start. If the file was changed, the manager keeps a copy as `configs\web-console-<time>.json` and tells you.
- **Tensor mode:** `gpu-mode tensor` is written only for Qwen4-35B-A3B and Mistral 5 Nano. For Mistral 5 Nano the manager leaves out pictures and parallel conversations, which it refuses in this mode.
- **Page file:** If Windows runs out of page file, the manager now says so.

## [2.10.1] - 2026-12-21

- **One-click Basalt onboarding for standalone EXE:** Starting `Basalt-Manager.exe` in an empty folder now offers a direct **Install Basalt here** action with live download progress, SHA-256 verification against `release.json`, automatic transition into the setup check (`basalt doctor`), an **Open bin folder** shortcut for cuBLAS DLLs, improved `uv` discovery, and working `Show log` from setup screens.
- **Tooltips across the UI (EN & DE):** Added fast floating hover/focus tooltips for access controls, model settings, speed modes, test run, expert profile, sidebar meters, and expert options.
- **Expert profile visibility:** Hides the `Expert profile` toggle and omits `expert-profile-save` when 100% of a model's experts already fit in VRAM.
- **Automated release changelogs:** GitHub Releases now automatically publish the matching section from `CHANGELOG.md` via `scripts/release-notes.ps1` instead of empty auto-generated compare links.

## [2.10.0] - 2026-12-20

- **Live catalog reload & local model refresh:** Refresh `docs/models/models.json` straight from GitHub (`jesdga95/basalt`) and rescan local `.basalt` models without restarting.
- **Basalt Manager self-updater:** Checks `osxdoc/basalt-manager` releases, verifies `SHA256SUMS.txt`, and updates `Basalt-Manager.exe` in place with automatic restart.
- **Hugging Face search & direct repository downloads:** Browse all `.basalt` repositories on Hugging Face (popular/newest) or paste an `owner/repo` / URL to download individual packs directly (with community-model warning).
- **Updated documentation & screenshots** in `README.md`.

## [2.9.1] - 2026-12-20

- **Automatic RAM-budget fit on RAM-guard stops:** Tracks each running model's actual RAM expert footprint from startup logs and live telemetry. When Basalt stops a request due to low/critical RAM, the manager lowers `resident-budget-gib` by the shortfall plus headroom, saves it per model in `fit_overrides`, and restarts Basalt once with the adjusted budget.
- **Other-programs warning:** When the RAM guard reports that other programs took host memory, the manager logs a clear warning once per session instead of shrinking the model's saved RAM budget.
- **Learned budget precedence fix:** Lowered learned `resident-budget-gib` overrides are now applied consistently even when a larger global budget is set in the form.

## [2.9.0] - 2026-12-20

- **Speed modes:** Choose **Balanced**, **Fast** or **Maximum** per model (shown when the model supports faster KV or drafting options).
- **Quick tuning:** The test run now offers **Quick tuning** (~2–4 min) using `basalt-bench` to measure CPU threads, prompt CPU share and adaptive swaps on real fixtures with a confirmation check, next to the **Long-text test** for very long prompts and VRAM expert split.
- **Smarter auto settings:** Context, parallel conversations, KV format and RAM placement are tuned to your CPU cores, GPU, RAM and Basalt's memory plan — switching KV to `nvfp4` automatically when a long context would otherwise not fit, and using Basalt's per-model VRAM reserve defaults.
- **Bottleneck detection & reset:** Spots stale global or old probe settings that silently slow a model down and lets you clear them in one click. You can also reset learned tuning values per model under **Details**.
- **Expert profile switch:** Toggle learned expert profiles straight from the model page for supported models.
- **Automated Windows builds:** Release binaries and `SHA256SUMS.txt` are now built directly via GitHub Actions.

## [2.8.1] - 2026-12-19

- **Setup check:** When it opens, the manager lists what Basalt still needs on your PC (NVIDIA driver, cuBLAS, Python packages), before you download a model. It can set up the Python packages for you.
- **Basalt folder:** If the exe is not in a Basalt folder, the manager says so and lets you choose the folder. Before, the model list was just empty.
- **Clearer errors:** If Basalt's own check stops a start, you now see the real reason.
- **Fixed:** Updating Basalt from the manager deleted cuBLAS DLLs placed in Basalt's `bin` folder. They are now kept.
