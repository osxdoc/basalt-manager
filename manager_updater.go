package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

var managerGitHubLatestAPI = ManagerGitHubLatestAPI

func cleanupPreviousManagerExe() {
	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		return
	}
	_ = os.Remove(exePath + ".old")
	_ = os.Remove(exePath + ".new")
}

func selectManagerReleaseAssets(assets []ReleaseAsset) (*ReleaseAsset, *ReleaseAsset) {
	var exeAsset, sumAsset *ReleaseAsset
	for i := range assets {
		low := strings.ToLower(assets[i].Name)
		if exeAsset == nil && strings.HasSuffix(low, ".exe") && strings.Contains(low, "basalt-manager") {
			c := assets[i]
			exeAsset = &c
		}
		if sumAsset == nil && (low == "sha256sums.txt" || strings.HasSuffix(low, "sha256sums.txt")) {
			c := assets[i]
			sumAsset = &c
		}
	}
	return exeAsset, sumAsset
}

func parseSHA256Sums(content, targetName string) (string, error) {
	want := strings.ToLower(strings.TrimSpace(targetName))
	for _, rawLine := range strings.Split(content, "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		fields := strings.Fields(line)
		if len(fields) < 2 {
			continue
		}
		hash := strings.ToLower(strings.TrimSpace(fields[0]))
		name := strings.TrimPrefix(strings.TrimSpace(fields[len(fields)-1]), "*")
		name = strings.ToLower(filepath.Base(name))
		if len(hash) == 64 && isHexString(hash) && (want == "" || name == want) {
			return hash, nil
		}
	}
	return "", fmt.Errorf(tr("%s not found in SHA256SUMS.txt", "%s nicht in SHA256SUMS.txt gefunden"), targetName)
}

func isHexString(s string) bool {
	for _, r := range s {
		if !((r >= '0' && r <= '9') || (r >= 'a' && r <= 'f') || (r >= 'A' && r <= 'F')) {
			return false
		}
	}
	return len(s) > 0
}

