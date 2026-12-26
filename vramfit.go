package main

import (
	"fmt"
	"math"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Learned hardware fit for the prompt path.
//
// "prompt path: N MiB short after 0 lends (K experts a layer off the card)"
// means the card has too little room for a prompt chunk. On a card too small
// for the model, the experts it holds are homes, not copies, so the prompt
// path cannot borrow from them. Neither --vram-reserve-mib nor
// --resident-budget-gib helps: the engine counts the reserve inside the
// prompt path's need (768 → 2304 → 3584 MiB reserve gave 782 → 565 → 641 MiB
// short), and a lend region needs every expert pinned in RAM, which Windows
// caps (~34.5 GiB on a 61 GiB machine).
//
// What works is a fixed --expert-cache: fewer experts on the card leave room
// the engine does not count as reserve. Measured on an RTX 5070 Ti 16 GB:
// 40 of 512 a layer (expert-cache 1160) read a 9,026-token prompt at
// 1,479 t/s in chunks of 4,608 rows, decoded at 57 t/s and read a picture.
// The manager learns the value per model file (manager_state.json,
// fit_overrides) and restarts the server once with it.

const (
	fitRAMHeadroomGiB  = 0.5 // stay below the engine's own free-RAM estimate
	fitRAMLowMarginGiB = 2.5 // cushion above the RAM guard after a runtime RAM-low stop
	fitRAMMinBudgetGiB = 4.0 // do not auto-shrink the RAM expert budget below this
	fitMaxAutoRestarts = 2   // per user-initiated start
)

var (
	reBudgetRoom         = regexp.MustCompile(`(?i)--resident-budget-gib \S+ exceeds available-room estimate \S+ \(([\d.]+) GiB available, ([\d.]+) GiB reserve`)
	reRAMLowBudgetStop   = regexp.MustCompile(`(?i)RAM (?:low|critical) \((\d+) MiB free < (\d+) MiB (?:guard|hard floor)\): request stopped; lower --resident-budget-gib`)
	reRAMLowOtherStop    = regexp.MustCompile(`(?i)RAM (?:low|critical) \((\d+) MiB free < (\d+) MiB (?:guard|hard floor)\): request stopped; other programs took (\d+) MiB`)
	reObservedRAMMistral = regexp.MustCompile(`(?i)experts\s+\([^)]+\)[^;]*,\s*([\d.]+)\s*GiB in RAM`)
	reObservedRAMTier    = regexp.MustCompile(`(?i)RAM expert tier\s+([\d.]+)\s*GiB`)
	reObservedRAMResMode = regexp.MustCompile(`(?i)resident RAM mode:\s*([\d.]+)\s*GiB of experts in RAM`)
	reObservedRAMAuto    = regexp.MustCompile(`(?i)\bram-experts=([\d.]+)GiB\b`)
)

// activeFitModel is a model the running server was started with.
type activeFitModel struct {
	FileName       string
	Arch           string
	Alias          string
	KV             string  // context format in the written config
	BudgetGiB      float64 // resident-budget-gib it started with (0 = auto)
	ObservedRAMGiB float64 // observed GiB of experts in RAM from startup log or /api/state/stream
}

func toInt(v interface{}) (int, bool) {
	switch t := v.(type) {
	case int:
		return t, true
	case int64:
		return int(t), true
	case float64:
		return int(t), true
	case string:
		if iv, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return iv, true
		}
	}
	return 0, false
}

func toFloat(v interface{}) (float64, bool) {
	switch t := v.(type) {
	case int:
		return float64(t), true
	case int64:
		return float64(t), true
	case float64:
		return t, true
	case string:
		if f, err := strconv.ParseFloat(strings.TrimSpace(t), 64); err == nil {
			return f, true
		}
	}
	return 0, false
}

func round1(v float64) float64 { return math.Floor(v*10) / 10 }

