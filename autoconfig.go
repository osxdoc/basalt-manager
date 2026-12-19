package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Automatic configuration. The interface asks for three things per model:
// context, parallel conversations and pictures. They are kept per model file in
// ServerConfigForm.ModelOverrides. With Preset "auto" every other base setting
// is worked out here from the model and this machine, unless the user pinned it
// (ServerConfigForm.Pins).

const autoPreset = "auto"

// AutoInfo is what the interface shows about one model's settings.
type AutoInfo struct {
	FileName      string       `json:"fileName"`
	MaxContext    int          `json:"maxContext"`
	Slots         int          `json:"slots"`
	Vision        bool         `json:"vision"`
	CanVision     bool         `json:"canVision"`
	CanMultiSlot  bool         `json:"canMultiSlot"`
	MaxContextCap int          `json:"maxContextCap"`
	LargerThanRAM bool         `json:"largerThanRam"`
	Items         []string     `json:"items"`
	Error         string       `json:"error,omitempty"`
	Measurement   *Measurement `json:"measurement,omitempty"`
	Stale         bool         `json:"stale"` // measured with other settings or another Basalt version
}

func isLargerThanRAM(m LocalModel, hw HardwareInfo) bool {
	return hw.RAMTotalGB > 0 && m.SizeGB > hw.RAMTotalGB
}

// defaultChoice is the starting point for a model the user has not set up yet.
func defaultChoice(m LocalModel, hw HardwareInfo) ModelOverride {
	c := ModelOverride{MaxContext: 262144, Slots: 4, Vision: "dynamic"}
	if isLargerThanRAM(m, hw) {
		c.MaxContext = 131072
	}
	// Little RAM is left beside the model: one conversation at a time.
	if hw.RAMTotalGB > 0 && m.SizeGB > hw.RAMTotalGB*0.8 {
		c.Slots = 1
	}
	if m.MaxContextCap > 0 && c.MaxContext > m.MaxContextCap {
		c.MaxContext = m.MaxContextCap
	}
	if !m.SupportsMultiSlot {
		c.Slots = 1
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
	big := isLargerThanRAM(m, hw)
	setStr("kv", &form.KV, "auto")
	setStr("drafter", &form.Drafter, "auto")
	setInt("vramReserveMib", &form.VRAMReserveMiB, 768)
	setInt("cacheDiskMib", &form.CacheDiskMiB, 32768)
	if big {
		// Every GiB of RAM goes to the model; its n-gram table stays on the SSD.
		setStr("ple", &form.PLE, "direct")
		setInt("ramReserveMib", &form.RAMReserveMiB, 3072)
		setInt("cacheRamMib", &form.CacheRAMMiB, 0)
	} else {
		setStr("ple", &form.PLE, "auto")
		setInt("ramReserveMib", &form.RAMReserveMiB, 4096)
		cache := 8192
		if nominalRAMGB(hw.RAMTotalGB) < 48 {
			cache = 2048
		}
		setInt("cacheRamMib", &form.CacheRAMMiB, cache)
	}
	form.Lazy = false
	form.VRAMElastic = false
	form.OpenBrowser = false
	return form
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
	info := AutoInfo{
		FileName:      m.FileName,
		MaxContext:    form.MaxContext,
		Slots:         form.Slots,
		Vision:        !strings.EqualFold(form.Vision, "off"),
		CanVision:     m.SupportsVision,
		CanMultiSlot:  m.SupportsMultiSlot,
		MaxContextCap: m.MaxContextCap,
		LargerThanRAM: isLargerThanRAM(m, hw),
		Items:         []string{},
	}
	a.mu.RLock()
	if ms, ok := a.state.Measurements[m.FileName]; ok {
		cp := ms
		info.Measurement = &cp
		info.Stale = ms.MaxContext != form.MaxContext || ms.Slots != form.Slots ||
			ms.Vision != info.Vision || ms.Version != a.installedVersion
	}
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
	if p, ok := e["ple-io"].(string); ok {
		if p == "direct" {
			items = append(items, tr("The model's word table stays on the SSD", "Die Worttabelle des Modells bleibt auf der SSD"))
		} else if p == "ram" {
			items = append(items, tr("The model's word table is held in system memory", "Die Worttabelle des Modells liegt im Arbeitsspeicher"))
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
	return items
}