func fetchExpectedSHA256FromSums(sumsURL, assetName string) (string, error) {
	client := &http.Client{Timeout: 15 * time.Second}
	req, err := http.NewRequest("GET", sumsURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("SHA256SUMS.txt HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 256*1024))
	if err != nil {
		return "", err
	}
	return parseSHA256Sums(string(raw), assetName)
}

func verifyPEExecutable(path string) error {
	st, err := os.Stat(path)
	if err != nil {
		return err
	}
	if st.Size() < 1024*1024 {
		return errors.New(tr("Downloaded file is too small to be Basalt Manager.", "Heruntergeladene Datei ist zu klein für den Basalt Manager."))
	}
	f, err := os.Open(path)
	if err != nil {
		return err
	}
	defer f.Close()
	var hdr [2]byte
	if _, err := io.ReadFull(f, hdr[:]); err != nil {
		return err
	}
	if hdr[0] != 'M' || hdr[1] != 'Z' {
		return errors.New(tr("Downloaded file is not a valid Windows executable.", "Heruntergeladene Datei ist keine gültige Windows-Anwendung."))
	}
	return nil
}

func swapExecutableFiles(exePath, newPath string) error {
	oldPath := exePath + ".old"
	_ = os.Remove(oldPath)
	if err := os.Rename(exePath, oldPath); err != nil {
		return err
	}
	if err := os.Rename(newPath, exePath); err != nil {
		_ = os.Rename(oldPath, exePath)
		return err
	}
	return nil
}

func (a *App) CheckForManagerUpdates() ManagerReleaseInfo {
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", managerGitHubLatestAPI, nil)
	if err != nil {
		return ManagerReleaseInfo{InstalledVersion: AppVersion, Error: err.Error()}
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	req.Header.Set("Accept", "application/vnd.github+json")

	resp, err := client.Do(req)
	if err != nil {
		return ManagerReleaseInfo{InstalledVersion: AppVersion, Error: err.Error()}
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return ManagerReleaseInfo{
			InstalledVersion: AppVersion,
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
		return ManagerReleaseInfo{InstalledVersion: AppVersion, Error: err.Error()}
	}

	exeAsset, sumAsset := selectManagerReleaseAssets(gh.Assets)
	info := ManagerReleaseInfo{
		TagName:          gh.TagName,
		Name:             gh.Name,
		Body:             gh.Body,
		PublishedAt:      gh.PublishedAt,
		HTMLURL:          gh.HTMLURL,
		ExeAsset:         exeAsset,
		ChecksumsAsset:   sumAsset,
		InstalledVersion: AppVersion,
		IsNewer:          isSemverNewer(gh.TagName, AppVersion),
	}

	a.mu.Lock()
	a.latestManagerRelease = &info
	a.mu.Unlock()
	return info
}

func (a *App) StartManagerUpdate() error {
	a.mgrUpdMu.Lock()
	if a.mgrUpdActive {
		a.mgrUpdMu.Unlock()
		return errors.New(tr("A manager update is already running.", "Es läuft bereits ein Manager-Update."))
	}
	a.mu.RLock()
	rel := a.latestManagerRelease
	a.mu.RUnlock()

	if rel == nil || rel.ExeAsset == nil {
		a.mgrUpdMu.Unlock()
		return errors.New(tr("No manager release loaded. Please check for updates first.", "Kein Manager-Release geladen. Bitte zuerst nach Updates suchen."))
	}

	exePath, err := os.Executable()
	if err != nil || exePath == "" {
		a.mgrUpdMu.Unlock()
		return errors.New(tr("Could not locate the running executable.", "Konnte die laufende Programmdatei nicht finden."))
	}
	a.mgrUpdActive = true
	a.mgrUpdMu.Unlock()

	a.procMu.Lock()
	srvRunning := a.serverCmd != nil
	a.procMu.Unlock()
	if srvRunning {
		_ = a.StopServer()
		time.Sleep(500 * time.Millisecond)
	}

	asset := *rel.ExeAsset
	var sums *ReleaseAsset
	if rel.ChecksumsAsset != nil {
		c := *rel.ChecksumsAsset
		sums = &c
	}
	tag := rel.TagName
	go a.runManagerUpdateWorker(exePath, asset, sums, tag)
	return nil
}

func (a *App) runManagerUpdateWorker(exePath string, asset ReleaseAsset, sums *ReleaseAsset, tag string) {
	defer func() {
		a.mgrUpdMu.Lock()
		a.mgrUpdActive = false
		a.mgrUpdMu.Unlock()
	}()

	a.emitLog(fmt.Sprintf(tr("[manager-updater] Starting Basalt Manager update to %s...", "[manager-updater] Starte Basalt-Manager-Update auf %s..."), tag), "accent")
	a.emitEvent("manager:update:progress", ManagerUpdateProgress{
		Active:     true,
		Stage:      fmt.Sprintf(tr("Downloading %s...", "Lade %s herunter..."), asset.Name),
		Percent:    2,
		TotalBytes: asset.Size,
		Tag:        tag,
	})

	newPath := exePath + ".new"
	_ = os.Remove(newPath)

	req, err := http.NewRequest("GET", asset.BrowserDownloadURL, nil)
	if err != nil {
		a.emitManagerUpdateError(tag, err)
		return
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		a.emitManagerUpdateError(tag, err)
		return
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		a.emitManagerUpdateError(tag, fmt.Errorf(tr("Download error: HTTP %d", "Download-Fehler: HTTP %d"), resp.StatusCode))
		return
	}

	out, err := os.OpenFile(newPath, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0755)
	if err != nil {
		a.emitManagerUpdateError(tag, err)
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
			if _, wErr := out.Write(buf[:n]); wErr != nil {
				_ = out.Close()
				_ = os.Remove(newPath)
				a.emitManagerUpdateError(tag, wErr)
				return
			}
			downloaded += int64(n)
			if total > 0 && time.Since(lastEmit) >= 150*time.Millisecond {
				lastEmit = time.Now()
				pct := math.Min(85.0, (float64(downloaded)/float64(total))*85.0)
				a.emitEvent("manager:update:progress", ManagerUpdateProgress{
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
			_ = out.Close()
			_ = os.Remove(newPath)
			a.emitManagerUpdateError(tag, rErr)
			return
		}
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(newPath)
		a.emitManagerUpdateError(tag, err)
		return
	}

	if err := verifyPEExecutable(newPath); err != nil {
		_ = os.Remove(newPath)
		a.emitManagerUpdateError(tag, err)
		return
	}

	verifiedSHA := false
	if sums != nil && sums.BrowserDownloadURL != "" {
		a.emitEvent("manager:update:progress", ManagerUpdateProgress{
			Active:  true,
			Stage:   tr("Checking SHA-256 against SHA256SUMS.txt...", "Prüfe SHA-256 gegen SHA256SUMS.txt..."),
			Percent: 90,
			Tag:     tag,
		})
		expectedHash, sErr := fetchExpectedSHA256FromSums(sums.BrowserDownloadURL, asset.Name)
		if sErr != nil {
			a.emitLog(fmt.Sprintf(tr("[manager-updater] Note: SHA256SUMS.txt could not be checked (%v). Continuing.", "[manager-updater] Hinweis: SHA256SUMS.txt konnte nicht geprüft werden (%v) — fahre fort."), sErr), "warn")
		} else {
			actualHash, hErr := computeFileSHA256(newPath)
			if hErr != nil {
				_ = os.Remove(newPath)
				a.emitManagerUpdateError(tag, fmt.Errorf(tr("SHA-256 calculation failed: %w", "SHA-256 Berechnung fehlgeschlagen: %w"), hErr))
				return
			}
			if !strings.EqualFold(actualHash, expectedHash) {
				_ = os.Remove(newPath)
				a.emitManagerUpdateError(tag, fmt.Errorf(tr("SHA-256 checksum does not match SHA256SUMS.txt (expected %s, got %s)", "SHA-256-Prüfsumme stimmt nicht mit SHA256SUMS.txt überein (erwartet %s, erhalten %s)"), expectedHash[:12], actualHash[:12]))
				return
			}
			verifiedSHA = true
			a.emitLog(fmt.Sprintf(tr("[manager-updater] SHA-256 verified (%s...).", "[manager-updater] SHA-256 verifiziert (%s...)."), actualHash[:12]), "ok")
		}
	}

	a.emitEvent("manager:update:progress", ManagerUpdateProgress{
		Active:         true,
		Stage:          tr("Replacing Basalt Manager and restarting...", "Ersetze Basalt Manager und starte neu..."),
		Percent:        96,
		Tag:            tag,
		VerifiedSHA256: verifiedSHA,
	})

	if err := swapExecutableFiles(exePath, newPath); err != nil {
		_ = os.Remove(newPath)
		a.emitManagerUpdateError(tag, fmt.Errorf(tr("Could not replace Basalt-Manager.exe: %w", "Konnte Basalt-Manager.exe nicht ersetzen: %w"), err))
		return
	}

	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[manager-updater] Updated to %s, restarting now.", "[manager-updater] Auf %s aktualisiert, starte jetzt neu."), tag), "ok")
	a.emitEvent("manager:update:progress", ManagerUpdateProgress{
		Active:         false,
		Stage:          fmt.Sprintf(tr("Updated to %s. Restarting...", "Auf %s aktualisiert. Neustart..."), tag),
		Percent:        100,
		Done:           true,
		Restarting:     true,
		Tag:            tag,
		VerifiedSHA256: verifiedSHA,
	})

	relaunch := exec.Command(exePath)
	relaunch.Dir = filepath.Dir(exePath)
	if err := relaunch.Start(); err != nil {
		a.emitLog(fmt.Sprintf(tr("[manager-updater] Could not restart automatically: %v", "[manager-updater] Automatischer Neustart fehlgeschlagen: %v"), err), "warn")
		return
	}

	time.Sleep(350 * time.Millisecond)
	if a.ctx != nil {
		wailsRuntime.Quit(a.ctx)
	}
}

func (a *App) emitManagerUpdateError(tag string, err error) {
	a.emitLog(fmt.Sprintf(tr("[manager-updater] ERROR: %v", "[manager-updater] FEHLER: %v"), err), "err")
	a.emitEvent("manager:update:progress", ManagerUpdateProgress{
		Active: false,
		Stage:  tr("Update failed", "Update fehlgeschlagen"),
		Tag:    tag,
		Error:  err.Error(),
	})
}
