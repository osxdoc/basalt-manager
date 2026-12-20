package main

import (
	"fmt"
	"path/filepath"
	"strings"
)

// Model fit rules: one place that decides which of the form's settings a
// given model accepts. The config writer, the --gpu-plan dry run and the
// preflight all go through these functions, so a setting carried over from
// another model's profile is dropped or adapted before Basalt refuses it.

// fitNote describes one setting that was dropped or changed for a model.
type fitNote struct {
	Setting string
	Detail  string
}

// archRefusesKVFloor lists architectures whose engine refuses --kv-pool full|N.
// mistral5 (Basalt v0.9.0): "the pool holds one conversation of the context
// and the slots' state; no floor".
var archRefusesKVFloor = map[string]bool{
	"mistral5": true,
}

// archRefusesGPUSplit lists architectures that refuse --gpu-mode split.
var archRefusesGPUSplit = map[string]bool{
	"mistral5": true,
}

// archRefusesGPUPeer lists architectures that refuse --gpu-mode peer.
// museglimmer (Basalt v0.10.0): a dense model has no experts to lend.
var archRefusesGPUPeer = map[string]bool{
	"museglimmer": true,
}

// archVisionDynamicOnly lists architectures whose only image mode is
// --vision dynamic (cpu and a GPU sidecar are refused).
var archVisionDynamicOnly = map[string]bool{
	"mistral5":    true,
	"museglimmer": true,
}

// kvPoolFor returns the kv-pool value to write for model m. ok=false means
// "leave the default (on)". A non-empty note says why a requested floor was
// dropped.
func kvPoolFor(m LocalModel, requested string) (val interface{}, ok bool, note string) {
	v, has := parseKVPoolValue(requested)
	if !has {
		return nil, false, ""
	}
	if archRefusesKVFloor[m.Arch] {
		return nil, false, fmt.Sprintf(tr("kv-pool=%v is not written for %s: this model refuses any KV floor (the pool already holds one conversation over the full context plus slot state). The default 'on' applies.", "kv-pool=%v wird für %s nicht geschrieben: dieses Modell lehnt jeden KV-Floor ab (der Pool hält bereits eine Unterhaltung über den ganzen Kontext plus Slot-State). Es gilt der Standard 'on'."), v, m.Alias)
	}
	return v, true, ""
}

// gpuModeFor returns the gpu-mode to write for model m on a multi-GPU spec.
func gpuModeFor(m LocalModel, requested string) (mode string, note string) {
	mode = strings.ToLower(strings.TrimSpace(requested))
	if mode == "split" && archRefusesGPUSplit[m.Arch] {
		return "peer", fmt.Sprintf(tr("gpu-mode=split is written as peer for %s: this model refuses a layer split.", "gpu-mode=split wird für %s als peer geschrieben: dieses Modell lehnt einen Layer-Split ab."), m.Alias)
	}
	if mode == "peer" && archRefusesGPUPeer[m.Arch] {
		return "split", fmt.Sprintf(tr("gpu-mode=peer is written as split for %s: a dense model has no experts to move out.", "gpu-mode=peer wird für %s als split geschrieben: ein dichtes Modell hat keine Experten zum Auslagern."), m.Alias)
	}
	return mode, ""
}

// visionFor returns the vision value to write for model m ("" = none).
func visionFor(m LocalModel, requested string) (vision string, note string) {
	vision = strings.TrimSpace(requested)
	if !m.SupportsVision || strings.EqualFold(vision, "off") {
		return "", ""
	}
	if archVisionDynamicOnly[m.Arch] {
		low := strings.ToLower(vision)
		if low != "" && low != "dynamic" {
			return "dynamic", fmt.Sprintf(tr("vision=%s is written as dynamic for %s: cpu and the GPU sidecar are refused.", "vision=%s wird für %s als dynamic geschrieben: cpu und GPU-Sidecar werden abgelehnt."), vision, m.Alias)
		}
		return "dynamic", ""
	}
	return vision, ""
}