// learnedBudgetFor returns the learned RAM budget for a model file, if any.
func learnedBudgetFor(fit map[string]map[string]interface{}, fileName string) (float64, bool) {
	if fo := fit[fileName]; fo != nil {
		if v, ok := toFloat(fo["resident-budget-gib"]); ok && v > 0 {
			return v, true
		}
	}
	return 0, false
}

// expertLayout describes a model's routed experts for the expert-cache math.
type expertLayout struct {
	Experts   int // routed experts per layer
	Layers    int // layers with routed experts (expert-cache counts blobs = experts x layers)
	ColumnMiB int // VRAM of one expert in every layer (one expert-cache step per layer)
}

// archExpertLayout: routed expert counts and layer counts per architecture
// (from docs/models/index.md). ColumnMiB is overridden dynamically from
// --gpu-plan when ExpertTotalBytes is available.
var archExpertLayout = map[string]expertLayout{
	"mistral5":   {Experts: 512, Layers: 29, ColumnMiB: 92},
	"qwen4exp":   {Experts: 256, Layers: 40, ColumnMiB: 69},
	"deepseek41": {Experts: 384, Layers: 40, ColumnMiB: 320},
	"hy4flash":   {Experts: 512, Layers: 41, ColumnMiB: 156},
	"ernie55":    {Experts: 512, Layers: 42, ColumnMiB: 260},
	"inkling2":   {Experts: 128, Layers: 24, ColumnMiB: 118},
	"gemma4":     {Experts: 128, Layers: 30, ColumnMiB: 120},
}

// expertLayoutForModel refines archExpertLayout using live --gpu-plan data
// (distinguishing Qwen4-35B 40x256 from Flash-Next 48x512 and computing exact ColumnMiB).
func expertLayoutForModel(m LocalModel) (expertLayout, bool) {
	l, ok := archExpertLayout[m.Arch]
	if !ok {
		return expertLayout{}, false
	}
	if m.Arch == "qwen4exp" && !isQwen4_35B(m.ModelName, m.FileName) {
		if m.PlanSummary != nil && m.PlanSummary.TotalExperts >= 20000 {
			l.Experts = 512
			l.Layers = 48
		}
	}
	if m.PlanSummary != nil && m.PlanSummary.TotalExperts > 0 && m.PlanSummary.ExpertTotalBytes > 0 && l.Layers > 0 {
		perLayer := m.PlanSummary.TotalExperts / l.Layers
		if perLayer > 0 {
			l.Experts = perLayer
		}
		colBytes := float64(m.PlanSummary.ExpertTotalBytes) / float64(m.PlanSummary.TotalExperts) * float64(l.Layers)
		if colMiB := int(math.Round(colBytes / (1024 * 1024))); colMiB > 0 {
			l.ColumnMiB = colMiB
		}
	}
	return l, true
}

const (
	fitPictureMiB       = 870 // a picture borrows up to 0.85 GiB of the card while it is encoded
	fitChunkHeadroomMiB = 512 // room for wider prompt chunks than the smallest
	fitMinPerLayer      = 8
)

var rePromptShort = regexp.MustCompile(`(?i)prompt path: (\d+) MiB short after \d+ lends \((\d+) experts a layer off the card\)`)

// parsePromptShort reads the engine's prompt-path warning.
func parsePromptShort(line string) (shortMiB, offCard int, ok bool) {
	m := rePromptShort.FindStringSubmatch(line)
	if len(m) < 3 {
		return 0, 0, false
	}
	a, e1 := strconv.Atoi(m[1])
	b, e2 := strconv.Atoi(m[2])
	return a, b, e1 == nil && e2 == nil && a > 0
}

// suggestedExpertCache: fewer experts on the card so the room the engine is
// short of, plus a picture and wider chunks, stays free.
func suggestedExpertCache(l expertLayout, offCard, shortMiB int) (perLayer, blobs int, ok bool) {
	onCard := l.Experts - offCard
	drop := (shortMiB + fitPictureMiB + fitChunkHeadroomMiB + l.ColumnMiB - 1) / l.ColumnMiB
	perLayer = onCard - drop
	if perLayer < fitMinPerLayer {
		return 0, 0, false
	}
	return perLayer, perLayer * l.Layers, true
}

