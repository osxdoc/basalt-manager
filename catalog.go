package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const hfFilesCacheTTL = 10 * time.Minute

type hfFilesCacheEntry struct {
	files []HFFile
	at    time.Time
}

var (
	hfRepoRe         = regexp.MustCompile(`huggingface\.co/([^/]+/[^/?#]+)`)
	hfPlainRepoRe    = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*/[A-Za-z0-9][A-Za-z0-9._-]*$`)
	catalogRemoteURL = GitHubModelsRawURL
	hfAPIBase        = "https://huggingface.co"
)

func normalizeHFRepoInput(input string) string {
	s := strings.TrimSpace(input)
	if s == "" {
		return ""
	}
	if m := hfRepoRe.FindStringSubmatch(s); len(m) > 1 {
		id := strings.TrimSuffix(m[1], ".git")
		if hfPlainRepoRe.MatchString(id) {
			return id
		}
		return ""
	}
	s = strings.Trim(s, "/")
	s = strings.TrimSuffix(s, ".git")
	if hfPlainRepoRe.MatchString(s) {
		return s
	}
	return ""
}

func repoIDFromURL(packURL string) string {
	m := hfRepoRe.FindStringSubmatch(packURL)
	if len(m) > 1 {
		return m[1]
	}
	return ""
}

func formatBytes(b int64) string {
	if b <= 0 {
		return "-"
	}
	const gb = 1e9
	const mb = 1e6
	if float64(b) >= gb {
		return fmt.Sprintf("%.2f GB", float64(b)/gb)
	}
	return fmt.Sprintf("%.1f MB", float64(b)/mb)
}

func formatSizeRange(minBytes, maxBytes int64) string {
	if minBytes <= 0 && maxBytes <= 0 {
		return ""
	}
	if maxBytes <= 0 || minBytes == maxBytes {
		return formatBytes(minBytes)
	}
	if minBytes <= 0 {
		return formatBytes(maxBytes)
	}
	const gb = 1e9
	if float64(minBytes) >= gb && float64(maxBytes) >= gb {
		minGB, maxGB := float64(minBytes)/gb, float64(maxBytes)/gb
		lo, hi := fmt.Sprintf("%.1f", minGB), fmt.Sprintf("%.1f", maxGB)
		if lo == hi {
			return fmt.Sprintf("%.2f – %.2f GB", minGB, maxGB)
		}
		return fmt.Sprintf("%s – %s GB", lo, hi)
	}
	return formatBytes(minBytes) + " – " + formatBytes(maxBytes)
}

// countBasaltVersions counts logical model versions across .basalt paths,
// collapsing multi-part packs (base-01.basalt, base-02.basalt, ...) with >= 2
// parts into a single version.
func countBasaltVersions(paths []string) int {
	if len(paths) == 0 {
		return 0
	}
	partCounts := make(map[string]int)
	standalone := 0
	for _, p := range paths {
		if !strings.HasSuffix(strings.ToLower(p), ".basalt") {
			continue
		}
		if base, _, ok := parseMultiPartBasalt(filepath.Base(p)); ok {
			partCounts[base]++
		} else {
			standalone++
		}
	}
	versions := standalone
	for _, cnt := range partCounts {
		if cnt >= 2 {
			versions++
		} else {
			versions += cnt
		}
	}
	return versions
}

// annotateAndSummarizeHFFiles tags multi-part files (>= 2 parts sharing a base)
// with part number, part count and group total size, and computes the version
// count and min/max version download size across the repo.
func annotateAndSummarizeHFFiles(files []HFFile) (minBytes, maxBytes int64, versionCount int, sizeLabel string) {
	if len(files) == 0 {
		return 0, 0, 0, ""
	}
	groups := make(map[string][]int)
	partNums := make([]int, len(files))
	for i := range files {
		files[i].PartNum = 0
		files[i].PartsCount = 0
		files[i].GroupSizeBytes = 0
		files[i].GroupSizeLabel = ""
		if base, pNum, ok := parseMultiPartBasalt(files[i].FileName); ok {
			groups[base] = append(groups[base], i)
			partNums[i] = pNum
		}
	}

	inGroup := make([]bool, len(files))
	var versionSizes []int64
	for _, idxs := range groups {
		if len(idxs) < 2 {
			continue
		}
		var total int64
		for _, idx := range idxs {
			inGroup[idx] = true
			if files[idx].SizeBytes > 0 {
				total += files[idx].SizeBytes
			}
		}
		totalLabel := formatBytes(total)
		for _, idx := range idxs {
			files[idx].PartNum = partNums[idx]
			files[idx].PartsCount = len(idxs)
			files[idx].GroupSizeBytes = total
			files[idx].GroupSizeLabel = totalLabel
		}
		versionCount++
		if total > 0 {
			versionSizes = append(versionSizes, total)
		}
	}
	for i := range files {
		if inGroup[i] {
			continue
		}
		versionCount++
		if files[i].SizeBytes > 0 {
			versionSizes = append(versionSizes, files[i].SizeBytes)
		}
	}
	for _, sz := range versionSizes {
		if minBytes == 0 || sz < minBytes {
			minBytes = sz
		}
		if sz > maxBytes {
			maxBytes = sz
		}
	}
	sizeLabel = formatSizeRange(minBytes, maxBytes)
	return minBytes, maxBytes, versionCount, sizeLabel
}

// nominalRAMGB maps OS-reported usable GiB (e.g. 61.4 GiB on a 64 GB Windows system
// due to hardware/iGPU reservation) to its nominal installed RAM class.
func nominalRAMGB(usableGiB float64) float64 {
	if usableGiB <= 0 {
		return 64.0
	}
	tiers := []float64{16, 24, 32, 48, 64, 96, 128, 192, 256, 384, 512}
	for _, tier := range tiers {
		if usableGiB >= tier*0.90 && usableGiB <= tier*1.05 {
			return tier
		}
	}
	return math.Round(usableGiB)
}

func recommendedDefaultFile(entryID string, hint CatalogHint, hw HardwareInfo) string {
	ramGB := nominalRAMGB(hw.RAMTotalGB)
	vramGB := 16.0
	if hw.GPU.TotalMiB > 0 {
		vramGB = math.Max(8.0, math.Round(float64(hw.GPU.TotalMiB)/1024.0))
	}
	switch entryID {
	case "Qwen3.8-Flash-Next":
		if ramGB >= 96 {
			return "Qwen3.8-FN-NVFP4-DQ6_K.basalt"
		}
		return "Qwen3.8-FN-UD-IQ3_XXS.basalt"
	case "Qwen4-35B-A3B-STQ":
		if vramGB >= 16 {
			return "Qwen4-35B-A3B-STQ-3.000bpw-16GB.basalt"
		}
		if vramGB >= 12 {
			return "Qwen4-35B-A3B-STQ-2.750bpw-12GB.basalt"
		}
		return "Qwen4-35B-A3B-STQ-2.500bpw-8GB.basalt"
	case "Muse-Glimmer-1.5-30B-STQ":
		if vramGB >= 20 {
			return "Muse-Glimmer-1.5-30B-STQ-3.50bpw-Attn4.00.basalt"
		}
		if vramGB >= 16 {
			return "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt"
		}
		return "Muse-Glimmer-1.5-30B-STQ-2.00bpw-Attn2.50.basalt"
	case "Hy4.1-flash-STQ":
		if ramGB >= 128 || vramGB >= 96 {
			return "Hy4.1-Flash-STQ-4.000bpw-exp.basalt"
		}
		if ramGB >= 96 {
			return "Hy4.1-Flash-STQ-3.500bpw-exp.basalt"
		}
		return "Hy4.1-Flash-STQ-3.000bpw-exp.basalt"
	}
	return hint.DefaultFile
}

func (a *App) hardwareFitFor(entry CatalogEntryRaw, hw HardwareInfo) (string, string) {
	hint, hasHint := catalogHints[entry.ID]
	vramGB := 16.0
	if hw.GPU.TotalMiB > 0 {
		vramGB = math.Max(8.0, math.Round(float64(hw.GPU.TotalMiB)/1024.0))
	}
	ramGB := nominalRAMGB(hw.RAMTotalGB)

	minVRAM := 16.0
	recRAM := 32.0
	if hasHint {
		minVRAM = hint.MinVRAMGB
		recRAM = hint.RecRAMGB
	}

	if entry.Successor != "" || entry.ID == "Qwen3.6-35B-A3B" {
		succ := entry.Successor
		if succ == "" {
			succ = "Qwen4-35B-A3B"
		}
		return fmt.Sprintf(tr("Deprecated in v0.12.0 (use %s)", "Veraltet in v0.12.0 (nutze %s)"), succ), "no"
	}
	if !entry.ExpertsInRAM && minVRAM > vramGB {
		return fmt.Sprintf(tr("Too large (needs >= %.0f GB VRAM)", "Zu groß (braucht >= %.0f GB VRAM)"), minVRAM), "no"
	}
	if entry.ID == "Qwen3.8-Flash-Next" {
		if ramGB >= 96 {
			return tr("Ideal (NVFP4-DQ6_K without spill)", "Ideal (NVFP4-DQ6_K ohne Spill)"), "ideal"
		}
		if ramGB >= 64 {
			return tr("Good fit (UD-IQ3_XXS / IQ4_XS)", "Gut geeignet (UD-IQ3_XXS / IQ4_XS)"), "ideal"
		}
		return tr("Too tight (needs >= 64 GB RAM)", "Zu knapp (braucht >= 64 GB RAM)"), "no"
	}
	if strings.HasPrefix(entry.ID, "DeepSeek-V4.1-Flash") {
		if ramGB >= 128 {
			return tr("Ideal (0% spill with UD-IQ1_M / STQ-1.75bpw)", "Ideal (0% Spill bei UD-IQ1_M / STQ-1.75bpw)"), "ideal"
		}
		if ramGB >= 64 {
			return tr("Runs with NVMe spill (128 GB RAM recommended)", "Lauffähig mit NVMe-Spill (empf. 128 GB RAM)"), "hard"
		}
		return tr("Too large (needs >= 64 GB RAM + NVMe)", "Zu groß (braucht >= 64 GB RAM + NVMe)"), "no"
	}
	if recRAM > ramGB*2 {
		return fmt.Sprintf(tr("Too large (%.0f GB RAM recommended, extreme spill)", "Zu groß (empf. %.0f GB RAM, extremer Spill)"), recRAM), "no"
	}
	if recRAM > ramGB {
		return fmt.Sprintf(tr("Borderline (%.0f GB RAM recommended, SSD spill)", "Grenzwertig (empf. %.0f GB RAM, SSD-Spill)"), recRAM), "hard"
	}
	return tr("Ideal for your hardware", "Ideal für deine Hardware"), "ideal"
}

func isCatalogEntryInstalled(entryID, defaultFile string, localNames []string) bool {
	for _, ln := range localNames {
		if defaultFile != "" && strings.ToLower(defaultFile) == ln {
			return true
		}
	}

	normName := func(s string) string {
		return strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(strings.ToLower(s))
	}

	// Variant-aware matching for Qwen4-35B-A3B and DeepSeek-V4.1-Flash packs
	switch entryID {
	case "Qwen4-35B-A3B-STQ":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "qwen435b") && strings.Contains(normLn, "stq") {
				return true
			}
		}
		return false
	case "Qwen4-35B-A3B-Unbound":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "qwen435b") && strings.Contains(normLn, "unbound") {
				return true
			}
		}
		return false
	case "Qwen4-35B-A3B-Abliterated":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "qwen435b") && (strings.Contains(normLn, "abliterated") || strings.Contains(normLn, "sc117")) {
				return true
			}
		}
		return false
	case "Qwen4-35B-A3B":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "qwen435b") &&
				!strings.Contains(normLn, "stq") &&
				!strings.Contains(normLn, "unbound") &&
				!strings.Contains(normLn, "abliterated") &&
				!strings.Contains(normLn, "uncensored") &&
				!strings.Contains(normLn, "heretic") {
				return true
			}
		}
		return false
	case "Muse-Glimmer-1.5-30B-STQ", "Muse-Glimmer-1.5-30B":
		// Only the packs of the two listed repositories; there are many finetunes.
		wantSTQ := entryID == "Muse-Glimmer-1.5-30B-STQ"
		for _, ln := range localNames {
			normLn := normName(ln)
			if wantSTQ && strings.HasPrefix(normLn, "museglimmer1530bstq") && strings.Contains(normLn, "bpwattn") {
				return true
			}
			if !wantSTQ && strings.HasPrefix(normLn, "museglimmer1530bnvfp4") {
				return true
			}
		}
		return false
	case "DeepSeek-V4.1-Flash-1214":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "deepseek") && strings.Contains(normLn, "1214") {
				return true
			}
		}
		return false
	case "DeepSeek-V4.1-Flash-1017-STQ":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "deepseek") && strings.Contains(normLn, "stq") && !strings.Contains(normLn, "1214") {
				return true
			}
		}
		return false
	case "Hy4.1-flash":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "hy41flash") && !strings.Contains(normLn, "stq") {
				return true
			}
		}
		return false
	case "Hy4.1-flash-STQ":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "hy41flash") && strings.Contains(normLn, "stq") {
				return true
			}
		}
		return false
	case "Hy4-flash":
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "hy4flash") && !strings.Contains(normLn, "hy41") && !strings.Contains(normLn, "stq") {
				return true
			}
		}
		return false
	case "DeepSeek-V4.1-Flash":
		if strings.Contains(strings.ToLower(defaultFile), "1214") {
			for _, ln := range localNames {
				normLn := normName(ln)
				if strings.Contains(normLn, "deepseek") && strings.Contains(normLn, "1214") && !strings.Contains(normLn, "stq") {
					return true
				}
			}
			return false
		}
		for _, ln := range localNames {
			normLn := normName(ln)
			if strings.Contains(normLn, "deepseek") && !strings.Contains(normLn, "1214") && !strings.Contains(normLn, "stq") {
				return true
			}
		}
		return false
	}

	token := normName(entryID)
	tokenPrefix := token
	if len(tokenPrefix) > 8 {
		tokenPrefix = tokenPrefix[:8]
	}
	for _, ln := range localNames {
		normLn := normName(ln)
		if (tokenPrefix != "" && strings.Contains(normLn, tokenPrefix)) ||
			(entryID == "Qwen3.8-Flash-Next" && strings.Contains(normLn, "qwen38fn")) {
			return true
		}
	}
	return false
}

func parseCatalogJSON(rawBytes []byte) ([]CatalogEntryRaw, error) {
	var parsed struct {
		Models []CatalogEntryRaw `json:"models"`
	}
	if err := json.Unmarshal(rawBytes, &parsed); err != nil {
		return nil, err
	}
	if len(parsed.Models) == 0 {
		return nil, errors.New(tr("Model list is empty.", "Modellliste ist leer."))
	}
	return parsed.Models, nil
}

func (a *App) buildCatalogFromEntries(entries []CatalogEntryRaw, hw HardwareInfo, localModels []LocalModel) []CatalogItem {
	officialDeepSeekIs1214 := false
	for _, entry := range entries {
		if entry.ID == "DeepSeek-V4.1-Flash" && strings.Contains(strings.ToLower(entry.Pack), "1214") {
			officialDeepSeekIs1214 = true
			break
		}
	}
	seenIDs := make(map[string]bool, len(entries))
	mergedEntries := make([]CatalogEntryRaw, 0, len(entries)+len(communityCatalogEntries))
	for _, entry := range entries {
		// Insert newer DeepSeek-V4.1-Flash-1214 BEFORE older 1017 entry (skip when official already points to 1214 in v0.12.0+)
		if entry.ID == "DeepSeek-V4.1-Flash" && !officialDeepSeekIs1214 {
			for _, comm := range communityCatalogEntries {
				if comm.ID == "DeepSeek-V4.1-Flash-1214" && !seenIDs[comm.ID] {
					seenIDs[comm.ID] = true
					mergedEntries = append(mergedEntries, comm)
				}
			}
		}
		seenIDs[entry.ID] = true
		mergedEntries = append(mergedEntries, entry)
		// Insert curated Qwen4-35B-A3B community packs directly after official Qwen4-35B-A3B
		if entry.ID == "Qwen4-35B-A3B" {
			for _, comm := range communityCatalogEntries {
				if strings.HasPrefix(comm.ID, "Qwen4-35B-A3B-") && !seenIDs[comm.ID] {
					seenIDs[comm.ID] = true
					mergedEntries = append(mergedEntries, comm)
				}
			}
		}
		// Insert curated Hy4.1-flash STQ pack directly after official Hy4.1-flash
		if entry.ID == "Hy4.1-flash" {
			for _, comm := range communityCatalogEntries {
				if comm.ID == "Hy4.1-flash-STQ" && !seenIDs[comm.ID] {
					seenIDs[comm.ID] = true
					mergedEntries = append(mergedEntries, comm)
				}
			}
		}
		// Insert remaining DeepSeek community packs right after DeepSeek-V4.1-Flash
		if entry.ID == "DeepSeek-V4.1-Flash" {
			for _, comm := range communityCatalogEntries {
				if officialDeepSeekIs1214 && comm.ID == "DeepSeek-V4.1-Flash-1214" {
					continue
				}
				if strings.HasPrefix(comm.ID, "DeepSeek-V4.1-Flash-") && !seenIDs[comm.ID] {
					seenIDs[comm.ID] = true
					mergedEntries = append(mergedEntries, comm)
				}
			}
		}
	}
	for _, comm := range communityCatalogEntries {
		if officialDeepSeekIs1214 && comm.ID == "DeepSeek-V4.1-Flash-1214" {
			continue
		}
		if !seenIDs[comm.ID] {
			seenIDs[comm.ID] = true
			mergedEntries = append(mergedEntries, comm)
		}
	}

	localNames := make([]string, len(localModels))
	for i, m := range localModels {
		localNames[i] = strings.ToLower(m.FileName)
	}

	items := make([]CatalogItem, 0, len(mergedEntries))
	for _, entry := range mergedEntries {
		hint, hasHint := catalogHints[entry.ID]
		if entry.ID == "DeepSeek-V4.1-Flash" && officialDeepSeekIs1214 {
			if h1214, ok := catalogHints["DeepSeek-V4.1-Flash-1214"]; ok {
				hint = h1214
				hasHint = true
			}
		}
		if entry.Pack == "" {
			entry.Pack = hint.Pack
		}
		sizeLabel := "-"
		sizeGB := 0.0
		if hasHint && hint.SizeGB > 0 {
			sizeGB = hint.SizeGB
			sizeLabel = fmt.Sprintf("%.1f GB", hint.SizeGB)
		}

		ctxLabel := "-"
		if entry.MaxContext >= 1048576 {
			ctxLabel = "1M"
		} else if entry.MaxContext > 0 {
			ctxLabel = fmt.Sprintf("%dK", entry.MaxContext/1024)
		}

		fitText, fitLevel := a.hardwareFitFor(entry, hw)
		defaultFile := recommendedDefaultFile(entry.ID, hint, hw)
		if gb, ok := packSizesGB[defaultFile]; ok {
			sizeGB = gb
			sizeLabel = fmt.Sprintf("%.1f GB", gb)
		}

		installed := isCatalogEntryInstalled(entry.ID, defaultFile, localNames)
		verCount := countBasaltVersions(entry.Packs)
		if verCount == 0 && defaultFile != "" {
			verCount = 1
		}

		items = append(items, CatalogItem{
			ID:           entry.ID,
			Name:         entry.Name,
			Type:         strings.ToUpper(entry.Type),
			MaxContext:   entry.MaxContext,
			CtxLabel:     ctxLabel,
			Input:        entry.Input,
			MaxGPUs:      entry.MaxGPUs,
			ExpertsInRAM: entry.ExpertsInRAM,
			Pack:         entry.Pack,
			Packs:        entry.Packs,
			RepoID:       repoIDFromURL(entry.Pack),
			Guide:        entry.Guide,
			SizeGB:       sizeGB,
			SizeLabel:    sizeLabel,
			DefaultFile:  defaultFile,
			VersionCount: verCount,
			Note:         hint.Note,
			FitText:      fitText,
			FitLevel:     fitLevel,
			Installed:    installed,
		})
	}
	fitRank := map[string]int{"ideal": 0, "tight": 1, "hard": 2, "no": 3}
	sort.SliceStable(items, func(i, j int) bool {
		ri, okI := fitRank[items[i].FitLevel]
		if !okI {
			ri = 4
		}
		rj, okJ := fitRank[items[j].FitLevel]
		if !okJ {
			rj = 4
		}
		if ri != rj {
			return ri < rj
		}
		if items[i].Installed != items[j].Installed {
			return items[i].Installed
		}
		return false
	})
	return items
}

func (a *App) LoadCatalog() []CatalogItem {
	a.mu.RLock()
	basaltDir := a.basaltDir
	hw := a.hwInfo
	localModels := make([]LocalModel, len(a.localModels))
	copy(localModels, a.localModels)
	a.mu.RUnlock()

	catFile := filepath.Join(basaltDir, "docs", "models", "models.json")
	rawBytes, err := os.ReadFile(catFile)
	if err != nil {
		return []CatalogItem{}
	}

	entries, err := parseCatalogJSON(rawBytes)
	if err != nil {
		return []CatalogItem{}
	}
	return a.buildCatalogFromEntries(entries, hw, localModels)
}

func fetchRemoteCatalogJSON(rawURL string) ([]byte, []CatalogEntryRaw, error) {
	client := &http.Client{Timeout: 12 * time.Second}
	req, err := http.NewRequest("GET", rawURL, nil)
	if err != nil {
		return nil, nil, err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)

	resp, err := client.Do(req)
	if err != nil {
		return nil, nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, nil, fmt.Errorf(tr("GitHub status %d", "GitHub Status %d"), resp.StatusCode)
	}
	rawBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil, nil, err
	}
	entries, err := parseCatalogJSON(rawBytes)
	if err != nil {
		return nil, nil, err
	}
	return rawBytes, entries, nil
}

// ReloadLocalModels rescans the models folder and refreshes the catalog's installed badges.
func (a *App) ReloadLocalModels() []LocalModel {
	models := a.ScanLocalModels()
	catalog := a.LoadCatalog()
	a.emitEvent("models:updated", models)
	a.emitEvent("catalog:updated", catalog)
	a.emitLog(fmt.Sprintf(tr("[manager] Reloaded local models (%d found).", "[manager] Lokale Modelle neu geladen (%d gefunden)."), len(models)), "info")
	return models
}

// RefreshCatalog fetches the latest docs/models/models.json from GitHub, persists it
// locally when basaltDir exists, rescans local models, and emits updated events.
func (a *App) RefreshCatalog() CatalogRefreshResult {
	localModels := a.ScanLocalModels()

	a.mu.RLock()
	basaltDir := a.basaltDir
	hw := a.hwInfo
	a.mu.RUnlock()

	rawBytes, entries, err := fetchRemoteCatalogJSON(catalogRemoteURL)
	if err != nil {
		catalog := a.LoadCatalog()
		a.emitEvent("models:updated", localModels)
		a.emitEvent("catalog:updated", catalog)
		a.emitLog(fmt.Sprintf(tr("[catalog] Could not refresh online (%v); reloaded local list.", "[catalog] Online-Aktualisierung fehlgeschlagen (%v); lokale Liste neu geladen."), err), "warn")
		return CatalogRefreshResult{
			Catalog:     catalog,
			LocalModels: localModels,
			Online:      false,
			Error:       err.Error(),
		}
	}

	if basaltDir != "" && dirExists(basaltDir) {
		catDir := filepath.Join(basaltDir, "docs", "models")
		if mkErr := os.MkdirAll(catDir, 0755); mkErr == nil {
			catFile := filepath.Join(catDir, "models.json")
			if wErr := os.WriteFile(catFile, rawBytes, 0644); wErr != nil {
				a.emitLog(fmt.Sprintf(tr("[catalog] Could not save models.json (%v).", "[catalog] Konnte models.json nicht speichern (%v)."), wErr), "warn")
			}
		}
	}

	catalog := a.buildCatalogFromEntries(entries, hw, localModels)
	a.emitEvent("models:updated", localModels)
	a.emitEvent("catalog:updated", catalog)
	a.emitLog(fmt.Sprintf(tr("[catalog] Model list updated from GitHub (%d models).", "[catalog] Modellliste von GitHub aktualisiert (%d Modelle)."), len(catalog)), "ok")
	return CatalogRefreshResult{
		Catalog:     catalog,
		LocalModels: localModels,
		Online:      true,
	}
}

func (a *App) getCachedHFFiles(repoID string) ([]HFFile, bool) {
	a.hfMu.RLock()
	defer a.hfMu.RUnlock()
	if a.hfFilesCache == nil {
		return nil, false
	}
	entry, ok := a.hfFilesCache[repoID]
	if !ok || time.Since(entry.at) >= hfFilesCacheTTL {
		return nil, false
	}
	out := make([]HFFile, len(entry.files))
	copy(out, entry.files)
	return out, true
}

func (a *App) setCachedHFFiles(repoID string, files []HFFile) {
	cp := make([]HFFile, len(files))
	copy(cp, files)
	a.hfMu.Lock()
	if a.hfFilesCache == nil {
		a.hfFilesCache = make(map[string]hfFilesCacheEntry)
	}
	a.hfFilesCache[repoID] = hfFilesCacheEntry{
		files: cp,
		at:    time.Now(),
	}
	a.hfMu.Unlock()
}

func (a *App) applyInstalledFlags(files []HFFile) []HFFile {
	a.mu.RLock()
	installedSet := make(map[string]bool, len(a.localModels))
	for _, m := range a.localModels {
		installedSet[strings.ToLower(m.FileName)] = true
	}
	modelsDir := a.modelsDir
	a.mu.RUnlock()

	out := make([]HFFile, len(files))
	copy(out, files)
	for i := range out {
		base := out[i].FileName
		if base == "" {
			base = filepath.Base(out[i].Path)
			out[i].FileName = base
		}
		out[i].Installed = installedSet[strings.ToLower(base)] || (modelsDir != "" && fileExists(filepath.Join(modelsDir, base)))
	}
	return out
}

func fetchHFFilesRemote(ctx context.Context, repoID string) ([]HFFile, error) {
	apiURL := fmt.Sprintf("%s/api/models/%s/tree/main?recursive=true", strings.TrimRight(hfAPIBase, "/"), repoID)
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequestWithContext(ctx, "GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusNotFound {
		return nil, fmt.Errorf(tr("Repository %s was not found on Hugging Face.", "Repository %s wurde auf Hugging Face nicht gefunden."), repoID)
	}
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(tr("Hugging Face API status %d", "Hugging Face API Status %d"), resp.StatusCode)
	}

	var entries []struct {
		Type string `json:"type"`
		Path string `json:"path"`
		Size int64  `json:"size"`
		LFS  *struct {
			Size int64 `json:"size"`
		} `json:"lfs"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&entries); err != nil {
		return nil, err
	}

	var files []HFFile
	for _, e := range entries {
		if e.Type == "file" && strings.HasSuffix(strings.ToLower(e.Path), ".basalt") {
			sz := e.Size
			if e.LFS != nil && e.LFS.Size > 0 {
				sz = e.LFS.Size
			}
			base := filepath.Base(e.Path)
			files = append(files, HFFile{
				Path:      e.Path,
				FileName:  base,
				SizeBytes: sz,
				SizeLabel: formatBytes(sz),
			})
		}
	}
	sort.Slice(files, func(i, j int) bool { return files[i].Path < files[j].Path })
	if files == nil {
		files = []HFFile{}
	}
	annotateAndSummarizeHFFiles(files)
	return files, nil
}

