package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Automatic configuration. The interface asks for four things per model:
// context, parallel conversations, pictures and speed profile. They are kept
// per model file in ServerConfigForm.ModelOverrides. With Preset "auto" every
// other base setting is worked out here from the model and this machine,
// unless the user pinned it (ServerConfigForm.Pins).

const autoPreset = "auto"

// AutoInfo is what the interface shows about one model's settings.
type AutoInfo struct {
	FileName        string       `json:"fileName"`
	MaxContext      int          `json:"maxContext"`
	Slots           int          `json:"slots"`
	Vision          bool         `json:"vision"`
	SpeedMode       string       `json:"speedMode"`
	LearnProfile    bool         `json:"learnProfile"`
	CanVision       bool         `json:"canVision"`
	CanMultiSlot    bool         `json:"canMultiSlot"`
	CanSpeedMode    bool         `json:"canSpeedMode"`
	CanMaxSpeedMode bool         `json:"canMaxSpeedMode"`
	CanLearnProfile bool         `json:"canLearnProfile"`
	MaxContextCap   int          `json:"maxContextCap"`
	LargerThanRAM   bool         `json:"largerThanRam"`
	TightRAM        bool         `json:"tightRam"`
	HasLearned      bool         `json:"hasLearned"`
	ContextHint     string       `json:"contextHint,omitempty"`
	SlotsHint       string       `json:"slotsHint,omitempty"`
	SpeedHint       string       `json:"speedHint,omitempty"`
	Warnings        []string     `json:"warnings,omitempty"`
	Items           []string     `json:"items"`
	Error           string       `json:"error,omitempty"`
	Measurement     *Measurement `json:"measurement,omitempty"`
	Stale           bool         `json:"stale"` // measured with other settings or another Basalt version
}

func isLargerThanRAM(m LocalModel, hw HardwareInfo) bool {
	return hw.RAMTotalGB > 0 && m.SizeGB > hw.RAMTotalGB
}

// isTightRAM reports when a model fills most of host RAM (or spills to SSD),
// so every GiB of RAM should go to model experts rather than caches/checkpoints.
func isTightRAM(m LocalModel, hw HardwareInfo) bool {
	if isLargerThanRAM(m, hw) {
		return true
	}
	if m.PlanSummary != nil {
		if m.PlanSummary.Verdict == "disk" || m.PlanSummary.Verdict == "ssd" {
			return true
		}
		if m.PlanSummary.HostAvailableGiB > 0 && m.PlanSummary.HostTotalGiB > m.PlanSummary.HostAvailableGiB*0.85 {
			return true
		}
	}
	return hw.RAMTotalGB > 0 && m.SizeGB > hw.RAMTotalGB*0.75
}

func normalizeSpeedMode(s string) string {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "fast":
		return "fast"
	case "max":
		return "max"
	default:
		return "balanced"
	}
}

// speedModeCapabilities returns whether a model has meaningful "fast" and "max"
// speed options in Basalt v0.10.0.
func speedModeCapabilities(m LocalModel) (canFast, canMax bool) {
	canFast = (m.SupportsNVFP4KV && m.Arch != "museglimmer") ||
		m.Arch == "deepseek41" || m.Arch == "hy4flash" || m.Arch == "ernie55"
	canMax = m.SupportsRelaxedDraft || m.Arch == "deepseek41"
	return canFast, canMax
}