// isNarrowPromptWarning recognises the v0.10.0 warning that a long prompt is
// read in decode windows because its buffers do not fit the card.
func isNarrowPromptWarning(line string) bool {
	return strings.Contains(strings.ToLower(line), "no room for prompt buffers and staging")
}

// parseObservedRAMExpertsGiB reads the engine's actual RAM expert footprint from
// startup lines across architectures (mistral5, deepseek41/hy4/ernie55, qwen4/flash-next).
func parseObservedRAMExpertsGiB(line string) (float64, bool) {
	for _, re := range []*regexp.Regexp{reObservedRAMMistral, reObservedRAMTier, reObservedRAMResMode, reObservedRAMAuto} {
		if m := re.FindStringSubmatch(line); len(m) > 1 {
			if v, err := strconv.ParseFloat(m[1], 64); err == nil && v > 0 {
				return v, true
			}
		}
	}
	return 0, false
}

// parseRAMLowStop recognises a runtime RAM-guard stop line and distinguishes
// between the engine's own RAM growth (lower --resident-budget-gib) and other
// programs taking host memory.
func parseRAMLowStop(line string) (freeMiB, guardMiB int, lowerBudget bool, otherMiB int, ok bool) {
	if m := reRAMLowBudgetStop.FindStringSubmatch(line); len(m) > 2 {
		f, e1 := strconv.Atoi(m[1])
		g, e2 := strconv.Atoi(m[2])
		if e1 == nil && e2 == nil && g > 0 {
			return f, g, true, 0, true
		}
	}
	if m := reRAMLowOtherStop.FindStringSubmatch(line); len(m) > 3 {
		f, e1 := strconv.Atoi(m[1])
		g, e2 := strconv.Atoi(m[2])
		o, e3 := strconv.Atoi(m[3])
		if e1 == nil && e2 == nil && e3 == nil && g > 0 {
			return f, g, false, o, true
		}
	}
	return 0, 0, false, 0, false
}

// suggestedRAMBudgetGiB lowers the effective RAM expert footprint by the guard
// shortfall plus fitRAMLowMarginGiB so free RAM settles comfortably above the guard.
func suggestedRAMBudgetGiB(currentBudgetGiB, observedRAMGiB float64, freeMiB, guardMiB int) (float64, bool) {
	base := currentBudgetGiB
	if observedRAMGiB > 0 && (base <= 0 || observedRAMGiB < base) {
		base = observedRAMGiB
	}
	if base <= 0 {
		return 0, false
	}
	deficitGiB := 0.0
	if guardMiB > freeMiB {
		deficitGiB = float64(guardMiB-freeMiB) / 1024.0
	}
	next := round1(base - deficitGiB - fitRAMLowMarginGiB)
	if next < fitRAMMinBudgetGiB || next >= base {
		return 0, false
	}
	return next, true
}

// noteObservedRAMExpertsGiB records the live RAM expert footprint from /api/state/stream.
func (a *App) noteObservedRAMExpertsGiB(gib float64) {
	if gib <= 0 {
		return
	}
	a.fitMu.Lock()
	if len(a.activeFit) == 1 {
		a.activeFit[0].ObservedRAMGiB = gib
	}
	a.fitMu.Unlock()
}

// pickShortModel chooses which active model a shortfall line is about.
func pickShortModel(line string, active []activeFitModel) (activeFitModel, bool) {
	low := strings.ToLower(line)
	for _, m := range active {
		if m.Alias != "" && strings.Contains(low, strings.ToLower(m.Alias)+" did not load:") {
			return m, true
		}
	}
	for _, m := range active {
		if m.Arch != "" && strings.Contains(low, strings.ToLower(m.Arch)+":") {
			return m, true
		}
	}
	if len(active) == 1 {
		return active[0], true
	}
	return activeFitModel{}, false
}

