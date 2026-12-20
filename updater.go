package main

import (
	"archive/zip"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"
)

var basaltGitHubLatestAPI = GitHubLatestAPI

func selectReleaseAssets(assets []ReleaseAsset) (*ReleaseAsset, *ReleaseAsset) {
	var winAsset, manifestAsset *ReleaseAsset
	for i := range assets {
		low := strings.ToLower(assets[i].Name)
		if winAsset == nil && strings.HasSuffix(low, "windows-x64.zip") {
			c := assets[i]
			winAsset = &c
		}
		if manifestAsset == nil && low == "release.json" {
			c := assets[i]
			manifestAsset = &c
		}
	}
	return winAsset, manifestAsset
}

func fetchExpectedSHA256FromManifest(manifestURL, assetName string) (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", manifestURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("release.json HTTP %d", resp.StatusCode)
	}
	var manifest struct {
		Schema int `json:"schema"`
		Assets []struct {
			Name   string `json:"name"`
			SHA256 string `json:"sha256"`
		} `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&manifest); err != nil {
		return "", err
	}
	for _, a := range manifest.Assets {
		if strings.EqualFold(a.Name, assetName) && strings.TrimSpace(a.SHA256) != "" {
			return strings.ToLower(strings.TrimSpace(a.SHA256)), nil
		}
	}
	return "", fmt.Errorf(tr("%s not found in release.json", "%s nicht in release.json gefunden"), assetName)
}

func computeFileSHA256(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	h := sha256.New()
	if _, err := io.Copy(h, f); err != nil {
		return "", err
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (a *App) CheckForUpdates() ReleaseInfo {
	installed := a.RefreshVersion()
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", basaltGitHubLatestAPI, nil)
	if err != nil {
		return ReleaseInfo{InstalledVersion: installed, Error: err.Error()}
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return ReleaseInfo{InstalledVersion: installed, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return ReleaseInfo{
			InstalledVersion: installed,
			Error:            fmt.Sprintf(tr("GitHub API status %d", "GitHub API Status %d"), resp.StatusCode),
		}
	}

	var gh struct {
		TagName     string         `json:"tag_name"`
		Name        string         `json:"name"`
		Body        string         `json:"body"`
		PublishedAt string         `json:"published_at"`
		HTMLURL     string         `json:"html_url"`
		Assets      []ReleaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&gh); err != nil {
		return ReleaseInfo{InstalledVersion: installed, Error: err.Error()}
	}

	winAsset, manifestAsset := selectReleaseAssets(gh.Assets)

	info := ReleaseInfo{
		TagName:          gh.TagName,
		Name:             gh.Name,
		Body:             gh.Body,
		PublishedAt:      gh.PublishedAt,
		HTMLURL:          gh.HTMLURL,
		Asset:            winAsset,
		ManifestAsset:    manifestAsset,
		InstalledVersion: installed,
		IsNewer:          isSemverNewer(gh.TagName, installed),
	}

	a.mu.Lock()
	a.latestRelease = &info
	a.mu.Unlock()

	return info
}

func (a *App) FetchReleaseHistory() ([]ReleaseInfo, error) {
	installed := a.RefreshVersion()
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", GitHubReleasesAPI, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != 200 {
		return nil, fmt.Errorf(tr("GitHub API status %d", "GitHub API Status %d"), resp.StatusCode)
	}

	var list []struct {
		TagName     string         `json:"tag_name"`
		Name        string         `json:"name"`
		Body        string         `json:"body"`
		PublishedAt string         `json:"published_at"`
		HTMLURL     string         `json:"html_url"`
		Assets      []ReleaseAsset `json:"assets"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&list); err != nil {
		return nil, err
	}

	out := make([]ReleaseInfo, 0, len(list))
	for _, gh := range list {
		winAsset, manifestAsset := selectReleaseAssets(gh.Assets)
		out = append(out, ReleaseInfo{
			TagName:          gh.TagName,
			Name:             gh.Name,
			Body:             gh.Body,
			PublishedAt:      gh.PublishedAt,
			HTMLURL:          gh.HTMLURL,
			Asset:            winAsset,
			ManifestAsset:    manifestAsset,
			InstalledVersion: installed,
			IsNewer:          isSemverNewer(gh.TagName, installed),
		})
	}
	return out, nil
}