// modelFitNotes lists every adjustment the config writer makes for model m
// with this form (used for the start log and the preflight).
func modelFitNotes(m LocalModel, form ServerConfigForm) []fitNote {
	var notes []fitNote
	if _, _, n := kvPoolFor(m, form.KVPool); n != "" {
		notes = append(notes, fitNote{"kv-pool", n})
	}
	gpu := strings.TrimSpace(form.GPU)
	if ov, ok := lookupOverride(form, m); ok {
		if strings.TrimSpace(ov.GPU) != "" {
			gpu = strings.TrimSpace(ov.GPU)
		}
	}
	if isMultiGPUSpec(gpu) {
		req := form.GPUMode
		if ov, ok := lookupOverride(form, m); ok && strings.TrimSpace(ov.GPUMode) != "" {
			req = ov.GPUMode
		}
		if _, n := gpuModeFor(m, req); n != "" {
			notes = append(notes, fitNote{"gpu-mode", n})
		}
	}
	req := form.Vision
	if ov, ok := lookupOverride(form, m); ok && strings.TrimSpace(ov.Vision) != "" {
		req = ov.Vision
	}
	if _, n := visionFor(m, req); n != "" {
		notes = append(notes, fitNote{"vision", n})
	}
	return notes
}

func lookupOverride(form ServerConfigForm, m LocalModel) (ModelOverride, bool) {
	if form.ModelOverrides == nil {
		return ModelOverride{}, false
	}
	if ov, ok := form.ModelOverrides[m.FileName]; ok {
		return ov, true
	}
	if ov, ok := form.ModelOverrides[m.Path]; ok {
		return ov, true
	}
	return ModelOverride{}, false
}

// isKVFloorFitError reports whether a --gpu-plan / start error says the KV
// floor does not fit the card(s).
func isKVFloorFitError(msg string) bool {
	low := strings.ToLower(msg)
	return strings.Contains(low, "kv-pool") || strings.Contains(low, "kv floor") || strings.Contains(low, "floor")
}

// selectedLocalModels returns the local models the form has ticked.
func (a *App) selectedLocalModels(form ServerConfigForm) ([]LocalModel, HardwareInfo) {
	a.mu.RLock()
	modelsCopy := make([]LocalModel, len(a.localModels))
	copy(modelsCopy, a.localModels)
	hw := a.hwInfo
	a.mu.RUnlock()
	set := make(map[string]bool, len(form.SelectedModelPaths))
	for _, p := range form.SelectedModelPaths {
		set[strings.ToLower(filepath.Clean(p))] = true
	}
	var out []LocalModel
	for _, m := range modelsCopy {
		if set[strings.ToLower(filepath.Clean(m.Path))] {
			out = append(out, m)
		}
	}
	return out, hw
}

