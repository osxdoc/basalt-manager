package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"syscall"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

func (a *App) findPythonExe() string {
	venvPy := filepath.Join(a.basaltDir, ".venv", "Scripts", "python.exe")
	if info, err := os.Stat(venvPy); err == nil && !info.IsDir() {
		return venvPy
	}
	if p, err := exec.LookPath("python.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("python"); err == nil {
		return p
	}
	return "python"
}

const (
	createNewProcessGroup = 0x00000200
	ctrlBreakEvent        = 1
)

var generateConsoleCtrlEvent = kernel32.NewProc("GenerateConsoleCtrlEvent")

func killProcessTree(cmd *exec.Cmd) {
	if cmd == nil || cmd.Process == nil {
		return
	}
	pid := cmd.Process.Pid
	killCmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	killCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = killCmd.Run()
	_ = cmd.Process.Kill()
}

func sendCtrlBreak(pid int) {
	if pid <= 0 {
		return
	}
	_, _, _ = generateConsoleCtrlEvent.Call(uintptr(ctrlBreakEvent), uintptr(pid))
}

func randomAPIKey() string {
	b := make([]byte, 20)
	_, _ = rand.Read(b)
	return "bslt-" + hex.EncodeToString(b)
}

func splitCLIArgs(input string) []string {
	var args []string
	var cur strings.Builder
	inQuote := rune(0)
	for _, r := range input {
		switch {
		case inQuote != 0:
			if r == inQuote {
				inQuote = 0
			} else {
				cur.WriteRune(r)
			}
		case r == '"' || r == '\'':
			inQuote = r
		case r == ' ' || r == '\t':
			if cur.Len() > 0 {
				args = append(args, cur.String())
				cur.Reset()
			}
		default:
			cur.WriteRune(r)
		}
	}
	if cur.Len() > 0 {
		args = append(args, cur.String())
	}
	return args
}

func resolvePLEMode(m LocalModel, requested string, hw HardwareInfo) string {
	req := strings.TrimSpace(requested)
	if req == "ram" || req == "direct" {
		return req
	}
	// Auto:
	// - Qwen4-35B-A3B STQ (~26.6 GB, ~11.4 GiB experts + 10.7 GiB PLE): fits in >= 32 GB RAM.
	// - Qwen4-35B-A3B IQ4_NL (~34.4 GB): keep in RAM when >= 48 GB RAM is present.
	// - Qwen4-35B-A3B Q8_0 PLE (~44.6 GB, ~21 GiB PLE): needs >= 64 GB RAM.
	// - DeepSeek-V4.1-Flash (~121 GiB experts + ~139 GiB Engram): needs >= 256 GB RAM.
	// - Hy4-flash (~78 GiB experts + ~59 GiB Engram): needs >= 192 GB RAM.
	ramGB := nominalRAMGB(hw.RAMTotalGB)
	n := strings.ToLower(m.Alias + " " + m.FileName)
	if isQwen4_35B(m.ModelName, m.FileName) {
		isLargeQ8PLE := strings.Contains(n, "ple-q8") || strings.Contains(n, "ple_q8") || (m.SizeGB > 40.0 && m.SizeGB <= 46.5)
		if isLargeQ8PLE {
			if ramGB >= 64 {
				return "ram"
			}
			return "direct"
		}
		if m.SizeGB > 0 && m.SizeGB <= 28.0 && ramGB >= 32 {
			return "ram"
		}
		if m.SizeGB <= 40.0 && ramGB >= 48 {
			return "ram"
		}
	}
	if m.Arch == "deepseek41" {
		if ramGB >= 256 {
			return "ram"
		}
		return "direct"
	}
	if m.Arch == "hy4flash" {
		if ramGB >= 192 {
			return "ram"
		}
		return "direct"
	}
	if ramGB >= 128 {
		return "ram"
	}
	return "direct"
}

func learnedProfileRelPath(basaltDir, cfgParent, fileName string) string {
	stem := strings.TrimSuffix(filepath.Base(fileName), filepath.Ext(fileName))
	var clean strings.Builder
	for _, r := range stem {
		if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
			clean.WriteRune(r)
		} else {
			clean.WriteByte('_')
		}
	}
	absProf := filepath.Join(basaltDir, "data", "profiles", "learned-"+clean.String()+".prof")
	if rel, err := filepath.Rel(cfgParent, absProf); err == nil {
		return filepath.ToSlash(rel)
	}
	return filepath.ToSlash(absProf)
}

func isMultiGPUSpec(gpu string) bool {
	g := strings.ToLower(strings.TrimSpace(gpu))
	return g == "all" || strings.Contains(g, ",")
}

func parseOptInt(s string) (int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	v, err := strconv.Atoi(s)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseOptFloat(s string) (float64, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0, false
	}
	s = strings.ReplaceAll(s, ",", ".")
	v, err := strconv.ParseFloat(s, 64)
	if err != nil {
		return 0, false
	}
	return v, true
}

func parseOptBoolOrNum(s string) (interface{}, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	low := strings.ToLower(s)
	if low == "true" || low == "on" || low == "yes" {
		return true, true
	}
	if low == "false" || low == "off" || low == "no" {
		return nil, false
	}
	if low == "all" || low == "auto" {
		return low, true
	}
	if iv, err := strconv.Atoi(s); err == nil {
		return iv, true
	}
	if fv, err := strconv.ParseFloat(strings.ReplaceAll(s, ",", "."), 64); err == nil {
		return fv, true
	}
	return s, true
}

func parsePeerReserveMiB(s string) (interface{}, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	parts := strings.Split(s, ",")
	var vals []int
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		v, err := strconv.Atoi(p)
		if err != nil || v < 0 {
			return nil, false
		}
		vals = append(vals, v)
	}
	if len(vals) == 0 {
		return nil, false
	}
	if len(vals) == 1 {
		return vals[0], true
	}
	return vals, true
}

func parseCSVList(s string) []string {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil
	}
	parts := strings.Split(s, ",")
	var out []string
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p != "" {
			out = append(out, p)
		}
	}
	return out
}

func parseKVPoolValue(s string) (interface{}, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	low := strings.ToLower(s)
	switch low {
	case "on", "true", "auto":
		return nil, false
	case "full", "off", "false":
		// Basalt v0.8.0 replaced --kv-pool off / false with --kv-pool full
		return "full", true
	}
	if iv, err := strconv.Atoi(s); err == nil && iv > 0 {
		return iv, true
	}
	// Accept shorthand like 300k, 32K, 1M
	if len(s) >= 2 {
		suffix := s[len(s)-1]
		if suffix == 'k' || suffix == 'K' || suffix == 'm' || suffix == 'M' {
			if iv, err := strconv.Atoi(s[:len(s)-1]); err == nil && iv > 0 {
				return s, true
			}
		}
	}
	return nil, false
}

func findUVExe() string {
	if p, err := exec.LookPath("uv.exe"); err == nil {
		return p
	}
	if p, err := exec.LookPath("uv"); err == nil {
		return p
	}
	localApp := os.Getenv("LOCALAPPDATA")
	if localApp != "" {
		candidates := []string{
			filepath.Join(localApp, "Programs", "uv", "uv.exe"),
			filepath.Join(localApp, "Microsoft", "WinGet", "Links", "uv.exe"),
		}
		// winget may only add this folder to PATH, which a running manager does not see
		pkgs, _ := filepath.Glob(filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "astral-sh.uv_*", "uv.exe"))
		pkgsNested, _ := filepath.Glob(filepath.Join(localApp, "Microsoft", "WinGet", "Packages", "astral-sh.uv_*", "*", "uv.exe"))
		candidates = append(candidates, pkgs...)
		candidates = append(candidates, pkgsNested...)
		for _, c := range candidates {
			if fileExists(c) {
				return c
			}
		}
	}
	if home, err := os.UserHomeDir(); err == nil && home != "" {
		for _, c := range []string{
			filepath.Join(home, ".local", "bin", "uv.exe"),
			filepath.Join(home, ".cargo", "bin", "uv.exe"),
		} {
			if fileExists(c) {
				return c
			}
		}
	}
	return ""
}
func parseIntPair(s string) ([]int, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return nil, false
	}
	repl := strings.NewReplacer(",", " ", "-", " ", ":", " ")
	fields := strings.Fields(repl.Replace(s))
	if len(fields) != 2 {
		return nil, false
	}
	a, err1 := strconv.Atoi(fields[0])
	b, err2 := strconv.Atoi(fields[1])
	if err1 != nil || err2 != nil {
		return nil, false
	}
	return []int{a, b}, true
}