// activeFitFromConfig pairs the config's model entries with the selected
// models (buildConfigMap writes one entry per selected model, in order).
func activeFitFromConfig(selected []LocalModel, cfg map[string]interface{}) []activeFitModel {
	entries, _ := cfg["models"].([]map[string]interface{})
	engine, _ := cfg["engine"].(map[string]interface{})
	var out []activeFitModel
	for i, m := range selected {
		if i >= len(entries) {
			break
		}
		b, ok := toFloat(entries[i]["resident-budget-gib"])
		if !ok {
			b, _ = toFloat(engine["resident-budget-gib"])
		}
		kv, _ := entries[i]["kv"].(string)
		out = append(out, activeFitModel{FileName: m.FileName, Arch: m.Arch, Alias: m.Alias, BudgetGiB: b, KV: kv})
	}
	return out
}

func (a *App) storeLearned(fileName, key string, value interface{}) {
	a.mu.Lock()
	if a.state.FitOverrides == nil {
		a.state.FitOverrides = map[string]map[string]interface{}{}
	}
	fo := a.state.FitOverrides[fileName]
	if fo == nil {
		fo = map[string]interface{}{}
	}
	fo[key] = value
	delete(fo, "vram-reserve-mib") // older manager builds learned this; it does not help
	a.state.FitOverrides[fileName] = fo
	a.mu.Unlock()
	a.saveState()
}