func (a *App) FetchHFFiles(repoInput string) ([]HFFile, error) {
	repoID := normalizeHFRepoInput(repoInput)
	if repoID == "" {
		return nil, errors.New(tr("Please enter a Hugging Face repository (owner/repo) or URL.", "Bitte ein Hugging-Face-Repository (Besitzer/Repo) oder eine URL angeben."))
	}
	if cached, ok := a.getCachedHFFiles(repoID); ok {
		return a.applyInstalledFlags(cached), nil
	}
	files, err := fetchHFFilesRemote(context.Background(), repoID)
	if err != nil {
		return nil, err
	}
	a.setCachedHFFiles(repoID, files)
	return a.applyInstalledFlags(files), nil
}

func (a *App) fetchHFRepoSizeUpdate(ctx context.Context, repoID string) (HFRepoSizeUpdate, error) {
	files, ok := a.getCachedHFFiles(repoID)
	if !ok {
		var err error
		files, err = fetchHFFilesRemote(ctx, repoID)
		if err != nil {
			return HFRepoSizeUpdate{}, err
		}
		a.setCachedHFFiles(repoID, files)
	}
	minBytes, maxBytes, verCount, sizeLabel := annotateAndSummarizeHFFiles(files)
	return HFRepoSizeUpdate{
		RepoID:       repoID,
		BasaltCount:  len(files),
		VersionCount: verCount,
		MinSizeBytes: minBytes,
		MaxSizeBytes: maxBytes,
		SizeLabel:    sizeLabel,
		Files:        a.applyInstalledFlags(files),
	}, nil
}