func (a *App) buildConfigMap(form ServerConfigForm, configTargetPath string) (map[string]interface{}, error) {
	a.mu.RLock()
	modelsCopy := make([]LocalModel, len(a.localModels))
	copy(modelsCopy, a.localModels)
	hw := a.hwInfo
	fitOverrides := make(map[string]map[string]interface{}, len(a.state.FitOverrides))
	for k, v := range a.state.FitOverrides {
		fitOverrides[k] = v
	}
	overrides := make(map[string]map[string]interface{}, len(a.state.ProbeOverrides))
	for k, v := range a.state.ProbeOverrides {
		cp := make(map[string]interface{}, len(v))
		for pk, pv := range v {
			cp[pk] = pv
		}
		overrides[k] = cp
	}
	a.mu.RUnlock()

	selectedSet := make(map[string]bool, len(form.SelectedModelPaths))
	for _, p := range form.SelectedModelPaths {
		selectedSet[strings.ToLower(filepath.Clean(p))] = true
	}

	var selected []LocalModel
	for _, m := range modelsCopy {
		if selectedSet[strings.ToLower(filepath.Clean(m.Path))] {
			selected = append(selected, m)
		}
	}
	if len(selected) == 0 {
		return nil, errors.New(tr("Please choose at least one local .basalt model.", "Bitte mindestens ein lokales .basalt Modell auswählen."))
	}

	clamp := func(v, def, minVal int) int {
		if v == 0 && def > 0 && minVal > 0 {
			return def
		}
		if v < minVal {
			return minVal
		}
		return v
	}

	reqCtx := clamp(form.MaxContext, 131072, 1024)
	reqKV := strings.TrimSpace(form.KV)
	if reqKV == "" {
		reqKV = "auto"
	}
	reqSlots := clamp(form.Slots, 1, 1)
	if reqSlots > 64 {
		reqSlots = 64
	}
	reqVision := strings.TrimSpace(form.Vision)
	if reqVision == "" {
		reqVision = "dynamic"
	}
	reqPLE := strings.TrimSpace(form.PLE)
	if reqPLE == "" {
		reqPLE = "auto"
	}
	reqDrafter := strings.TrimSpace(form.Drafter)
	if reqDrafter == "" {
		reqDrafter = "auto"
	}
	idleUnload := form.IdleUnload
	if idleUnload < 0 {
		idleUnload = 0
	}
	port := clamp(form.Port, 8080, 1)
	vramRes := form.VRAMReserveMiB
	if vramRes < 0 {
		vramRes = 0
	}
	ramRes := form.RAMReserveMiB
	if ramRes < 0 {
		ramRes = 0
	}
	cacheRAM := form.CacheRAMMiB
	if cacheRAM < 0 {
		cacheRAM = 0
	}
	cacheDisk := form.CacheDiskMiB
	if cacheDisk < 0 {
		cacheDisk = 0
	}
	preferCompact := form.Preset == "light"

	gpuVal := strings.TrimSpace(form.GPU)
	if gpuVal == "" {
		gpuVal = "0"
	}
	gpuMode := strings.ToLower(strings.TrimSpace(form.GPUMode))
	gpuShare := strings.TrimSpace(form.GPUShare)

	fitMaxTokens := true
	if form.FitMaxTokens != nil {
		fitMaxTokens = *form.FitMaxTokens
	}
	explicitStall, hasExplicitStall := parseOptInt(form.StallSeconds)
	explicitSpec, hasExplicitSpec := parseOptInt(form.Spec)
	explicitPoolWorkers := strings.TrimSpace(form.PoolWorkers) != ""
	explicitPrefillCPU := strings.TrimSpace(form.PrefillCPUShare) != ""
	explicitAdaptEvery := strings.TrimSpace(form.AdaptEvery) != ""
	explicitAdaptSwaps := strings.TrimSpace(form.AdaptSwaps) != ""
	explicitAdaptDecay := strings.TrimSpace(form.AdaptDecay) != ""

	cfgParent := filepath.Dir(configTargetPath)
	if abs, err := filepath.Abs(cfgParent); err == nil {
		cfgParent = abs
	}

	usedAliases := make(map[string]bool)
	modelsCfg := make([]map[string]interface{}, 0, len(selected))

	for _, m := range selected {
		absModel, err := filepath.Abs(m.Path)
		if err != nil {
			absModel = m.Path
		}
		relModel := absModel
		if rel, err := filepath.Rel(cfgParent, absModel); err == nil {
			relModel = filepath.ToSlash(rel)
		}

		// Check optional per-model override (Multi-Model Router fine-tuning)
		var ov ModelOverride
		hasOv := false
		if form.ModelOverrides != nil {
			if found, ok := form.ModelOverrides[m.FileName]; ok {
				ov = found
				hasOv = true
			} else if found, ok := form.ModelOverrides[m.Path]; ok {
				ov = found
				hasOv = true
			}
		}

		alias := m.Alias
		if hasOv && strings.TrimSpace(ov.Alias) != "" {
			alias = strings.TrimSpace(ov.Alias)
		}
		if usedAliases[alias] {
			alias = strings.TrimSuffix(m.FileName, filepath.Ext(m.FileName))
		}
		usedAliases[alias] = true

		ctxVal := reqCtx
		if hasOv && ov.MaxContext >= 1024 {
			ctxVal = ov.MaxContext
		}
		if m.MaxContextCap > 0 && ctxVal > m.MaxContextCap && strings.TrimSpace(form.RopeScaling) == "" {
			ctxVal = m.MaxContextCap
		}

		mSpeedMode := "balanced"
		if hasOv {
			mSpeedMode = normalizeSpeedMode(ov.SpeedMode)
		}
		mKVReq := reqKV
		if hasOv && strings.TrimSpace(ov.KV) != "" {
			mKVReq = strings.TrimSpace(ov.KV)
		}
		kvCompact := preferCompact || mSpeedMode == "fast" || mSpeedMode == "max"

		mGPU := gpuVal
		mGPUMode := gpuMode
		mGPUShare := gpuShare
		if hasOv && strings.TrimSpace(ov.GPU) != "" {
			mGPU = strings.TrimSpace(ov.GPU)
		}
		if hasOv && strings.TrimSpace(ov.GPUMode) != "" {
			mGPUMode = strings.ToLower(strings.TrimSpace(ov.GPUMode))
		}
		if hasOv && strings.TrimSpace(ov.GPUShare) != "" {
			mGPUShare = strings.TrimSpace(ov.GPUShare)
		}
		mMultiGPU := isMultiGPUSpec(mGPU)

		mPLE := reqPLE
		if hasOv && strings.TrimSpace(ov.PLE) != "" {
			mPLE = strings.TrimSpace(ov.PLE)
		}
		mDrafter := reqDrafter
		if hasOv && strings.TrimSpace(ov.Drafter) != "" {
			mDrafter = strings.TrimSpace(ov.Drafter)
		}
		mSpecVal, mHasSpec := explicitSpec, hasExplicitSpec
		if hasOv && strings.TrimSpace(ov.Spec) != "" {
			if sv, ok := parseOptInt(ov.Spec); ok && sv >= 0 {
				mSpecVal, mHasSpec = sv, true
			}
		}
		mVision := reqVision
		if hasOv && strings.TrimSpace(ov.Vision) != "" {
			mVision = strings.TrimSpace(ov.Vision)
		}
		mSlots := reqSlots
		if hasOv && ov.Slots >= 1 {
			mSlots = ov.Slots
			if mSlots > 64 {
				mSlots = 64
			}
		}
		mIdleUnload := idleUnload
		if hasOv && ov.IdleUnload > 0 {
			mIdleUnload = ov.IdleUnload
		}

		mForKV := m
		if mSlots > 1 && m.SupportsMultiSlot && m.PlanSummary != nil {
			specForPlan := m.SpecDefault
			if mDrafter == "off" {
				specForPlan = 0
			} else if mHasSpec {
				specForPlan = mSpecVal
			}
			mVis := m.SupportsVision && !strings.EqualFold(mVision, "off")
			if sLimits := a.cachedSlotLimits(m.FileName, mSlots, mVis, specForPlan, mGPU); len(sLimits) > 0 {
				cp := *m.PlanSummary
				cp.LargestContext = sLimits
				mForKV.PlanSummary = &cp
			}
		}
		kvVal, _ := mForKV.BestKVForContext(mKVReq, kvCompact, ctxVal)

		entry := map[string]interface{}{
			"alias":       alias,
			"model":       relModel,
			"gpu":         mGPU,
			"max-context": ctxVal,
			"kv":          kvVal,
		}
		if fitMaxTokens {
			entry["fit-max-tokens"] = true
		}
		if mMultiGPU && mGPUMode != "" {
			entry["gpu-mode"], _ = gpuModeFor(m, mGPUMode)
		}
		oneSlotOnly := tensorOneSlot(m, writtenGPUMode(m, form))
		if mMultiGPU && mGPUShare != "" {
			entry["gpu-share"] = mGPUShare
		}
		if m.SupportsPLE {
			entry["ple-io"] = resolvePLEMode(m, mPLE, hw)
		}
		if hasOv && strings.TrimSpace(ov.StallSeconds) != "" {
			if sv, ok := parseOptInt(ov.StallSeconds); ok && sv >= 0 {
				entry["stall-seconds"] = sv
			}
		} else if !hasExplicitStall && m.SizeGB >= 65.0 {
			// Prevent premature 60s stall watchdog during long prompt reads with SSD-backed experts/tables
			entry["stall-seconds"] = 180
		}
		if mDrafter == "off" {
			entry["spec"] = 0
		} else {
			if (mDrafter == "dflash2" || mDrafter == "mtp") && m.SupportsDrafterChoice {
				entry["drafter"] = mDrafter
			} else if mDrafter == "dmtp" && m.Arch == "qwen4exp" {
				if d, _ := drafterFor(m, form, "dmtp"); d != "" {
					entry["drafter"] = d
				}
			}
			if mHasSpec && mSpecVal >= 0 {
				entry["spec"] = mSpecVal
			}
		}
		if v, _ := visionFor(m, mVision); v != "" {
			entry["vision"] = v
			if v != "dynamic" && strings.TrimSpace(form.VisionExe) != "" {
				entry["vision-exe"] = strings.TrimSpace(form.VisionExe)
			}
		}
		if m.SupportsMultiSlot && mSlots > 1 && !oneSlotOnly {
			entry["max-running"] = mSlots
		}
		if v, ok, _ := kvResidentFor(m, form); ok {
			entry["kv-resident"] = v
		}
		if v, ok, _ := adapterFor(m, form); ok {
			entry["adapter"] = v
		}
		if dir, _ := kvDiskFor(m, form); dir != "" {
			entry["kv-disk"] = dir
			// The engine refuses conversation parking beside it.
			entry["conversation-cache-mib"] = 0
			entry["conversation-cache-disk-mib"] = 0
		}
		if kvPoolVal, ok, _ := kvPoolFor(m, form.KVPool); ok {
			limit, limited := fitKVLimitFor(fitOverrides, m.FileName)
			if !limited || kvFloorTokens(kvPoolVal, ctxVal, effectiveSlots(m, mSlots)) <= limit {
				entry["kv-pool"] = kvPoolVal
			}
		}
		if mIdleUnload > 0 {
			entry["idle-unload"] = mIdleUnload
		}
		if hasOv && strings.TrimSpace(ov.Temperature) != "" {
			if tv, ok := parseOptFloat(ov.Temperature); ok && tv >= 0 {
				entry["temperature"] = tv
			}
		}
		if hasOv && strings.TrimSpace(ov.ReasoningEffort) != "" {
			reVal := strings.ToLower(strings.TrimSpace(ov.ReasoningEffort))
			if reVal != "auto" {
				entry["reasoning-effort"] = reVal
			}
		}

		// Per-model speed profile (validated against data/flags.toml per arch)
		if mSpeedMode == "fast" || mSpeedMode == "max" {
			if strings.TrimSpace(form.RoutePrior) == "" {
				switch m.Arch {
				case "deepseek41":
					entry["route-prior"] = 0.1
				case "hy4flash":
					entry["route-prior"] = 0.01
				case "ernie55":
					entry["route-prior"] = 0.05
				}
			}
		}
		if mSpeedMode == "max" {
			if m.SupportsRelaxedDraft && strings.TrimSpace(form.RelaxedDrafting) == "" {
				entry["relaxed-drafting"] = 0.5
			}
			if strings.TrimSpace(form.RouteTailSkip) == "" {
				switch m.Arch {
				case "qwen4exp":
					// Only useful when some experts sit outside VRAM.
					if m.PlanSummary == nil || m.PlanSummary.TotalExperts == 0 || m.PlanSummary.VRAMShare < 0.99 {
						entry["route-tail-skip"] = 9
					}
				case "deepseek41":
					entry["route-tail-skip"] = 5
				}
			}
		}
		if hasOv && ov.LearnProfile && m.SupportsProfileSave && hasSpilledExperts(m) && strings.TrimSpace(form.ExpertProfileSave) == "" {
			entry["expert-profile-save"] = learnedProfileRelPath(a.basaltDir, cfgParent, m.FileName)
		}

		// Merge saved basalt-probe overrides for this model (unless explicitly overridden in form)
		probeVals := overrides[m.FileName]
		if probeVals == nil {
			probeVals = overrides[m.Path]
		}
		for pk, pv := range probeVals {
			if (pk == "adapt-every" || pk == "adapt-swaps" || pk == "adapt-decay" || pk == "prefill-cpu-share") && m.Arch != "qwen4exp" {
				continue
			}
			if (pk == "pool-workers" && explicitPoolWorkers) ||
				(pk == "prefill-cpu-share" && explicitPrefillCPU) ||
				(pk == "adapt-every" && explicitAdaptEvery) ||
				(pk == "adapt-swaps" && explicitAdaptSwaps) ||
				(pk == "adapt-decay" && explicitAdaptDecay) {
				continue
			}
			entry[pk] = pv
		}

		// Learned from test run (supersedes legacy basalt-probe overrides unless set in form)
		if !explicitPoolWorkers {
			if pw, ok := learnedPoolWorkersFor(fitOverrides, m.FileName); ok {
				entry["pool-workers"] = pw
			}
		}
		if m.Arch == "qwen4exp" && !explicitPrefillCPU {
			if pcs, ok := learnedPrefillCPUShareFor(fitOverrides, m.FileName); ok {
				entry["prefill-cpu-share"] = pcs
			}
		}
		if m.Arch == "qwen4exp" && !explicitAdaptSwaps {
			if as, ok := learnedAdaptSwapsFor(fitOverrides, m.FileName); ok {
				entry["adapt-swaps"] = as
			}
		}

		// Learned on this machine: fewer card experts so the prompt path has room
		if learned, ok := learnedExpertCacheFor(fitOverrides, m.FileName); ok {
			cur, isCount := parseOptInt(strings.TrimSpace(form.ExpertCache))
			if !isCount || cur <= 0 || learned < cur {
				entry["expert-cache"] = learned
			}
		}
		// Learned on this machine: a RAM budget that fits beside everything else
		if learned, ok := learnedBudgetFor(fitOverrides, m.FileName); ok {
			entry["resident-budget-gib"] = learned
		}
		// Stored for this model: its own RAM reserve, so a preset cannot undo it
		if v, ok := fitRAMReserveFor(fitOverrides, m.FileName); ok {
			entry["ram-reserve-mib"] = v
		}

		modelsCfg = append(modelsCfg, entry)
	}

	// ---- Engine block (shared across models; Basalt skips unsupported engine flags per model) ----
	engineCfg := map[string]interface{}{
		"ram-reserve-mib": ramRes,
	}
	if vramRes > 0 {
		engineCfg["vram-reserve-mib"] = vramRes
	}
	switch strings.ToLower(strings.TrimSpace(form.ExpertMode)) {
	case "", "resident":
		engineCfg["resident-experts"] = true
	case "mmap":
		engineCfg["mmap-experts"] = true
	case "mmap-cpu":
		engineCfg["mmap-experts"] = true
		engineCfg["resident-cpu-experts"] = true
	case "auto":
		// let Basalt pick automatically
	}
	if form.VRAMElastic {
		engineCfg["vram-elastic"] = true
		if v, ok := parseOptInt(form.VRAMSegmentMiB); ok && v >= 64 {
			engineCfg["vram-segment-mib"] = v
		}
	}

	// Multi-GPU & CPU Pool
	if v, ok := parsePeerReserveMiB(form.PeerReserveMiB); ok {
		engineCfg["peer-reserve-mib"] = v
	}
	if form.PeerExclusive {
		engineCfg["peer-exclusive"] = true
	}
	if v, ok := parseOptInt(form.PeerAdaptSwaps); ok && v >= 0 {
		engineCfg["peer-adapt-swaps"] = v
	}
	if form.NoPromptSplit {
		engineCfg["no-prompt-split"] = true
	}
	if v, ok := parseOptInt(form.PoolWorkers); ok && v > 0 {
		engineCfg["pool-workers"] = v
	}
	if s := strings.TrimSpace(form.PoolAffinity); s != "" {
		engineCfg["pool-affinity"] = s
	}

	// Reasoning, Thinking & Script Guard
	if s := strings.ToLower(strings.TrimSpace(form.ReasoningEffort)); s != "" && s != "auto" {
		engineCfg["reasoning-effort"] = s
	}
	if form.Terse {
		engineCfg["terse"] = true
	}
	if v, ok := parseOptInt(form.ReasoningBudgetTokens); ok && v >= 0 {
		engineCfg["reasoning-budget-tokens"] = v
	}
	if s := strings.ToLower(strings.TrimSpace(form.ReasoningWrapUp)); s == "model" || s == "bare" {
		engineCfg["reasoning-wrap-up"] = s
	}
	if v, ok := parseOptInt(form.ThinkingLoopTokens); ok && v >= 0 {
		engineCfg["thinking-loop-tokens"] = v
	}
	if v, ok := parseOptInt(form.ThinkingMaxCodeblocks); ok && v >= 0 {
		engineCfg["thinking-max-codeblocks"] = v
	}
	if s := strings.TrimSpace(form.AnswerRoom); s != "" {
		if strings.EqualFold(s, "auto") {
			engineCfg["answer-room"] = "auto"
		} else if v, ok := parseOptInt(s); ok && v >= 0 {
			engineCfg["answer-room"] = v
		}
	}
	if s := strings.ToLower(strings.TrimSpace(form.ScriptFilter)); s != "" && s != "off" {
		engineCfg["script-filter"] = s
	}

	// Base Sampling & Grammar (MODEL_OPTIONS -> valid in engine)
	if strings.ToLower(strings.TrimSpace(form.Grammar)) == "off" {
		engineCfg["grammar"] = false
	}
	if v, ok := parseOptFloat(form.Temperature); ok && v >= 0 {
		engineCfg["temperature"] = v
	}
	if v, ok := parseOptFloat(form.TopP); ok && v > 0 && v <= 1 {
		engineCfg["top-p"] = v
	}
	if v, ok := parseOptInt(form.TopK); ok && v >= -1 {
		engineCfg["top-k"] = v
	}
	if v, ok := parseOptFloat(form.MinP); ok && v >= 0 && v <= 1 {
		engineCfg["min-p"] = v
	}
	if v, ok := parseOptFloat(form.PresencePenalty); ok {
		engineCfg["presence-penalty"] = v
	}
	if v, ok := parseOptFloat(form.FrequencyPenalty); ok {
		engineCfg["frequency-penalty"] = v
	}
	if v, ok := parseOptFloat(form.RepetitionPenalty); ok && v > 0 {
		engineCfg["repetition-penalty"] = v
	}
	if v, ok := parseOptInt(form.PenaltyLastN); ok && v >= 0 && v <= 4096 {
		engineCfg["penalty-last-n"] = v
	}
	if v, ok := parseOptInt(form.Seed); ok {
		engineCfg["seed"] = v
	}

	// RoPE / YaRN (kv-resident is written per model via kvResidentFor)
	if s := strings.ToLower(strings.TrimSpace(form.RopeScaling)); s != "" && s != "auto" {
		engineCfg["rope-scaling"] = s
	}
	if v, ok := parseOptFloat(form.RopeScale); ok && v > 0 {
		engineCfg["rope-scale"] = v
	}
	if v, ok := parseOptFloat(form.RopeFreqBase); ok && v > 0 {
		engineCfg["rope-freq-base"] = v
	}
	if v, ok := parseOptFloat(form.RopeFreqScale); ok && v > 0 {
		engineCfg["rope-freq-scale"] = v
	}
	if v, ok := parseOptInt(form.YarnOrigCtx); ok && v > 0 {
		engineCfg["yarn-orig-ctx"] = v
	}
	if v, ok := parseOptFloat(form.YarnExtFactor); ok {
		engineCfg["yarn-ext-factor"] = v
	}
	if v, ok := parseOptFloat(form.YarnAttnFactor); ok {
		engineCfg["yarn-attn-factor"] = v
	}
	if v, ok := parseOptFloat(form.YarnBetaFast); ok {
		engineCfg["yarn-beta-fast"] = v
	}
	if v, ok := parseOptFloat(form.YarnBetaSlow); ok {
		engineCfg["yarn-beta-slow"] = v
	}

	// Expert Cache, PLE, Adaptive & Prefill
	if v, ok := parseOptFloat(form.ResidentBudgetGiB); ok && v > 0 {
		engineCfg["resident-budget-gib"] = v
	}
	if s := strings.TrimSpace(form.ExpertCache); s != "" && !strings.EqualFold(s, "auto") {
		if v, ok := parseOptInt(s); ok && v >= 0 {
			engineCfg["expert-cache"] = v
		} else {
			engineCfg["expert-cache"] = s
		}
	}
	if s := strings.TrimSpace(form.ExpertProfile); s != "" {
		engineCfg["expert-profile"] = s
	}
	if s := strings.TrimSpace(form.ExpertProfileSave); s != "" {
		engineCfg["expert-profile-save"] = s
	}
	if v, ok := parseOptInt(form.ExpertProfileSaveEvery); ok && v >= 0 {
		engineCfg["expert-profile-save-every"] = v
	}
	if s := strings.TrimSpace(form.SharedExpertArena); s != "" {
		engineCfg["shared-expert-arena"] = s
	}
	if v, ok := parseOptInt(form.PLERowCache); ok && v >= 0 {
		engineCfg["ple-row-cache"] = v
	}
	if v, ok := parseOptInt(form.PLEInflight); ok && v >= 1 {
		engineCfg["ple-inflight"] = v
	}
	if v, ok := parseOptInt(form.AdaptEvery); ok && v >= 0 {
		engineCfg["adapt-every"] = v
	}
	if v, ok := parseOptInt(form.AdaptSwaps); ok && v >= 0 {
		engineCfg["adapt-swaps"] = v
	}
	if v, ok := parseOptFloat(form.AdaptDecay); ok && v > 0 {
		engineCfg["adapt-decay"] = v
	}
	if s := strings.TrimSpace(form.Prefill); s != "" && !strings.EqualFold(s, "auto") {
		if v, ok := parseOptInt(s); ok && v > 0 {
			engineCfg["prefill"] = v
		} else {
			engineCfg["prefill"] = s
		}
	}
	if v, ok := parseOptFloat(form.PrefillCPUShare); ok && v >= 0 && v <= 1 {
		engineCfg["prefill-cpu-share"] = v
	}
	if v, ok := parseOptInt(form.ShortRead); ok && v >= 0 {
		engineCfg["short-read"] = v
	}
	if form.NoPromptSkip {
		engineCfg["no-prompt-skip"] = true
	}

	// Drafting & Speculation
	if v, ok := parseOptInt(form.SuffixDraft); ok && v >= 0 {
		engineCfg["suffix-draft"] = v
	}
	if v, ok := parseOptInt(form.MTPMaxT); ok && v >= 0 {
		engineCfg["mtp-max-t"] = v
	}
	if v, ok := parseOptInt(form.MTPWindow); ok && v >= 0 {
		engineCfg["mtp-window"] = v
	}
	if s := strings.TrimSpace(form.DMTPWeights); s != "" {
		engineCfg["dmtp-weights"] = s
	}
	if v, ok := parseOptInt(form.DraftExperts); ok && v >= 0 {
		engineCfg["draft-experts"] = v
	}
	if s := strings.TrimSpace(form.DraftVocab); s != "" {
		engineCfg["draft-vocab"] = s
	}
	if v, ok := parseOptBoolOrNum(form.RelaxedDrafting); ok {
		engineCfg["relaxed-drafting"] = v
	}
	if v, ok := parseOptBoolOrNum(form.RouteTailSkip); ok {
		engineCfg["route-tail-skip"] = v
	}
	if v, ok := parseOptBoolOrNum(form.RoutePrior); ok {
		engineCfg["route-prior"] = v
	}

	// Conversation Cache & Checkpoints
	if cacheRAM > 0 {
		engineCfg["conversation-cache-mib"] = cacheRAM
	}
	if cacheDisk > 0 {
		engineCfg["conversation-cache-disk-mib"] = cacheDisk
	}
	if v, ok := parseOptInt(form.ConvIdleSeconds); ok && v > 0 {
		engineCfg["conversation-idle-seconds"] = v
	}
	if s := strings.ToLower(strings.TrimSpace(form.ConvCacheEviction)); s == "lru" || s == "value" {
		engineCfg["conversation-cache-eviction"] = s
	}
	if s := strings.ToLower(strings.TrimSpace(form.ConvCacheParkMode)); s == "auto" || s == "stream" || s == "image" {
		engineCfg["conversation-cache-park-mode"] = s
	}
	if s := strings.ToLower(strings.TrimSpace(form.ConvCachePageLock)); s == "on" || s == "off" {
		engineCfg["conversation-cache-page-lock"] = s
	}
	if v, ok := parseOptInt(form.ConvCacheSlots); ok && v >= 0 {
		engineCfg["conversation-cache-slots"] = v
	}
	if v, ok := parseOptInt(form.ConvCacheMinFreeMiB); ok && v >= 0 {
		engineCfg["conversation-cache-min-free-mib"] = v
	}
	if v, ok := parseOptInt(form.ConvCacheMinTokens); ok && v >= 0 {
		engineCfg["conversation-cache-min-tokens"] = v
	}
	if v, ok := parseOptInt(form.ConvCachePrefaultMiB); ok && v > 0 {
		engineCfg["conversation-cache-prefault-mib"] = v
	}
	if v, ok := parseOptInt(form.ConvCacheDiskQueueMiB); ok && v > 0 {
		engineCfg["conversation-cache-disk-queue-mib"] = v
	}
	if v, ok := parseOptInt(form.ConvCacheDiskMinTokens); ok && v >= 0 {
		engineCfg["conversation-cache-disk-min-tokens"] = v
	}
	if s := strings.TrimSpace(form.ConvCacheDir); s != "" {
		engineCfg["conversation-cache-dir"] = s
	}
	if v, ok := parseOptInt(form.PromptCache); ok && v >= 0 {
		engineCfg["prompt-cache"] = v
	}
	if v, ok := parseOptInt(form.CheckpointPoolMiB); ok && v >= 0 {
		engineCfg["checkpoint-pool-mib"] = v
	}
	if v, ok := parseOptInt(form.PromptCacheEvery); ok && v >= 0 {
		engineCfg["prompt-cache-every"] = v
	}
	if form.LateEditCheckpoint {
		engineCfg["late-edit-checkpoint"] = true
	}
	if v, ok := parseOptInt(form.PromptCacheRoot); ok && v >= 0 {
		engineCfg["prompt-cache-root"] = v
	}
	if v, ok := parseOptInt(form.TurnToken); ok && v >= 0 {
		engineCfg["turn-token"] = v
	}
	if v, ok := parseOptInt(form.TailRoleToken); ok {
		engineCfg["tail-role-token"] = v
	}

	// Media / Misc MODEL_OPTIONS & Stalled requests
	if form.MediaCache {
		engineCfg["media-cache"] = true
	}
	if v, ok := parseOptInt(form.VisionCacheMiB); ok && v >= 0 {
		engineCfg["vision-cache-mib"] = v
	}
	if v, ok := parseOptInt(form.VideoMaxTokens); ok && v >= 64 && v <= 262144 {
		engineCfg["video-max-tokens"] = v
	}
	if v, ok := parseOptInt(form.MinFreeVRAMMiB); ok && v > 0 {
		engineCfg["min-free-vram-mib"] = v
	}
	if v, ok := parseOptInt(form.IdleSleep); ok && v > 0 {
		engineCfg["idle-sleep"] = v
	}
	if hasExplicitStall && explicitStall >= 0 {
		engineCfg["stall-seconds"] = explicitStall
	}

	// Diagnostics & Flight Recorder (adapters are written per model via adapterFor)
	if v, ok := parseOptBoolOrNum(form.GapWarnings); ok {
		engineCfg["gap-warnings"] = v
	}
	if v, ok := parseOptBoolOrNum(form.TraceRing); ok {
		engineCfg["trace-ring"] = v
	}
	if s := strings.TrimSpace(form.TraceDir); s != "" {
		engineCfg["trace-dir"] = s
	}
	if v, ok := parseOptInt(form.TraceGapMs); ok && v > 0 {
		engineCfg["trace-gap-ms"] = v
	}
	if form.DecodeTiming {
		engineCfg["decode-timing"] = true
	}
	if form.Profile {
		engineCfg["profile"] = true
	}
	if form.WaitStats {
		engineCfg["wait-stats"] = true
	}
	if form.Reproducible {
		engineCfg["reproducible"] = true
	}
	if s := strings.TrimSpace(form.DraftLog); s != "" {
		engineCfg["draft-log"] = s
	}

	// ---- Server block (shared server options verified against data/flags.toml v0.8.0) ----
	host := "127.0.0.1"
	if form.LAN {
		host = "0.0.0.0"
	}
	serverCfg := map[string]interface{}{
		"host": host,
		"port": port,
	}
	if wp, ok := parseOptInt(form.WebPort); ok && wp > 0 && wp <= 65535 && wp != port {
		serverCfg["web-port"] = wp
		if wh := strings.TrimSpace(form.WebHost); wh != "" {
			serverCfg["web-host"] = wh
		}
	}
	if v, ok := parseOptInt(form.MaxLoadedModels); ok && v > 1 {
		serverCfg["max-loaded-models"] = v
	}
	if form.PoolSpread {
		serverCfg["pool-spread"] = true
	}
	if v, ok := parseOptInt(form.MaxQueue); ok && v > 0 {
		serverCfg["max-queue"] = v
	}
	if v, ok := parseOptFloat(form.QueueTimeout); ok && v > 0 {
		serverCfg["queue-timeout"] = v
	}
	if form.Lazy {
		serverCfg["lazy"] = true
	}
	if s := strings.TrimSpace(form.HealthLoading); s == "503" {
		serverCfg["health-loading"] = "503"
	}
	if list := parseCSVList(form.AllowedHosts); len(list) > 0 {
		serverCfg["allowed-host"] = list
	}
	if list := parseCSVList(form.CORSOrigins); len(list) > 0 {
		serverCfg["cors-origin"] = list
	}
	if s := strings.TrimSpace(form.SessionHeaders); s != "" {
		serverCfg["session-headers"] = s
	}
	if v, ok := parseOptInt(form.MaxPayloadMiB); ok && v > 0 {
		serverCfg["max-payload-mib"] = v
	}
	if form.RequestLines {
		serverCfg["request-lines"] = true
	}
	if s := strings.ToLower(strings.TrimSpace(form.LogColors)); s == "auto" || s == "on" || s == "off" {
		serverCfg["log-colors"] = s
	}
	if v, ok := parseOptInt(form.ModelCacheMiB); ok && v > 0 {
		serverCfg["model-cache-mib"] = v
	}
	if form.ForceCallOnReopen {
		serverCfg["force-call-on-reopen"] = true
	}
	if s := strings.ToLower(strings.TrimSpace(form.GBNFGrammar)); s == "on" {
		serverCfg["gbnf-grammar"] = "on"
	}
	if s := strings.ToLower(strings.TrimSpace(form.MoreSamplers)); s == "on" {
		serverCfg["more-samplers"] = "on"
	}
	// Per-phase & extended samplers live in "server" per serve/config.py (v0.7.3)
	if v, ok := parseOptFloat(form.ThinkingTemperature); ok && v >= 0 {
		serverCfg["thinking-temperature"] = v
	}
	if v, ok := parseOptFloat(form.TFS); ok && v >= 0 && v <= 1 {
		serverCfg["tfs"] = v
	}
	if v, ok := parseOptFloat(form.Typical); ok && v >= 0 && v <= 1 {
		serverCfg["typical"] = v
	}
	if v, ok := parseOptFloat(form.TopA); ok && v >= 0 && v <= 1 {
		serverCfg["top-a"] = v
	}
	if v, ok := parseOptFloat(form.XTCThreshold); ok && v >= 0 && v <= 0.5 {
		serverCfg["xtc-threshold"] = v
	}
	if v, ok := parseOptFloat(form.XTCProbability); ok && v >= 0 && v <= 1 {
		serverCfg["xtc-probability"] = v
	}
	if v, ok := parseOptFloat(form.DynatempMin); ok && v >= 0 {
		serverCfg["dynatemp-min"] = v
	}
	if v, ok := parseOptFloat(form.DynatempMax); ok && v >= 0 {
		serverCfg["dynatemp-max"] = v
	}
	if v, ok := parseOptFloat(form.DynatempExponent); ok && v >= 0 {
		serverCfg["dynatemp-exponent"] = v
	}
	if v, ok := parseOptFloat(form.SmoothingFactor); ok && v >= 0 {
		serverCfg["smoothing-factor"] = v
	}
	if v, ok := parseOptFloat(form.SmoothingCurve); ok {
		serverCfg["smoothing-curve"] = v
	}

	// Image sources
	if list := parseCSVList(form.ImageURLHosts); len(list) > 0 {
		serverCfg["image-url-host"] = list
	}
	if list := parseCSVList(form.ImageDirs); len(list) > 0 {
		serverCfg["image-dir"] = list
	}
	if form.ImageRemoteOnly {
		serverCfg["image-remote-only"] = true
	}

	// Totals & Pricing
	if s := strings.TrimSpace(form.TotalsFile); s != "" {
		serverCfg["totals-file"] = s
	}
	if v, ok := parseOptFloat(form.CostIn); ok && v >= 0 {
		serverCfg["cost-in"] = v
	}
	if v, ok := parseOptFloat(form.CostOut); ok && v >= 0 {
		serverCfg["cost-out"] = v
	}
	if v, ok := parseOptFloat(form.CostCacheWrite); ok && v >= 0 {
		serverCfg["cost-cache-write"] = v
	}
	if v, ok := parseOptFloat(form.CostCacheHit); ok && v >= 0 {
		serverCfg["cost-cache-hit"] = v
	}

	return map[string]interface{}{
		"version": 2,
		"models":  modelsCfg,
		"engine":  engineCfg,
		"server":  serverCfg,
	}, nil
}