// fitFormToHardware runs before a start. It logs the model fit adjustments
// and, when a KV floor is set, asks the engine's --gpu-plan whether that
// floor fits this machine's card(s). A floor that does not fit is dropped
// for this start (default 'on'), so the server starts instead of exiting 78.
func (a *App) fitFormToHardware(exe string, form ServerConfigForm) ServerConfigForm {
	selected, hw := a.selectedLocalModels(form)
	a.mu.RLock()
	fit := a.state.FitOverrides
	a.mu.RUnlock()
	for _, m := range selected {
		for _, fn := range modelFitNotes(m, form) {
			a.emitLog(tr("[manager] Model fit: ", "[manager] Modell-Anpassung: ")+fn.Detail, "warn")
		}
		if ec, ok := learnedExpertCacheFor(fit, m.FileName); ok {
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s starts with the expert-cache %d learned on this card (at most that many experts on the card).", "[manager] Hardware-Anpassung: %s startet mit dem auf dieser Karte gelernten expert-cache %d (höchstens so viele Experten auf der Karte)."), m.Alias, ec), "info")
		}
		if pw, ok := learnedPoolWorkersFor(fit, m.FileName); ok {
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s uses %d CPU pool workers found in a test run.", "[manager] Hardware-Anpassung: %s nutzt %d CPU-Pool-Worker aus dem Testlauf."), m.Alias, pw), "info")
		}
		if m.Arch == "qwen4exp" {
			if pcs, ok := learnedPrefillCPUShareFor(fit, m.FileName); ok {
				a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s uses prefill-cpu-share %.2f found in a test run.", "[manager] Hardware-Anpassung: %s nutzt prefill-cpu-share %.2f aus dem Testlauf."), m.Alias, pcs), "info")
			}
			if as, ok := learnedAdaptSwapsFor(fit, m.FileName); ok {
				a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s uses adapt-swaps %d found in a test run.", "[manager] Hardware-Anpassung: %s nutzt adapt-swaps %d aus dem Testlauf."), m.Alias, as), "info")
			}
		}
		if b, ok := learnedBudgetFor(fit, m.FileName); ok {
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s starts with the RAM budget learned on this PC, at least %.1f GiB.", "[manager] Hardware-Anpassung: %s startet mit dem auf diesem Rechner gelernten RAM-Budget von mindestens %.1f GiB."), m.Alias, b), "info")
		}
		if r, ok := fitRAMReserveFor(fit, m.FileName); ok {
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: %s starts with its own RAM reserve of %d MiB (instead of %d MiB from the form).", "[manager] Hardware-Anpassung: %s startet mit eigener RAM-Reserve %d MiB (statt %d MiB aus dem Formular)."), m.Alias, r, form.RAMReserveMiB), "info")
		}
	}
	if _, has := parseKVPoolValue(form.KVPool); !has || !fileExists(exe) {
		return form
	}
	reclaim := queryBasaltReclaimMiB()
	for _, m := range selected {
		v, ok, _ := kvPoolFor(m, form.KVPool)
		if !ok || !fileExists(m.Path) {
			continue
		}
		need := kvFloorTokens(v, effectiveContext(m, form), effectiveSlots(m, formSlotsFor(m, form)))
		dropped := func(limit int) {
			a.emitLog(fmt.Sprintf(tr("[manager] Hardware fit: kv-pool=%v would reserve a fixed amount for %s, %d tokens, but only about %d fit on the card. Starting with the default 'on' (the pool grows with the conversations).", "[manager] Hardware-Anpassung: kv-pool=%v würde für %s %d Tokens fest reservieren, auf die Karte passen etwa %d — Start mit Standard 'on' (Pool wächst mit den Gesprächen)."), v, m.Alias, need, limit), "warn")
		}
		if limit, known := fitKVLimitFor(fit, m.FileName); known && need > limit {
			dropped(limit)
			continue
		}
		summary, planErr := a.runModelMemoryDryRun(exe, m, form, hw, reclaim)
		// --gpu-plan does not refuse a floor that is too large (Basalt v0.9.0), but it
		// names the largest number of cells that starts
		if summary != nil {
			if lc, ok := summary.LargestContext[kvTypeFor(m, form)]; ok && lc.Starts > 0 && need > lc.Starts {
				a.storeLearned(m.FileName, fitKVLimitKey, lc.Starts)
				dropped(lc.Starts)
				continue
			}
		}
		if planErr != "" && isKVFloorFitError(planErr) {
			a.emitLog(fmt.Sprintf(tr("[manager] Model fit: kv-pool=%s does not fit this hardware for %s (%s). Starting with the default 'on'.", "[manager] Modell-Anpassung: kv-pool=%s passt für %s nicht auf diese Hardware (%s) — Start mit Standard 'on'."), strings.TrimSpace(form.KVPool), m.Alias, planErr), "warn")
			form.KVPool = ""
			break
		}
	}
	return form
}