func (a *App) startHFRepoSizeEnrichment(repoIDs []string) {
	if len(repoIDs) == 0 || a.ctx == nil {
		return
	}
	a.hfMu.Lock()
	if a.hfEnrichCancel != nil {
		a.hfEnrichCancel()
	}
	ctx, cancel := context.WithTimeout(a.ctx, 45*time.Second)
	a.hfEnrichCancel = cancel
	a.hfMu.Unlock()

	go func() {
		defer cancel()
		jobs := make(chan string, len(repoIDs))
		for _, id := range repoIDs {
			jobs <- id
		}
		close(jobs)

		updates := make(chan HFRepoSizeUpdate, len(repoIDs))
		workers := 6
		if len(repoIDs) < workers {
			workers = len(repoIDs)
		}
		var wg sync.WaitGroup
		for i := 0; i < workers; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				for id := range jobs {
					if ctx.Err() != nil {
						return
					}
					upd, err := a.fetchHFRepoSizeUpdate(ctx, id)
					if err != nil || ctx.Err() != nil {
						continue
					}
					updates <- upd
				}
			}()
		}
		go func() {
			wg.Wait()
			close(updates)
		}()

		var batch []HFRepoSizeUpdate
		ticker := time.NewTicker(250 * time.Millisecond)
		defer ticker.Stop()
		flush := func() {
			if len(batch) == 0 {
				return
			}
			out := make([]HFRepoSizeUpdate, len(batch))
			copy(out, batch)
			batch = batch[:0]
			a.emitEvent("hf:repoSizes", out)
		}

		for {
			select {
			case upd, ok := <-updates:
				if !ok {
					flush()
					return
				}
				batch = append(batch, upd)
				if len(batch) >= 4 {
					flush()
				}
			case <-ticker.C:
				flush()
			case <-ctx.Done():
				flush()
				return
			}
		}
	}()
}

