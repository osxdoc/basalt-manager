package main

import (
	"regexp"
	"strconv"
	"strings"
)

// KV floor fit: --kv-pool full|N holds KV on the card from the start. "full" is
// every slot at the whole context, which a 16 GB card often cannot hold. The
// largest floor a model can hold is kept per model file (fit_overrides); larger
// floors are left out, so the pool runs as "on" and grows with the conversations.

const fitKVLimitKey = "kv-pool-limit"

var reKVFloorRefusal = regexp.MustCompile(`(?i)--kv-pool \S+(?: \([^)]*\))? needs \d+ MiB of KV, \d+ MiB available(?:; limit is --kv-pool (\d+))?`)

// parseKVFloorRefusal reads the engine's refusal. Without a named limit no
// floor fits, which is returned as 0.
func parseKVFloorRefusal(line string) (limit int, ok bool) {
	m := reKVFloorRefusal.FindStringSubmatch(line)
	if m == nil {
		return 0, false
	}
	limit, _ = strconv.Atoi(m[1])
	return limit, true
}

var reContextRefusal = regexp.MustCompile(`(?i)did not load: --max-context (\d+) needs \d+ MiB, \d+ MiB available`)

// switchToCompactKV handles a context the card cannot hold in the larger KV
// format although the engine's plan allowed it: the plan can be a few hundred
// MiB too optimistic (Muse Glimmer STQ, Basalt v0.11.0). It
// reports whether a new start would use
// nvfp4 now. A format the user fixed stays, and a rescan of the models forgets it.
func (a *App) switchToCompactKV(line string, mdl activeFitModel) bool {
	m := reContextRefusal.FindStringSubmatch(line)
	a.fitMu.Lock()
	last := a.lastStartForm
	a.fitMu.Unlock()
	if m == nil || last == nil || mdl.KV == "nvfp4" {
		return false
	}
	ctx, _ := strconv.Atoi(m[1])
	form := a.autoForm(*last)
	a.mu.Lock()
	defer a.mu.Unlock()
	for i := range a.localModels {
		lm := &a.localModels[i]
		if lm.FileName != mdl.FileName {
			continue
		}
		before := lm.ContextRefused
		lm.ContextRefused = ctx
		if kvTypeFor(*lm, form) == "nvfp4" {
			return true
		}
		lm.ContextRefused = before
	}
	return false
}

// kvFloorTokens is the number of tokens a kv-pool value holds from the start.
func kvFloorTokens(v interface{}, ctx, slots int) int {
	s, isText := v.(string)
	if !isText {
		n, _ := toInt(v)
		return n
	}
	s = strings.ToLower(strings.TrimSpace(s))
	if s == "full" {
		return ctx * slots
	}
	mult := 1
	if strings.HasSuffix(s, "k") {
		mult = 1000
	} else if strings.HasSuffix(s, "m") {
		mult = 1000000
	}
	n, _ := strconv.Atoi(strings.TrimRight(s, "km"))
	return n * mult
}

func fitKVLimitFor(fit map[string]map[string]interface{}, fileName string) (int, bool) {
	if fo := fit[fileName]; fo != nil {
		return toInt(fo[fitKVLimitKey])
	}
	return 0, false
}

// effectiveSlots is the slot count the config writer uses for a model.
func effectiveSlots(m LocalModel, slots int) int {
	if !m.SupportsMultiSlot || slots < 1 {
		return 1
	}
	if slots > 64 {
		return 64
	}
	return slots
}

func formSlotsFor(m LocalModel, form ServerConfigForm) int {
	if ov, ok := lookupOverride(form, m); ok && ov.Slots >= 1 {
		return ov.Slots
	}
	return form.Slots
}

func effectiveContext(m LocalModel, form ServerConfigForm) int {
	ctx := form.MaxContext
	if ov, ok := lookupOverride(form, m); ok && ov.MaxContext >= 1024 {
		ctx = ov.MaxContext
	}
	if ctx < 1024 {
		ctx = 131072
	}
	if m.MaxContextCap > 0 && ctx > m.MaxContextCap && strings.TrimSpace(form.RopeScaling) == "" {
		ctx = m.MaxContextCap
	}
	return ctx
}

func kvTypeFor(m LocalModel, form ServerConfigForm) string {
	kv := form.KV
	preferCompact := form.Preset == "light"
	if ov, ok := lookupOverride(form, m); ok {
		if strings.TrimSpace(ov.KV) != "" {
			kv = strings.TrimSpace(ov.KV)
		}
		if ov.SpeedMode == "fast" || ov.SpeedMode == "max" {
			preferCompact = true
		}
	}
	res, _ := m.BestKVForContext(kv, preferCompact, effectiveContext(m, form))
	return res
}