// defaultChoice is the starting point for a model the user has not set up yet,
// taking both RAM pressure, VRAM size and model KV/slot architecture into account.
func defaultChoice(m LocalModel, hw HardwareInfo) ModelOverride {
	c := ModelOverride{MaxContext: 262144, Slots: 4, Vision: "dynamic", SpeedMode: "balanced"}
	tight := isTightRAM(m, hw)
	ramGB := nominalRAMGB(hw.RAMTotalGB)
	vramGB := float64(hw.GPU.TotalMiB) / 1024.0

	// Context defaults per architecture & hardware tier
	switch m.Arch {
	case "deepseek41":
		// DeepSeek fp8 KV is tiny (~95 MiB/100K): 131K loses 0 VRAM experts vs 64K
		// while keeping suffix-draft RAM small.
		c.MaxContext = 131072
	case "mistral5":
		// 131K saves ~0.8 GiB VRAM vs 262K on 16 GB cards (~9 experts/layer + prompt staging).
		if tight || (vramGB > 0 && vramGB <= 18) {
			c.MaxContext = 131072
		}
	case "inkling2":
		if vramGB > 0 && vramGB <= 13 {
			c.MaxContext = 65536
		} else if vramGB > 0 && vramGB <= 18 {
			c.MaxContext = 131072
		}
	case "qwen4exp":
		if tight || (ramGB > 0 && ramGB <= 48) || (vramGB > 0 && vramGB <= 13) {
			c.MaxContext = 131072
		}
	default:
		if tight {
			c.MaxContext = 131072
		}
	}

	// Clamp default context to what actually starts on this GPU when --gpu-plan knows it.
	if m.PlanSummary != nil && len(m.PlanSummary.LargestContext) > 0 {
		kv := m.BestKV("auto", false)
		if lc, ok := m.PlanSummary.LargestContext[kv]; ok && lc.Starts > 0 && c.MaxContext > lc.Starts {
			for _, step := range []int{262144, 131072, 65536, 32768, 16384} {
				if step <= lc.Starts {
					c.MaxContext = step
					break
				}
			}
		}
	}

	// Slot defaults per architecture & memory pressure
	if !m.SupportsMultiSlot {
		c.Slots = 1
	} else if tight {
		// Tight RAM / SSD spill: 1 slot avoids SSD thrashing and frees checkpoint/suffix RAM.
		c.Slots = 1
	} else if m.Arch == "mistral5" && ((vramGB > 0 && vramGB <= 20) || (ramGB > 0 && ramGB <= 64)) {
		// Each Mistral 5 slot takes 201 MiB of DeltaProduct state in VRAM.
		c.Slots = 1
	} else if m.Arch == "museglimmer" && vramGB > 0 && vramGB <= 18 {
		// Dense: every slot's caches take room from the context.
		c.Slots = 1
	} else if m.Arch == "inkling2" && vramGB > 0 && vramGB <= 18 {
		// Each additional Inkling 2 slot adds graph headroom in VRAM.
		c.Slots = 2
	} else if m.Arch == "qwen4exp" && ramGB > 0 && ramGB <= 48 {
		// On 32–48 GB RAM keep checkpoint/suffix RAM moderate.
		c.Slots = 2
	}

	if m.MaxContextCap > 0 && c.MaxContext > m.MaxContextCap {
		c.MaxContext = m.MaxContextCap
	}
	if !m.SupportsVision {
		c.Vision = "off"
	}
	return c
}

// choiceFor is the user's choice for m, with the gaps filled by the defaults.
func choiceFor(m LocalModel, form ServerConfigForm, hw HardwareInfo) ModelOverride {
	def := defaultChoice(m, hw)
	ov, _ := lookupOverride(form, m)
	if ov.MaxContext < 1024 {
		ov.MaxContext = def.MaxContext
	}
	if m.MaxContextCap > 0 && ov.MaxContext > m.MaxContextCap && strings.TrimSpace(form.RopeScaling) == "" {
		ov.MaxContext = m.MaxContextCap
	}
	if ov.Slots < 1 || !m.SupportsMultiSlot {
		ov.Slots = def.Slots
	}
	if strings.TrimSpace(ov.Vision) == "" || !m.SupportsVision {
		ov.Vision = def.Vision
	}
	canFast, canMax := speedModeCapabilities(m)
	ov.SpeedMode = normalizeSpeedMode(ov.SpeedMode)
	if ov.SpeedMode == "max" && !canMax {
		if canFast {
			ov.SpeedMode = "fast"
		} else {
			ov.SpeedMode = "balanced"
		}
	} else if ov.SpeedMode == "fast" && !canFast {
		ov.SpeedMode = "balanced"
	}
	if !m.SupportsAdaptive {
		ov.LearnProfile = false
	}
	return ov
}