// handleServerLine watches the server's output. It acts once per server process.
func (a *App) handleServerLine(cmd *exec.Cmd, line string) {
	a.procMu.Lock()
	current := a.serverCmd == cmd
	a.procMu.Unlock()
	if !current {
		return // a line from a server process that was already replaced
	}

	// Track how much RAM the engine actually placed experts into, so a later
	// runtime RAM-low stop knows what figure to step down from even under auto.
	if obsGiB, ok := parseObservedRAMExpertsGiB(line); ok {
		a.fitMu.Lock()
		if mdl, found := pickShortModel(line, a.activeFit); found {
			for i := range a.activeFit {
				if a.activeFit[i].FileName == mdl.FileName {
					a.activeFit[i].ObservedRAMGiB = obsGiB
					break
				}
			}
		}
		a.fitMu.Unlock()
	}

	// A learned budget above what this machine has free now: take the engine's figure.
	if m := reBudgetRoom.FindStringSubmatch(line); len(m) > 2 {
		avail, _ := strconv.ParseFloat(m[1], 64)
		over, _ := strconv.ParseFloat(m[2], 64)
		a.fitMu.Lock()
		mdl, found := pickShortModel(line, a.activeFit)
		act := found && !a.fitHandled && avail-over > 1
		if act {
			a.fitHandled = true
		}
		a.fitMu.Unlock()
		if act {
			b := round1(avail - over - fitRAMHeadroomGiB)
			a.storeLearned(mdl.FileName, "resident-budget-gib", b)
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: RAM budget for %s lowered to %.1f GiB (free right now: %.1f GiB).", "[manager] Hardware-Anpassung: RAM-Budget für %s auf %.1f GiB gesenkt (gerade frei: %.1f GiB)."), mdl.Alias, b, avail), "warn")
			a.scheduleFitRestart()
		}
		return
	}

	// Runtime RAM guard stopped a request. If the engine itself grew past the
	// guard, lower its RAM expert budget and restart with headroom; if other
	// programs took the RAM, only warn once without shrinking the model's budget.
	if freeMiB, guardMiB, lowerBudget, otherMiB, ok := parseRAMLowStop(line); ok {
		if lowerBudget {
			a.fitMu.Lock()
			mdl, found := pickShortModel(line, a.activeFit)
			act := found && !a.fitHandled
			if act {
				a.fitHandled = true
			}
			a.fitMu.Unlock()
			if !act {
				return
			}
			if b, ok := suggestedRAMBudgetGiB(mdl.BudgetGiB, mdl.ObservedRAMGiB, freeMiB, guardMiB); ok {
				a.storeLearned(mdl.FileName, "resident-budget-gib", b)
				a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: RAM fell below the guard (%d MiB free < %d MiB). RAM expert budget for %s lowered to %.1f GiB and saved to leave headroom.", "[manager] Hardware-Anpassung: Freier RAM fiel unter das Limit (%d MiB frei < %d MiB). RAM-Experten-Budget für %s auf %.1f GiB gesenkt und gespeichert, damit Puffer bleibt."), freeMiB, guardMiB, mdl.Alias, b), "warn")
				a.scheduleFitRestart()
			} else {
				a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: RAM fell below the guard for %s (%d MiB free < %d MiB). Lower --resident-budget-gib by hand or close background programs.", "[manager] Hardware-Anpassung: Freier RAM fiel für %s unter das Limit (%d MiB frei < %d MiB). Bitte --resident-budget-gib manuell senken oder Hintergrundprogramme schließen."), mdl.Alias, freeMiB, guardMiB), "err")
			}
			return
		}
		if otherMiB > 0 {
			a.fitMu.Lock()
			tell := !a.otherRAMWarned
			if tell {
				a.otherRAMWarned = true
			}
			a.fitMu.Unlock()
			if tell {
				a.emitLog(fmt.Sprintf(tr("[manager] Request stopped by the RAM guard (%d MiB free < %d MiB): other programs took about %d MiB since start. Close background apps or lower the RAM expert budget.", "[manager] Anfrage vom RAM-Schutz beendet (%d MiB frei < %d MiB): Andere Programme haben seit dem Start etwa %d MiB belegt. Hintergrundprogramme schließen oder das RAM-Experten-Budget senken."), freeMiB, guardMiB, otherMiB), "warn")
			}
			return
		}
	}

	// The context does not fit in the larger KV format: start again with nvfp4.
	if reContextRefusal.MatchString(line) {
		a.fitMu.Lock()
		mdl, found := pickShortModel(line, a.activeFit)
		act := found && !a.fitHandled
		a.fitMu.Unlock()
		if act && a.switchToCompactKV(line, mdl) {
			a.fitMu.Lock()
			a.fitHandled = true
			a.fitMu.Unlock()
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: the context for %s does not fit on the card with %s. Using the compact format nvfp4 instead.", "[manager] Hardware-Anpassung: Der Kontext passt für %s mit %s nicht auf die Karte. Stattdessen wird das kompakte Format nvfp4 benutzt."), mdl.Alias, mdl.KV), "warn")
			a.scheduleFitRestart()
		}
		return
	}

	// A KV floor the card cannot hold: remember the engine's limit and start without it.
	if limit, ok := parseKVFloorRefusal(line); ok {
		a.fitMu.Lock()
		mdl, found := pickShortModel(line, a.activeFit)
		act := found && !a.fitHandled
		if act {
			a.fitHandled = true
		}
		a.fitMu.Unlock()
		if act {
			a.storeLearned(mdl.FileName, fitKVLimitKey, limit)
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: the fixed KV pool for %s does not fit on the card (limit %d tokens). Saved; larger floors are no longer written for this model.", "[manager] Hardware-Anpassung: Der feste KV-Pool passt für %s nicht auf die Karte (Grenze %d Tokens). Gespeichert; größere Floors werden für dieses Modell nicht mehr geschrieben."), mdl.Alias, limit), "warn")
			a.scheduleFitRestart()
		}
		return
	}

	// Basalt v0.10.0 reads on in small windows where v0.9.0 failed. The line names
	// no size to learn from, so this only says what helps.
	if isNarrowPromptWarning(line) {
		a.fitMu.Lock()
		mdl, found := pickShortModel(line, a.activeFit)
		tell := found && !a.narrowWarned
		if tell {
			a.narrowWarned = true
		}
		a.fitMu.Unlock()
		if tell {
			a.emitLog(fmt.Sprintf(tr("[manager] %s has too little room on the card to read long texts quickly, so it reads them more slowly. Free up graphics memory (games, browsers), choose less context or start a test run.", "[manager] %s hat auf der Karte zu wenig Platz, um lange Texte zügig einzulesen, und liest sie deshalb langsamer. Grafikspeicher freigeben (Spiele, Browser), weniger Kontext wählen oder einen Testlauf starten."), mdl.Alias), "warn")
		}
		return
	}

	shortMiB, offCard, ok := parsePromptShort(line)
	if !ok {
		return
	}
	a.fitMu.Lock()
	if a.fitHandled {
		a.fitMu.Unlock()
		return
	}
	mdl, found := pickShortModel(line, a.activeFit)
	if found {
		a.fitHandled = true
	}
	a.fitMu.Unlock()
	if !found {
		return
	}

	layout, known := archExpertLayout[mdl.Arch]
	if !known {
		a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s is %d MiB short on the card for the prompt path. The manager knows no expert split for this model. Lower expert-cache by hand, or use fewer slots or less context.", "[manager] Hardware-Anpassung: %s fehlen %d MiB auf der Karte für den Prompt-Pfad. Für dieses Modell kennt der Manager keine Experten-Aufteilung — expert-cache manuell senken oder Slots/Kontext verkleinern."), mdl.Alias, shortMiB), "err")
		return
	}
	perLayer, blobs, ok := suggestedExpertCache(layout, offCard, shortMiB)
	if !ok {
		a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s is %d MiB short on the card, and fewer experts on the card no longer help. Use fewer slots or less context.", "[manager] Hardware-Anpassung: %s fehlen %d MiB auf der Karte, und weniger Experten auf der Karte reichen nicht mehr. Slots oder Kontext verkleinern."), mdl.Alias, shortMiB), "err")
		return
	}
	a.storeLearned(mdl.FileName, "expert-cache", blobs)
	a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s is %d MiB short on the card for the prompt path. Experts on the card %d → %d per layer (expert-cache %d) saved for this model; the freed space holds the prompt and images.", "[manager] Hardware-Anpassung: %s fehlen %d MiB auf der Karte für den Prompt-Pfad. Experten auf der Karte %d → %d pro Layer (expert-cache %d) für dieses Modell gespeichert; der frei bleibende Platz trägt Prompt und Bilder."), mdl.Alias, shortMiB, layout.Experts-offCard, perLayer, blobs), "warn")
	a.scheduleFitRestart()
}