func (a *App) StartBasaltUpdate() error {
	a.updMu.Lock()
	if a.updActive {
		a.updMu.Unlock()
		return errors.New(tr("An update is already running.", "Es läuft bereits ein Update."))
	}
	a.mu.RLock()
	rel := a.latestRelease
	basaltDir := a.basaltDir
	a.mu.RUnlock()

	if rel == nil || rel.Asset == nil {
		a.updMu.Unlock()
		fetched := a.CheckForUpdates()
		if fetched.Error != "" {
			return fmt.Errorf(tr("Could not check latest Basalt release: %s", "Konnte neuestes Basalt-Release nicht prüfen: %s"), fetched.Error)
		}
		if fetched.Asset == nil {
			return errors.New(tr("No matching Windows x64 release found on GitHub.", "Kein passendes Windows-x64-Release auf GitHub gefunden."))
		}
		a.updMu.Lock()
		if a.updActive {
			a.updMu.Unlock()
			return errors.New(tr("An update is already running.", "Es läuft bereits ein Update."))
		}
		rel = &fetched
	}
	a.updActive = true
	a.updMu.Unlock()

	// Stop server if currently running so bin/*.exe isn't locked on Windows
	a.procMu.Lock()
	srvRunning := a.serverCmd != nil
	a.procMu.Unlock()
	if srvRunning {
		_ = a.StopServer()
		time.Sleep(600 * time.Millisecond)
	}

	asset := *rel.Asset
	var manifest *ReleaseAsset
	if rel.ManifestAsset != nil {
		mCopy := *rel.ManifestAsset
		manifest = &mCopy
	}
	tag := rel.TagName
	go a.runUpdateWorker(basaltDir, asset, manifest, tag)
	return nil
}

func readDependencySnapshot(dir string) string {
	var parts []string
	for _, name := range []string{"uv.lock", "pyproject.toml", "requirements.txt"} {
		if b, err := os.ReadFile(filepath.Join(dir, name)); err == nil {
			sum := sha256.Sum256(b)
			parts = append(parts, name+"="+hex.EncodeToString(sum[:]))
		}
	}
	return strings.Join(parts, ";")
}

// clearReleaseDir empties a release folder but keeps cuBLAS, which is not part of
// a Basalt release: users copy it beside basalt.exe, as Basalt's README says.
func clearReleaseDir(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	for _, e := range entries {
		name := strings.ToLower(e.Name())
		if strings.HasPrefix(name, "cublas") && strings.HasSuffix(name, ".dll") {
			continue
		}
		if err := os.RemoveAll(filepath.Join(dir, e.Name())); err != nil {
			return err
		}
	}
	return nil
}

func applyBasaltReleaseTree(srcRoot, basaltDir string) error {
	// Replace Basalt release dirs: bin, serve, docs
	for _, dname := range basaltReleaseDirs {
		srcD := filepath.Join(srcRoot, dname)
		dstD := filepath.Join(basaltDir, dname)
		if dirExists(srcD) {
			if err := clearReleaseDir(dstD); err != nil {
				return fmt.Errorf(tr("Folder '%s' could not be replaced (is a process still running?): %w", "Ordner '%s' konnte nicht ersetzt werden (läuft noch ein Prozess?): %w"), dname, err)
			}
			if err := copyDirMerge(srcD, dstD, nil); err != nil {
				return fmt.Errorf(tr("Copying '%s' failed: %w", "Kopieren von '%s' fehlgeschlagen: %w"), dname, err)
			}
		}
	}

	// Merge tools/ while protecting download_model.py
	if dirExists(filepath.Join(srcRoot, "tools")) {
		if err := copyDirMerge(filepath.Join(srcRoot, "tools"), filepath.Join(basaltDir, "tools"), basaltProtectedToolFiles); err != nil {
			return err
		}
	}

	// Merge data/ release subdirs (bench, draft-vocab, profiles) AND top-level data/ files (e.g. flags.toml, min-driver.txt)
	srcData := filepath.Join(srcRoot, "data")
	dstData := filepath.Join(basaltDir, "data")
	if dirExists(srcData) {
		for _, sub := range basaltReleaseDataSubdirs {
			srcSub := filepath.Join(srcData, sub)
			if dirExists(srcSub) {
				if err := copyDirMerge(srcSub, filepath.Join(dstData, sub), nil); err != nil {
					return err
				}
			}
		}
		if entries, err := os.ReadDir(srcData); err == nil {
			for _, e := range entries {
				if e.IsDir() {
					continue
				}
				if err := copyFile(filepath.Join(srcData, e.Name()), filepath.Join(dstData, e.Name())); err != nil {
					return err
				}
			}
		}
	}

	// Copy Basalt root files (including v0.8.0 pyproject.toml & uv.lock)
	for _, fname := range basaltReleaseFiles {
		srcF := filepath.Join(srcRoot, fname)
		if fileExists(srcF) {
			if err := copyFile(srcF, filepath.Join(basaltDir, fname)); err != nil {
				return err
			}
		}
	}
	return nil
}

