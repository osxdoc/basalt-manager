package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"
)

// stripJSONLineComments strips // comments outside double-quoted JSON strings (Basalt v0.7.3).
func stripJSONLineComments(src []byte) []byte {
	var out bytes.Buffer
	out.Grow(len(src))
	inStr := false
	escaped := false
	for i := 0; i < len(src); i++ {
		c := src[i]
		if inStr {
			out.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inStr = false
			}
			continue
		}
		if c == '"' {
			inStr = true
			out.WriteByte(c)
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			for i < len(src) && src[i] != '\n' {
				i++
			}
			if i < len(src) {
				out.WriteByte('\n')
			}
			continue
		}
		out.WriteByte(c)
	}
	return out.Bytes()
}

func (a *App) ListConfigProfiles() []ConfigProfileSummary {
	a.mu.RLock()
	basaltDir := a.basaltDir
	a.mu.RUnlock()

	var profiles []ConfigProfileSummary

	inspect := func(name, fullPath string, isDefault bool) {
		st, err := os.Stat(fullPath)
		if err != nil || st.IsDir() {
			return
		}
		raw, err := os.ReadFile(fullPath)
		if err != nil {
			return
		}
		var doc map[string]interface{}
		if json.Unmarshal(stripJSONLineComments(raw), &doc) != nil {
			return
		}
		mCount := 0
		if ms, ok := doc["models"].([]interface{}); ok {
			mCount = len(ms)
		}
		profiles = append(profiles, ConfigProfileSummary{
			Name:       name,
			Path:       fullPath,
			IsDefault:  isDefault,
			ModelCount: mCount,
			UpdatedAt:  st.ModTime().Format("02.01.2006 15:04"),
		})
	}

	inspect(tr("basalt_config.json (default)", "basalt_config.json (Standard)"), filepath.Join(basaltDir, "basalt_config.json"), true)

	cfgDir := filepath.Join(basaltDir, "configs")
	entries, err := os.ReadDir(cfgDir)
	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		for _, e := range entries {
			if e.IsDir() {
				continue
			}
			low := strings.ToLower(e.Name())
			if !strings.HasSuffix(low, ".json") || strings.Contains(low, ".totals.") || low == "gui_active.json" || low == "gui_active.prev.json" {
				continue
			}
			stem := strings.TrimSuffix(e.Name(), filepath.Ext(e.Name()))
			inspect(stem, filepath.Join(cfgDir, e.Name()), false)
		}
	}
	if profiles == nil {
		profiles = []ConfigProfileSummary{}
	}
	return profiles
}

func configSHA(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

// keepConsoleEdits saves a copy of gui_active.json when someone else changed it
// since this manager wrote it (Basalt's web console can, since v0.11.0). The
// manager writes the file anew at every start, so the change would be lost.
func (a *App) keepConsoleEdits(cfgPath string) {
	a.mu.RLock()
	last := a.state.ActiveConfigSHA
	a.mu.RUnlock()
	if last == "" {
		return
	}
	data, err := os.ReadFile(cfgPath)
	if err != nil || configSHA(data) == last {
		return
	}
	kept := filepath.Join(filepath.Dir(cfgPath), "web-console-"+time.Now().Format("20060102-150405")+".json")
	if err := os.WriteFile(kept, data, 0644); err != nil {
		a.emitLog(fmt.Sprintf(tr("[manager] The config was changed outside the manager, but the copy failed: %v", "[manager] Die Konfiguration wurde außerhalb des Managers geändert, die Kopie ist aber fehlgeschlagen: %v"), err), "err")
		return
	}
	a.emitLog(fmt.Sprintf(tr("[manager] The config was changed outside the manager, for example in Basalt's web console. This start uses the manager's settings. The changed file is kept as %s; set what you want to keep in the manager.", "[manager] Die Konfiguration wurde außerhalb des Managers geändert, zum Beispiel in der Web-Konsole von Basalt. Dieser Start nutzt die Einstellungen des Managers. Die geänderte Datei liegt als %s bereit; stelle im Manager ein, was du behalten willst."), kept), "warn")
	a.emitEvent("config:kept", filepath.Base(kept))
}

var safeProfileNameRe = regexp.MustCompile(`[^a-zA-Z0-9._-]+`)

func (a *App) SaveConfigProfile(name string, form ServerConfigForm) (string, error) {
	clean := strings.TrimSpace(name)
	clean = strings.TrimSuffix(clean, ".json")
	clean = safeProfileNameRe.ReplaceAllString(clean, "-")
	clean = strings.Trim(clean, "-.")
	if clean == "" || strings.EqualFold(clean, "gui_active") {
		return "", errors.New(tr("Please enter a valid profile name (e.g. my-coding-profile).", "Bitte einen gültigen Profilnamen angeben (z. B. mein-coding-profil)."))
	}

	a.mu.RLock()
	basaltDir := a.basaltDir
	a.mu.RUnlock()

	target := filepath.Join(basaltDir, "configs", clean+".json")
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return "", err
	}
	cfg, err := a.buildConfigMap(form, target)
	if err != nil {
		return "", err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return "", err
	}
	if err := os.WriteFile(target, append(data, '\n'), 0644); err != nil {
		return "", err
	}
	_ = a.SaveFormState(form)
	a.emitLog(fmt.Sprintf(tr("[profiles] Profile saved: %s", "[profiles] Profil gespeichert: %s"), target), "ok")
	return target, nil
}