// autoForm fills the base settings of an "auto" form for its (one) model.
func (a *App) autoForm(form ServerConfigForm) ServerConfigForm {
	if form.Preset != autoPreset {
		return form
	}
	selected, hw := a.selectedLocalModels(form)
	if len(selected) == 0 {
		return form
	}
	m := selected[0]
	form.SelectedModelPaths = []string{m.Path}

	choice := choiceFor(m, form, hw)
	overrides := make(map[string]ModelOverride, len(form.ModelOverrides)+1)
	for k, v := range form.ModelOverrides {
		overrides[k] = v
	}
	overrides[m.FileName] = choice
	form.ModelOverrides = overrides
	form.MaxContext, form.Slots, form.Vision = choice.MaxContext, choice.Slots, choice.Vision

	pinned := map[string]bool{}
	for _, p := range form.Pins {
		pinned[p] = true
	}
	setStr := func(key string, dst *string, v string) {
		if !pinned[key] {
			*dst = v
		}
	}
	setInt := func(key string, dst *int, v int) {
		if !pinned[key] {
			*dst = v
		}
	}

	tight := isTightRAM(m, hw)
	setStr("kv", &form.KV, "auto")
	drafter := "auto"
	if m.DrafterTooBig && !isMultiGPUSpec(form.GPU) && strings.TrimSpace(form.Spec) == "" {
		drafter = "off"
	}
	setStr("drafter", &form.Drafter, drafter)
	// Leave vram-reserve-mib unset (0) so Basalt v0.10.0 applies each model's own
	// calibrated default (512 MiB Mistral, 700/300 MiB Qwen4, 1024 MiB Gemma/Inkling/Muse).
	setInt("vramReserveMib", &form.VRAMReserveMiB, 0)
	setInt("cacheDiskMib", &form.CacheDiskMiB, 32768)
	if tight {
		// Every GiB of RAM goes to experts; keep n-gram table on SSD and shrink checkpoints.
		setStr("ple", &form.PLE, "direct")
		setInt("ramReserveMib", &form.RAMReserveMiB, 2048)
		setInt("cacheRamMib", &form.CacheRAMMiB, 0)
		if strings.TrimSpace(form.PromptCache) == "" {
			form.PromptCache = "3"
		}
		if strings.TrimSpace(form.CheckpointPoolMiB) == "" {
			form.CheckpointPoolMiB = "1024"
		}
	} else {
		setStr("ple", &form.PLE, "auto")
		setInt("ramReserveMib", &form.RAMReserveMiB, 4096)
		cache := 8192
		if nominalRAMGB(hw.RAMTotalGB) < 48 {
			cache = 2048
		}
		setInt("cacheRamMib", &form.CacheRAMMiB, cache)
	}

	// Lossless speed defaults when the user did not override them explicitly.
	if m.SupportsVision && !strings.EqualFold(form.Vision, "off") {
		form.MediaCache = true
	}
	if form.CacheRAMMiB > 0 && strings.TrimSpace(form.ConvCacheEviction) == "" {
		form.ConvCacheEviction = "value"
	}
	if form.Slots > 1 && hw.GPU.TotalMiB > 0 && hw.GPU.TotalMiB <= 24576 &&
		(form.CacheRAMMiB > 0 || form.CacheDiskMiB > 0) && strings.TrimSpace(form.ConvIdleSeconds) == "" {
		form.ConvIdleSeconds = "300"
	}

	form.Lazy = false
	form.VRAMElastic = false
	form.OpenBrowser = false
	return form
}