func (a *App) runUpdateWorker(basaltDir string, asset ReleaseAsset, manifest *ReleaseAsset, tag string) {
	defer func() {
		a.updMu.Lock()
		a.updActive = false
		a.updMu.Unlock()
	}()

	a.emitLog(fmt.Sprintf(tr("[updater] Starting the in-place update to %s (%s)...", "[updater] Starte In-Place-Update auf %s (%s)..."), tag, asset.Name), "accent")
	a.emitEvent("update:progress", UpdateProgress{
		Active:     true,
		Stage:      fmt.Sprintf(tr("Downloading %s...", "Lade %s herunter..."), asset.Name),
		Percent:    1,
		TotalBytes: asset.Size,
		Tag:        tag,
	})

	tmpDir, err := os.MkdirTemp("", "basalt_update_*")
	if err != nil {
		a.emitUpdateError(tag, err)
		return
	}
	defer os.RemoveAll(tmpDir)

	oldDeps := readDependencySnapshot(basaltDir)

	// 1. Download release zip
	zipPath := filepath.Join(tmpDir, asset.Name)
	req, err := http.NewRequest("GET", asset.BrowserDownloadURL, nil)
	if err != nil {
		a.emitUpdateError(tag, err)
		return
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		a.emitUpdateError(tag, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		a.emitUpdateError(tag, fmt.Errorf(tr("Download error: HTTP %d", "Download-Fehler: HTTP %d"), resp.StatusCode))
		return
	}

	outFile, err := os.Create(zipPath)
	if err != nil {
		a.emitUpdateError(tag, err)
		return
	}

	total := asset.Size
	if total <= 0 && resp.ContentLength > 0 {
		total = resp.ContentLength
	}
	buf := make([]byte, 256*1024)
	var downloaded int64
	lastEmit := time.Now()

	for {
		n, rErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := outFile.Write(buf[:n]); wErr != nil {
				_ = outFile.Close()
				a.emitUpdateError(tag, wErr)
				return
			}
			downloaded += int64(n)
			if total > 0 && time.Since(lastEmit) >= 150*time.Millisecond {
				lastEmit = time.Now()
				pct := math.Min(82.0, (float64(downloaded)/float64(total))*82.0)
				a.emitEvent("update:progress", UpdateProgress{
					Active:          true,
					Stage:           fmt.Sprintf("Download: %.1f / %.1f MB", float64(downloaded)/1e6, float64(total)/1e6),
					Percent:         math.Round(pct*10) / 10,
					DownloadedBytes: downloaded,
					TotalBytes:      total,
					Tag:             tag,
				})
			}
		}
		if rErr == io.EOF {
			break
		}
		if rErr != nil {
			_ = outFile.Close()
			a.emitUpdateError(tag, rErr)
			return
		}
	}
	if err := outFile.Close(); err != nil {
		a.emitUpdateError(tag, err)
		return
	}

	// 1b. Verify SHA-256 against release.json manifest if available (Basalt v0.8.0+)
	verifiedSHA := false
	if manifest != nil && manifest.BrowserDownloadURL != "" {
		a.emitEvent("update:progress", UpdateProgress{
			Active:  true,
			Stage:   tr("Checking SHA-256 against release.json...", "Prüfe SHA-256 gegen release.json..."),
			Percent: 83,
			Tag:     tag,
		})
		expectedHash, mErr := fetchExpectedSHA256FromManifest(manifest.BrowserDownloadURL, asset.Name)
		if mErr != nil {
			a.emitLog(fmt.Sprintf(tr("[updater] Note: release.json could not be checked (%v). Continuing.", "[updater] Hinweis: release.json konnte nicht geprüft werden (%v) — fahre fort."), mErr), "warn")
		} else {
			actualHash, hErr := computeFileSHA256(zipPath)
			if hErr != nil {
				a.emitUpdateError(tag, fmt.Errorf(tr("SHA-256 calculation failed: %w", "SHA-256 Berechnung fehlgeschlagen: %w"), hErr))
				return
			}
			if !strings.EqualFold(actualHash, expectedHash) {
				a.emitUpdateError(tag, fmt.Errorf(tr("SHA-256 checksum does not match release.json (expected %s, got %s)", "SHA-256-Prüfsumme stimmt nicht mit release.json überein (erwartet %s, erhalten %s)"), expectedHash[:12], actualHash[:12]))
				return
			}
			verifiedSHA = true
			a.emitLog(fmt.Sprintf(tr("[updater] SHA-256 verified against release.json (%s...).", "[updater] SHA-256 gegen release.json verifiziert (%s...)."), actualHash[:12]), "ok")
		}
	}

	// 2. Extract zip safely
	a.emitEvent("update:progress", UpdateProgress{
		Active:  true,
		Stage:   tr("Unpacking the release archive...", "Entpacke Release-Archiv..."),
		Percent: 85,
		Tag:     tag,
	})
	extractDir := filepath.Join(tmpDir, "extracted")
	if err := unzipSafe(zipPath, extractDir); err != nil {
		a.emitUpdateError(tag, err)
		return
	}

	// Find release root (either directly bin/ or single subfolder basalt-vX.Y.Z-windows-x64/bin/)
	srcRoot := extractDir
	if !dirExists(filepath.Join(srcRoot, "bin")) {
		entries, _ := os.ReadDir(extractDir)
		var subdirs []string
		for _, e := range entries {
			if e.IsDir() {
				subdirs = append(subdirs, filepath.Join(extractDir, e.Name()))
			}
		}
		if len(subdirs) == 1 && dirExists(filepath.Join(subdirs[0], "bin")) {
			srcRoot = subdirs[0]
		}
	}
	if !fileExists(filepath.Join(srcRoot, "bin", "basalt.exe")) {
		a.emitUpdateError(tag, errors.New(tr("Invalid Basalt archive: bin\\basalt.exe is missing.", "Ungültiges Basalt-Archiv: bin\\basalt.exe fehlt.")))
		return
	}

	// 3. Apply In-Place Update with bin backup & rollback
	a.emitEvent("update:progress", UpdateProgress{
		Active:  true,
		Stage:   tr("Updating the Basalt files (models, configs and manager are kept)...", "Aktualisiere Basalt-Dateien (schütze Modelle, Configs & Manager)..."),
		Percent: 92,
		Tag:     tag,
	})

	binBackup := filepath.Join(basaltDir, "bin.__backup__")
	_ = os.RemoveAll(binBackup)
	if dirExists(filepath.Join(basaltDir, "bin")) {
		if err := copyDirMerge(filepath.Join(basaltDir, "bin"), binBackup, nil); err != nil {
			a.emitUpdateError(tag, fmt.Errorf(tr("Backup of bin\\ failed: %w", "Backup von bin\\ fehlgeschlagen: %w"), err))
			return
		}
	}

	rollbackBin := func() {
		if dirExists(binBackup) {
			_ = os.RemoveAll(filepath.Join(basaltDir, "bin"))
			_ = os.Rename(binBackup, filepath.Join(basaltDir, "bin"))
			a.emitLog(tr("[updater] bin\\ was rolled back.", "[updater] Rollback von bin\\ ausgeführt."), "warn")
		}
	}

	if err := applyBasaltReleaseTree(srcRoot, basaltDir); err != nil {
		rollbackBin()
		a.emitUpdateError(tag, err)
		return
	}

	_ = os.RemoveAll(binBackup)

	newDeps := readDependencySnapshot(basaltDir)
	hasUVLock := fileExists(filepath.Join(basaltDir, "uv.lock"))
	hasVenvPy := fileExists(filepath.Join(basaltDir, ".venv", "Scripts", "python.exe"))
	reqChanged := (newDeps != oldDeps) || (hasUVLock && !hasVenvPy)

	newVer := a.RefreshVersion()
	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[updater] Update to %s finished (installed: %s).", "[updater] Update auf %s erfolgreich abgeschlossen (installiert: %s)!"), tag, newVer), "ok")

	a.emitEvent("update:progress", UpdateProgress{
		Active:         false,
		Stage:          fmt.Sprintf(tr("Updated to %s.", "Erfolgreich auf %s aktualisiert!"), tag),
		Percent:        100,
		Done:           true,
		Tag:            tag,
		ReqChanged:     reqChanged,
		HasUVLock:      hasUVLock,
		VerifiedSHA256: verifiedSHA,
	})

	// Refresh local models, catalog & release info
	a.emitEvent("version:updated", newVer)
	a.emitEvent("probe:available", a.hasProbeBinary())
	models := a.ScanLocalModels()
	a.emitEvent("models:updated", models)
	a.emitEvent("catalog:updated", a.LoadCatalog())
	a.emitEvent("release:updated", a.CheckForUpdates())
}