func (a *App) DeleteConfigProfile(path string) error {
	a.mu.RLock()
	cfgDir := filepath.Clean(filepath.Join(a.basaltDir, "configs"))
	a.mu.RUnlock()

	clean := filepath.Clean(path)
	if !strings.HasPrefix(strings.ToLower(clean), strings.ToLower(cfgDir+string(os.PathSeparator))) {
		return errors.New(tr("Only profiles inside configs/ can be deleted.", "Es dürfen nur Profile innerhalb von configs/ gelöscht werden."))
	}
	if strings.EqualFold(filepath.Base(clean), "gui_active.json") {
		return errors.New(tr("gui_active.json cannot be deleted.", "gui_active.json kann nicht gelöscht werden."))
	}
	if err := os.Remove(clean); err != nil {
		return err
	}
	a.emitLog(fmt.Sprintf(tr("[profiles] Profile deleted: %s", "[profiles] Profil gelöscht: %s"), filepath.Base(clean)), "warn")
	return nil
}

func jsonToString(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case float64:
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		if t {
			return "true"
		}
		return "false"
	case []interface{}:
		parts := make([]string, 0, len(t))
		for _, item := range t {
			parts = append(parts, jsonToString(item))
		}
		return strings.Join(parts, ", ")
	default:
		return ""
	}
}

func jsonToInt(v interface{}, def int) int {
	switch t := v.(type) {
	case float64:
		return int(t)
	case string:
		if iv, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return iv
		}
	}
	return def
}

func jsonToBool(v interface{}) bool {
	if b, ok := v.(bool); ok {
		return b
	}
	return false
}