// detectBottleneckWarnings spots stale global or legacy probe overrides that
// silently throttle the currently selected model.
func detectBottleneckWarnings(m LocalModel, form ServerConfigForm, hw HardwareInfo,
	probe, fit map[string]map[string]interface{}, hasProbeBin bool) []string {
	var warns []string
	// 1. Legacy probe_overrides pool-workers throttling CPU expert pool
	if po := probe[m.FileName]; po != nil {
		if pw, ok := toInt(po["pool-workers"]); ok && pw > 0 {
			if _, hasTuned := learnedPoolWorkersFor(fit, m.FileName); !hasTuned && strings.TrimSpace(form.PoolWorkers) == "" {
				if hw.CPUCores >= 6 && pw < hw.CPUCores-1 {
					warns = append(warns, fmt.Sprintf(
						tr("An old probe value limits CPU experts to %d of %d cores (pool-workers=%d).",
							"Ein alter Probe-Wert begrenzt CPU-Experten auf %d von %d Kernen (pool-workers=%d)."),
						pw, hw.CPUCores, pw))
				} else if !hasProbeBin {
					warns = append(warns, fmt.Sprintf(
						tr("An old probe value sets pool-workers=%d for this model.",
							"Ein alter Probe-Wert setzt pool-workers=%d für dieses Modell."), pw))
				}
			}
		}
	}
	// 2. Global --spec below this model's drafter default
	if sp, ok := parseOptInt(form.Spec); ok && sp > 0 && m.SpecDefault > 0 && sp < m.SpecDefault {
		warns = append(warns, fmt.Sprintf(
			tr("Global option --spec %d slows this model's drafter (default is %d).",
				"Globale Option --spec %d bremst den Drafter dieses Modells (Standard ist %d)."),
			sp, m.SpecDefault))
	}
	// 3. Global --resident-budget-gib capping RAM well below system memory
	if rb, ok := parseOptFloat(form.ResidentBudgetGiB); ok && rb > 0 && hw.RAMTotalGB > 0 && rb < hw.RAMTotalGB*0.65 {
		warns = append(warns, fmt.Sprintf(
			tr("Global RAM expert budget (%.0f GiB) is much smaller than your %.0f GB system memory.",
				"Globales RAM-Experten-Budget (%.0f GiB) ist deutlich kleiner als deine %.0f GB Arbeitsspeicher."),
			rb, hw.RAMTotalGB))
	}
	// 4. Global --kv-pool full (either refused or wastes VRAM on tight cards)
	if strings.EqualFold(strings.TrimSpace(form.KVPool), "full") {
		warns = append(warns, tr("Global option --kv-pool full tries to reserve all slots up front instead of letting KV grow dynamically.",
			"Globale Option --kv-pool full versucht, alle Slots vorab zu reservieren, statt KV dynamisch wachsen zu lassen."))
	}
	return warns
}

func contextHintFor(m LocalModel, form ServerConfigForm, hw HardwareInfo, autoSwitchedKV bool) string {
	if autoSwitchedKV {
		return tr("Automatically uses compact nvfp4 KV so this context fits on your card.",
			"Nutzt automatisch kompaktes nvfp4-KV, damit dieser Kontext auf die Karte passt.")
	}
	if m.PlanSummary != nil && m.PlanSummary.TotalExperts > 0 && m.PlanSummary.VRAMExpertsFull > 0 &&
		m.PlanSummary.VRAMExpertsFull < m.PlanSummary.VRAMExperts {
		return fmt.Sprintf(tr("At full context, about %d of %d experts stay in VRAM.",
			"Bei vollem Kontext bleiben etwa %d von %d Experten im VRAM."),
			m.PlanSummary.VRAMExpertsFull, m.PlanSummary.TotalExperts)
	}
	vramGB := float64(hw.GPU.TotalMiB) / 1024.0
	if m.Arch == "mistral5" && form.MaxContext >= 262144 && vramGB > 0 && vramGB <= 18 {
		return tr("131K saves ~0.8 GB VRAM for more experts and prompt staging on a 16 GB card.",
			"131K spart ~0,8 GB VRAM für mehr Experten & Prompt-Staging auf einer 16-GB-Karte.")
	}
	return ""
}