func (a *App) scheduleFitRestart() {
	a.fitMu.Lock()
	restart := a.fitRestarts < fitMaxAutoRestarts && a.lastStartForm != nil
	if restart {
		a.fitRestarts++
		a.fitRestartPending = true
	}
	a.fitMu.Unlock()
	if restart {
		a.emitLog(tr("[manager] Restarting Basalt with the adjusted values...", "[manager] Starte Basalt mit den angepassten Werten neu..."), "warn")
		go a.restartForFit()
	} else {
		a.emitLog(tr("[manager] No automatic restart (already tried). Please check the notes above and restart by hand.", "[manager] Automatischer Neustart ausgesetzt (bereits versucht) — bitte Hinweise oben prüfen und manuell neu starten."), "err")
	}
}

func (a *App) restartForFit() {
	time.Sleep(500 * time.Millisecond)
	a.fitMu.Lock()
	form := a.lastStartForm
	a.fitMu.Unlock()
	if form == nil {
		return
	}
	_ = a.StopServer()
	if _, err := a.startServer(*form, true); err != nil {
		a.fitMu.Lock()
		a.fitRestartPending = false
		a.fitMu.Unlock()
		a.emitEvent("server:failed", StartFailure{Title: tr("The automatic restart did not work.", "Der automatische Neustart hat nicht geklappt."), Detail: err.Error()})
		a.emitLog(fmt.Sprintf(tr("[manager] Restart failed: %v", "[manager] Neustart fehlgeschlagen: %v"), err), "err")
	}
}