func (a *App) LoadConfigProfile(path string) (ServerConfigForm, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return ServerConfigForm{}, err
	}
	var doc map[string]interface{}
	if err := json.Unmarshal(stripJSONLineComments(raw), &doc); err != nil {
		return ServerConfigForm{}, fmt.Errorf(tr("Invalid config JSON: %w", "Ungültige Config-JSON: %w"), err)
	}

	fitTrue := true
	form := ServerConfigForm{
		Preset:         "custom",
		MaxContext:     131072,
		KV:             "auto",
		Slots:          1,
		Vision:         "off",
		PLE:            "auto",
		Drafter:        "auto",
		VRAMReserveMiB: 0,
		RAMReserveMiB:  2048,
		Port:           8080,
		ExpertMode:     "auto",
		FitMaxTokens:   &fitTrue,
		ModelOverrides: map[string]ModelOverride{},
	}

	cfgDir := filepath.Dir(path)
	a.mu.RLock()
	localModels := make([]LocalModel, len(a.localModels))
	copy(localModels, a.localModels)
	a.mu.RUnlock()

	byLowerPath := map[string]LocalModel{}
	byLowerFile := map[string]LocalModel{}
	for _, m := range localModels {
		byLowerPath[strings.ToLower(filepath.Clean(m.Path))] = m
		byLowerFile[strings.ToLower(m.FileName)] = m
	}

	// Parse server block
	if srv, ok := doc["server"].(map[string]interface{}); ok {
		if h, ok := srv["host"].(string); ok && h == "0.0.0.0" {
			form.LAN = true
		}
		if v, ok := srv["port"]; ok {
			form.Port = jsonToInt(v, 8080)
		}
		if v, ok := srv["web-host"]; ok {
			form.WebHost = jsonToString(v)
		}
		if v, ok := srv["web-port"]; ok {
			form.WebPort = jsonToString(v)
		}
		if v, ok := srv["max-loaded-models"]; ok {
			form.MaxLoadedModels = jsonToString(v)
		}
		form.PoolSpread = jsonToBool(srv["pool-spread"])
		if v, ok := srv["max-queue"]; ok {
			form.MaxQueue = jsonToString(v)
		}
		if v, ok := srv["queue-timeout"]; ok {
			form.QueueTimeout = jsonToString(v)
		}
		form.Lazy = jsonToBool(srv["lazy"])
		form.Debug = jsonToBool(srv["debug"])
		form.OpenBrowser = jsonToBool(srv["open"])
		form.RequestLines = jsonToBool(srv["request-lines"])
		if v, ok := srv["log-colors"]; ok {
			form.LogColors = jsonToString(v)
		}
		form.ForceCallOnReopen = jsonToBool(srv["force-call-on-reopen"])
		form.ImageRemoteOnly = jsonToBool(srv["image-remote-only"])
		if v, ok := srv["health-loading"]; ok {
			form.HealthLoading = jsonToString(v)
		}
		if v, ok := srv["allowed-host"]; ok {
			form.AllowedHosts = jsonToString(v)
		}
		if v, ok := srv["cors-origin"]; ok {
			form.CORSOrigins = jsonToString(v)
		}
		if v, ok := srv["session-headers"]; ok {
			form.SessionHeaders = jsonToString(v)
		}
		if v, ok := srv["max-payload-mib"]; ok {
			form.MaxPayloadMiB = jsonToString(v)
		}
		if v, ok := srv["model-cache-mib"]; ok {
			form.ModelCacheMiB = jsonToString(v)
		}
		if v, ok := srv["gbnf-grammar"]; ok {
			form.GBNFGrammar = jsonToString(v)
		}
		if v, ok := srv["more-samplers"]; ok {
			form.MoreSamplers = jsonToString(v)
		}
		if v, ok := srv["thinking-temperature"]; ok {
			form.ThinkingTemperature = jsonToString(v)
		}
		if v, ok := srv["tfs"]; ok {
			form.TFS = jsonToString(v)
		}
		if v, ok := srv["typical"]; ok {
			form.Typical = jsonToString(v)
		}
		if v, ok := srv["top-a"]; ok {
			form.TopA = jsonToString(v)
		}
		if v, ok := srv["xtc-threshold"]; ok {
			form.XTCThreshold = jsonToString(v)
		}
		if v, ok := srv["xtc-probability"]; ok {
			form.XTCProbability = jsonToString(v)
		}
		if v, ok := srv["dynatemp-min"]; ok {
			form.DynatempMin = jsonToString(v)
		}
		if v, ok := srv["dynatemp-max"]; ok {
			form.DynatempMax = jsonToString(v)
		}
		if v, ok := srv["dynatemp-exponent"]; ok {
			form.DynatempExponent = jsonToString(v)
		}
		if v, ok := srv["smoothing-factor"]; ok {
			form.SmoothingFactor = jsonToString(v)
		}
		if v, ok := srv["smoothing-curve"]; ok {
			form.SmoothingCurve = jsonToString(v)
		}
		if v, ok := srv["image-url-host"]; ok {
			form.ImageURLHosts = jsonToString(v)
		}
		if v, ok := srv["image-dir"]; ok {
			form.ImageDirs = jsonToString(v)
		}
		if v, ok := srv["totals-file"]; ok {
			form.TotalsFile = jsonToString(v)
		}
		if v, ok := srv["cost-in"]; ok {
			form.CostIn = jsonToString(v)
		}
		if v, ok := srv["cost-out"]; ok {
			form.CostOut = jsonToString(v)
		}
		if v, ok := srv["cost-cache-write"]; ok {
			form.CostCacheWrite = jsonToString(v)
		}
		if v, ok := srv["cost-cache-hit"]; ok {
			form.CostCacheHit = jsonToString(v)
		}
	}

	// Parse engine block
	if eng, ok := doc["engine"].(map[string]interface{}); ok {
		if jsonToBool(eng["mmap-experts"]) && jsonToBool(eng["resident-cpu-experts"]) {
			form.ExpertMode = "mmap-cpu"
		} else if jsonToBool(eng["mmap-experts"]) {
			form.ExpertMode = "mmap"
		} else if jsonToBool(eng["resident-experts"]) {
			form.ExpertMode = "resident"
		}
		if v, ok := eng["vram-reserve-mib"]; ok {
			form.VRAMReserveMiB = jsonToInt(v, 0)
		}
		if v, ok := eng["ram-reserve-mib"]; ok {
			form.RAMReserveMiB = jsonToInt(v, 2048)
		}
		form.VRAMElastic = jsonToBool(eng["vram-elastic"])
		if v, ok := eng["vram-segment-mib"]; ok {
			form.VRAMSegmentMiB = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-mib"]; ok {
			form.CacheRAMMiB = jsonToInt(v, 0)
		}
		if v, ok := eng["conversation-cache-disk-mib"]; ok {
			form.CacheDiskMiB = jsonToInt(v, 0)
		}
		if v, ok := eng["conversation-idle-seconds"]; ok {
			form.ConvIdleSeconds = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-eviction"]; ok {
			form.ConvCacheEviction = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-slots"]; ok {
			form.ConvCacheSlots = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-min-free-mib"]; ok {
			form.ConvCacheMinFreeMiB = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-min-tokens"]; ok {
			form.ConvCacheMinTokens = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-prefault-mib"]; ok {
			form.ConvCachePrefaultMiB = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-disk-queue-mib"]; ok {
			form.ConvCacheDiskQueueMiB = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-disk-min-tokens"]; ok {
			form.ConvCacheDiskMinTokens = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-dir"]; ok {
			form.ConvCacheDir = jsonToString(v)
		}
		if v, ok := eng["prompt-cache"]; ok {
			form.PromptCache = jsonToString(v)
		}
		if v, ok := eng["checkpoint-pool-mib"]; ok {
			form.CheckpointPoolMiB = jsonToString(v)
		}
		if v, ok := eng["prompt-cache-every"]; ok {
			form.PromptCacheEvery = jsonToString(v)
		}
		if jsonToBool(eng["late-edit-checkpoint"]) {
			form.LateEditCheckpoint = true
		}
		if v, ok := eng["prompt-cache-root"]; ok {
			form.PromptCacheRoot = jsonToString(v)
		}
		if v, ok := eng["turn-token"]; ok {
			form.TurnToken = jsonToString(v)
		}
		if v, ok := eng["tail-role-token"]; ok {
			form.TailRoleToken = jsonToString(v)
		}
		if v, ok := eng["peer-reserve-mib"]; ok {
			form.PeerReserveMiB = jsonToString(v)
		}
		form.PeerExclusive = jsonToBool(eng["peer-exclusive"])
		if v, ok := eng["peer-adapt-swaps"]; ok {
			form.PeerAdaptSwaps = jsonToString(v)
		}
		form.NoPromptSplit = jsonToBool(eng["no-prompt-split"])
		if v, ok := eng["pool-workers"]; ok {
			form.PoolWorkers = jsonToString(v)
		}
		if v, ok := eng["pool-affinity"]; ok {
			form.PoolAffinity = jsonToString(v)
		}
		if v, ok := eng["reasoning-effort"]; ok {
			form.ReasoningEffort = jsonToString(v)
		}
		if jsonToBool(eng["terse"]) {
			form.Terse = true
		}
		if v, ok := eng["reasoning-budget-tokens"]; ok {
			form.ReasoningBudgetTokens = jsonToString(v)
		}
		if v, ok := eng["reasoning-wrap-up"]; ok {
			form.ReasoningWrapUp = jsonToString(v)
		}
		if v, ok := eng["thinking-loop-tokens"]; ok {
			form.ThinkingLoopTokens = jsonToString(v)
		}
		if v, ok := eng["thinking-max-codeblocks"]; ok {
			form.ThinkingMaxCodeblocks = jsonToString(v)
		}
		if v, ok := eng["answer-room"]; ok {
			form.AnswerRoom = jsonToString(v)
		}
		if v, ok := eng["script-filter"]; ok {
			form.ScriptFilter = jsonToString(v)
		}
		if v, ok := eng["grammar"]; ok {
			if b, isB := v.(bool); isB && !b {
				form.Grammar = "off"
			}
		}
		if v, ok := eng["temperature"]; ok {
			form.Temperature = jsonToString(v)
		}
		if v, ok := eng["top-p"]; ok {
			form.TopP = jsonToString(v)
		}
		if v, ok := eng["top-k"]; ok {
			form.TopK = jsonToString(v)
		}
		if v, ok := eng["min-p"]; ok {
			form.MinP = jsonToString(v)
		}
		if v, ok := eng["presence-penalty"]; ok {
			form.PresencePenalty = jsonToString(v)
		}
		if v, ok := eng["frequency-penalty"]; ok {
			form.FrequencyPenalty = jsonToString(v)
		}
		if v, ok := eng["repetition-penalty"]; ok {
			form.RepetitionPenalty = jsonToString(v)
		}
		if v, ok := eng["penalty-last-n"]; ok {
			form.PenaltyLastN = jsonToString(v)
		}
		if v, ok := eng["seed"]; ok {
			form.Seed = jsonToString(v)
		}
		if v, ok := eng["kv-pool"]; ok {
			if b, isB := v.(bool); isB {
				if !b {
					form.KVPool = "full"
				}
			} else {
				form.KVPool = jsonToString(v)
			}
		}
		if v, ok := eng["kv-resident"]; ok {
			form.KVResident = jsonToString(v)
		}
		if v, ok := eng["kv-disk"]; ok {
			form.KVDisk = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-park-mode"]; ok {
			form.ConvCacheParkMode = jsonToString(v)
		}
		if v, ok := eng["conversation-cache-page-lock"]; ok {
			form.ConvCachePageLock = jsonToString(v)
		}
		if v, ok := eng["vision-cache-mib"]; ok {
			form.VisionCacheMiB = jsonToString(v)
		}
		if v, ok := eng["rope-scaling"]; ok {
			form.RopeScaling = jsonToString(v)
		}
		if v, ok := eng["rope-scale"]; ok {
			form.RopeScale = jsonToString(v)
		}
		if v, ok := eng["rope-freq-base"]; ok {
			form.RopeFreqBase = jsonToString(v)
		}
		if v, ok := eng["rope-freq-scale"]; ok {
			form.RopeFreqScale = jsonToString(v)
		}
		if v, ok := eng["yarn-orig-ctx"]; ok {
			form.YarnOrigCtx = jsonToString(v)
		}
		if v, ok := eng["yarn-ext-factor"]; ok {
			form.YarnExtFactor = jsonToString(v)
		}
		if v, ok := eng["yarn-attn-factor"]; ok {
			form.YarnAttnFactor = jsonToString(v)
		}
		if v, ok := eng["yarn-beta-fast"]; ok {
			form.YarnBetaFast = jsonToString(v)
		}
		if v, ok := eng["yarn-beta-slow"]; ok {
			form.YarnBetaSlow = jsonToString(v)
		}
		if v, ok := eng["resident-budget-gib"]; ok {
			form.ResidentBudgetGiB = jsonToString(v)
		}
		if v, ok := eng["expert-cache"]; ok {
			form.ExpertCache = jsonToString(v)
		}
		if v, ok := eng["expert-profile"]; ok {
			form.ExpertProfile = jsonToString(v)
		}
		if v, ok := eng["expert-profile-save"]; ok {
			form.ExpertProfileSave = jsonToString(v)
		}
		if v, ok := eng["expert-profile-save-every"]; ok {
			form.ExpertProfileSaveEvery = jsonToString(v)
		}
		if v, ok := eng["shared-expert-arena"]; ok {
			form.SharedExpertArena = jsonToString(v)
		}
		if v, ok := eng["ple-row-cache"]; ok {
			form.PLERowCache = jsonToString(v)
		}
		if v, ok := eng["ple-inflight"]; ok {
			form.PLEInflight = jsonToString(v)
		}
		if v, ok := eng["adapt-every"]; ok {
			form.AdaptEvery = jsonToString(v)
		}
		if v, ok := eng["adapt-swaps"]; ok {
			form.AdaptSwaps = jsonToString(v)
		}
		if v, ok := eng["adapt-decay"]; ok {
			form.AdaptDecay = jsonToString(v)
		}
		if v, ok := eng["prefill"]; ok {
			form.Prefill = jsonToString(v)
		}
		if v, ok := eng["prefill-cpu-share"]; ok {
			form.PrefillCPUShare = jsonToString(v)
		}
		if v, ok := eng["short-read"]; ok {
			form.ShortRead = jsonToString(v)
		}
		form.NoPromptSkip = jsonToBool(eng["no-prompt-skip"])
		if v, ok := eng["suffix-draft"]; ok {
			form.SuffixDraft = jsonToString(v)
		}
		if v, ok := eng["mtp-max-t"]; ok {
			form.MTPMaxT = jsonToString(v)
		}
		if v, ok := eng["mtp-window"]; ok {
			form.MTPWindow = jsonToString(v)
		}
		if v, ok := eng["dmtp-weights"]; ok {
			form.DMTPWeights = jsonToString(v)
		}
		if v, ok := eng["draft-experts"]; ok {
			form.DraftExperts = jsonToString(v)
		}
		if v, ok := eng["draft-vocab"]; ok {
			form.DraftVocab = jsonToString(v)
		}
		if v, ok := eng["relaxed-drafting"]; ok {
			form.RelaxedDrafting = jsonToString(v)
		}
		if v, ok := eng["route-tail-skip"]; ok {
			form.RouteTailSkip = jsonToString(v)
		}
		if v, ok := eng["route-prior"]; ok {
			form.RoutePrior = jsonToString(v)
		}
		form.MediaCache = jsonToBool(eng["media-cache"])
		if v, ok := eng["video-max-tokens"]; ok {
			form.VideoMaxTokens = jsonToString(v)
		}
		if v, ok := eng["min-free-vram-mib"]; ok {
			form.MinFreeVRAMMiB = jsonToString(v)
		}
		if v, ok := eng["idle-sleep"]; ok {
			form.IdleSleep = jsonToString(v)
		}
		if v, ok := eng["stall-seconds"]; ok {
			form.StallSeconds = jsonToString(v)
		}
		// Migrate removed pre-v0.12.0 control-vector keys to v0.12.0 adapter fields
		if v, ok := eng["control-vector"]; ok && form.Adapter == "" {
			form.Adapter = jsonToString(v)
		}
		if v, ok := eng["control-vector-layer-range"]; ok && form.AdapterLayers == "" {
			form.AdapterLayers = strings.Join(strings.Fields(strings.ReplaceAll(jsonToString(v), ",", " ")), " ")
		}
		if v, ok := eng["cvec-mode"]; ok && form.AdapterMode == "" {
			form.AdapterMode = jsonToString(v)
		}
		if v, ok := eng["gap-warnings"]; ok {
			form.GapWarnings = jsonToString(v)
		}
		if v, ok := eng["trace-ring"]; ok {
			form.TraceRing = jsonToString(v)
		}
		if v, ok := eng["trace-dir"]; ok {
			form.TraceDir = jsonToString(v)
		}
		if v, ok := eng["trace-gap-ms"]; ok {
			form.TraceGapMs = jsonToString(v)
		}
		form.DecodeTiming = jsonToBool(eng["decode-timing"])
		form.Profile = jsonToBool(eng["profile"])
		form.WaitStats = jsonToBool(eng["wait-stats"])
		form.Reproducible = jsonToBool(eng["reproducible"])
		if v, ok := eng["draft-log"]; ok {
			form.DraftLog = jsonToString(v)
		}
	}

	// Parse models[] block: first model populates core form defaults; additional differing models populate ModelOverrides
	if rawModels, ok := doc["models"].([]interface{}); ok && len(rawModels) > 0 {
		modelIdx := 0
		for _, item := range rawModels {
			mMap, ok := item.(map[string]interface{})
			if !ok {
				continue
			}
			// Skip v0.12.0 adapter alias entries (they share another entry's engine via "base")
			if _, isAdapterEntry := mMap["base"]; isAdapterEntry {
				continue
			}
			idx := modelIdx
			modelIdx++
			mRel, _ := mMap["model"].(string)
			resolved := mRel
			if !filepath.IsAbs(resolved) {
				resolved = filepath.Clean(filepath.Join(cfgDir, resolved))
			}
			matchedPath := ""
			matchedFile := filepath.Base(resolved)
			if lm, ok := byLowerPath[strings.ToLower(resolved)]; ok {
				matchedPath = lm.Path
				matchedFile = lm.FileName
			} else if lm, ok := byLowerFile[strings.ToLower(matchedFile)]; ok {
				matchedPath = lm.Path
				matchedFile = lm.FileName
			}
			if matchedPath != "" {
				form.SelectedModelPaths = append(form.SelectedModelPaths, matchedPath)
			}

			if v, ok := mMap["kv-disk"]; ok && form.KVDisk == "" {
				form.KVDisk = jsonToString(v)
			}
			if v, ok := mMap["kv-resident"]; ok && form.KVResident == "" {
				form.KVResident = jsonToString(v)
			}
			if jsonToBool(mMap["terse"]) && !form.Terse {
				form.Terse = true
			}
			if jsonToBool(mMap["late-edit-checkpoint"]) && !form.LateEditCheckpoint {
				form.LateEditCheckpoint = true
			}
			if rawAd, ok := mMap["adapter"]; ok && (idx == 0 || form.Adapter == "") {
				applyAdapterSpecToForm(&form, rawAd)
			}
			if idx == 0 {
				if v, ok := mMap["max-context"]; ok {
					form.MaxContext = jsonToInt(v, 131072)
				}
				if v, ok := mMap["kv"]; ok {
					kvStr := jsonToString(v)
					if strings.EqualFold(kvStr, "q4_0") {
						kvStr = "nvfp4"
					}
					form.KV = kvStr
				}
				if v, ok := mMap["max-running"]; ok {
					form.Slots = jsonToInt(v, 1)
				}
				if v, ok := mMap["vision"]; ok {
					form.Vision = jsonToString(v)
				}
				if v, ok := mMap["vision-exe"]; ok {
					form.VisionExe = jsonToString(v)
				}
				if v, ok := mMap["ple-io"]; ok {
					form.PLE = jsonToString(v)
				}
				if v, ok := mMap["drafter"]; ok {
					form.Drafter = jsonToString(v)
				}
				if v, ok := mMap["spec"]; ok {
					if jsonToInt(v, -1) == 0 {
						form.Drafter = "off"
					} else {
						form.Spec = jsonToString(v)
					}
				}
				if v, ok := mMap["gpu"]; ok {
					g := jsonToString(v)
					if g != "" && g != "0" {
						form.GPU = g
					}
				}
				if v, ok := mMap["gpu-mode"]; ok {
					form.GPUMode = jsonToString(v)
				}
				if v, ok := mMap["gpu-share"]; ok {
					form.GPUShare = jsonToString(v)
				}
				if v, ok := mMap["idle-unload"]; ok {
					form.IdleUnload = jsonToInt(v, 0)
				}
				if v, ok := mMap["kv-pool"]; ok {
					if b, isB := v.(bool); isB {
						if !b {
							form.KVPool = "full"
						}
					} else {
						form.KVPool = jsonToString(v)
					}
				}
				if v, ok := mMap["fit-max-tokens"]; ok {
					b := jsonToBool(v)
					form.FitMaxTokens = &b
				}
				if v, ok := mMap["stall-seconds"]; ok && form.StallSeconds == "" {
					form.StallSeconds = jsonToString(v)
				}
			} else if matchedFile != "" {
				ov := ModelOverride{}
				if v, ok := mMap["alias"].(string); ok {
					ov.Alias = v
				}
				if v, ok := mMap["max-context"]; ok {
					ov.MaxContext = jsonToInt(v, 0)
				}
				if v, ok := mMap["kv"]; ok {
					kvStr := jsonToString(v)
					if strings.EqualFold(kvStr, "q4_0") {
						kvStr = "nvfp4"
					}
					ov.KV = kvStr
				}
				if v, ok := mMap["max-running"]; ok {
					ov.Slots = jsonToInt(v, 0)
				}
				if v, ok := mMap["vision"]; ok {
					ov.Vision = jsonToString(v)
				}
				if v, ok := mMap["ple-io"]; ok {
					ov.PLE = jsonToString(v)
				}
				if v, ok := mMap["drafter"]; ok {
					ov.Drafter = jsonToString(v)
				}
				if v, ok := mMap["spec"]; ok {
					ov.Spec = jsonToString(v)
				}
				if v, ok := mMap["gpu"]; ok {
					ov.GPU = jsonToString(v)
				}
				if v, ok := mMap["gpu-mode"]; ok {
					ov.GPUMode = jsonToString(v)
				}
				if v, ok := mMap["gpu-share"]; ok {
					ov.GPUShare = jsonToString(v)
				}
				if v, ok := mMap["stall-seconds"]; ok {
					ov.StallSeconds = jsonToString(v)
				}
				if v, ok := mMap["idle-unload"]; ok {
					ov.IdleUnload = jsonToInt(v, 0)
				}
				if v, ok := mMap["temperature"]; ok {
					ov.Temperature = jsonToString(v)
				}
				if v, ok := mMap["reasoning-effort"]; ok {
					ov.ReasoningEffort = jsonToString(v)
				}
				form.ModelOverrides[matchedFile] = ov
			}
		}
	}

	return form, nil
}

func applyAdapterSpecToForm(form *ServerConfigForm, raw interface{}) {
	if list, ok := raw.([]interface{}); ok {
		if len(list) == 0 {
			return
		}
		raw = list[0]
	}
	switch t := raw.(type) {
	case string:
		if s := strings.TrimSpace(t); s != "" {
			form.Adapter = s
		}
	case map[string]interface{}:
		if f, ok := t["file"].(string); ok && strings.TrimSpace(f) != "" {
			form.Adapter = strings.TrimSpace(f)
		}
		if s, ok := t["scale"]; ok {
			form.AdapterScale = jsonToString(s)
		}
		if l, ok := t["layers"]; ok {
			form.AdapterLayers = strings.Join(strings.Fields(strings.ReplaceAll(jsonToString(l), ",", " ")), " ")
		}
		if m, ok := t["mode"].(string); ok {
			form.AdapterMode = strings.ToLower(strings.TrimSpace(m))
		}
		if d, ok := t["decode-only"].(bool); ok {
			form.AdapterDecodeOnly = d
		}
	}
}