func slotsHintFor(m LocalModel, form ServerConfigForm, hw HardwareInfo) string {
	if form.Slots <= 1 {
		return ""
	}
	if isTightRAM(m, hw) {
		return tr("With tight RAM, 1 conversation is noticeably faster (less RAM and SSD pressure).",
			"Bei knappem RAM ist 1 Gespräch spürbar schneller (weniger RAM- und SSD-Druck).")
	}
	if m.Arch == "mistral5" {
		return fmt.Sprintf(tr("Each extra conversation takes 201 MiB of VRAM (%d MiB total).",
			"Jedes zusätzliche Gespräch belegt 201 MiB VRAM (gesamt %d MiB)."), form.Slots*201)
	}
	return ""
}

func speedHintFor(m LocalModel, mode string) string {
	switch mode {
	case "fast":
		switch m.Arch {
		case "qwen4exp":
			return tr("Uses nvfp4 KV: ~5–10% faster and keeps hundreds more experts in VRAM.",
				"Nutzt nvfp4-KV: ~5–10 % schneller und hält hunderte Experten mehr im VRAM.")
		case "deepseek41", "hy4flash", "ernie55":
			return tr("Uses gentle route-prior: noticeably faster writing with minimal quality impact.",
				"Nutzt sanftes route-prior: spürbar schnelleres Schreiben bei minimaler Abweichung.")
		default:
			return tr("Uses compact nvfp4 KV to keep more experts in VRAM.",
				"Nutzt kompaktes nvfp4-KV, damit mehr Experten im VRAM bleiben.")
		}
	case "max":
		switch m.Arch {
		case "qwen4exp":
			return tr("Adds relaxed-drafting (0.5) & tail-skip: faster sampling; greedy, tools & JSON stay exact.",
				"Zusätzlich relaxed-drafting (0.5) & tail-skip: schnelleres Sampling; Tools & JSON bleiben exakt.")
		case "deepseek41":
			return tr("Adds route-prior (0.1) & route-tail-skip (5): fastest writing with slight routing drift.",
				"Zusätzlich route-prior (0.1) & route-tail-skip (5): höchstes Tempo mit leichter Abweichung.")
		}
	}
	return ""
}

// hasSpilledExperts reports whether at least some experts sit outside VRAM
// (at start or once context fills). Returns true when no GPU plan is known yet.
func hasSpilledExperts(m LocalModel) bool {
	if m.PlanSummary == nil || m.PlanSummary.TotalExperts == 0 {
		return true
	}
	if m.PlanSummary.VRAMShare < 0.99 {
		return true
	}
	return m.PlanSummary.VRAMExpertsFull > 0 && m.PlanSummary.VRAMExpertsFull < m.PlanSummary.TotalExperts
}