func (a *App) buildServeCLIArgs(form ServerConfigForm, cfgPath string, maskSecret bool) ([]string, string) {
	args := []string{"serve", "--config", cfgPath}
	apiKey := strings.TrimSpace(form.APIKey)
	apiKeyFile := strings.TrimSpace(form.APIKeyFile)
	if form.LAN && apiKey == "" && apiKeyFile == "" {
		if maskSecret {
			apiKey = "<auto-generated>"
		} else {
			apiKey = randomAPIKey()
		}
	}
	if apiKey != "" {
		if maskSecret {
			args = append(args, "--api-key", "***")
		} else {
			args = append(args, "--api-key", apiKey)
		}
	} else if apiKeyFile != "" {
		args = append(args, "--api-key-file", apiKeyFile)
	}
	if form.OpenBrowser {
		args = append(args, "--open")
	}
	if form.Debug {
		args = append(args, "--debug")
	}
	if form.TotalsReset {
		args = append(args, "--totals-reset")
	}
	if strings.TrimSpace(form.ExtraFlags) != "" {
		args = append(args, splitCLIArgs(strings.TrimSpace(form.ExtraFlags))...)
	}
	return args, apiKey
}

func formatWindowsCmdLine(exe string, args []string) string {
	quote := func(s string) string {
		if s == "" {
			return `""`
		}
		if !strings.ContainsAny(s, " \t\"") {
			return s
		}
		var b strings.Builder
		b.WriteByte('"')
		bs := 0
		for i := 0; i < len(s); i++ {
			ch := s[i]
			switch ch {
			case '\\':
				bs++
			case '"':
				for j := 0; j < bs*2+1; j++ {
					b.WriteByte('\\')
				}
				b.WriteByte('"')
				bs = 0
			default:
				for j := 0; j < bs; j++ {
					b.WriteByte('\\')
				}
				bs = 0
				b.WriteByte(ch)
			}
		}
		for j := 0; j < bs*2; j++ {
			b.WriteByte('\\')
		}
		b.WriteByte('"')
		return b.String()
	}
	parts := make([]string, 0, len(args)+1)
	if exe != "" {
		parts = append(parts, quote(exe))
	}
	for _, a := range args {
		parts = append(parts, quote(a))
	}
	return strings.Join(parts, " ")
}

