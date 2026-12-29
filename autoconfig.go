package main

import (
	"fmt"
	"path/filepath"
	"sort"
	"strconv"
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
	HasLearned      bool              `json:"hasLearned"`
	ContextHint     string            `json:"contextHint,omitempty"`
	SlotsHint       string            `json:"slotsHint,omitempty"`
	VisionHint      string            `json:"visionHint,omitempty"`
	SpeedHint       string            `json:"speedHint,omitempty"`
	ContextTip      string            `json:"contextTip,omitempty"`
	SlotsTip        string            `json:"slotsTip,omitempty"`
	VisionTip       string            `json:"visionTip,omitempty"`
	SpeedTip        string            `json:"speedTip,omitempty"`
	PlanWarning     string            `json:"planWarning,omitempty"`
	PlanChecking    bool              `json:"planChecking,omitempty"`
	Warnings        []string          `json:"warnings,omitempty"`
	Items           []string          `json:"items"`
	Diff            []ConfigDiffEntry `json:"diff,omitempty"`
	StartCommand    string            `json:"startCommand,omitempty"`
	DirectCommand   string            `json:"directCommand,omitempty"`
	Error           string            `json:"error,omitempty"`
	Measurement     *Measurement      `json:"measurement,omitempty"`
	Stale           bool              `json:"stale"` // measured with other settings or another Basalt version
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
		if hw.RAMTotalGB > 0 {
			if m.PlanSummary.HostTotalGiB > hw.RAMTotalGB*0.85 {
				return true
			}
		} else if m.PlanSummary.HostAvailableGiB > 0 && m.PlanSummary.HostTotalGiB > m.PlanSummary.HostAvailableGiB*0.85 {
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
	if !m.SupportsProfileSave {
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
	// Leave vram-reserve-mib unset (0) so Basalt v0.12.0 applies each model's own
	// calibrated default (512 MiB Mistral & Hy4-flash, 700/300 MiB Qwen4, 1024 MiB Gemma/Inkling/Muse).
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
	if !pinned["mediaCache"] && m.SupportsVision && !strings.EqualFold(form.Vision, "off") {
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

func ctxShort(tokens int) string {
	if tokens >= 1048576 {
		return "1M"
	}
	if tokens <= 0 {
		return "0"
	}
	return fmt.Sprintf("%dK", (tokens+512)/1024)
}

func planMaxContextText(p *ModelPlanSummary, effKV string) string {
	if p == nil {
		return ""
	}
	lc := p.LargestContext[effKV]
	if lc.Starts > 0 {
		if effKV != "nvfp4" {
			if nv, ok := p.LargestContext["nvfp4"]; ok && nv.Starts > lc.Starts {
				return fmt.Sprintf(tr("max ~%s with %s, ~%s with nvfp4", "max. ~%s mit %s, ~%s mit nvfp4"), ctxShort(lc.Starts), effKV, ctxShort(nv.Starts))
			}
		}
		return fmt.Sprintf(tr("max ~%s with %s", "max. ~%s mit %s"), ctxShort(lc.Starts), effKV)
	}
	if nv, ok := p.LargestContext["nvfp4"]; ok && nv.Starts > 0 {
		return fmt.Sprintf(tr("max ~%s with nvfp4", "max. ~%s mit nvfp4"), ctxShort(nv.Starts))
	}
	return ""
}

func planWarningFor(m LocalModel, form ServerConfigForm, effKV string, livePlan *ModelPlanSummary) string {
	if livePlan != nil && livePlan.Verdict == "no" {
		maxTxt := planMaxContextText(livePlan, effKV)
		if maxTxt != "" {
			if form.Slots > 1 {
				return fmt.Sprintf(tr("%s with %d conversations does not fit in VRAM (%s). Lower context or parallel conversations.",
					"%s mit %d Gesprächen passt nicht ins VRAM (%s). Kontext oder parallele Gespräche verringern."),
					ctxShort(form.MaxContext), form.Slots, maxTxt)
			}
			return fmt.Sprintf(tr("%s does not fit in VRAM (%s). Lower context.",
				"%s passt nicht ins VRAM (%s). Kontext verringern."),
				ctxShort(form.MaxContext), maxTxt)
		}
		if livePlan.Why != "" {
			return fmt.Sprintf(tr("Does not fit in VRAM: %s", "Passt nicht ins VRAM: %s"), livePlan.Why)
		}
		return tr("This combination does not fit in your graphics memory. Lower context or parallel conversations.",
			"Diese Kombination passt nicht in deinen Grafikspeicher. Kontext oder parallele Gespräche verringern.")
	}
	if m.Dense && m.PlanSummary != nil {
		if lc, ok := m.PlanSummary.LargestContext[effKV]; ok && lc.Starts > 0 && form.MaxContext > lc.Starts {
			if form.Slots > 1 {
				return fmt.Sprintf(tr("%s with %d conversations may not fit in VRAM (max ~%s with %s). Lower context or conversations.",
					"%s mit %d Gesprächen passt voraussichtlich nicht ins VRAM (max. ~%s mit %s). Kontext oder Gespräche verringern."),
					ctxShort(form.MaxContext), form.Slots, ctxShort(lc.Starts), effKV)
			}
			return fmt.Sprintf(tr("%s exceeds the estimated limit of ~%s with %s.",
				"%s überschreitet das geschätzte Limit von ~%s mit %s."),
				ctxShort(form.MaxContext), ctxShort(lc.Starts), effKV)
		}
	}
	return ""
}

func contextHintFor(m LocalModel, form ServerConfigForm, hw HardwareInfo, def ModelOverride, effKV string, autoSwitchedKV bool, livePlan *ModelPlanSummary) string {
	active := m.PlanSummary
	if livePlan != nil {
		active = livePlan
	}
	if livePlan != nil && livePlan.Verdict == "no" {
		maxTxt := planMaxContextText(livePlan, effKV)
		if maxTxt != "" {
			return fmt.Sprintf(tr("Too large for VRAM (%s) — lower context or conversations.",
				"Zu groß für VRAM (%s) — Kontext oder Gespräche senken."), maxTxt)
		}
		return tr("Too large for VRAM — lower context or conversations.",
			"Zu groß für VRAM — Kontext oder Gespräche senken.")
	}
	if form.MaxContext > def.MaxContext {
		vramGB := float64(hw.GPU.TotalMiB) / 1024.0
		if active != nil && active.TotalExperts > 0 && active.VRAMExpertsFull > 0 {
			return fmt.Sprintf(tr("Recommended: %s. At %s, about %d of %d experts stay in VRAM at full context.",
				"Empfohlen: %s. Bei %s bleiben bei vollem Kontext etwa %d von %d Experten im VRAM."),
				ctxShort(def.MaxContext), ctxShort(form.MaxContext), active.VRAMExpertsFull, active.TotalExperts)
		}
		if m.Arch == "mistral5" && vramGB > 0 && vramGB <= 18 {
			return fmt.Sprintf(tr("Recommended: %s. Larger context uses ~0.8 GB more VRAM on a 16 GB card.",
				"Empfohlen: %s. Mehr Kontext belegt auf einer 16-GB-Karte ~0,8 GB mehr VRAM."),
				ctxShort(def.MaxContext))
		}
		if autoSwitchedKV {
			return fmt.Sprintf(tr("Recommended: %s. Uses compact nvfp4 KV so %s fits on your card.",
				"Empfohlen: %s. Nutzt kompaktes nvfp4-KV, damit %s auf die Karte passt."),
				ctxShort(def.MaxContext), ctxShort(form.MaxContext))
		}
		return fmt.Sprintf(tr("Recommended: %s. Larger context needs more VRAM and reduces headroom.",
			"Empfohlen: %s. Mehr Kontext braucht mehr VRAM und lässt weniger Spielraum."),
			ctxShort(def.MaxContext))
	}
	if form.MaxContext < def.MaxContext {
		if m.Dense {
			return fmt.Sprintf(tr("Recommended: %s. Smaller context leaves more free VRAM headroom.",
				"Empfohlen: %s. Kleinerer Kontext lässt mehr freien VRAM-Spielraum."),
				ctxShort(def.MaxContext))
		}
		if active != nil && active.TotalExperts > 0 && active.VRAMExpertsFull > 0 {
			return fmt.Sprintf(tr("Recommended: %s. Smaller context keeps about %d of %d experts in VRAM.",
				"Empfohlen: %s. Kleinerer Kontext hält etwa %d von %d Experten im VRAM."),
				ctxShort(def.MaxContext), active.VRAMExpertsFull, active.TotalExperts)
		}
		return fmt.Sprintf(tr("Recommended: %s. Smaller context leaves more VRAM for experts and faster prompt reading.",
			"Empfohlen: %s. Kleinerer Kontext lässt mehr VRAM für Experten und schnelleres Einlesen."),
			ctxShort(def.MaxContext))
	}
	if autoSwitchedKV {
		return tr("Automatically uses compact nvfp4 KV so this context fits on your card.",
			"Nutzt automatisch kompaktes nvfp4-KV, damit dieser Kontext auf die Karte passt.")
	}
	if active != nil && active.TotalExperts > 0 && active.VRAMExpertsFull > 0 &&
		active.VRAMExpertsFull < active.VRAMExperts {
		return fmt.Sprintf(tr("At full context, about %d of %d experts stay in VRAM.",
			"Bei vollem Kontext bleiben etwa %d von %d Experten im VRAM."),
			active.VRAMExpertsFull, active.TotalExperts)
	}
	return ""
}

func contextTipFor(m LocalModel, hw HardwareInfo, def ModelOverride, effKV string, autoSwitchedKV bool) string {
	vramGB := float64(hw.GPU.TotalMiB) / 1024.0
	if m.Dense {
		if autoSwitchedKV {
			return fmt.Sprintf(tr("Recommended for your PC: %s. The model and KV cache share VRAM; compact nvfp4 is enabled automatically so this length fits.",
				"Empfohlen für deinen PC: %s. Modell und KV-Cache teilen sich den VRAM; kompaktes nvfp4 ist automatisch aktiv, damit diese Länge passt."),
				ctxShort(def.MaxContext))
		}
		return fmt.Sprintf(tr("Recommended for your PC: %s (format %s). The whole model and its context share the graphics memory.",
			"Empfohlen für deinen PC: %s (Format %s). Das ganze Modell und sein Kontext teilen sich den Grafikspeicher."),
			ctxShort(def.MaxContext), effKV)
	}
	if m.Arch == "deepseek41" {
		return fmt.Sprintf(tr("Recommended for your PC: %s. DeepSeek fp8 KV is very compact while keeping suffix-draft RAM low.",
			"Empfohlen für deinen PC: %s. DeepSeeks fp8-KV ist sehr kompakt und hält den Suffix-Draft-RAM gering."),
			ctxShort(def.MaxContext))
	}
	if m.Arch == "mistral5" && vramGB > 0 && vramGB <= 18 {
		return fmt.Sprintf(tr("Recommended for your PC: %s. On a 16 GB card this saves ~0.8 GB VRAM for extra experts and prompt staging.",
			"Empfohlen für deinen PC: %s. Auf einer 16-GB-Karte spart das ~0,8 GB VRAM für mehr Experten und Prompt-Staging."),
			ctxShort(def.MaxContext))
	}
	if isTightRAM(m, hw) {
		return fmt.Sprintf(tr("Recommended for your PC: %s. Chosen lower because RAM is tight, leaving more headroom for experts.",
			"Empfohlen für deinen PC: %s. Niedriger gewählt, weil RAM knapp ist und mehr Platz für Experten bleiben soll."),
			ctxShort(def.MaxContext))
	}
	return fmt.Sprintf(tr("Recommended for your PC: %s (format %s). Balances long conversations with keeping plenty of experts in VRAM.",
		"Empfohlen für deinen PC: %s (Format %s). Verbindet lange Gespräche mit möglichst vielen Experten im VRAM."),
		ctxShort(def.MaxContext), effKV)
}

func slotsHintFor(m LocalModel, form ServerConfigForm, hw HardwareInfo, def ModelOverride, effKV string, livePlan *ModelPlanSummary) string {
	active := m.PlanSummary
	if livePlan != nil {
		active = livePlan
	}
	if form.Slots > def.Slots {
		if m.Dense {
			if maxTxt := planMaxContextText(livePlan, effKV); maxTxt != "" {
				return fmt.Sprintf(tr("Recommended: %d. Extra conversations share VRAM with context (%s).",
					"Empfohlen: %d. Zusätzliche Gespräche teilen sich VRAM mit dem Kontext (%s)."),
					def.Slots, maxTxt)
			}
			return fmt.Sprintf(tr("Recommended: %d. Extra conversations take batch VRAM away from the context.",
				"Empfohlen: %d. Zusätzliche Gespräche nehmen dem Kontext VRAM für Batch-Puffer weg."),
				def.Slots)
		}
		if m.Arch == "mistral5" {
			if active != nil && active.TotalExperts > 0 && active.VRAMExpertsFull > 0 {
				return fmt.Sprintf(tr("Recommended: %d. Uses %d MiB slot state in VRAM (~%d of %d experts at full context) and raises RAM pressure.",
					"Empfohlen: %d. Belegt %d MiB Slot-State im VRAM (~%d von %d Experten bei vollem Kontext) und erhöht den RAM-Druck."),
					def.Slots, form.Slots*201, active.VRAMExpertsFull, active.TotalExperts)
			}
			return fmt.Sprintf(tr("Recommended: %d. Each extra conversation takes 201 MiB of VRAM (%d MiB total) and raises RAM pressure.",
				"Empfohlen: %d. Jedes zusätzliche Gespräch belegt 201 MiB VRAM (%d MiB gesamt) und erhöht den RAM-Druck."),
				def.Slots, form.Slots*201)
		}
		if isTightRAM(m, hw) {
			return fmt.Sprintf(tr("Recommended: %d. With tight RAM, parallel conversations add RAM and SSD pressure and run slower.",
				"Empfohlen: %d. Bei knappem RAM erhöhen parallele Gespräche den RAM- und SSD-Druck und laufen langsamer."),
				def.Slots)
		}
		return fmt.Sprintf(tr("Recommended: %d. Extra conversations reserve additional VRAM and RAM buffers.",
			"Empfohlen: %d. Zusätzliche Gespräche belegen weiteren VRAM- und RAM-Puffer."),
			def.Slots)
	}
	if form.Slots < def.Slots {
		return fmt.Sprintf(tr("Recommended: %d. Fewer conversations free VRAM and RAM for context and experts.",
			"Empfohlen: %d. Weniger Gespräche geben VRAM und RAM für Kontext und Experten frei."),
			def.Slots)
	}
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

func slotsTipFor(m LocalModel, hw HardwareInfo, def ModelOverride) string {
	if m.Dense {
		return fmt.Sprintf(tr("Recommended for your PC: %d. Dense models keep everything in VRAM, so extra slots reduce the maximum context length.",
			"Empfohlen für deinen PC: %d. Dichte Modelle halten alles im VRAM; zusätzliche Slots verringern den maximalen Kontext."),
			def.Slots)
	}
	if isTightRAM(m, hw) {
		return fmt.Sprintf(tr("Recommended for your PC: %d. RAM is tight or spills to SSD, so 1 conversation avoids thrashing and extra checkpoint memory.",
			"Empfohlen für deinen PC: %d. RAM ist knapp oder lagert auf SSD aus; 1 Gespräch vermeidet Thrashing und extra Checkpoint-RAM."),
			def.Slots)
	}
	if m.Arch == "mistral5" {
		return fmt.Sprintf(tr("Recommended for your PC: %d. Each Mistral 5 slot takes 201 MiB of DeltaProduct state in VRAM plus extra RAM.",
			"Empfohlen für deinen PC: %d. Jeder Mistral-5-Slot belegt 201 MiB DeltaProduct-State im VRAM plus zusätzliches RAM."),
			def.Slots)
	}
	return fmt.Sprintf(tr("Recommended for your PC: %d. Your GPU and RAM handle parallel conversations comfortably with dynamic KV growth.",
		"Empfohlen für deinen PC: %d. Deine GPU und dein RAM tragen parallele Gespräche dank dynamischem KV-Wachstum gut."),
		def.Slots)
}

func visionHintFor(m LocalModel, form ServerConfigForm, def ModelOverride) string {
	if !m.SupportsVision {
		return ""
	}
	defOn := !strings.EqualFold(def.Vision, "off")
	nowOn := !strings.EqualFold(form.Vision, "off")
	if defOn && !nowOn {
		return tr("Recommended: On (dynamic). Turning it off frees ~1.5–3 GB of host RAM for the encoder.",
			"Empfohlen: An (dynamic). Ausschalten gibt ~1,5–3 GB Arbeitsspeicher für den Encoder frei.")
	}
	return ""
}

func visionTipFor(def ModelOverride) string {
	if !strings.EqualFold(def.Vision, "off") {
		return tr("Recommended: On (dynamic). The encoder uses 0 GB standing VRAM and loads on demand when a picture arrives (~1.5–3 GB pinned RAM).",
			"Empfohlen: An (dynamic). Der Encoder belegt 0 GB dauerhaftes VRAM und lädt erst bei einem Bild (~1,5–3 GB pinned RAM).")
	}
	return tr("Enables reading images (and video where supported) via the dynamic encoder.",
		"Aktiviert das Verstehen von Bildern (und ggf. Videos) über den dynamischen Encoder.")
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

func speedTipFor(m LocalModel, mode string) string {
	if mode == "balanced" {
		return tr("Recommended: Balanced. Keeps full model quality and exact sampling without routing or drafting shortcuts.",
			"Empfohlen: Ausgewogen. Hält volle Modellqualität und exaktes Sampling ohne Routing- oder Drafting-Abkürzungen.")
	}
	if mode == "fast" {
		if m.Arch == "qwen4exp" {
			return tr("Switched from Balanced: uses compact nvfp4 KV so more experts stay in VRAM for faster output.",
				"Geändert gegenüber Ausgewogen: nutzt kompaktes nvfp4-KV für mehr Experten im VRAM und höheres Tempo.")
		}
		return tr("Switched from Balanced: trades a tiny amount of precision/routing for higher throughput.",
			"Geändert gegenüber Ausgewogen: tauscht minimal Präzision/Routing gegen höheres Tempo.")
	}
	return tr("Switched from Balanced: maximum speed using relaxed drafting / route shortcuts (greedy, tools and JSON stay exact where supported).",
		"Geändert gegenüber Ausgewogen: maximales Tempo über Relaxed Drafting / Routing-Abkürzungen (Greedy, Tools und JSON bleiben wo unterstützt exakt).")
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

func (a *App) modelWithSlotLimits(m LocalModel, form ServerConfigForm) (LocalModel, *ModelPlanSummary, bool) {
	ov, _ := lookupOverride(form, m)
	gpu := strings.TrimSpace(form.GPU)
	if strings.TrimSpace(ov.GPU) != "" {
		gpu = strings.TrimSpace(ov.GPU)
	}
	if gpu == "" {
		gpu = "0"
	}
	spec := m.SpecDefault
	if strings.EqualFold(strings.TrimSpace(form.Drafter), "off") || strings.EqualFold(strings.TrimSpace(ov.Drafter), "off") {
		spec = 0
	} else if sv, ok := parseOptInt(ov.Spec); ok && sv >= 0 {
		spec = sv
	} else if sv, ok := parseOptInt(form.Spec); ok && sv >= 0 {
		spec = sv
	}
	vis := m.SupportsVision && !strings.EqualFold(form.Vision, "off")
	slots := effectiveSlots(m, form.Slots)
	preferCompact := ov.SpeedMode == "fast" || ov.SpeedMode == "max"
	kvReq := form.KV
	if strings.TrimSpace(ov.KV) != "" {
		kvReq = strings.TrimSpace(ov.KV)
	}

	mAdj := m
	if sLimits := a.cachedSlotLimits(m.FileName, slots, vis, spec, gpu); len(sLimits) > 0 && m.PlanSummary != nil {
		cp := *m.PlanSummary
		cp.LargestContext = sLimits
		mAdj.PlanSummary = &cp
	}
	effKV, _ := mAdj.BestKVForContext(kvReq, preferCompact, form.MaxContext)

	livePlan, sLimits, pending := a.lookupOrScheduleLivePlan(m, form.MaxContext, slots, effKV, vis, spec, gpu)
	if len(sLimits) > 0 {
		var cp ModelPlanSummary
		if m.PlanSummary != nil {
			cp = *m.PlanSummary
		}
		cp.LargestContext = sLimits
		mAdj.PlanSummary = &cp
	}
	if livePlan != nil {
		mAdj.PlanSummary = livePlan
	}
	return mAdj, livePlan, pending
}

// GetAutoInfo describes what a start of the form's model would use. It reads the
// values from the config that would be written, so it cannot drift from it.
func (a *App) GetAutoInfo(form ServerConfigForm) AutoInfo {
	rawForm := form
	form.Preset = autoPreset
	form = a.autoForm(form)
	selected, hw := a.selectedLocalModels(form)
	if len(selected) == 0 {
		return AutoInfo{Error: tr("Model not found.", "Modell nicht gefunden.")}
	}
	m := selected[0]
	def := defaultChoice(m, hw)
	ov, _ := lookupOverride(form, m)
	canFast, canMax := speedModeCapabilities(m)
	preferCompact := ov.SpeedMode == "fast" || ov.SpeedMode == "max"

	mLive, livePlan, planChecking := a.modelWithSlotLimits(m, form)
	effKV, autoSwitchedKV := mLive.BestKVForContext(form.KV, preferCompact, form.MaxContext)

	canLearn := m.SupportsProfileSave && hasSpilledExperts(mLive)
	mode := normalizeSpeedMode(ov.SpeedMode)

	info := AutoInfo{
		FileName:        m.FileName,
		MaxContext:      form.MaxContext,
		Slots:           form.Slots,
		Vision:          !strings.EqualFold(form.Vision, "off"),
		SpeedMode:       mode,
		LearnProfile:    ov.LearnProfile && canLearn,
		CanVision:       m.SupportsVision,
		CanMultiSlot:    m.SupportsMultiSlot,
		CanSpeedMode:    canFast,
		CanMaxSpeedMode: canMax,
		CanLearnProfile: canLearn,
		MaxContextCap:   m.MaxContextCap,
		LargerThanRAM:   isLargerThanRAM(m, hw),
		TightRAM:        isTightRAM(m, hw),
		ContextHint:     contextHintFor(mLive, form, hw, def, effKV, autoSwitchedKV, livePlan),
		SlotsHint:       slotsHintFor(mLive, form, hw, def, effKV, livePlan),
		VisionHint:      visionHintFor(m, form, def),
		SpeedHint:       speedHintFor(m, mode),
		ContextTip:      contextTipFor(mLive, hw, def, effKV, autoSwitchedKV),
		SlotsTip:        slotsTipFor(mLive, hw, def),
		VisionTip:       visionTipFor(def),
		SpeedTip:        speedTipFor(m, mode),
		PlanWarning:     planWarningFor(mLive, form, effKV, livePlan),
		PlanChecking:    planChecking,
		Items:           []string{},
	}
	a.mu.RLock()
	fitCopy := make(map[string]map[string]interface{}, len(a.state.FitOverrides))
	for k, v := range a.state.FitOverrides {
		fitCopy[k] = v
	}
	probeCopy := make(map[string]map[string]interface{}, len(a.state.ProbeOverrides))
	for k, v := range a.state.ProbeOverrides {
		probeCopy[k] = v
	}
	if ms, ok := a.state.Measurements[m.FileName]; ok {
		cp := ms
		info.Measurement = &cp
		info.Stale = ms.MaxContext != form.MaxContext || ms.Slots != form.Slots ||
			ms.Vision != info.Vision || ms.Version != a.installedVersion
	}
	info.HasLearned = hasLearnedOverrides(fitCopy, probeCopy, m.FileName)
	info.Warnings = detectBottleneckWarnings(m, form, hw, probeCopy, fitCopy, a.hasProbeBinary())
	a.mu.RUnlock()

	cfgPath := filepath.Join(a.basaltDir, "configs", "gui_active.json")
	cfg, err := a.buildConfigMap(form, cfgPath)
	if err != nil {
		info.Error = err.Error()
		return info
	}
	cliArgs, _ := a.buildServeCLIArgs(form, cfgPath, true)
	exe := a.basaltExe()
	info.Items = describeConfig(mLive, cfg, info.Measurement)
	info.Diff = buildConfigDiff(rawForm, form, mLive, hw, cfg, cliArgs, fitCopy, probeCopy)
	info.StartCommand = formatWindowsCmdLine(exe, cliArgs)
	info.DirectCommand = formatWindowsCmdLine(exe, buildDirectCLIArgs(mLive, cfg, cliArgs))
	return info
}

func basaltDefaultKV(m LocalModel) string {
	if strings.TrimSpace(m.DefaultKV) != "" {
		return strings.TrimSpace(m.DefaultKV)
	}
	switch m.Arch {
	case "deepseek41", "ernie55", "mistral5":
		return "fp8"
	default:
		return "fp16"
	}
}

func basaltFlagDefault(key string) string {
	switch key {
	case "ple-io":
		return "direct"
	case "ple-row-cache":
		return "1048576"
	case "ple-inflight":
		return "256"
	case "kv-resident":
		return "0"
	case "kv-pool":
		return "on"
	case "kv-disk":
		return "off"
	case "gpu":
		return "0"
	case "max-context":
		return "8192"
	case "max-running":
		return "1"
	case "vision":
		return "off"
	case "vision-cache-mib":
		return "1024"
	case "media-cache":
		return "off"
	case "video-max-tokens":
		return "8192"
	case "fit-max-tokens":
		return "off"
	case "grammar":
		return "on"
	case "gbnf-grammar":
		return "off"
	case "more-samplers":
		return "off"
	case "temperature":
		return "model default"
	case "top-p":
		return "0.95"
	case "top-k":
		return "20"
	case "min-p":
		return "0"
	case "repetition-penalty":
		return "1"
	case "presence-penalty", "frequency-penalty":
		return "0"
	case "penalty-last-n":
		return "64"
	case "seed":
		return "random"
	case "reasoning-effort":
		return "auto"
	case "reasoning-budget-tokens":
		return "0"
	case "reasoning-wrap-up":
		return "model"
	case "thinking-loop-tokens":
		return "256"
	case "thinking-max-codeblocks":
		return "0"
	case "answer-room":
		return "auto"
	case "script-filter":
		return "off"
	case "force-call-on-reopen":
		return "off"
	case "ram-reserve-mib":
		return "2048"
	case "vram-reserve-mib":
		return "model default"
	case "peer-reserve-mib":
		return "600"
	case "pool-affinity":
		return "auto"
	case "pool-workers":
		return "auto"
	case "adapt-every":
		return "1"
	case "adapt-swaps":
		return "96"
	case "adapt-decay":
		return "0.85"
	case "prefill-cpu-share":
		return "0.6"
	case "short-read":
		return "64"
	case "expert-cache":
		return "auto"
	case "resident-budget-gib":
		return "auto"
	case "resident-experts":
		return "on"
	case "mmap-experts":
		return "off"
	case "vram-elastic":
		return "off"
	case "vram-segment-mib":
		return "512"
	case "expert-profile-save-every":
		return "10"
	case "suffix-draft":
		return "3"
	case "mtp-max-t":
		return "0"
	case "mtp-window":
		return "32768"
	case "dmtp-weights":
		return "nvfp4"
	case "draft-experts":
		return "32"
	case "relaxed-drafting", "route-tail-skip", "route-prior":
		return "off"
	case "conversation-idle-seconds":
		return "0"
	case "conversation-cache-mib":
		return "0"
	case "conversation-cache-disk-mib":
		return "0"
	case "conversation-cache-eviction":
		return "lru"
	case "conversation-cache-park-mode":
		return "auto"
	case "conversation-cache-page-lock":
		return "on"
	case "conversation-cache-slots":
		return "4"
	case "conversation-cache-min-free-mib":
		return "2560"
	case "conversation-cache-min-tokens":
		return "0"
	case "conversation-cache-prefault-mib":
		return "0"
	case "conversation-cache-disk-queue-mib":
		return "4096"
	case "conversation-cache-disk-min-tokens":
		return "8192"
	case "prompt-cache":
		return "6"
	case "checkpoint-pool-mib":
		return "4096"
	case "prompt-cache-every":
		return "0"
	case "prompt-cache-root":
		return "2048"
	case "turn-token":
		return "pack default"
	case "tail-role-token":
		return "-1"
	case "stall-seconds":
		return "60"
	case "host":
		return "127.0.0.1"
	case "port":
		return "8080"
	case "health-loading":
		return "200"
	case "max-loaded-models":
		return "1"
	case "max-queue":
		return "0"
	case "queue-timeout":
		return "0"
	case "max-payload-mib":
		return "256"
	case "rope-scaling":
		return "none"
	case "rope-scale":
		return "1"
	case "log-colors":
		return "auto"
	case "terse", "late-edit-checkpoint", "adapter":
		return "off"
	case "trace-dir":
		return "basalt-traces"
	case "cost-in", "cost-out", "cost-cache-write", "cost-cache-hit":
		return "0"
	default:
		return "off"
	}
}

func formatDiffValue(v interface{}) string {
	switch t := v.(type) {
	case bool:
		if t {
			return tr("on", "an")
		}
		return tr("off", "aus")
	case int:
		return strconv.Itoa(t)
	case int64:
		return strconv.FormatInt(t, 10)
	case float64:
		return strconv.FormatFloat(t, 'f', -1, 64)
	case []string:
		return strings.Join(t, ", ")
	case []int:
		parts := make([]string, len(t))
		for i, n := range t {
			parts[i] = strconv.Itoa(n)
		}
		return strings.Join(parts, ",")
	case map[string]interface{}:
		if s := formatAdapterCLIArg(t); s != "" {
			return s
		}
		return fmt.Sprintf("%v", t)
	default:
		return fmt.Sprintf("%v", t)
	}
}

func sortedMapKeys(m map[string]interface{}) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}

func buildConfigDiff(rawForm, resolvedForm ServerConfigForm, m LocalModel, hw HardwareInfo, cfg map[string]interface{}, cliArgs []string, fit, probe map[string]map[string]interface{}) []ConfigDiffEntry {
	var diff []ConfigDiffEntry
	pinned := map[string]bool{}
	for _, p := range rawForm.Pins {
		pinned[p] = true
	}
	defChoice := defaultChoice(m, hw)
	rawOv, hasRawOv := lookupOverride(rawForm, m)
	resOv, _ := lookupOverride(resolvedForm, m)
	probeVals := probe[m.FileName]
	if probeVals == nil {
		probeVals = probe[m.Path]
	}

	speedMode := normalizeSpeedMode(resOv.SpeedMode)
	kvCompact := resolvedForm.Preset == "light" || speedMode == "fast" || speedMode == "max"
	reqKV := resolvedForm.KV
	if hasRawOv && strings.TrimSpace(rawOv.KV) != "" {
		reqKV = strings.TrimSpace(rawOv.KV)
	}
	_, autoSwitchedKV := m.BestKVForContext(reqKV, kvCompact, resolvedForm.MaxContext)

	add := func(key, flag, scope, defVal, effVal, source, reason string) {
		diff = append(diff, ConfigDiffEntry{
			Key:           key,
			Flag:          flag,
			Scope:         scope,
			BasaltDefault: defVal,
			Effective:     effVal,
			Source:        source,
			Reason:        reason,
		})
	}

	modelSeen := map[string]bool{}
	if models, ok := cfg["models"].([]map[string]interface{}); ok && len(models) > 0 {
		entry := models[0]
		for k := range entry {
			modelSeen[k] = true
		}
		for _, k := range sortedMapKeys(entry) {
			if k == "alias" || k == "model" {
				continue
			}
			v := entry[k]
			flag := "--" + k
			eff := formatDiffValue(v)
			def := basaltFlagDefault(k)

			switch k {
			case "gpu":
				if eff == "0" {
					continue
				}
				add(k, flag, "model", "0", eff, "user", tr("Uses your selected graphics card(s).", "Nutzt die ausgewählte(n) Grafikkarte(n)."))
			case "max-context":
				if eff == "8192" {
					continue
				}
				src := "auto"
				reason := tr("Recommended for your GPU/RAM to balance context length and VRAM experts.", "Empfohlen für deine GPU/RAM als Balance aus Kontextlänge und Experten im VRAM.")
				if hasRawOv && rawOv.MaxContext >= 1024 && rawOv.MaxContext != defChoice.MaxContext {
					src = "user"
					reason = fmt.Sprintf(tr("Set on the model page (app recommended %s for your hardware).", "Auf der Modellseite eingestellt (App empfiehlt %s für deine Hardware)."), ctxShort(defChoice.MaxContext))
				}
				add(k, flag, "model", "8192", eff, src, reason)
			case "kv":
				defKV := basaltDefaultKV(m)
				if eff == defKV && !pinned["kv"] && !(hasRawOv && strings.TrimSpace(rawOv.KV) != "") {
					continue
				}
				src := "auto"
				reason := tr("Halves context memory on the GPU so more experts fit.", "Halbiert den Kontextspeicher im VRAM, damit mehr Experten passen.")
				if pinned["kv"] || (hasRawOv && strings.TrimSpace(rawOv.KV) != "") {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				} else if speedMode == "fast" || speedMode == "max" {
					src = "user"
					reason = tr("Selected via the speed mode for more VRAM room and higher throughput.", "Durch den Tempo-Modus für mehr VRAM-Platz und höheres Tempo gewählt.")
				} else if autoSwitchedKV {
					reason = tr("Switched automatically to compact nvfp4 so this context fits on your card.", "Automatisch auf kompaktes nvfp4 gewechselt, damit dieser Kontext auf die Karte passt.")
				} else if eff == "fp8" && defKV == "fp16" {
					reason = tr("Uses compact fp8 context memory for this model.", "Nutzt kompakten fp8-Kontextspeicher für dieses Modell.")
				}
				add(k, flag, "model", defKV, eff, src, reason)
			case "max-running":
				if n, ok := toInt(v); ok && n <= 1 {
					continue
				}
				src := "auto"
				reason := tr("Allows parallel conversations based on available memory.", "Erlaubt parallele Gespräche passend zum verfügbaren Speicher.")
				if hasRawOv && rawOv.Slots >= 1 && rawOv.Slots != defChoice.Slots {
					src = "user"
					reason = fmt.Sprintf(tr("Set on the model page (app recommended %d for your hardware).", "Auf der Modellseite eingestellt (App empfiehlt %d für deine Hardware)."), defChoice.Slots)
				}
				add(k, flag, "model", "1", eff, src, reason)
			case "vision":
				src := "auto"
				reason := tr("Loads the vision encoder on demand only when an image or video is sent.", "Lädt den Bild-Encoder erst bei Bedarf, wenn ein Bild oder Video gesendet wird.")
				if hasRawOv && strings.TrimSpace(rawOv.Vision) != "" && !strings.EqualFold(rawOv.Vision, defChoice.Vision) {
					src = "user"
					reason = tr("Set on the model page.", "Auf der Modellseite eingestellt.")
				}
				add(k, flag, "model", "off", eff, src, reason)
			case "ple-io":
				if eff == "direct" && !pinned["ple"] && !(hasRawOv && strings.TrimSpace(rawOv.PLE) != "") {
					continue
				}
				src := "auto"
				reason := tr("Keeps the n-gram table in RAM instead of reading it from the SSD.", "Hält die n-Gramm-Tabelle im RAM statt sie von der SSD zu lesen.")
				if pinned["ple"] || (hasRawOv && strings.TrimSpace(rawOv.PLE) != "") {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				}
				add(k, flag, "model", "direct", eff, src, reason)
			case "fit-max-tokens":
				if b, ok := v.(bool); ok && b {
					add(k, flag, "model", tr("off", "aus"), tr("on", "an"), "auto", tr("Clamps max_tokens to the remaining context instead of returning HTTP 400.", "Klemmt max_tokens auf den Restkontext statt einen HTTP-400-Fehler auszugeben."))
				}
			case "spec":
				defSpec := "auto"
				if m.SpecDefault > 0 {
					defSpec = strconv.Itoa(m.SpecDefault)
				}
				if n, ok := toInt(v); ok && n == 0 && m.DrafterTooBig && strings.TrimSpace(rawForm.Spec) == "" && !(hasRawOv && strings.TrimSpace(rawOv.Spec) != "") {
					add(k, flag, "model", defSpec, eff, "auto", tr("Drafter turned off because it leaves too little room for the context on this card.", "Drafter deaktiviert, weil sonst zu wenig Platz für den Kontext auf der Karte bleibt."))
				} else {
					add(k, flag, "model", defSpec, eff, "user", tr("Set manually for speculative decoding.", "Manuell für spekulatives Decoding gesetzt."))
				}
			case "stall-seconds":
				if hasRawOv && strings.TrimSpace(rawOv.StallSeconds) != "" {
					add(k, flag, "model", "60", eff, "user", tr("Custom stall watchdog timeout for this model.", "Benutzerdefiniertes Stall-Watchdog-Limit für dieses Modell."))
				} else if n, ok := toInt(v); ok && n == 180 && strings.TrimSpace(rawForm.StallSeconds) == "" && m.SizeGB >= 65.0 {
					add(k, flag, "model", "60", eff, "auto", tr("Raised for large models so long SSD reads do not trip the watchdog.", "Für große Modelle erhöht, damit lange SSD-Lesevorgänge den Watchdog nicht auslösen."))
				} else {
					add(k, flag, "model", "60", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			case "expert-cache":
				if learned, ok := learnedExpertCacheFor(fit, m.FileName); ok {
					if n, ok := toInt(v); ok && n == learned {
						add(k, flag, "model", "auto", eff, "learned", tr("Learned on this card so prompts and images keep enough room in VRAM.", "Auf dieser Karte gelernt, damit Prompts und Bilder genug VRAM-Platz behalten."))
						continue
					}
				}
				add(k, flag, "model", "auto", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
			case "resident-budget-gib":
				if learned, ok := learnedBudgetFor(fit, m.FileName); ok {
					if f, ok := toFloat(v); ok && f == learned {
						add(k, flag, "model", "auto", eff, "learned", tr("Learned on this PC so system memory stays above the RAM guard.", "Auf diesem PC gelernt, damit der Arbeitsspeicher über dem RAM-Limit bleibt."))
						continue
					}
				}
				add(k, flag, "model", "auto", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
			case "ram-reserve-mib":
				if r, ok := fitRAMReserveFor(fit, m.FileName); ok {
					if n, ok := toInt(v); ok && n == r {
						add(k, flag, "model", "2048", eff, "learned", tr("Per-model RAM reserve stored on this PC.", "Pro Modell gespeicherte RAM-Reserve für diesen PC."))
						continue
					}
				}
				add(k, flag, "model", "2048", eff, "user", tr("Set manually for this model.", "Manuell für dieses Modell gesetzt."))
			case "pool-workers":
				if pw, ok := learnedPoolWorkersFor(fit, m.FileName); ok {
					if n, ok := toInt(v); ok && n == pw {
						add(k, flag, "model", "auto", eff, "learned", tr("Found in a test run on this CPU.", "Im Testlauf auf dieser CPU ermittelt."))
						continue
					}
				}
				if pv, exists := probeVals["pool-workers"]; exists && formatDiffValue(pv) == eff && strings.TrimSpace(rawForm.PoolWorkers) == "" {
					add(k, flag, "model", "auto", eff, "learned", tr("Imported from an earlier basalt-probe run.", "Aus einem früheren basalt-probe-Lauf übernommen."))
				} else {
					add(k, flag, "model", "auto", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			case "prefill-cpu-share":
				if pcs, ok := learnedPrefillCPUShareFor(fit, m.FileName); ok {
					if f, ok := toFloat(v); ok && f == pcs {
						add(k, flag, "model", "0.6", eff, "learned", tr("Found in a test run on this PC.", "Im Testlauf auf diesem PC ermittelt."))
						continue
					}
				}
				if pv, exists := probeVals["prefill-cpu-share"]; exists && formatDiffValue(pv) == eff && strings.TrimSpace(rawForm.PrefillCPUShare) == "" {
					add(k, flag, "model", "0.6", eff, "learned", tr("Imported from an earlier basalt-probe run.", "Aus einem früheren basalt-probe-Lauf übernommen."))
				} else {
					add(k, flag, "model", "0.6", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			case "adapt-swaps":
				if as, ok := learnedAdaptSwapsFor(fit, m.FileName); ok {
					if n, ok := toInt(v); ok && n == as {
						add(k, flag, "model", "96", eff, "learned", tr("Found in a test run on this PC.", "Im Testlauf auf diesem PC ermittelt."))
						continue
					}
				}
				if pv, exists := probeVals["adapt-swaps"]; exists && formatDiffValue(pv) == eff && strings.TrimSpace(rawForm.AdaptSwaps) == "" {
					add(k, flag, "model", "96", eff, "learned", tr("Imported from an earlier basalt-probe run.", "Aus einem früheren basalt-probe-Lauf übernommen."))
				} else {
					add(k, flag, "model", "96", eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			case "adapt-every", "adapt-decay":
				if pv, exists := probeVals[k]; exists && formatDiffValue(pv) == eff &&
					((k == "adapt-every" && strings.TrimSpace(rawForm.AdaptEvery) == "") || (k == "adapt-decay" && strings.TrimSpace(rawForm.AdaptDecay) == "")) {
					add(k, flag, "model", def, eff, "learned", tr("Imported from an earlier basalt-probe run.", "Aus einem früheren basalt-probe-Lauf übernommen."))
				} else {
					add(k, flag, "model", def, eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			case "relaxed-drafting":
				add(k, flag, "model", "off", eff, "user", tr("Enabled via speed mode (Maximum) for faster sampling.", "Durch den Tempo-Modus (Maximum) für schnelleres Sampling aktiviert."))
			case "route-prior":
				add(k, flag, "model", "off", eff, "user", tr("Enabled via speed mode to favor GPU-resident experts.", "Durch den Tempo-Modus aktiviert, um Experten im VRAM zu bevorzugen."))
			case "route-tail-skip":
				add(k, flag, "model", "off", eff, "user", tr("Enabled via speed mode (Maximum) to skip low-rank CPU/SSD experts.", "Durch den Tempo-Modus (Maximum) aktiviert, um niedergewichtete Off-Card-Experten zu überspringen."))
			case "expert-profile-save":
				add(k, flag, "model", "off", eff, "user", tr("Saves learned GPU expert placement across restarts.", "Speichert die gelernte GPU-Experten-Platzierung über Neustarts."))
			case "kv-resident":
				add(k, flag, "model", "0", eff, "user", tr("Controls where KV rows live (VRAM cells, pinned host RAM, or auto spill).", "Steuert, wo KV-Zeilen liegen (VRAM-Zellen, pinned Host-RAM oder automatischer Spill)."))
			case "adapter":
				add(k, flag, "model", "off", eff, "user", tr("Applies a LoRA adapter or control vector beside the base model.", "Wendet einen LoRA-Adapter oder Control Vector neben dem Basismodell an."))
			default:
				add(k, flag, "model", def, eff, "user", tr("Set manually.", "Manuell eingestellt."))
			}
		}
	}

	if eng, ok := cfg["engine"].(map[string]interface{}); ok {
		for _, k := range sortedMapKeys(eng) {
			if modelSeen[k] || !engineFlagSupportedByArch(k, m.Arch) {
				continue
			}
			v := eng[k]
			flag := "--" + k
			eff := formatDiffValue(v)
			def := basaltFlagDefault(k)

			switch k {
			case "resident-experts":
				// Basalt's default with an expert profile is already resident-experts on.
				continue
			case "ram-reserve-mib":
				if n, ok := toInt(v); ok && n == 2048 && !pinned["ramReserveMib"] {
					continue
				}
				src := "auto"
				reason := tr("Keeps extra system memory free for Windows and background apps.", "Hält zusätzlichen Arbeitsspeicher für Windows und Hintergrund-Apps frei.")
				if pinned["ramReserveMib"] {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				}
				add(k, flag, "engine", "2048", eff, src, reason)
			case "vram-reserve-mib":
				src := "auto"
				reason := tr("Reserves graphics memory for Windows and other apps.", "Reserviert Grafikspeicher für Windows und andere Programme.")
				if pinned["vramReserveMib"] {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				}
				add(k, flag, "engine", "model default", eff, src, reason)
			case "conversation-cache-mib":
				src := "auto"
				reason := tr("Caches parked conversations in RAM so switching chats stays fast.", "Parkt Gespräche im RAM, damit Chatwechsel schnell bleiben.")
				if pinned["cacheRamMib"] {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				}
				add(k, flag, "engine", "0", eff, src, reason)
			case "conversation-cache-disk-mib":
				src := "auto"
				reason := tr("Saves parked conversations on the SSD for fast reuse after restarts.", "Speichert geparkte Gespräche auf der SSD für schnelle Wiederverwendung nach Neustarts.")
				if pinned["cacheDiskMib"] {
					src = "user"
					reason = tr("Pinned manually in expert settings.", "Manuell in den Experten-Einstellungen festgelegt.")
				}
				add(k, flag, "engine", "0", eff, src, reason)
			case "conversation-cache-eviction":
				if eff == "lru" && strings.TrimSpace(rawForm.ConvCacheEviction) == "" {
					continue
				}
				src := "user"
				reason := tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt.")
				if eff == "value" && strings.TrimSpace(rawForm.ConvCacheEviction) == "" {
					src = "auto"
					reason = tr("Evicts the parked conversation saving the least prefill per MiB first.", "Verdrängt zuerst das geparkte Gespräch mit der geringsten Ersparnis pro MiB.")
				}
				add(k, flag, "engine", "lru", eff, src, reason)
			case "conversation-idle-seconds":
				src := "user"
				reason := tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt.")
				if strings.TrimSpace(rawForm.ConvIdleSeconds) == "" {
					src = "auto"
					reason = tr("Moves idle conversations out of VRAM after 5 minutes to free room.", "Lagert inaktive Gespräche nach 5 Minuten aus dem VRAM aus, um Platz freizugeben.")
				}
				add(k, flag, "engine", "0", eff, src, reason)
			case "media-cache":
				if b, ok := v.(bool); ok && b {
					src := "user"
					reason := tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt.")
					if !pinned["mediaCache"] && (!rawForm.MediaCache || (m.SupportsVision && !strings.EqualFold(resolvedForm.Vision, "off"))) {
						src = "auto"
						reason = tr("Caches image embeddings in memory for faster follow-up turns.", "Hält Bild-Embeddings im Speicher für schnellere Folgezüge.")
					}
					add(k, flag, "engine", tr("off", "aus"), tr("on", "an"), src, reason)
				}
			case "prompt-cache":
				if eff == "6" && strings.TrimSpace(rawForm.PromptCache) == "" {
					continue
				}
				src := "user"
				reason := tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt.")
				if strings.TrimSpace(rawForm.PromptCache) == "" {
					src = "auto"
					reason = tr("Reduced on tight RAM so more system memory stays free for experts.", "Bei knappem RAM reduziert, damit mehr Arbeitsspeicher für Experten frei bleibt.")
				}
				add(k, flag, "engine", "6", eff, src, reason)
			case "checkpoint-pool-mib":
				if eff == "4096" && strings.TrimSpace(rawForm.CheckpointPoolMiB) == "" {
					continue
				}
				src := "user"
				reason := tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt.")
				if strings.TrimSpace(rawForm.CheckpointPoolMiB) == "" {
					src = "auto"
					reason = tr("Reduced on tight RAM so more system memory stays free for experts.", "Bei knappem RAM reduziert, damit mehr Arbeitsspeicher für Experten frei bleibt.")
				}
				add(k, flag, "engine", "4096", eff, src, reason)
			case "grammar":
				if b, ok := v.(bool); ok && !b {
					add(k, "--no-grammar", "engine", tr("on", "an"), tr("off", "aus"), "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
				}
			default:
				add(k, flag, "engine", def, eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
			}
		}
	}

	if srv, ok := cfg["server"].(map[string]interface{}); ok {
		for _, k := range sortedMapKeys(srv) {
			v := srv[k]
			flag := "--" + k
			eff := formatDiffValue(v)
			switch k {
			case "host":
				if eff == "127.0.0.1" {
					continue
				}
				add(k, flag, "server", "127.0.0.1", eff, "user", tr("Home network access enabled.", "Zugriff im Heimnetz aktiviert."))
			case "port":
				if eff == "8080" {
					continue
				}
				add(k, flag, "server", "8080", eff, "user", tr("Custom API server port.", "Benutzerdefinierter API-Server-Port."))
			default:
				add(k, flag, "server", basaltFlagDefault(k), eff, "user", tr("Set manually in expert settings.", "Manuell in den Experten-Einstellungen gesetzt."))
			}
		}
	}

	if len(cliArgs) >= 3 && cliArgs[0] == "serve" && cliArgs[1] == "--config" {
		tail := cliArgs[3:]
		for i := 0; i < len(tail); i++ {
			tok := tail[i]
			switch tok {
			case "--api-key":
				if i+1 < len(tail) {
					i++
				}
				if rawForm.LAN && strings.TrimSpace(rawForm.APIKey) == "" && strings.TrimSpace(rawForm.APIKeyFile) == "" {
					add("api-key", "--api-key", "cli", tr("none", "keiner"), tr("generated", "erzeugt"), "auto", tr("Generated automatically when home network access is enabled.", "Wird bei aktiviertem Heimnetz-Zugriff automatisch erzeugt."))
				} else {
					add("api-key", "--api-key", "cli", tr("none", "keiner"), "***", "user", tr("API key configured for requests.", "API-Schlüssel für Anfragen gesetzt."))
				}
			case "--api-key-file":
				val := ""
				if i+1 < len(tail) {
					val = tail[i+1]
					i++
				}
				add("api-key-file", "--api-key-file", "cli", tr("none", "keiner"), val, "user", tr("Reads the API key from file.", "Liest den API-Schlüssel aus einer Datei."))
			case "--open":
				add("open", "--open", "cli", tr("off", "aus"), tr("on", "an"), "user", tr("Opens the web page when ready.", "Öffnet die Webseite nach dem Start."))
			case "--debug":
				add("debug", "--debug", "cli", tr("off", "aus"), tr("on", "an"), "user", tr("Enables detailed debug logging and gap warnings.", "Aktiviert ausführliches Debug-Logging und Gap-Warnungen."))
			case "--totals-reset":
				add("totals-reset", "--totals-reset", "cli", tr("off", "aus"), tr("on", "an"), "user", tr("Resets persistent token counters at start.", "Setzt gespeicherte Token-Zähler beim Start zurück."))
			}
		}
		if ef := strings.TrimSpace(rawForm.ExtraFlags); ef != "" {
			add("extra-flags", ef, "cli", tr("none", "keiner"), tr("appended", "angehängt"), "user", tr("Additional CLI flags appended directly to basalt.exe serve.", "Zusätzliche CLI-Flags direkt an basalt.exe serve angehängt."))
		}
	}

	for _, fn := range modelFitNotes(m, resolvedForm) {
		add(fn.Setting, "--"+fn.Setting, "model", "-", tr("adapted", "angepasst"), "fit", fn.Detail)
	}

	return diff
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