// GetAutoInfo describes what a start of the form's model would use. It reads the
// values from the config that would be written, so it cannot drift from it.
func (a *App) GetAutoInfo(form ServerConfigForm) AutoInfo {
	form.Preset = autoPreset
	form = a.autoForm(form)
	selected, hw := a.selectedLocalModels(form)
	if len(selected) == 0 {
		return AutoInfo{Error: tr("Model not found.", "Modell nicht gefunden.")}
	}
	m := selected[0]
	ov, _ := lookupOverride(form, m)
	canFast, canMax := speedModeCapabilities(m)
	preferCompact := ov.SpeedMode == "fast" || ov.SpeedMode == "max"
	_, autoSwitchedKV := m.BestKVForContext(form.KV, preferCompact, form.MaxContext)

	canLearn := m.SupportsAdaptive && hasSpilledExperts(m)

	info := AutoInfo{
		FileName:        m.FileName,
		MaxContext:      form.MaxContext,
		Slots:           form.Slots,
		Vision:          !strings.EqualFold(form.Vision, "off"),
		SpeedMode:       normalizeSpeedMode(ov.SpeedMode),
		LearnProfile:    ov.LearnProfile && canLearn,
		CanVision:       m.SupportsVision,
		CanMultiSlot:    m.SupportsMultiSlot,
		CanSpeedMode:    canFast,
		CanMaxSpeedMode: canMax,
		CanLearnProfile: canLearn,
		MaxContextCap:   m.MaxContextCap,
		LargerThanRAM:   isLargerThanRAM(m, hw),
		TightRAM:        isTightRAM(m, hw),
		ContextHint:     contextHintFor(m, form, hw, autoSwitchedKV),
		SlotsHint:       slotsHintFor(m, form, hw),
		SpeedHint:       speedHintFor(m, normalizeSpeedMode(ov.SpeedMode)),
		Items:           []string{},
	}
	a.mu.RLock()
	if ms, ok := a.state.Measurements[m.FileName]; ok {
		cp := ms
		info.Measurement = &cp
		info.Stale = ms.MaxContext != form.MaxContext || ms.Slots != form.Slots ||
			ms.Vision != info.Vision || ms.Version != a.installedVersion
	}
	info.HasLearned = hasLearnedOverrides(a.state.FitOverrides, a.state.ProbeOverrides, m.FileName)
	info.Warnings = detectBottleneckWarnings(m, form, hw, a.state.ProbeOverrides, a.state.FitOverrides, a.hasProbeBinary())
	a.mu.RUnlock()

	cfg, err := a.buildConfigMap(form, filepath.Join(a.basaltDir, "configs", "gui_active.json"))
	if err != nil {
		info.Error = err.Error()
		return info
	}
	info.Items = describeConfig(m, cfg, info.Measurement)
	return info
}

func mibText(mib int) string {
	if mib%1024 == 0 {
		return fmt.Sprintf("%d GB", mib/1024)
	}
	return fmt.Sprintf("%.1f GB", float64(mib)/1024)
}