func engineFlagSupportedByArch(key, arch string) bool {
	switch key {
	case "resident-experts", "resident-cpu-experts",
		"vram-elastic", "vram-segment-mib", "ple-inflight",
		"adapt-every", "adapt-swaps", "adapt-decay", "prefill", "prefill-cpu-share",
		"short-read", "mtp-max-t", "mtp-window", "dmtp-weights",
		"peer-exclusive", "no-prompt-split", "peer-adapt-swaps",
		"shared-expert-arena", "terse",
		"decode-timing", "profile", "wait-stats",
		"relaxed-drafting", "drafter", "kv-disk":
		return arch == "qwen4exp"
	case "mmap-experts":
		return arch == "qwen4exp" || arch == "mistral5"
	case "expert-profile-save", "expert-profile-save-every", "ple-row-cache":
		return arch == "qwen4exp" || arch == "deepseek41"
	case "prompt-cache-every":
		return arch == "qwen4exp" || arch == "museglimmer"
	case "late-edit-checkpoint":
		return arch == "mistral5" || arch == "museglimmer"
	case "adapter":
		return archSupportsAdapter[arch]
	case "kv-resident":
		return arch == "qwen4exp" || arch == "qwen35" || arch == "qwen35moe" || arch == "mistral5" || arch == "museglimmer"
	case "rope-scaling", "rope-scale", "rope-freq-base", "rope-freq-scale",
		"yarn-orig-ctx", "yarn-ext-factor", "yarn-attn-factor", "yarn-beta-fast", "yarn-beta-slow":
		return arch == "qwen4exp" || arch == "qwen35" || arch == "qwen35moe"
	case "ple-io":
		return arch == "qwen4exp" || arch == "deepseek41" || arch == "hy4flash"
	case "route-prior", "route-tail-skip":
		return arch == "qwen4exp" || arch == "deepseek41" || arch == "hy4flash" || arch == "ernie55"
	case "no-prompt-skip":
		return arch == "deepseek41"
	case "draft-experts":
		return arch == "deepseek41" || arch == "ernie55"
	case "draft-vocab":
		return arch == "inkling2" || arch == "mistral5" || arch == "qwen4exp"
	case "max-running":
		return arch != "ernie55" && arch != "glm5next"
	case "suffix-draft":
		return arch != "glm5next" && arch != "mistral5" && arch != "museglimmer"
	default:
		return true
	}
}

