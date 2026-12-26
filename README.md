# Basalt Manager

A Windows desktop app for the [Basalt](https://github.com/jesdga95/basalt) inference engine: pick a model, start it, done.

![Running Qwen4 35B A3B in Basalt Manager with live expert visualization](docs/screenshot.png)

> This is a community project and not an official part of Basalt.

## What it does

- **Chooses the settings for you:** You set context, parallel conversations and pictures. The manager works out the rest from the model, graphics card and system memory.
- **Test run:** Measures several settings with short to very long texts and keeps the fastest.
- **Checks before the start:** Values that a model refuses or that do not fit on the card are adjusted and explained in the log.
- **Downloads models:** The catalog shows which models fit your hardware and downloads them from Hugging Face. You can refresh the model list straight from GitHub (`jesdga95/basalt`) and rescan your local models folder anytime.
- **Deletes models:** Remove a model you no longer need from the model page. The manager asks first.
- **Frees graphics memory:** Lists background apps and how much graphics memory each one uses, and ends the ones you choose.
- **Expert settings, diff inspector & start command line:** Browse and search all Basalt options by category, inspect every change and optimization against Basalt's defaults, preview and copy the exact start command line (and expanded CLI command), and get live multi-slot memory warnings.
- **Hugging Face search & direct downloads:** Browse and sort all `.basalt` model repositories on Hugging Face, or paste any `owner/repo` or URL to inspect and download its files directly.
- **Updates Basalt & Basalt Manager:** New versions of both the Basalt engine and Basalt Manager (`osxdoc/basalt-manager`) are checked automatically, verified by SHA-256 and installed in place. Your models and settings are kept.
- **Chat and live view:** Both open straight from the manager.
- **English and German:** The manager follows your Windows language. You can change it in the settings.

## Screenshots

### Recommended model downloads

Refresh the catalog from GitHub, see which models fit your GPU and RAM, and download them with one click.

![Recommended model catalog in Basalt Manager](docs/screenshot-add-model.png)

### Hugging Face search & direct repository downloads

Search all `.basalt` model repositories on Hugging Face (sorted by popular or newest), or paste an `owner/repo` or full Hugging Face URL to browse and download individual files.

> **Warning — third-party models:** Hugging Face search lists community uploads that are not vetted by Basalt or Basalt Manager. Only download `.basalt` packs from authors you trust — unofficial packs may fail to load, contain broken quantizations, or behave unexpectedly.

![Hugging Face model search and file list in Basalt Manager](docs/screenshot-huggingface.png)

### Settings & updates

Manage access, idle VRAM release, language, folders, automatic updates for both Basalt and Basalt Manager, and searchable expert options.

![Settings and auto-updater page in Basalt Manager](docs/screenshot-settings.png)

## Requirements

- Windows 11 with WebView2 (included in Windows 11)
- an unpacked [Basalt release for Windows x64](https://github.com/jesdga95/basalt/releases)
- what [Basalt itself needs](https://github.com/jesdga95/basalt#requirements):
  - an NVIDIA Blackwell card (RTX 50 series) with driver R580 or newer
  - cuBLAS for CUDA 13: the [CUDA 13 toolkit](https://developer.nvidia.com/cuda-downloads), or just the two DLLs from a [libcublas zip](https://developer.download.nvidia.com/compute/cuda/redist/libcublas/windows-x86_64/) in Basalt's `bin\` folder
  - [uv](https://docs.astral.sh/uv/getting-started/installation/) for the Python packages: `winget install astral-sh.uv`

The manager checks this when it opens, names what is missing and can set up the Python packages for you.

Last checked with Basalt v0.11.0.

## Install

1. Download `Basalt-Manager.exe` from the [latest release](https://github.com/osxdoc/basalt-manager/releases/latest).
2. Put it in your Basalt folder, next to `bin\`, `serve\` and `docs\`.
3. Start it, add a model and click **Start**.

The file is not signed, so Windows SmartScreen may warn you the first time. To check the download, compare its hash with the one in `SHA256SUMS.txt` on the release page:

```powershell
Get-FileHash .\Basalt-Manager.exe
```

## Build it yourself

You need [Git](https://git-scm.com/), [Go](https://go.dev/dl/) 1.26 or newer and [Node.js](https://nodejs.org/).

1. Install the Wails command line tool:

   ```powershell
   go install github.com/wailsapp/wails/v2/cmd/wails@v2.17.2
   ```

   If `wails` is not found afterwards, add `%USERPROFILE%\go\bin` to your `PATH` and open a new terminal.

2. Get the source code:

   ```powershell
   git clone https://github.com/osxdoc/basalt-manager.git
   ```

   ```powershell
   cd basalt-manager
   ```

3. Build:

   ```powershell
   wails build -trimpath
   ```

The result is `build\bin\Basalt-Manager.exe`. Copy it to your Basalt folder. `-trimpath` keeps the paths of your PC out of the file.

### Development

Clone the repository into your Basalt folder, so that `wails dev` finds the engine by itself. The tests need neither Basalt nor a graphics card. Run them with:

```powershell
go test ./...
```

[CLAUDE.md](CLAUDE.md) describes how the code is organised.

## Data and security

- Settings are kept in `manager_state.json` next to the exe. This file also holds the **API key in plain text**. Do not share it.
- With **Home network**, other devices in your network can reach the server. Use this only with an API key.
- The manager connects to GitHub (updates) and Hugging Face (models).
- Models found via the **Hugging Face** tab are third-party community uploads and are not verified by Basalt or Basalt Manager. Check the author and repository page before downloading.

## License

[MIT](LICENSE). Fonts and the icon come from other projects, see [THIRD_PARTY_NOTICES.md](THIRD_PARTY_NOTICES.md).
