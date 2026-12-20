param(
    [Parameter(Mandatory = $true)]
    [string]$Tag,
    [string]$OutFile = "build/bin/RELEASE_NOTES.md"
)

$ErrorActionPreference = "Stop"

$ver = $Tag.TrimStart('v')
$prevTag = ""
$rawPrev = git describe --tags --abbrev=0 "$Tag^" 2>$null
if ($LASTEXITCODE -eq 0 -and $rawPrev) {
    $prevTag = ($rawPrev | Select-Object -First 1).Trim()
}

# Extract matching section from CHANGELOG.md
$sectionLines = @()
if (Test-Path "CHANGELOG.md") {
    $lines = Get-Content -Path "CHANGELOG.md" -Encoding UTF8
    $headerPattern = "^##\s+\[?v?" + [regex]::Escape($ver) + "\]?(\s|$)"
    $inSection = $false
    foreach ($line in $lines) {
        if ($line -match $headerPattern) {
            $inSection = $true
            continue
        }
        if ($inSection -and $line -match "^##\s+") {
            break
        }
        if ($inSection) {
            $sectionLines += $line
        }
    }
}

$section = ($sectionLines -join "`n").Trim()

if ([string]::IsNullOrWhiteSpace($section)) {
    # Fallback to git commit subjects
    if ($prevTag) {
        $commits = git log --pretty=format:"- %s" "$prevTag..$Tag" 2>$null
    } else {
        $commits = git log --pretty=format:"- %s" -n 10 $Tag 2>$null
    }
    if ($commits) {
        $section = "## What's new`n`n" + ($commits -join "`n")
    } else {
        $section = "## What's new`n`nMaintenance release $Tag."
    }
} elseif ($section -notmatch "(?m)^##\s+") {
    $section = "## What's new`n`n$section"
}

$footer = @'

## Install or update

1. Close the manager if it is open. This also stops a running model.
2. Download `Basalt-Manager.exe` below and put it in your Basalt folder (or run it in an empty folder to install Basalt directly). Your settings are kept.
3. Start it.

Needs Windows 11, a [Basalt release for Windows x64](https://github.com/jesdga95/basalt/releases) and what Basalt itself requires, see [Requirements](https://github.com/osxdoc/basalt-manager#requirements).

The file is not signed, so Windows SmartScreen may warn you the first time. `SHA256SUMS.txt` holds its checksum. You can also [build it yourself](https://github.com/osxdoc/basalt-manager#build-it-yourself).

This is a community project and not an official part of Basalt.
'@

$notes = $section + "`n`n" + $footer.TrimStart("`r", "`n")
if ($prevTag) {
    $notes += "`n`n**Full Changelog**: https://github.com/osxdoc/basalt-manager/compare/$prevTag...$Tag"
}
$notes += "`n"

$outPath = $OutFile
if (-not [System.IO.Path]::IsPathRooted($outPath)) {
    $outPath = Join-Path (Get-Location).Path $outPath
}
$outDir = Split-Path -Parent $outPath
if ($outDir -and -not (Test-Path $outDir)) {
    New-Item -ItemType Directory -Path $outDir -Force | Out-Null
}
[System.IO.File]::WriteAllText($outPath, $notes, (New-Object System.Text.UTF8Encoding($false)))
Write-Host "Wrote release notes for $Tag to $outPath"