func formatAdapterCLIArg(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case map[string]interface{}:
		file, _ := t["file"].(string)
		if file == "" {
			return ""
		}
		parts := []string{file}
		if s, ok := t["scale"]; ok {
			parts = append(parts, "scale="+formatScalarCLIValue(s))
		}
		if rawLayers, ok := t["layers"]; ok {
			switch l := rawLayers.(type) {
			case []int:
				if len(l) == 2 {
					parts = append(parts, fmt.Sprintf("layers=%d-%d", l[0], l[1]))
				}
			case []interface{}:
				if len(l) == 2 {
					parts = append(parts, fmt.Sprintf("layers=%s-%s", formatScalarCLIValue(l[0]), formatScalarCLIValue(l[1])))
				}
			}
		}
		if m, ok := t["mode"].(string); ok && m != "" {
			parts = append(parts, "mode="+m)
		}
		if d, ok := t["decode-only"].(bool); ok && d {
			parts = append(parts, "decode-only=1")
		}
		return strings.Join(parts, ",")
	default:
		return ""
	}
}

func formatScalarCLIValue(v interface{}) string {
	switch t := v.(type) {
	case string:
		return t
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case bool:
		return strconv.FormatBool(t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func buildDirectCLIArgs(m LocalModel, cfg map[string]interface{}, serveCLIArgs []string) []string {
	args := []string{"serve", "--model", m.Path}
	appendMap := func(blk map[string]interface{}, skip map[string]bool, isEngine bool) {
		if len(blk) == 0 {
			return
		}
		keys := make([]string, 0, len(blk))
		for k := range blk {
			if skip[k] {
				continue
			}
			if isEngine && !engineFlagSupportedByArch(k, m.Arch) {
				continue
			}
			keys = append(keys, k)
		}
		sort.Strings(keys)
		for _, k := range keys {
			v := blk[k]
			flag := "--" + k
			switch t := v.(type) {
			case bool:
				if k == "grammar" && !t {
					args = append(args, "--no-grammar")
				} else if t {
					args = append(args, flag)
				}
			case []string:
				for _, s := range t {
					args = append(args, flag, s)
				}
			case []int:
				if len(t) == 0 {
					continue
				}
				nums := make([]string, len(t))
				for i, n := range t {
					nums[i] = strconv.Itoa(n)
				}
				args = append(args, flag, strings.Join(nums, ","))
			case map[string]interface{}:
				if k == "adapter" {
					if val := formatAdapterCLIArg(t); val != "" {
						args = append(args, flag, val)
					}
				} else {
					args = append(args, flag, formatScalarCLIValue(v))
				}
			default:
				args = append(args, flag, formatScalarCLIValue(v))
			}
		}
	}

	if srv, ok := cfg["server"].(map[string]interface{}); ok {
		appendMap(srv, nil, false)
	}
	modelSkip := map[string]bool{"model": true}
	engineSkip := map[string]bool{}
	if models, ok := cfg["models"].([]map[string]interface{}); ok && len(models) > 0 {
		entry := models[0]
		appendMap(entry, modelSkip, false)
		for k := range entry {
			engineSkip[k] = true
		}
	}
	if eng, ok := cfg["engine"].(map[string]interface{}); ok {
		appendMap(eng, engineSkip, true)
	}

	if len(serveCLIArgs) >= 3 && serveCLIArgs[0] == "serve" && serveCLIArgs[1] == "--config" {
		args = append(args, serveCLIArgs[3:]...)
	}
	return args
}

func (a *App) PreviewConfig(form ServerConfigForm) (ConfigPreview, error) {
	rawForm := form
	form = a.autoForm(form)
	cfgPath := filepath.Join(a.basaltDir, "configs", "gui_active.json")
	cfg, err := a.buildConfigMap(form, cfgPath)
	if err != nil {
		return ConfigPreview{}, err
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return ConfigPreview{}, err
	}
	cliArgs, _ := a.buildServeCLIArgs(form, cfgPath, true)
	exe := a.basaltExe()
	startCmd := formatWindowsCmdLine(exe, cliArgs)

	selected, hw := a.selectedLocalModels(form)
	var directCmd string
	var diff []ConfigDiffEntry
	if len(selected) > 0 {
		a.mu.RLock()
		fitCopy := make(map[string]map[string]interface{}, len(a.state.FitOverrides))
		for k, v := range a.state.FitOverrides {
			fitCopy[k] = v
		}
		probeCopy := make(map[string]map[string]interface{}, len(a.state.ProbeOverrides))
		for k, v := range a.state.ProbeOverrides {
			probeCopy[k] = v
		}
		a.mu.RUnlock()
		directCmd = formatWindowsCmdLine(exe, buildDirectCLIArgs(selected[0], cfg, cliArgs))
		diff = buildConfigDiff(rawForm, form, selected[0], hw, cfg, cliArgs, fitCopy, probeCopy)
	}
	return ConfigPreview{
		JSON:          string(data),
		CLIArgs:       cliArgs,
		Executable:    exe,
		StartCommand:  startCmd,
		DirectCommand: directCmd,
		Diff:          diff,
	}, nil
}

func (a *App) SaveDefaultConfig(form ServerConfigForm) (string, error) {
	target := filepath.Join(a.basaltDir, "basalt_config.json")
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
	a.emitLog(fmt.Sprintf("[manager] Gespeichert: %s", target), "ok")
	return target, nil
}

func (a *App) StartServer(form ServerConfigForm) (ServerTelemetry, error) {
	if a.tuning() {
		return a.GetServerTelemetry(), errors.New(tr("A test run is in progress.", "Gerade läuft ein Testlauf."))
	}
	port := form.Port
	if port <= 0 {
		port = 8080
	}
	a.procMu.Lock()
	ours := a.serverCmd != nil
	a.procMu.Unlock()
	if !ours && !portFree(port) {
		f := portBusyFailure(port)
		a.emitLog(tr("[manager] Start cancelled: ", "[manager] Start abgebrochen: ")+f.Title+" "+f.Detail, "err")
		a.emitEvent("server:failed", f)
		return a.GetServerTelemetry(), errors.New(f.Title)
	}
	return a.startServer(form, false)
}

func (a *App) startServer(rawForm ServerConfigForm, autoRestart bool) (ServerTelemetry, error) {
	a.procMu.Lock()
	if a.serverCmd != nil {
		a.procMu.Unlock()
		return a.GetServerTelemetry(), errors.New(tr("The Basalt server is already running.", "Basalt Server läuft bereits."))
	}
	a.procMu.Unlock()

	exe := a.basaltExe()
	if _, err := os.Stat(exe); err != nil {
		return a.GetServerTelemetry(), fmt.Errorf(tr("bin\\basalt.exe not found: %s", "bin\\basalt.exe nicht gefunden: %s"), exe)
	}

	cfgPath := filepath.Join(a.basaltDir, "configs", "gui_active.json")
	if err := os.MkdirAll(filepath.Dir(cfgPath), 0755); err != nil {
		return a.GetServerTelemetry(), err
	}
	userForm := rawForm
	form := a.autoForm(rawForm)
	form = a.fitFormToHardware(exe, form)
	cfg, err := a.buildConfigMap(form, cfgPath)
	if err != nil {
		return a.GetServerTelemetry(), err
	}
	selectedForFit, _ := a.selectedLocalModels(form)
	a.fitMu.Lock()
	a.activeFit = activeFitFromConfig(selectedForFit, cfg)
	a.lastStartForm = &userForm
	a.fitHandled = false
	a.narrowWarned = false
	a.otherRAMWarned = false
	a.fitRestartPending = false
	a.serverTail = nil
	if !autoRestart {
		a.fitRestarts = 0
	}
	a.fitMu.Unlock()
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return a.GetServerTelemetry(), err
	}
	a.keepConsoleEdits(cfgPath)
	data = append(data, '\n')
	if err := os.WriteFile(cfgPath, data, 0644); err != nil {
		return a.GetServerTelemetry(), err
	}
	a.mu.Lock()
	a.state.ActiveConfigSHA = configSHA(data)
	a.mu.Unlock()

	args, apiKey := a.buildServeCLIArgs(form, cfgPath, false)
	if form.LAN && strings.TrimSpace(form.APIKey) == "" && strings.TrimSpace(form.APIKeyFile) == "" && apiKey != "" {
		userForm.APIKey = apiKey
		a.emitLog(fmt.Sprintf(tr("[manager] Home network access is on. API key generated automatically (saved): %s", "[manager] LAN aktiv — automatisch generierter API-Key (gespeichert): %s"), apiKey), "warn")
	}
	_ = a.SaveFormState(userForm)

	port := form.Port
	if port <= 0 {
		port = 8080
	}
	webPort := 0
	if wp, ok := parseOptInt(form.WebPort); ok && wp > 0 && wp <= 65535 && wp != port {
		webPort = wp
	}

	a.emitLog(strings.Repeat("═", 68), "accent")
	a.emitLog(fmt.Sprintf(tr("[manager] Starting Basalt (%s) with %d model(s) on port %d...", "[manager] Starte Basalt (%s) mit %d Modell(en) auf Port %d..."), a.installedVersion, len(form.SelectedModelPaths), port), "accent")

	safeParts := make([]string, len(args))
	for i, arg := range args {
		if i > 0 && args[i-1] == "--api-key" {
			safeParts[i] = "***"
		} else {
			safeParts[i] = arg
		}
	}
	a.emitLog(fmt.Sprintf("[manager] %s %s", exe, strings.Join(safeParts, " ")), "info")

	cmd := exec.Command(exe, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}

	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return a.GetServerTelemetry(), err
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		a.emitLog(fmt.Sprintf(tr("[manager] Start failed: %v", "[manager] Start fehlgeschlagen: %v"), err), "err")
		return a.GetServerTelemetry(), err
	}

	doneCh := make(chan struct{})
	a.procMu.Lock()
	a.serverCmd = cmd
	a.serverDone = doneCh
	a.serverPort = port
	a.serverWebPort = webPort
	a.serverAPIKey = apiKey
	a.procMu.Unlock()

	tel := ServerTelemetry{
		Running:     true,
		Port:        port,
		WebPort:     webPort,
		APIKey:      apiKey,
		HealthState: "starting",
	}
	a.emitEvent("server:state", tel)

	go a.streamProcessOutput(cmd, stdout, true, nil, doneCh)

	return tel, nil
}

type procInspectInfo struct {
	PID       int    `json:"pid"`
	ParentPID int    `json:"ppid"`
	Name      string `json:"name"`
	CmdLine   string `json:"cmd"`
}

func isBasaltServerProcess(p procInspectInfo) bool {
	name := strings.ToLower(strings.TrimSpace(p.Name))
	cmd := strings.ToLower(p.CmdLine)
	if strings.Contains(name, "basalt") && !strings.Contains(name, "manager") && (strings.Contains(cmd, " serve") || strings.Contains(cmd, "--config")) {
		return true
	}
	if strings.Contains(name, "python") && strings.Contains(cmd, "serve.server") && strings.Contains(cmd, "basalt") {
		return true
	}
	return false
}

// selectBasaltRootPIDs inspects listener PIDs and process metadata and returns the
// root Basalt server PIDs (preferring the parent basalt.exe over its python serve.server child).
func selectBasaltRootPIDs(listenerPIDs []int, procs map[int]procInspectInfo) []int {
	seen := map[int]bool{}
	var roots []int
	add := func(pid int) {
		if pid > 0 && !seen[pid] {
			seen[pid] = true
			roots = append(roots, pid)
		}
	}
	for _, pid := range listenerPIDs {
		p, ok := procs[pid]
		if !ok {
			continue
		}
		parent, hasParent := procs[p.ParentPID]
		if hasParent && isBasaltServerProcess(parent) {
			add(parent.PID)
			continue
		}
		if isBasaltServerProcess(p) {
			add(p.PID)
		}
	}
	return roots
}

func findExternalBasaltServerPIDs(port int) []int {
	if port <= 0 {
		port = 8080
	}
	ps := fmt.Sprintf(`$pids = @(Get-NetTCPConnection -LocalPort %d -State Listen -ErrorAction SilentlyContinue | Select-Object -ExpandProperty OwningProcess -Unique)
if ($pids.Count -eq 0) { Write-Output '{"listeners":[],"procs":[]}'; exit 0 }
$all = @(Get-CimInstance Win32_Process -Filter "Name LIKE 'basalt%%' OR Name LIKE 'python%%'" -ErrorAction SilentlyContinue | ForEach-Object { @{ pid = [int]$_.ProcessId; ppid = [int]$_.ParentProcessId; name = [string]$_.Name; cmd = [string]$_.CommandLine } })
@{ listeners = $pids; procs = $all } | ConvertTo-Json -Depth 4 -Compress`, port)

	cmd := exec.Command("powershell.exe", "-NoProfile", "-NonInteractive", "-Command", ps)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	var payload struct {
		Listeners []int             `json:"listeners"`
		Procs     []procInspectInfo `json:"procs"`
	}
	if err := json.Unmarshal(out, &payload); err != nil {
		return nil
	}
	byPID := make(map[int]procInspectInfo, len(payload.Procs))
	for _, p := range payload.Procs {
		byPID[p.PID] = p
	}
	return selectBasaltRootPIDs(payload.Listeners, byPID)
}

func killPIDTree(pid int) {
	if pid <= 0 {
		return
	}
	killCmd := exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F")
	killCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	_ = killCmd.Run()
}

func (a *App) StopServer() error {
	a.procMu.Lock()
	cmd := a.serverCmd
	doneCh := a.serverDone
	port := a.serverPort
	webPort := a.serverWebPort
	apiKey := a.serverAPIKey
	a.serverCmd = nil
	a.serverDone = nil
	a.serverWebPort = 0
	a.procMu.Unlock()

	if port <= 0 {
		port = 8080
	}

	if cmd != nil {
		a.emitLog(tr("[manager] Shutting the Basalt server down cleanly (saving cache and profiles)...", "[manager] Fahre Basalt Server sauber herunter (Cache & Profile sichern)..."), "warn")

		// 1. Ask Basalt to cleanly unload engine first (flushes parked RAM conversations to disk & saves expert profile)
		_, _, _, _ = a.postWebControlJSON("/v1/unload", map[string]interface{}{}, 4*time.Second)

		// 2. Send CTRL_BREAK_EVENT to the server's process group for graceful SIGINT/SIGBREAK shutdown
		if cmd.Process != nil {
			sendCtrlBreak(cmd.Process.Pid)
		}

		// 3. Wait up to 4.5s for clean exit, else fall back to taskkill /T /F
		exitedCleanly := false
		if doneCh != nil {
			select {
			case <-doneCh:
				exitedCleanly = true
			case <-time.After(4500 * time.Millisecond):
			}
		}
		if !exitedCleanly {
			a.emitLog(tr("[manager] The process no longer answers the stop signal. Ending the process tree.", "[manager] Prozess antwortet nicht mehr auf sanftes Signal — beende Prozessbaum."), "warn")
			killProcessTree(cmd)
		} else {
			a.emitLog(tr("[manager] Basalt server stopped cleanly.", "[manager] Basalt Server sauber beendet."), "ok")
		}

		// Clean up any leftover Basalt listener on the same port
		if leftover := findExternalBasaltServerPIDs(port); len(leftover) > 0 {
			for _, pid := range leftover {
				killPIDTree(pid)
			}
		}
	} else {
		// Handle externally started or pre-existing Basalt server (e.g. after Manager restart)
		extPIDs := findExternalBasaltServerPIDs(port)
		if len(extPIDs) > 0 {
			a.emitLog(fmt.Sprintf(tr("[manager] Stopping the Basalt server already running on port %d (PID %v)...", "[manager] Stoppe bereits laufenden Basalt Server auf Port %d (PID %v)..."), port, extPIDs), "warn")
			_, _, _, _ = a.postWebControlJSON("/v1/unload", map[string]interface{}{}, 4*time.Second)
			for _, pid := range extPIDs {
				killPIDTree(pid)
			}
			// Wait briefly for socket release and verify
			for i := 0; i < 10; i++ {
				if len(findExternalBasaltServerPIDs(port)) == 0 {
					break
				}
				time.Sleep(150 * time.Millisecond)
			}
			a.emitLog(tr("[manager] The Basalt server that was already running has been stopped.", "[manager] Externer/vorgefundener Basalt Server beendet."), "ok")
		}
	}

	a.emitEvent("server:state", ServerTelemetry{
		Running:     false,
		Port:        port,
		WebPort:     webPort,
		APIKey:      apiKey,
		HealthState: "offline",
	})
	return nil
}

func (a *App) RunProbe(form ServerConfigForm) error {
	return a.runAuxTool("basalt-probe.exe", nil, form)
}

func (a *App) RunBench(form ServerConfigForm) error {
	return a.RunBenchCustom(form, BenchOptions{
		Tests:         "conv,struct,prose",
		PrefillDepths: "16k,32k",
		Reps:          1,
	})
}

func buildBenchArgs(selected LocalModel, opts BenchOptions, form ServerConfigForm, hw HardwareInfo) ([]string, error) {
	args := []string{"--model", selected.Path}
	if gpuVal := strings.TrimSpace(form.GPU); gpuVal != "" && gpuVal != "0" {
		args = append(args, "--gpu", gpuVal)
		if isMultiGPUSpec(gpuVal) {
			if gm := strings.TrimSpace(form.GPUMode); gm != "" {
				args = append(args, "--gpu-mode", gm)
			}
			if gs := strings.TrimSpace(form.GPUShare); gs != "" {
				args = append(args, "--gpu-share", gs)
			}
		}
	}

	if opts.Community {
		sub := strings.TrimSpace(opts.Submitter)
		if sub == "" {
			return nil, errors.New(tr("--community needs a submitter name (e.g. your GitHub name).", "Für --community muss ein Submitter-Name (z. B. dein GitHub-Name) angegeben werden."))
		}
		// basalt-bench --community refuses -t, -p, -r, --seed and any engine flags after --
		args = append(args, "--community", "--submitter", sub)
		if notes := strings.TrimSpace(opts.Notes); notes != "" {
			args = append(args, "--notes", notes)
		}
		if dir := strings.TrimSpace(opts.CommunityDir); dir != "" {
			args = append(args, "--community-dir", dir)
		}
		return args, nil
	}

	if t := strings.TrimSpace(opts.Tests); t != "" {
		args = append(args, "-t", t)
	}
	if p := strings.TrimSpace(opts.PrefillDepths); p != "" {
		args = append(args, "-p", p)
	}
	if opts.Reps > 1 {
		args = append(args, "-r", strconv.Itoa(opts.Reps))
	}
	if s := strings.TrimSpace(opts.Seed); s != "" {
		if _, err := strconv.Atoi(s); err == nil {
			args = append(args, "--seed", s)
		}
	}

	kvVal := selected.BestKV(form.KV, form.Preset == "light")
	eng := []string{"--kv", kvVal}
	if form.VRAMReserveMiB > 0 {
		eng = append(eng, "--vram-reserve-mib", strconv.Itoa(form.VRAMReserveMiB))
	}
	if selected.SupportsPLE {
		eng = append(eng, "--ple-io", resolvePLEMode(selected, form.PLE, hw))
	}
	args = append(args, "--")
	args = append(args, eng...)
	return args, nil
}

func (a *App) RunBenchCustom(form ServerConfigForm, opts BenchOptions) error {
	a.procMu.Lock()
	serverRunning := a.serverCmd != nil
	auxRunning := a.auxCmd != nil
	a.procMu.Unlock()

	if serverRunning {
		return errors.New(tr("Please stop the running server first so the GPU is free.", "Bitte zuerst den laufenden Server stoppen, damit die GPU frei ist."))
	}
	if auxRunning {
		return errors.New(tr("A probe, benchmark or pip process is already running.", "Es läuft bereits ein Probe-/Benchmark-/Pip-Prozess."))
	}

	selected, hw := a.firstSelectedModel(form)
	if selected == nil {
		return errors.New(tr("Please choose at least one local .basalt model first.", "Bitte zuerst mindestens ein lokales .basalt Modell auswählen."))
	}

	args, err := buildBenchArgs(*selected, opts, form, hw)
	if err != nil {
		return err
	}

	label := selected.Alias
	if opts.Community {
		label += " (Community-Preset)"
	}
	return a.startAuxCommand("basalt-bench.exe", args, label, nil)
}

func (a *App) RunHardwareBench() error {
	a.procMu.Lock()
	serverRunning := a.serverCmd != nil
	auxRunning := a.auxCmd != nil
	a.procMu.Unlock()

	if serverRunning {
		return errors.New(tr("Please stop the running server first so the GPU is free.", "Bitte zuerst den laufenden Server stoppen, damit die GPU frei ist."))
	}
	if auxRunning {
		return errors.New(tr("A probe, benchmark or pip process is already running.", "Es läuft bereits ein Probe-/Benchmark-/Pip-Prozess."))
	}
	return a.startAuxCommand("basalt-bench.exe", []string{"--hardware"}, tr("Hardware measurement (--hardware)", "Hardware-Messung (--hardware)"), nil)
}

func (a *App) StopAuxTool() error {
	a.procMu.Lock()
	cmd := a.auxCmd
	a.auxCmd = nil
	a.procMu.Unlock()
	if cmd != nil {
		a.emitLog(tr("[manager] Cancelling the helper process...", "[manager] Breche Hilfsprozess ab..."), "warn")
		killProcessTree(cmd)
	}
	return nil
}

func (a *App) firstSelectedModel(form ServerConfigForm) (*LocalModel, HardwareInfo) {
	a.mu.RLock()
	defer a.mu.RUnlock()
	hw := a.hwInfo
	selSet := make(map[string]bool)
	for _, p := range form.SelectedModelPaths {
		selSet[strings.ToLower(filepath.Clean(p))] = true
	}
	for i := range a.localModels {
		if selSet[strings.ToLower(filepath.Clean(a.localModels[i].Path))] {
			m := a.localModels[i]
			return &m, hw
		}
	}
	return nil, hw
}

func (a *App) startAuxCommand(exeName string, args []string, label string, probeTarget *[2]string) error {
	exe := filepath.Join(a.basaltDir, "bin", exeName)
	if _, err := os.Stat(exe); err != nil {
		return fmt.Errorf(tr("%s not found: %s", "%s nicht gefunden: %s"), exeName, exe)
	}

	a.emitLog(strings.Repeat("═", 68), "accent")
	a.emitLog(fmt.Sprintf(tr("[manager] Starting %s for %s...", "[manager] Starte %s für %s..."), exeName, label), "accent")
	a.emitLog(fmt.Sprintf("[manager] %s %s", exe, strings.Join(args, " ")), "info")

	cmd := exec.Command(exe, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout

	if err := cmd.Start(); err != nil {
		return err
	}

	a.procMu.Lock()
	a.auxCmd = cmd
	a.procMu.Unlock()

	a.emitEvent("aux:state", true)
	go a.streamProcessOutput(cmd, stdout, false, probeTarget, nil)
	return nil
}

func (a *App) runAuxTool(exeName string, extraBeforeSep []string, form ServerConfigForm) error {
	a.procMu.Lock()
	serverRunning := a.serverCmd != nil
	auxRunning := a.auxCmd != nil
	a.procMu.Unlock()

	if serverRunning {
		return errors.New(tr("Please stop the running server first so the GPU is free.", "Bitte zuerst den laufenden Server stoppen, damit die GPU frei ist."))
	}
	if auxRunning {
		return errors.New(tr("A probe, benchmark or pip process is already running.", "Es läuft bereits ein Probe-/Benchmark-/Pip-Prozess."))
	}

	selected, hw := a.firstSelectedModel(form)
	if selected == nil {
		return errors.New(tr("Please choose at least one local .basalt model first.", "Bitte zuerst mindestens ein lokales .basalt Modell auswählen."))
	}

	kvVal := selected.BestKV(form.KV, form.Preset == "light")
	vramRes := form.VRAMReserveMiB
	eng := []string{"--kv", kvVal}
	if vramRes > 0 {
		eng = append(eng, "--vram-reserve-mib", strconv.Itoa(vramRes))
	}
	if selected.SupportsPLE {
		eng = append(eng, "--ple-io", resolvePLEMode(*selected, form.PLE, hw))
	}

	args := []string{"--model", selected.Path}
	if gpuVal := strings.TrimSpace(form.GPU); gpuVal != "" && gpuVal != "0" {
		args = append(args, "--gpu", gpuVal)
		if isMultiGPUSpec(gpuVal) {
			if gm := strings.TrimSpace(form.GPUMode); gm != "" {
				args = append(args, "--gpu-mode", gm)
			}
			if gs := strings.TrimSpace(form.GPUShare); gs != "" {
				args = append(args, "--gpu-share", gs)
			}
		}
	}
	args = append(args, extraBeforeSep...)
	args = append(args, "--")
	args = append(args, eng...)

	var probeTarget *[2]string
	if exeName == "basalt-probe.exe" {
		t := [2]string{selected.Alias, selected.FileName}
		probeTarget = &t
	}
	return a.startAuxCommand(exeName, args, selected.Alias, probeTarget)
}

func (a *App) RunPipRequirements() error {
	a.procMu.Lock()
	auxRunning := a.auxCmd != nil
	a.procMu.Unlock()
	if auxRunning {
		return errors.New(tr("A helper process is already running.", "Es läuft bereits ein Hilfsprozess."))
	}

	uvLock := filepath.Join(a.basaltDir, "uv.lock")
	if fileExists(uvLock) {
		uvBin := findUVExe()
		if uvBin == "" {
			return errors.New(tr("uv was not found (needed for Basalt v0.8.0+ 'uv sync --locked'). Please install it: winget install astral-sh.uv", "uv wurde nicht gefunden (benötigt für Basalt v0.8.0+ 'uv sync --locked'). Bitte installieren: winget install astral-sh.uv"))
		}
		args := []string{"sync", "--locked"}
		a.emitLog(fmt.Sprintf("[uv] %s %s", uvBin, strings.Join(args, " ")), "accent")
		cmd := exec.Command(uvBin, args...)
		cmd.Dir = a.basaltDir
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		stdout, err := cmd.StdoutPipe()
		if err != nil {
			return err
		}
		cmd.Stderr = cmd.Stdout
		if err := cmd.Start(); err != nil {
			return err
		}
		a.procMu.Lock()
		a.auxCmd = cmd
		a.procMu.Unlock()
		a.emitEvent("aux:state", true)
		go a.streamProcessOutput(cmd, stdout, false, nil, nil)
		return nil
	}

	reqFile := filepath.Join(a.basaltDir, "requirements.txt")
	if _, err := os.Stat(reqFile); err != nil {
		return fmt.Errorf(tr("Found neither uv.lock nor requirements.txt in: %s", "Weder uv.lock noch requirements.txt gefunden in: %s"), a.basaltDir)
	}

	py := a.findPythonExe()
	args := []string{"-m", "pip", "install", "-r", reqFile}
	a.emitLog(fmt.Sprintf("[pip] %s %s", py, strings.Join(args, " ")), "accent")

	cmd := exec.Command(py, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		return err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return err
	}

	a.procMu.Lock()
	a.auxCmd = cmd
	a.procMu.Unlock()
	a.emitEvent("aux:state", true)
	go a.streamProcessOutput(cmd, stdout, false, nil, nil)
	return nil
}

var (
	rePoolWorkers     = regexp.MustCompile(`--pool-workers\s+(\d+)`)
	rePrefillCPUShare = regexp.MustCompile(`--prefill-cpu-share\s+([0-9]*\.?[0-9]+)`)
	reAdaptEvery      = regexp.MustCompile(`--adapt-every\s+(\d+)`)
	reAdaptSwaps      = regexp.MustCompile(`--adapt-swaps\s+(\d+)`)
	reAdaptDecay      = regexp.MustCompile(`--adapt-decay\s+([0-9]*\.?[0-9]+)`)
)

func parseProbeSuggestions(line string) map[string]interface{} {
	out := map[string]interface{}{}
	low := strings.ToLower(line)
	idx := strings.Index(low, "suggested:")
	if idx < 0 {
		return out
	}
	tail := line[idx+len("suggested:"):]

	if m := rePoolWorkers.FindStringSubmatch(tail); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			out["pool-workers"] = v
		}
	}
	if m := rePrefillCPUShare.FindStringSubmatch(tail); len(m) > 1 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			out["prefill-cpu-share"] = v
		}
	}
	if m := reAdaptEvery.FindStringSubmatch(tail); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			out["adapt-every"] = v
		}
	}
	if m := reAdaptSwaps.FindStringSubmatch(tail); len(m) > 1 {
		if v, err := strconv.Atoi(m[1]); err == nil {
			out["adapt-swaps"] = v
		}
	}
	if m := reAdaptDecay.FindStringSubmatch(tail); len(m) > 1 {
		if v, err := strconv.ParseFloat(m[1], 64); err == nil {
			out["adapt-decay"] = v
		}
	}
	return out
}