// describeConfig says in plain words what a rendered config does.
func describeConfig(m LocalModel, cfg map[string]interface{}, ms *Measurement) []string {
	entries, _ := cfg["models"].([]map[string]interface{})
	if len(entries) == 0 {
		return []string{}
	}
	e := entries[0]
	engine, _ := cfg["engine"].(map[string]interface{})
	get := func(key string) (interface{}, bool) {
		if v, ok := e[key]; ok {
			return v, true
		}
		v, ok := engine[key]
		return v, ok
	}
	items := []string{}
	if ec, ok := toInt(e["expert-cache"]); ok && ec > 0 {
		s := fmt.Sprintf(tr("At most %d experts on the graphics card, to leave room for reading long texts", "Höchstens %d Experten auf der Grafikkarte, damit Platz zum Einlesen langer Texte bleibt"), ec)
		if ms != nil && len(ms.Variants) > 1 {
			s += tr(" (found in a test run)", " (im Testlauf ermittelt)")
		}
		items = append(items, s)
	}
	if pw, ok := toInt(e["pool-workers"]); ok && pw > 0 {
		items = append(items, fmt.Sprintf(tr("%d CPU threads for experts in system memory", "%d CPU-Threads für Experten im Arbeitsspeicher"), pw))
	}
	if pcs, ok := toFloat(e["prefill-cpu-share"]); ok {
		items = append(items, fmt.Sprintf(tr("Prompt reading CPU share: %.0f%%", "CPU-Anteil beim Einlesen von Texten: %.0f %%"), pcs*100))
	}
	if as, ok := toInt(e["adapt-swaps"]); ok {
		items = append(items, fmt.Sprintf(tr("Adaptive expert swaps per round: %d", "Adaptive Experten-Swaps pro Runde: %d"), as))
	}
	if v, ok := e["kv-pool"]; ok {
		items = append(items, fmt.Sprintf(tr("Context memory reserved on the graphics card (kv-pool %v)", "Kontextspeicher fest auf der Grafikkarte reserviert (kv-pool %v)"), v))
	} else if archRefusesKVFloor[m.Arch] {
		items = append(items, tr("The graphics card always has room for one conversation with the full context", "Auf der Grafikkarte ist immer Platz für ein Gespräch mit vollem Kontext"))
	} else {
		items = append(items, tr("The context memory grows with the conversation instead of taking everything up front", "Der Kontextspeicher wächst mit dem Gespräch, statt vorab alles zu belegen"))
	}
	if kv, ok := e["kv"].(string); ok && kv != "" {
		items = append(items, tr("Context format ", "Kontextformat ")+kv)
	}
	if sp, ok := toInt(e["spec"]); ok && sp == 0 && m.DrafterTooBig {
		items = append(items, tr("Drafter off, because it leaves too little room for the context on this card", "Drafter aus, weil auf dieser Karte sonst zu wenig Platz für den Kontext bleibt"))
	}
	if rd, ok := e["relaxed-drafting"]; ok {
		items = append(items, fmt.Sprintf(tr("Relaxed drafting active (threshold %v)", "Relaxed Drafting aktiv (Schwelle %v)"), rd))
	}
	if rp, ok := e["route-prior"]; ok {
		items = append(items, fmt.Sprintf(tr("Route prior active (%v) for faster writing", "Route-Prior aktiv (%v) für schnelleres Schreiben"), rp))
	}
	if rts, ok := e["route-tail-skip"]; ok {
		items = append(items, fmt.Sprintf(tr("Route tail skip active (rank %v)", "Route-Tail-Skip aktiv (Rang %v)"), rts))
	}
	if eps, ok := e["expert-profile-save"].(string); ok && eps != "" {
		items = append(items, tr("Learned GPU expert placement is saved across restarts", "Gelernte GPU-Experten-Platzierung wird über Neustarts gemerkt"))
	}
	if p, ok := e["ple-io"].(string); ok {
		if p == "direct" {
			items = append(items, tr("The model's word table stays on the SSD", "Die Worttabelle des Modells bleibt auf der SSD"))
		} else if p == "ram" {
			items = append(items, tr("The model's word table is held in system memory", "Die Worttabelle des Modells liegt im Arbeitsspeicher"))
		}
	}
	if mc, ok := get("media-cache"); ok {
		if on, _ := mc.(bool); on {
			items = append(items, tr("Image embeddings are cached in memory for follow-up turns", "Bild-Embeddings werden für Folgezüge im Speicher gehalten"))
		}
	}
	if b, ok := get("resident-budget-gib"); ok {
		items = append(items, fmt.Sprintf(tr("Up to %v GiB of experts in system memory", "Bis zu %v GiB Experten im Arbeitsspeicher"), b))
	}
	if v, ok := get("ram-reserve-mib"); ok {
		if r, ok := toInt(v); ok && r > 0 {
			items = append(items, mibText(r)+tr(" of system memory stay free for Windows", " Arbeitsspeicher bleiben für Windows frei"))
		}
	}
	if v, ok := get("vram-reserve-mib"); ok {
		if r, ok := toInt(v); ok && r > 0 {
			items = append(items, fmt.Sprintf(tr("%d MiB graphics memory reserved (pinned)", "%d MiB Grafikspeicher reserviert (festgelegt)"), r))
		}
	} else {
		items = append(items, tr("Graphics memory reserve follows Basalt's per-model default", "Grafikspeicher-Reserve folgt dem modellspezifischen Basalt-Standard"))
	}
	return items
}