// forgetLearnedKey removes one learned override for a model file.
func (a *App) forgetLearnedKey(fileName, key string) {
	a.mu.Lock()
	if fo := a.state.FitOverrides[fileName]; fo != nil {
		delete(fo, key)
		if len(fo) == 0 {
			delete(a.state.FitOverrides, fileName)
		}
	}
	a.mu.Unlock()
	a.saveState()
}

// forgetLearnedExpertCache lets the engine divide the experts itself again.
func (a *App) forgetLearnedExpertCache(fileName string) {
	a.forgetLearnedKey(fileName, "expert-cache")
}

// clearProbeKey removes one legacy basalt-probe override for a model file when
// a newer test run supersedes it.
func (a *App) clearProbeKey(fileName, key string) {
	a.mu.Lock()
	changed := false
	for _, k := range []string{fileName, key} {
		_ = k
	}
	if po := a.state.ProbeOverrides[fileName]; po != nil {
		if _, ok := po[key]; ok {
			delete(po, key)
			changed = true
			if len(po) == 0 {
				delete(a.state.ProbeOverrides, fileName)
			}
		}
	}
	a.mu.Unlock()
	if changed {
		a.saveState()
	}
}

// learnedExpertCacheFor returns the learned expert-cache (blobs) for a model file.
func learnedExpertCacheFor(fit map[string]map[string]interface{}, fileName string) (int, bool) {
	if fo := fit[fileName]; fo != nil {
		if v, ok := toInt(fo["expert-cache"]); ok && v > 0 {
			return v, true
		}
	}
	return 0, false
}

// learnedPoolWorkersFor returns the tuned CPU pool-workers count for a model file.
func learnedPoolWorkersFor(fit map[string]map[string]interface{}, fileName string) (int, bool) {
	if fo := fit[fileName]; fo != nil {
		if v, ok := toInt(fo["pool-workers"]); ok && v > 0 {
			return v, true
		}
	}
	return 0, false
}

// learnedPrefillCPUShareFor returns the tuned prefill-cpu-share for a model file.
func learnedPrefillCPUShareFor(fit map[string]map[string]interface{}, fileName string) (float64, bool) {
	if fo := fit[fileName]; fo != nil {
		if raw, exists := fo["prefill-cpu-share"]; exists {
			if v, ok := toFloat(raw); ok && v >= 0 && v <= 1 {
				return v, true
			}
		}
	}
	return 0, false
}

// learnedAdaptSwapsFor returns the tuned adapt-swaps count for a model file.
func learnedAdaptSwapsFor(fit map[string]map[string]interface{}, fileName string) (int, bool) {
	if fo := fit[fileName]; fo != nil {
		if raw, exists := fo["adapt-swaps"]; exists {
			if v, ok := toInt(raw); ok && v >= 0 {
				return v, true
			}
		}
	}
	return 0, false
}

// hasLearnedOverrides reports whether a model has stored fit or legacy probe overrides.
func hasLearnedOverrides(fit, probe map[string]map[string]interface{}, fileName string) bool {
	if fo := fit[fileName]; len(fo) > 0 {
		return true
	}
	if po := probe[fileName]; len(po) > 0 {
		return true
	}
	return false
}

// fitRAMReserveFor returns the RAM reserve stored for a model file. It replaces
// the form's ram-reserve-mib, which is engine-wide and reset by every preset.
func fitRAMReserveFor(fit map[string]map[string]interface{}, fileName string) (int, bool) {
	if fo := fit[fileName]; fo != nil {
		if v, ok := toInt(fo["ram-reserve-mib"]); ok && v > 0 {
			return v, true
		}
	}
	return 0, false
}