// SearchHFBasaltModels searches Hugging Face for repositories containing .basalt model files.
func (a *App) SearchHFBasaltModels(query, sortBy string) ([]HFRepoSummary, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		q = "basalt"
	} else if !strings.Contains(strings.ToLower(q), "basalt") {
		q = q + " basalt"
	}

	sortParam := "downloads"
	if strings.EqualFold(strings.TrimSpace(sortBy), "lastModified") {
		sortParam = "lastModified"
	}

	params := url.Values{}
	params.Set("search", q)
	params.Set("sort", sortParam)
	params.Set("direction", "-1")
	params.Set("limit", "60")
	params.Add("expand[]", "siblings")
	params.Add("expand[]", "downloads")
	params.Add("expand[]", "likes")
	params.Add("expand[]", "lastModified")

	apiURL := fmt.Sprintf("%s/api/models?%s", strings.TrimRight(hfAPIBase, "/"), params.Encode())
	client := &http.Client{Timeout: 20 * time.Second}
	req, err := http.NewRequest("GET", apiURL, nil)
	if err != nil {
		return nil, err
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)

	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()

	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf(tr("Hugging Face API status %d", "Hugging Face API Status %d"), resp.StatusCode)
	}

	var raw []struct {
		ID           string `json:"id"`
		Downloads    int    `json:"downloads"`
		Likes        int    `json:"likes"`
		LastModified string `json:"lastModified"`
		Siblings     []struct {
			RFilename string `json:"rfilename"`
		} `json:"siblings"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&raw); err != nil {
		return nil, err
	}

	results := make([]HFRepoSummary, 0, len(raw))
	var uncached []string
	for _, item := range raw {
		if item.ID == "" {
			continue
		}
		var basaltPaths []string
		for _, s := range item.Siblings {
			if strings.HasSuffix(strings.ToLower(s.RFilename), ".basalt") {
				basaltPaths = append(basaltPaths, s.RFilename)
			}
		}
		if len(basaltPaths) == 0 {
			continue
		}
		author, name := "", item.ID
		if parts := strings.SplitN(item.ID, "/", 2); len(parts) == 2 {
			author, name = parts[0], parts[1]
		}
		summary := HFRepoSummary{
			RepoID:       item.ID,
			Author:       author,
			Name:         name,
			Downloads:    item.Downloads,
			Likes:        item.Likes,
			LastModified: item.LastModified,
			BasaltCount:  len(basaltPaths),
			VersionCount: countBasaltVersions(basaltPaths),
			URL:          "https://huggingface.co/" + item.ID,
		}
		if cached, ok := a.getCachedHFFiles(item.ID); ok {
			minBytes, maxBytes, verCount, sizeLabel := annotateAndSummarizeHFFiles(cached)
			summary.MinSizeBytes = minBytes
			summary.MaxSizeBytes = maxBytes
			summary.SizeLabel = sizeLabel
			if verCount > 0 {
				summary.VersionCount = verCount
			}
		} else {
			uncached = append(uncached, item.ID)
		}
		results = append(results, summary)
	}
	if len(uncached) > 0 && a.ctx != nil {
		a.startHFRepoSizeEnrichment(uncached)
	}
	return results, nil
}

func (a *App) CancelDownload() error {
	a.dlMu.Lock()
	cancel := a.dlCancel
	a.dlMu.Unlock()
	if cancel != nil {
		cancel()
	}
	return nil
}

func (a *App) DownloadModel(repoID, filename string) error {
	if norm := normalizeHFRepoInput(repoID); norm != "" {
		repoID = norm
	} else {
		repoID = strings.TrimSpace(repoID)
	}
	filename = strings.TrimSpace(filename)
	if repoID == "" || filename == "" {
		return errors.New(tr("Repository or file name is missing.", "Repository oder Dateiname fehlt."))
	}
	if strings.Contains(filename, "..") {
		return errors.New(tr("Invalid file name.", "Ungültiger Dateiname."))
	}

	a.dlMu.Lock()
	if a.dlActive {
		a.dlMu.Unlock()
		return errors.New(tr("A model download is already running.", "Es läuft bereits ein Modell-Download."))
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.dlActive = true
	a.dlCancel = cancel
	a.dlMu.Unlock()

	a.mu.RLock()
	modelsDir := a.modelsDir
	a.mu.RUnlock()

	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		a.dlMu.Lock()
		a.dlActive = false
		a.dlCancel = nil
		a.dlMu.Unlock()
		return err
	}

	go a.runModelDownload(ctx, repoID, filename, modelsDir)
	return nil
}

func (a *App) runModelDownload(ctx context.Context, repoID, filename, modelsDir string) {
	defer func() {
		a.dlMu.Lock()
		a.dlActive = false
		a.dlCancel = nil
		a.dlMu.Unlock()
	}()

	baseName := filepath.Base(filename)
	finalPath := filepath.Join(modelsDir, baseName)
	partPath := finalPath + ".part"

	var existing int64
	if st, err := os.Stat(partPath); err == nil {
		existing = st.Size()
	}

	// Build URL safely preserving path segments
	segments := strings.Split(filename, "/")
	for i, s := range segments {
		segments[i] = url.PathEscape(s)
	}
	dlURL := fmt.Sprintf("https://huggingface.co/%s/resolve/main/%s", repoID, strings.Join(segments, "/"))

	a.emitLog(fmt.Sprintf(tr("[download] Starting download: %s / %s -> %s", "[download] Starte Download: %s / %s -> %s"), repoID, filename, finalPath), "accent")
	a.emitEvent("download:progress", DownloadProgress{
		Active:          true,
		RepoID:          repoID,
		FileName:        baseName,
		DownloadedBytes: existing,
		Status:          tr("Connecting to Hugging Face...", "Verbinde mit Hugging Face..."),
	})

	req, err := http.NewRequestWithContext(ctx, "GET", dlURL, nil)
	if err != nil {
		a.emitDownloadError(repoID, baseName, err)
		return
	}
	req.Header.Set("User-Agent", "Basalt-Manager/"+AppVersion)
	if existing > 0 {
		req.Header.Set("Range", fmt.Sprintf("bytes=%d-", existing))
		a.emitLog(fmt.Sprintf(tr("[download] Resuming the interrupted download at %.2f GB...", "[download] Setze unterbrochenen Download fort ab %.2f GB..."), float64(existing)/1e9), "info")
	}

	client := &http.Client{Timeout: 0}
	resp, err := client.Do(req)
	if err != nil {
		a.emitDownloadError(repoID, baseName, err)
		return
	}
	defer resp.Body.Close()

	if resp.StatusCode == http.StatusRequestedRangeNotSatisfiable {
		// Already fully downloaded? Re-request without Range to verify
		_ = os.Remove(partPath)
		existing = 0
		a.emitDownloadError(repoID, baseName, errors.New(tr("The partial file was invalid and has been reset. Please start the download again.", "Teil-Datei ungültig, wurde zurückgesetzt — bitte erneut starten.")))
		return
	}
	if resp.StatusCode != http.StatusOK && resp.StatusCode != http.StatusPartialContent {
		a.emitDownloadError(repoID, baseName, fmt.Errorf(tr("HTTP %d from Hugging Face", "HTTP %d von Hugging Face"), resp.StatusCode))
		return
	}

	var totalBytes int64
	var openFlags int
	if resp.StatusCode == http.StatusPartialContent {
		totalBytes = existing + resp.ContentLength
		openFlags = os.O_WRONLY | os.O_APPEND | os.O_CREATE
	} else {
		existing = 0
		totalBytes = resp.ContentLength
		openFlags = os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	}

	f, err := os.OpenFile(partPath, openFlags, 0644)
	if err != nil {
		a.emitDownloadError(repoID, baseName, err)
		return
	}

	initPct := 0.0
	if existing > 0 && totalBytes > 0 {
		initPct = math.Round(math.Min(99.9, (float64(existing)/float64(totalBytes))*100.0)*10) / 10
	}
	a.emitEvent("download:progress", DownloadProgress{
		Active:          true,
		RepoID:          repoID,
		FileName:        baseName,
		DownloadedBytes: existing,
		TotalBytes:      totalBytes,
		Percent:         initPct,
		Status:          fmt.Sprintf(tr("Downloading %s...", "Lade %s..."), baseName),
	})

	buf := make([]byte, 512*1024)
	downloaded := existing
	sessionBytes := int64(0)
	startTime := time.Now()
	lastEmit := time.Now()

	for {
		n, readErr := resp.Body.Read(buf)
		if n > 0 {
			if _, wErr := f.Write(buf[:n]); wErr != nil {
				_ = f.Close()
				a.emitDownloadError(repoID, baseName, wErr)
				return
			}
			downloaded += int64(n)
			sessionBytes += int64(n)

			if time.Since(lastEmit) >= 220*time.Millisecond {
				lastEmit = time.Now()
				elapsed := time.Since(startTime).Seconds()
				speedMBs := 0.0
				if elapsed > 0.2 {
					speedMBs = (float64(sessionBytes) / 1e6) / elapsed
				}
				pct := 0.0
				eta := 0
				if totalBytes > 0 {
					pct = math.Min(99.9, (float64(downloaded)/float64(totalBytes))*100.0)
					if speedMBs > 0.01 {
						remMB := float64(totalBytes-downloaded) / 1e6
						eta = int(remMB / speedMBs)
					}
				}
				a.emitEvent("download:progress", DownloadProgress{
					Active:          true,
					RepoID:          repoID,
					FileName:        baseName,
					DownloadedBytes: downloaded,
					TotalBytes:      totalBytes,
					Percent:         math.Round(pct*10) / 10,
					SpeedMBs:        math.Round(speedMBs*10) / 10,
					ETASeconds:      eta,
					Status:          fmt.Sprintf(tr("Downloading %s (%.1f MB/s)...", "Lade %s (%.1f MB/s)..."), baseName, speedMBs),
				})
			}
		}

		if readErr == io.EOF {
			break
		}
		if readErr != nil {
			_ = f.Close()
			if errors.Is(ctx.Err(), context.Canceled) {
				a.emitLog(fmt.Sprintf(tr("[download] Cancelled (%s, the partial file is kept so you can resume).", "[download] Abgebrochen (%s — Teil-Datei bleibt zum Fortsetzen erhalten)."), baseName), "warn")
				a.emitEvent("download:progress", DownloadProgress{
					Active:          false,
					RepoID:          repoID,
					FileName:        baseName,
					DownloadedBytes: downloaded,
					TotalBytes:      totalBytes,
					Status:          tr("Download paused or cancelled (can be resumed).", "Download pausiert / abgebrochen (fortsetzbar)."),
				})
				return
			}
			a.emitDownloadError(repoID, baseName, readErr)
			return
		}
	}

	if err := f.Close(); err != nil {
		a.emitDownloadError(repoID, baseName, err)
		return
	}

	// Replace destination file atomically
	_ = os.Remove(finalPath)
	if err := os.Rename(partPath, finalPath); err != nil {
		a.emitDownloadError(repoID, baseName, err)
		return
	}

	mins := time.Since(startTime).Minutes()
	a.emitLog(fmt.Sprintf(tr("[download] Done: %s (%.2f GB in %.1f min)", "[download] Fertig: %s (%.2f GB in %.1f min)"), finalPath, float64(downloaded)/1e9, mins), "ok")
	a.emitEvent("download:progress", DownloadProgress{
		Active:          false,
		RepoID:          repoID,
		FileName:        baseName,
		DownloadedBytes: downloaded,
		TotalBytes:      downloaded,
		Percent:         100,
		Status:          fmt.Sprintf(tr("Downloaded: %s (%.2f GB)", "Fertig geladen: %s (%.2f GB)"), baseName, float64(downloaded)/1e9),
		Done:            true,
	})

	// Automatically rescan local models & refresh catalog
	models := a.ScanLocalModels()
	a.emitEvent("models:updated", models)
	a.emitEvent("catalog:updated", a.LoadCatalog())
}

func (a *App) emitDownloadError(repoID, filename string, err error) {
	a.emitLog(fmt.Sprintf(tr("[download] Error (%s): %v", "[download] Fehler (%s): %v"), filename, err), "err")
	a.emitEvent("download:progress", DownloadProgress{
		Active:   false,
		RepoID:   repoID,
		FileName: filename,
		Status:   tr("Download failed", "Download fehlgeschlagen"),
		Error:    err.Error(),
	})
}