func (a *App) emitUpdateError(tag string, err error) {
	a.emitLog(fmt.Sprintf(tr("[updater] ERROR: %v", "[updater] FEHLER: %v"), err), "err")
	a.emitEvent("update:progress", UpdateProgress{
		Active: false,
		Stage:  tr("Update failed", "Update fehlgeschlagen"),
		Tag:    tag,
		Error:  err.Error(),
	})
}

func unzipSafe(srcZip, destDir string) error {
	r, err := zip.OpenReader(srcZip)
	if err != nil {
		return err
	}
	defer r.Close()

	cleanDest := filepath.Clean(destDir) + string(os.PathSeparator)
	for _, f := range r.File {
		targetPath := filepath.Join(destDir, f.Name)
		if !strings.HasPrefix(filepath.Clean(targetPath)+string(os.PathSeparator), cleanDest) && filepath.Clean(targetPath) != filepath.Clean(destDir) {
			return fmt.Errorf(tr("invalid archive path: %s", "ungültiger Archiv-Pfad: %s"), f.Name)
		}
		if f.FileInfo().IsDir() {
			if err := os.MkdirAll(targetPath, 0755); err != nil {
				return err
			}
			continue
		}
		if err := os.MkdirAll(filepath.Dir(targetPath), 0755); err != nil {
			return err
		}
		rc, err := f.Open()
		if err != nil {
			return err
		}
		out, err := os.OpenFile(targetPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, f.Mode())
		if err != nil {
			_ = rc.Close()
			return err
		}
		_, copyErr := io.Copy(out, rc)
		closeErr := out.Close()
		_ = rc.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}

func copyFile(src, dst string) error {
	if err := os.MkdirAll(filepath.Dir(dst), 0755); err != nil {
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()

	info, err := in.Stat()
	if err != nil {
		return err
	}
	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, info.Mode())
	if err != nil {
		return err
	}
	_, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	return closeErr
}

func copyDirMerge(src, dst string, protectedRootNames map[string]bool) error {
	return filepath.WalkDir(src, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, path)
		if err != nil {
			return err
		}
		target := filepath.Join(dst, rel)
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		if filepath.Dir(rel) == "." && protectedRootNames != nil {
			if protectedRootNames[strings.ToLower(d.Name())] {
				return nil
			}
		}
		return copyFile(path, target)
	})
}

func dirExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && st.IsDir()
}

func fileExists(p string) bool {
	st, err := os.Stat(p)
	return err == nil && !st.IsDir()
}