func (a *App) streamProcessOutput(cmd *exec.Cmd, r interface{ Read([]byte) (int, error) }, isServer bool, probeTarget *[2]string, doneCh chan struct{}) {
	defer func() {
		if doneCh != nil {
			close(doneCh)
		}
	}()
	scanner := bufio.NewScanner(r)
	buf := make([]byte, 0, 64*1024)
	scanner.Buffer(buf, 1024*1024)

	captured := map[string]interface{}{}

	for scanner.Scan() {
		text := scanner.Text()
		low := strings.ToLower(text)
		level := "info"
		if strings.Contains(low, "error") || strings.Contains(low, "failed") || strings.Contains(low, "crash") || strings.Contains(low, "traceback") {
			level = "err"
		} else if strings.Contains(low, "warn") {
			level = "warn"
		} else if strings.Contains(low, "ready") || strings.Contains(low, "loaded") || strings.Contains(low, "listening") || strings.Contains(low, "suggested:") {
			level = "ok"
		}

		if probeTarget != nil && strings.Contains(low, "suggested:") {
			for k, v := range parseProbeSuggestions(text) {
				captured[k] = v
			}
		}
		a.emitLog(text, level)
		if isServer {
			a.rememberServerLine(text)
			a.handleServerLine(cmd, text)
		}
	}

	err := cmd.Wait()
	exitCode := 0
	if err != nil {
		if exitErr, ok := err.(*exec.ExitError); ok {
			exitCode = exitErr.ExitCode()
		} else {
			exitCode = 1
		}
	}

	level := "info"
	if exitCode == 78 && isServer {
		a.emitLog(tr("[manager] Basalt refused to start (exit code 78: the configuration or memory does not fit, e.g. KV floor, context or slots too large; see the lines above).", "[manager] Start von Basalt abgelehnt (Exit-Code 78 — Konfiguration/Speicher passt nicht, z. B. KV-Floor, Kontext oder Slots zu groß; Details siehe Zeilen oben)."), "err")
	} else {
		if exitCode != 0 {
			level = "warn"
		}
		a.emitLog(fmt.Sprintf(tr("[manager] Process ended (exit code %d).", "[manager] Prozess beendet (Exit-Code %d)."), exitCode), level)
	}

	a.procMu.Lock()
	wasCurrent := isServer && a.serverCmd == cmd
	if wasCurrent {
		a.serverCmd = nil
		a.serverWebPort = 0
	}
	if !isServer && a.auxCmd == cmd {
		a.auxCmd = nil
	}
	port := a.serverPort
	apiKey := a.serverAPIKey
	a.procMu.Unlock()

	if isServer {
		a.emitEvent("server:state", ServerTelemetry{
			Running:     false,
			Port:        port,
			APIKey:      apiKey,
			HealthState: "offline",
		})
		a.reportServerExit(wasCurrent, exitCode, port)
	} else {
		a.emitEvent("aux:state", false)
	}

	if probeTarget != nil && a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, "probe:result", ProbeResultEvent{
			ModelAlias: probeTarget[0],
			ModelFile:  probeTarget[1],
			ExitCode:   exitCode,
			Found:      captured,
		})
	}
}

func (a *App) emitLog(msg, level string) {
	entry := LogEntry{
		Timestamp: time.Now().Format("15:04:05"),
		Message:   msg,
		Level:     level,
	}
	a.emitEvent("log", entry)
}
