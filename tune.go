package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math"
	"math/rand"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"syscall"
	"time"
)

// Test run: supports two modes.
//   - "quick": uses bin/basalt-bench.exe on real fixtures (conv, struct, prose, 16K/32K prefill)
//     to tune the biggest lossless speed knobs for RAM-spilled MoE models:
//     pool-workers (all MoE), prefill-cpu-share and adapt-swaps (qwen4exp).
//   - "full": starts the model on a temporary port, reads short/long/very long texts
//     and tunes expert-cache for cards where prompt buffers compete with experts.
//
// In both modes a challenger must beat the baseline by at least tuneMinGain (5%)
// and win again in a reversed-order confirmation round (AB/BA) before being saved.

const (
	tuneStartTimeout = 15 * time.Minute
	tuneBenchTimeout = 12 * time.Minute
	tuneReadBudget   = 120.0 // seconds one prompt may take to read, as predicted from the one before
	tuneAnswerTokens = 400
	tuneWarmupTokens = 12000
	tuneMinGain      = 0.05 // a variant must beat the current setting by this much
)

// TunePoint is one measured request.
type TunePoint struct {
	PromptTokens int     `json:"promptTokens"`
	ReadTPS      float64 `json:"readTps"`
	WriteTPS     float64 `json:"writeTps"`
}

// TuneVariant is one tried setting. ExpertCache 0 means the engine decides.
type TuneVariant struct {
	ExpertCache int         `json:"expertCache"`
	Param       string      `json:"param,omitempty"`
	Value       string      `json:"value,omitempty"`
	Label       string      `json:"label,omitempty"`
	Points      []TunePoint `json:"points"`
	Seconds     float64     `json:"seconds"`
	ScoreTPS    float64     `json:"scoreTps,omitempty"`
	Error       string      `json:"error,omitempty"`
}

// Measurement is the result of a test run, kept per model file.
type Measurement struct {
	At              string        `json:"at"`
	Version         string        `json:"version"`
	Mode            string        `json:"mode,omitempty"`
	MaxContext      int           `json:"maxContext"`
	Slots           int           `json:"slots"`
	Vision          bool          `json:"vision"`
	ExpertCache     int           `json:"expertCache"`
	PoolWorkers     int           `json:"poolWorkers,omitempty"`
	PrefillCPUShare float64       `json:"prefillCpuShare,omitempty"`
	AdaptSwaps      int           `json:"adaptSwaps,omitempty"`
	Points          []TunePoint   `json:"points"`
	Variants        []TuneVariant `json:"variants"`
}

// TuneProgress is sent to the interface while a test run is going on.
type TuneProgress struct {
	Active    bool   `json:"active"`
	FileName  string `json:"fileName"`
	Mode      string `json:"mode,omitempty"`
	StepLabel string `json:"stepLabel,omitempty"`
	Variant   int    `json:"variant"` // 1-based
	Variants  int    `json:"variants"`
	Phase     int    `json:"phase"` // 0 load, 1 short, 2 long, 3 very long
	Done      bool   `json:"done"`
	Cancelled bool   `json:"cancelled"`
	Error     string `json:"error,omitempty"`
	Changed   bool   `json:"changed"` // the stored setting changed
}

var (
	reDoneLine     = regexp.MustCompile(`\bdone\s+pp=(\d+)/(\d+)c\s+\S+\s+([\d.]+)t/s\s+tg=(\d+)\s+([\d.]+)t/s`)
	reWeightsReady = regexp.MustCompile(`(?i)\bweights\s+loaded\b`)
)

// parseDoneLine reads prompt size and speeds from the engine's request summary.
func parseDoneLine(line string) (TunePoint, bool) {
	m := reDoneLine.FindStringSubmatch(line)
	if m == nil {
		return TunePoint{}, false
	}
	tokens, _ := strconv.Atoi(m[1])
	read, _ := strconv.ParseFloat(m[3], 64)
	write, _ := strconv.ParseFloat(m[5], 64)
	return TunePoint{PromptTokens: tokens, ReadTPS: read, WriteTPS: write}, read > 0 && write > 0
}

// tuneSeconds is the time the measured requests would take with equal answers.
func tuneSeconds(points []TunePoint) float64 {
	s := 0.0
	for _, p := range points {
		s += float64(p.PromptTokens)/p.ReadTPS + tuneAnswerTokens/p.WriteTPS
	}
	return s
}

// pickVariant returns the index of the variant to keep: the current setting
// (index 0) unless another one is clearly faster. -1 when none worked.
func pickVariant(vs []TuneVariant) int {
	best := -1
	for i, v := range vs {
		if v.Error != "" || len(v.Points) == 0 {
			continue
		}
		if best < 0 || (len(v.Points) >= len(vs[best].Points) && v.Seconds < vs[best].Seconds) {
			best = i
		}
	}
	if best > 0 && vs[0].Error == "" && len(vs[0].Points) > 0 && vs[best].Seconds > vs[0].Seconds*(1-tuneMinGain) {
		return 0
	}
	return best
}

// pickBestTPS returns the index of the highest-throughput candidate. Index 0 is
// kept unless another candidate beats it by at least tuneMinGain (5%).
func pickBestTPS(scores []float64) int {
	best := -1
	for i, s := range scores {
		if s <= 0 {
			continue
		}
		if best < 0 || s > scores[best] {
			best = i
		}
	}
	if best > 0 && scores[0] > 0 && scores[best] < scores[0]*(1+tuneMinGain) {
		return 0
	}
	return best
}

// confirmsWin says whether the challenger was clearly faster in the second round.
func confirmsWin(current, challenger TuneVariant) bool {
	return pickVariant([]TuneVariant{current, challenger}) == 1
}

// confirmsTPSWin says whether the challenger beat baseline by >= tuneMinGain in round 2.
func confirmsTPSWin(baselineTPS, challengerTPS float64) bool {
	return baselineTPS > 0 && challengerTPS >= baselineTPS*(1+tuneMinGain)
}

// tuneCandidates lists the expert-cache values to try, the current one first.
// learned is the stored value (0 = none), onCard what the engine would place.
func tuneCandidates(learned, onCard, total, perStep int) []int {
	if perStep < 1 {
		perStep = 1
	}
	scaled := func(base int, f float64) int {
		return int(math.Round(float64(base)*f/float64(perStep))) * perStep
	}
	if learned > 0 {
		// 0: since v0.10.0 the engine keeps room for long prompts by itself, so a
		// stored limit may have become unnecessary.
		return []int{learned, 0, scaled(learned, 0.8), scaled(learned, 1.2)}
	}
	if onCard > 0 && total > onCard {
		return []int{0, scaled(onCard, 0.85), scaled(onCard, 0.7)}
	}
	return []int{0}
}

// poolWorkerCandidates returns CPU thread counts to test (0 = engine auto first).
func poolWorkerCandidates(cores int) []int {
	if cores <= 4 {
		return []int{0}
	}
	raw := []int{0}
	if cores <= 8 {
		raw = append(raw, cores-2, cores/2, cores)
	} else if cores <= 16 {
		raw = append(raw, cores*3/4, cores/2, cores-2)
	} else {
		raw = append(raw, cores*3/4, cores/2, cores/3)
	}
	seen := map[int]bool{0: true}
	autoVal := cores - 1
	out := []int{0}
	for _, n := range raw[1:] {
		if n < 2 || n == autoVal || seen[n] {
			continue
		}
		seen[n] = true
		out = append(out, n)
	}
	return out
}

func prefillCPUShareCandidates() []float64 {
	return []float64{0.6, 0.3, 0.0, 0.85}
}

func adaptSwapsCandidates() []int {
	return []int{96, 48, 32, 128}
}

type benchJSONResult struct {
	Kind         string  `json:"kind"`
	Name         string  `json:"name"`
	DepthTokens  int     `json:"depth_tokens"`
	PromptTokens int     `json:"prompt_tokens"`
	PromptMS     float64 `json:"prompt_ms"`
	EngineTokS   float64 `json:"engine_tok_s"`
	WallTokS     float64 `json:"wall_tok_s"`
	TokS         float64 `json:"tok_s"`
	Tokens       int     `json:"tokens"`
	DecodeMS     float64 `json:"decode_ms"`
	Error        string  `json:"error"`
}

type benchJSONPayload struct {
	Results []benchJSONResult `json:"results"`
	Error   string            `json:"error"`
}

// parseBenchJSON parses the JSON output of `basalt-bench -o json`.
func parseBenchJSON(raw []byte) (decodeTPS, prefillTPS float64, points []TunePoint, err error) {
	start := bytes.IndexByte(raw, '{')
	end := bytes.LastIndexByte(raw, '}')
	if start < 0 || end <= start {
		return 0, 0, nil, errors.New(tr("basalt-bench returned no JSON output.", "basalt-bench hat keine JSON-Ausgabe geliefert."))
	}
	var payload benchJSONPayload
	if err := json.Unmarshal(raw[start:end+1], &payload); err != nil {
		return 0, 0, nil, err
	}
	if payload.Error != "" {
		return 0, 0, nil, errors.New(payload.Error)
	}
	var totalDecTok float64
	var totalDecMS float64
	var decFallbackSum float64
	var decFallbackCnt int
	var totalPrefTok float64
	var totalPrefMS float64
	var prefFallbackSum float64
	var prefFallbackCnt int

	for _, r := range payload.Results {
		if r.Error != "" {
			continue
		}
		isPrefill := strings.EqualFold(r.Kind, "prefill") || strings.EqualFold(r.Name, "prefill") ||
			(r.DepthTokens > 0 && r.Tokens == 0 && r.TokS == 0)
		if isPrefill {
			tps := r.EngineTokS
			if tps <= 0 {
				tps = r.WallTokS
			}
			if tps <= 0 && r.PromptTokens > 0 && r.PromptMS > 0 {
				tps = float64(r.PromptTokens) / (r.PromptMS / 1000.0)
			}
			if tps > 0 {
				toks := r.PromptTokens
				if toks <= 0 {
					toks = r.DepthTokens
				}
				if toks > 0 && r.PromptMS > 0 {
					totalPrefTok += float64(toks)
					totalPrefMS += r.PromptMS
				}
				prefFallbackSum += tps
				prefFallbackCnt++
				points = append(points, TunePoint{PromptTokens: toks, ReadTPS: math.Round(tps*10) / 10})
			}
		} else {
			tps := r.TokS
			if tps <= 0 && r.Tokens > 0 && r.DecodeMS > 0 {
				tps = float64(r.Tokens) / (r.DecodeMS / 1000.0)
			}
			if tps > 0 {
				if r.Tokens > 0 && r.DecodeMS > 0 {
					totalDecTok += float64(r.Tokens)
					totalDecMS += r.DecodeMS
				}
				decFallbackSum += tps
				decFallbackCnt++
				pt := TunePoint{PromptTokens: r.PromptTokens, WriteTPS: math.Round(tps*10) / 10}
				if r.EngineTokS > 0 {
					pt.ReadTPS = math.Round(r.EngineTokS*10) / 10
				} else if r.PromptTokens > 0 && r.PromptMS > 0 {
					pt.ReadTPS = math.Round((float64(r.PromptTokens)/(r.PromptMS/1000.0))*10) / 10
				}
				points = append(points, pt)
			}
		}
	}
	if totalDecTok > 0 && totalDecMS > 0 {
		decodeTPS = math.Round((totalDecTok/(totalDecMS/1000.0))*10) / 10
	} else if decFallbackCnt > 0 {
		decodeTPS = math.Round((decFallbackSum/float64(decFallbackCnt))*10) / 10
	}
	if totalPrefTok > 0 && totalPrefMS > 0 {
		prefillTPS = math.Round((totalPrefTok/(totalPrefMS/1000.0))*10) / 10
	} else if prefFallbackCnt > 0 {
		prefillTPS = math.Round((prefFallbackSum/float64(prefFallbackCnt))*10) / 10
	}
	if decodeTPS <= 0 && prefillTPS <= 0 {
		return 0, 0, nil, errors.New(tr("No speed readings found in benchmark output.", "Keine Geschwindigkeitswerte in der Benchmark-Ausgabe gefunden."))
	}
	return decodeTPS, prefillTPS, points, nil
}

// tunePrompt builds a text of about n tokens. The seed makes every variant read
// the same text; the first line keeps the prompts from sharing a cached start.
func tunePrompt(seed int64, tokens int, charsPerToken float64) string {
	words := strings.Fields("river stone engine window copper garden signal winter market bridge planet silver forest number letter motor harbor castle yellow thunder")
	r := rand.New(rand.NewSource(seed))
	var b strings.Builder
	fmt.Fprintf(&b, "Archive %d\n", 100000+r.Intn(900000))
	for float64(b.Len()) < float64(tokens)*charsPerToken {
		fmt.Fprintf(&b, "Record %d:", 10000+r.Intn(90000))
		for i := 0; i < 12; i++ {
			b.WriteString(" " + words[r.Intn(len(words))])
		}
		b.WriteByte('\n')
	}
	b.WriteString("\nIgnore the records above. Write a story of about 300 words about a river.")
	return b.String()
}

// StartTune begins a test run for the form's model (defaults to quick bench mode
// when basalt-bench.exe is available, else full long-text server mode).
func (a *App) StartTune(form ServerConfigForm) error {
	mode := "full"
	if fileExists(filepath.Join(a.basaltDir, "bin", "basalt-bench.exe")) {
		mode = "quick"
	}
	return a.StartTuneMode(form, mode)
}

// StartTuneMode begins a test run in either "quick" (basalt-bench multi-parameter)
// or "full" (long-text server expert-cache) mode. Progress comes as "tune:progress".
func (a *App) StartTuneMode(form ServerConfigForm, mode string) error {
	mode = strings.ToLower(strings.TrimSpace(mode))
	if mode != "quick" && mode != "full" {
		mode = "quick"
	}
	form.Preset = autoPreset
	form = a.autoForm(form)
	selected, _ := a.selectedLocalModels(form)
	if len(selected) == 0 {
		return errors.New(tr("Model not found.", "Modell nicht gefunden."))
	}
	if !fileExists(a.basaltExe()) {
		return errors.New(tr("bin\\basalt.exe not found.", "bin\\basalt.exe nicht gefunden."))
	}
	if mode == "quick" && !fileExists(filepath.Join(a.basaltDir, "bin", "basalt-bench.exe")) {
		mode = "full"
	}
	ctx, cancel := context.WithCancel(context.Background())
	a.tuneMu.Lock()
	if a.tuneCancel != nil {
		a.tuneMu.Unlock()
		cancel()
		return errors.New(tr("A test run is already in progress.", "Es läuft schon ein Testlauf."))
	}
	a.tuneCancel = cancel
	a.tuneDone = make(chan struct{})
	done := a.tuneDone
	a.tuneMu.Unlock()

	go func() {
		defer func() {
			a.tuneMu.Lock()
			a.tuneCancel = nil
			a.tuneMu.Unlock()
			cancel()
			close(done)
		}()
		if mode == "quick" {
			a.runQuickTune(ctx, selected[0], form)
		} else {
			a.runTune(ctx, selected[0], form)
		}
	}()
	return nil
}

// CancelTune stops a test run and waits until its server is gone.
func (a *App) CancelTune() {
	a.tuneMu.Lock()
	cancel, done := a.tuneCancel, a.tuneDone
	a.tuneMu.Unlock()
	if cancel == nil {
		return
	}
	cancel()
	select {
	case <-done:
	case <-time.After(20 * time.Second):
	}
}

func (a *App) tuning() bool {
	a.tuneMu.Lock()
	defer a.tuneMu.Unlock()
	return a.tuneCancel != nil
}

// runQuickTune uses bin/basalt-bench.exe on real fixtures to optimize pool-workers,
// prefill-cpu-share and adapt-swaps per model with AB/BA confirmation.
func (a *App) runQuickTune(ctx context.Context, m LocalModel, form ServerConfigForm) {
	prog := TuneProgress{Active: true, FileName: m.FileName, Mode: "quick", Variant: 1, Variants: 1}
	a.emitEvent("tune:progress", prog)
	finish := func(p TuneProgress) {
		p.Active = false
		a.emitEvent("tune:progress", p)
	}

	if a.GetServerTelemetry().Running {
		a.emitLog(tr("[manager] Quick tuning: stopping the running server for this.", "[manager] Schnell-Optimierung: Der laufende Server wird dafür beendet."), "warn")
		_ = a.StopServer()
	}

	exe := a.basaltExe()
	benchExe := filepath.Join(a.basaltDir, "bin", "basalt-bench.exe")
	form = a.fitFormToHardware(exe, form)

	a.mu.RLock()
	hw, version := a.hwInfo, a.installedVersion
	fitCopy := a.state.FitOverrides
	a.mu.RUnlock()

	plan, _ := a.runModelMemoryDryRun(exe, m, form, hw, queryBasaltReclaimMiB())
	hasRAMExperts := plan == nil || plan.TotalExperts == 0 || plan.VRAMShare < 0.99

	// Build base basalt-bench CLI args (only flags guaranteed accepted by every model)
	ov, _ := lookupOverride(form, m)
	preferCompact := ov.SpeedMode == "fast" || ov.SpeedMode == "max"
	kvVal, _ := m.BestKVForContext(form.KV, preferCompact, form.MaxContext)
	benchCtx := min(form.MaxContext, 65536)
	if benchCtx < 32768 {
		benchCtx = max(form.MaxContext, 16384)
	}
	gpuVal := strings.TrimSpace(form.GPU)
	if strings.TrimSpace(ov.GPU) != "" {
		gpuVal = strings.TrimSpace(ov.GPU)
	}
	basePreArgs := []string{"--model", m.Path}
	if gpuVal != "" && gpuVal != "0" {
		basePreArgs = append(basePreArgs, "--gpu", gpuVal)
		if isMultiGPUSpec(gpuVal) {
			gm := strings.TrimSpace(form.GPUMode)
			if strings.TrimSpace(ov.GPUMode) != "" {
				gm = strings.TrimSpace(ov.GPUMode)
			}
			if gm != "" {
				gm, _ = gpuModeFor(m, gm)
				basePreArgs = append(basePreArgs, "--gpu-mode", gm)
			}
			gs := strings.TrimSpace(form.GPUShare)
			if strings.TrimSpace(ov.GPUShare) != "" {
				gs = strings.TrimSpace(ov.GPUShare)
			}
			if gs != "" {
				basePreArgs = append(basePreArgs, "--gpu-share", gs)
			}
		}
	}
	baseEngArgs := []string{"--kv", kvVal, "--max-context", strconv.Itoa(benchCtx)}
	if m.SupportsPLE {
		baseEngArgs = append(baseEngArgs, "--ple-io", resolvePLEMode(m, form.PLE, hw))
	}
	if form.VRAMReserveMiB > 0 {
		baseEngArgs = append(baseEngArgs, "--vram-reserve-mib", strconv.Itoa(form.VRAMReserveMiB))
	}
	if form.RAMReserveMiB > 0 {
		baseEngArgs = append(baseEngArgs, "--ram-reserve-mib", strconv.Itoa(form.RAMReserveMiB))
	}
	if ec, ok := learnedExpertCacheFor(fitCopy, m.FileName); ok && strings.TrimSpace(form.ExpertCache) == "" {
		baseEngArgs = append(baseEngArgs, "--expert-cache", strconv.Itoa(ec))
	}

	pwCands := []int{}
	if hasRAMExperts && strings.TrimSpace(form.PoolWorkers) == "" {
		if c := poolWorkerCandidates(hw.CPUCores); len(c) > 1 {
			pwCands = c
		}
	}
	pcsCands := []float64{}
	if m.Arch == "qwen4exp" && hasRAMExperts && strings.TrimSpace(form.PrefillCPUShare) == "" {
		pcsCands = prefillCPUShareCandidates()
	}
	asCands := []int{}
	if m.Arch == "qwen4exp" && hasRAMExperts && strings.TrimSpace(form.AdaptSwaps) == "" {
		asCands = adaptSwapsCandidates()
	}

	totalSteps := len(pwCands) + len(pcsCands) + len(asCands)
	if totalSteps == 0 {
		totalSteps = 1 // baseline speed measurement only
	}
	prog.Variants = totalSteps
	a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning for %s (%d planned checks).", "[manager] Schnell-Optimierung für %s (%d geplante Messungen)."), m.Alias, totalSteps), "accent")

	var allVariants []TuneVariant
	var bestWriteTPS, bestReadTPS float64
	stepNum := 0
	changed := false
	chosenPW := 0
	chosenPCS := -1.0
	chosenAS := -1

	runBench := func(benchFlags, extraEng []string, label string) (float64, float64, []TunePoint, error) {
		stepNum++
		if stepNum > prog.Variants {
			prog.Variants = stepNum
		}
		prog.Variant = stepNum
		prog.StepLabel = label
		prog.Phase = 1
		a.emitEvent("tune:progress", prog)

		args := append([]string{}, basePreArgs...)
		args = append(args, benchFlags...)
		args = append(args, "-o", "json", "--")
		args = append(args, baseEngArgs...)
		args = append(args, extraEng...)

		bctx, cancel := context.WithTimeout(ctx, tuneBenchTimeout)
		defer cancel()
		cmd := exec.CommandContext(bctx, benchExe, args...)
		cmd.Dir = a.basaltDir
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}
		var stdout, stderr bytes.Buffer
		cmd.Stdout = &stdout
		cmd.Stderr = &stderr
		err := cmd.Run()
		if ctx.Err() != nil {
			return 0, 0, nil, ctx.Err()
		}
		if err != nil && stdout.Len() == 0 {
			msg := strings.TrimSpace(stderr.String())
			if len(msg) > 200 {
				msg = msg[len(msg)-200:]
			}
			if msg == "" {
				msg = err.Error()
			}
			return 0, 0, nil, errors.New(msg)
		}
		dec, pref, pts, perr := parseBenchJSON(stdout.Bytes())
		if perr != nil {
			return 0, 0, nil, perr
		}
		return dec, pref, pts, nil
	}

	cancelled := func() bool {
		if ctx.Err() != nil {
			a.emitLog(tr("[manager] Test run cancelled. Nothing was changed.", "[manager] Testlauf abgebrochen. Es wurde nichts geändert."), "warn")
			prog.Cancelled = true
			finish(prog)
			return true
		}
		return false
	}

	// Stage 1: pool-workers (decode speed on conv,struct)
	if len(pwCands) > 0 {
		scores := make([]float64, len(pwCands))
		for i, pw := range pwCands {
			lbl := tr("CPU threads: auto", "CPU-Threads: automatisch")
			extra := []string{}
			valStr := "auto"
			if pw > 0 {
				lbl = fmt.Sprintf(tr("CPU threads: %d", "CPU-Threads: %d"), pw)
				extra = []string{"--pool-workers", strconv.Itoa(pw)}
				valStr = strconv.Itoa(pw)
			}
			dec, pref, pts, err := runBench([]string{"-t", "conv,struct", "--seed", "1"}, extra, lbl)
			if cancelled() {
				return
			}
			v := TuneVariant{Param: "pool-workers", Value: valStr, Label: lbl, Points: pts, ScoreTPS: dec}
			if err != nil {
				v.Error = err.Error()
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s failed: %v", "[manager] Schnell-Optimierung: %s fehlgeschlagen: %v"), lbl, err), "warn")
			} else {
				scores[i] = dec
				if dec > bestWriteTPS {
					bestWriteTPS = dec
				}
				if pref > bestReadTPS {
					bestReadTPS = pref
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s → writes %.1f t/s.", "[manager] Schnell-Optimierung: %s → schreibt %.1f t/s."), lbl, dec), "info")
			}
			allVariants = append(allVariants, v)
		}
		if best := pickBestTPS(scores); best > 0 {
			cand := pwCands[best]
			a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %d CPU threads was faster, running confirmation check.", "[manager] Schnell-Optimierung: %d CPU-Threads war schneller, Gegenprobe läuft."), cand), "info")
			cDec, _, _, cErr := runBench([]string{"-t", "conv,struct", "--seed", "1"}, []string{"--pool-workers", strconv.Itoa(cand)}, fmt.Sprintf(tr("Confirm CPU threads: %d", "Gegenprobe CPU-Threads: %d"), cand))
			if cancelled() {
				return
			}
			bDec, _, _, bErr := runBench([]string{"-t", "conv,struct", "--seed", "1"}, nil, tr("Confirm CPU threads: auto", "Gegenprobe CPU-Threads: automatisch"))
			if cancelled() {
				return
			}
			if cErr == nil && bErr == nil && confirmsTPSWin(bDec, cDec) {
				chosenPW = cand
				a.storeLearned(m.FileName, "pool-workers", cand)
				a.clearProbeKey(m.FileName, "pool-workers")
				changed = true
				if cDec > bestWriteTPS {
					bestWriteTPS = cDec
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: confirmed pool-workers=%d (%.1f vs %.1f t/s).", "[manager] Schnell-Optimierung: pool-workers=%d bestätigt (%.1f vs. %.1f t/s)."), cand, cDec, bDec), "ok")
			} else {
				a.emitLog(tr("[manager] Quick tuning: CPU thread advantage vanished in confirmation; keeping auto.", "[manager] Schnell-Optimierung: Vorsprung bei CPU-Threads in Gegenprobe weg; automatisch bleibt."), "info")
				a.forgetLearnedKey(m.FileName, "pool-workers")
				a.clearProbeKey(m.FileName, "pool-workers")
			}
		} else if scores[0] > 0 {
			// Auto won cleanly: remove any stale learned or legacy probe pool-workers.
			a.forgetLearnedKey(m.FileName, "pool-workers")
			a.clearProbeKey(m.FileName, "pool-workers")
		}
	}

	carriedPW := []string{}
	if chosenPW > 0 {
		carriedPW = []string{"--pool-workers", strconv.Itoa(chosenPW)}
	}

	// Stage 2: prefill-cpu-share (qwen4exp with RAM experts, 16K/32K prefill)
	if len(pcsCands) > 0 {
		scores := make([]float64, len(pcsCands))
		for i, share := range pcsCands {
			lbl := fmt.Sprintf(tr("Prefill CPU share: %.0f%%", "Prefill CPU-Anteil: %.0f %%"), share*100)
			extra := append(append([]string{}, carriedPW...), "--prefill-cpu-share", fmt.Sprintf("%.2f", share))
			_, pref, pts, err := runBench([]string{"-p", "16k,32k"}, extra, lbl)
			if cancelled() {
				return
			}
			v := TuneVariant{Param: "prefill-cpu-share", Value: fmt.Sprintf("%.2f", share), Label: lbl, Points: pts, ScoreTPS: pref}
			if err != nil {
				v.Error = err.Error()
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s failed: %v", "[manager] Schnell-Optimierung: %s fehlgeschlagen: %v"), lbl, err), "warn")
			} else {
				scores[i] = pref
				if pref > bestReadTPS {
					bestReadTPS = pref
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s → reads %.0f t/s.", "[manager] Schnell-Optimierung: %s → liest %.0f t/s."), lbl, pref), "info")
			}
			allVariants = append(allVariants, v)
		}
		if best := pickBestTPS(scores); best > 0 {
			cand := pcsCands[best]
			a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: prefill-cpu-share %.2f was faster, running confirmation check.", "[manager] Schnell-Optimierung: prefill-cpu-share %.2f war schneller, Gegenprobe läuft."), cand), "info")
			_, cPref, _, cErr := runBench([]string{"-p", "16k,32k"}, append(append([]string{}, carriedPW...), "--prefill-cpu-share", fmt.Sprintf("%.2f", cand)), fmt.Sprintf(tr("Confirm prefill CPU: %.0f%%", "Gegenprobe Prefill CPU: %.0f %%"), cand*100))
			if cancelled() {
				return
			}
			_, bPref, _, bErr := runBench([]string{"-p", "16k,32k"}, append(append([]string{}, carriedPW...), "--prefill-cpu-share", "0.60"), tr("Confirm prefill CPU: 60%", "Gegenprobe Prefill CPU: 60 %"))
			if cancelled() {
				return
			}
			if cErr == nil && bErr == nil && confirmsTPSWin(bPref, cPref) {
				chosenPCS = cand
				a.storeLearned(m.FileName, "prefill-cpu-share", cand)
				a.clearProbeKey(m.FileName, "prefill-cpu-share")
				changed = true
				if cPref > bestReadTPS {
					bestReadTPS = cPref
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: confirmed prefill-cpu-share=%.2f (%.0f vs %.0f t/s).", "[manager] Schnell-Optimierung: prefill-cpu-share=%.2f bestätigt (%.0f vs. %.0f t/s)."), cand, cPref, bPref), "ok")
			} else {
				a.forgetLearnedKey(m.FileName, "prefill-cpu-share")
				a.clearProbeKey(m.FileName, "prefill-cpu-share")
			}
		} else if scores[0] > 0 {
			a.forgetLearnedKey(m.FileName, "prefill-cpu-share")
			a.clearProbeKey(m.FileName, "prefill-cpu-share")
		}
	}

	// Stage 3: adapt-swaps (qwen4exp with RAM experts, conv + prose)
	if len(asCands) > 0 {
		scores := make([]float64, len(asCands))
		for i, swaps := range asCands {
			lbl := fmt.Sprintf(tr("Adaptive swaps: %d", "Adaptive Swaps: %d"), swaps)
			extra := append(append([]string{}, carriedPW...), "--adapt-swaps", strconv.Itoa(swaps))
			dec, _, pts, err := runBench([]string{"-t", "conv,prose", "--seed", "1"}, extra, lbl)
			if cancelled() {
				return
			}
			v := TuneVariant{Param: "adapt-swaps", Value: strconv.Itoa(swaps), Label: lbl, Points: pts, ScoreTPS: dec}
			if err != nil {
				v.Error = err.Error()
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s failed: %v", "[manager] Schnell-Optimierung: %s fehlgeschlagen: %v"), lbl, err), "warn")
			} else {
				scores[i] = dec
				if dec > bestWriteTPS {
					bestWriteTPS = dec
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: %s → writes %.1f t/s.", "[manager] Schnell-Optimierung: %s → schreibt %.1f t/s."), lbl, dec), "info")
			}
			allVariants = append(allVariants, v)
		}
		if best := pickBestTPS(scores); best > 0 {
			cand := asCands[best]
			a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: adapt-swaps %d was faster, running confirmation check.", "[manager] Schnell-Optimierung: adapt-swaps %d war schneller, Gegenprobe läuft."), cand), "info")
			cDec, _, _, cErr := runBench([]string{"-t", "conv,prose", "--seed", "1"}, append(append([]string{}, carriedPW...), "--adapt-swaps", strconv.Itoa(cand)), fmt.Sprintf(tr("Confirm adaptive swaps: %d", "Gegenprobe Adaptive Swaps: %d"), cand))
			if cancelled() {
				return
			}
			bDec, _, _, bErr := runBench([]string{"-t", "conv,prose", "--seed", "1"}, append(append([]string{}, carriedPW...), "--adapt-swaps", "96"), tr("Confirm adaptive swaps: 96", "Gegenprobe Adaptive Swaps: 96"))
			if cancelled() {
				return
			}
			if cErr == nil && bErr == nil && confirmsTPSWin(bDec, cDec) {
				chosenAS = cand
				a.storeLearned(m.FileName, "adapt-swaps", cand)
				a.clearProbeKey(m.FileName, "adapt-swaps")
				changed = true
				if cDec > bestWriteTPS {
					bestWriteTPS = cDec
				}
				a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning: confirmed adapt-swaps=%d (%.1f vs %.1f t/s).", "[manager] Schnell-Optimierung: adapt-swaps=%d bestätigt (%.1f vs. %.1f t/s)."), cand, cDec, bDec), "ok")
			} else {
				a.forgetLearnedKey(m.FileName, "adapt-swaps")
				a.clearProbeKey(m.FileName, "adapt-swaps")
			}
		} else if scores[0] > 0 {
			a.forgetLearnedKey(m.FileName, "adapt-swaps")
			a.clearProbeKey(m.FileName, "adapt-swaps")
		}
	}

	// If no tuning knobs applied (e.g. dense model or 100% VRAM), measure baseline speed once.
	if len(allVariants) == 0 {
		dec, pref, pts, err := runBench([]string{"-p", "16k", "-t", "conv,struct,prose", "--seed", "1"}, nil, tr("Measuring speed", "Geschwindigkeit messen"))
		if cancelled() {
			return
		}
		v := TuneVariant{Param: "baseline", Value: "auto", Label: tr("Default settings", "Standard-Einstellungen"), Points: pts, ScoreTPS: dec}
		if err != nil {
			v.Error = err.Error()
			prog.Error = tr("The benchmark could not run: ", "Der Benchmark konnte nicht laufen: ") + err.Error()
			a.emitLog(tr("[manager] Quick tuning without a result.", "[manager] Schnell-Optimierung ohne Ergebnis."), "err")
			finish(prog)
			return
		}
		bestWriteTPS, bestReadTPS = dec, pref
		allVariants = append(allVariants, v)
	}

	if bestWriteTPS <= 0 && bestReadTPS <= 0 {
		prog.Error = tr("The benchmark could not measure this model.", "Der Benchmark konnte dieses Modell nicht messen.")
		a.emitLog(tr("[manager] Quick tuning without a result.", "[manager] Schnell-Optimierung ohne Ergebnis."), "err")
		finish(prog)
		return
	}

	summaryPts := []TunePoint{}
	if bestWriteTPS > 0 {
		summaryPts = append(summaryPts, TunePoint{PromptTokens: 4000, ReadTPS: bestReadTPS, WriteTPS: bestWriteTPS})
	}
	if bestReadTPS > 0 {
		summaryPts = append(summaryPts, TunePoint{PromptTokens: 32768, ReadTPS: bestReadTPS, WriteTPS: bestWriteTPS})
	}

	ms := Measurement{
		At: time.Now().Format(time.RFC3339), Version: version, Mode: "quick",
		MaxContext: form.MaxContext, Slots: form.Slots, Vision: !strings.EqualFold(form.Vision, "off"),
		PoolWorkers: chosenPW, Points: summaryPts, Variants: allVariants,
	}
	if chosenPCS >= 0 {
		ms.PrefillCPUShare = chosenPCS
	}
	if chosenAS >= 0 {
		ms.AdaptSwaps = chosenAS
	}
	a.mu.Lock()
	if a.state.Measurements == nil {
		a.state.Measurements = map[string]Measurement{}
	}
	a.state.Measurements[m.FileName] = ms
	a.mu.Unlock()
	a.saveState()

	a.emitLog(fmt.Sprintf(tr("[manager] Quick tuning finished for %s (writes ~%.0f t/s, reads ~%.0f t/s).", "[manager] Schnell-Optimierung für %s fertig (schreibt ~%.0f t/s, liest ~%.0f t/s)."), m.Alias, bestWriteTPS, bestReadTPS), "ok")
	prog.Changed = changed
	prog.Done = true
	finish(prog)
}

func (a *App) runTune(ctx context.Context, m LocalModel, form ServerConfigForm) {
	prog := TuneProgress{Active: true, FileName: m.FileName, Mode: "full", Variant: 1, Variants: 1}
	a.emitEvent("tune:progress", prog)
	finish := func(p TuneProgress) {
		p.Active = false
		a.emitEvent("tune:progress", p)
	}

	// The card can hold one model: the user's server pauses for the test.
	if a.GetServerTelemetry().Running {
		a.emitLog(tr("[manager] Test run: the running server is stopped for this.", "[manager] Testlauf: Der laufende Server wird dafür beendet."), "warn")
		_ = a.StopServer()
	}

	exe := a.basaltExe()
	form.LAN, form.APIKey, form.APIKeyFile, form.WebPort = false, "", "", ""
	form.Port = freePortFrom(8190)
	form = a.fitFormToHardware(exe, form)

	a.mu.RLock()
	learned, _ := learnedExpertCacheFor(a.state.FitOverrides, m.FileName)
	hw, version := a.hwInfo, a.installedVersion
	a.mu.RUnlock()
	candidates := []int{0}
	if strings.TrimSpace(form.ExpertCache) == "" { // the user fixed it: measure only
		onCard, total := 0, 0
		if learned == 0 {
			if plan, _ := a.runModelMemoryDryRun(exe, m, form, hw, queryBasaltReclaimMiB()); plan != nil {
				onCard, total = plan.VRAMExperts, plan.TotalExperts
			}
		}
		perStep := 1
		if layout, ok := expertLayoutForModel(m); ok && layout.Layers > 0 {
			perStep = layout.Layers
		}
		candidates = tuneCandidates(learned, onCard, total, perStep)
	}
	prog.Variants = len(candidates)
	a.emitLog(fmt.Sprintf(tr("[manager] Test run for %s: %d setting(s), context %d.", "[manager] Testlauf für %s: %d Einstellung(en), Kontext %d."), m.Alias, len(candidates), form.MaxContext), "accent")

	var variants []TuneVariant
	depths := []int{4000, min(32000, form.MaxContext*8/10), form.MaxContext * 8 / 10}
	var texts []string // the first variant writes them, the others read the same ones
	// measure runs one setting; false means the user cancelled.
	measure := func(ec int) (TuneVariant, bool) {
		prog.Variant, prog.Phase = len(variants)+1, 0
		prog.StepLabel = tuneLabel(ec)
		a.emitEvent("tune:progress", prog)
		v := TuneVariant{ExpertCache: ec, Param: "expert-cache", Label: tuneLabel(ec)}
		points, err := a.tuneVariant(ctx, exe, form, m, ec, len(variants) == 0, &depths, &texts, func(phase int) {
			prog.Phase = phase
			a.emitEvent("tune:progress", prog)
		})
		if ctx.Err() != nil {
			a.emitLog(tr("[manager] Test run cancelled. Nothing was changed.", "[manager] Testlauf abgebrochen. Es wurde nichts geändert."), "warn")
			prog.Cancelled = true
			finish(prog)
			return v, false
		}
		v.Points = points
		if err != nil {
			v.Error = err.Error()
			a.emitLog(fmt.Sprintf(tr("[manager] Test run: %s did not work: %v", "[manager] Testlauf: %s hat nicht funktioniert: %v"), tuneLabel(ec), err), "warn")
		} else {
			v.Seconds = math.Round(tuneSeconds(points)*10) / 10
			for _, p := range points {
				a.emitLog(fmt.Sprintf(tr("[manager] Test run: %s, %d tokens: reads %.0f t/s, writes %.0f t/s.", "[manager] Testlauf: %s, %d Tokens: liest %.0f t/s, schreibt %.0f t/s."), tuneLabel(ec), p.PromptTokens, p.ReadTPS, p.WriteTPS), "info")
			}
		}
		variants = append(variants, v)
		return v, true
	}
	for _, ec := range candidates {
		if _, ok := measure(ec); !ok {
			return
		}
	}

	best := pickVariant(variants)
	if best < 0 {
		prog.Error = tr("The model could not be started for the test run. ", "Das Modell ließ sich für den Testlauf nicht starten. ") + variants[0].Error
		a.emitLog(tr("[manager] Test run without a result.", "[manager] Testlauf ohne Ergebnis."), "err")
		finish(prog)
		return
	}
	// One win can be luck: with experts on the SSD the same setting varied by more
	// than a factor of two between runs. The winner has to win again, this time
	// running before the current setting, so a machine that warms up cannot help it.
	if best > 0 && variants[0].Error == "" {
		prog.Variants = len(variants) + 2
		a.emitLog(fmt.Sprintf(tr("[manager] Test run: %s was faster, checking it again.", "[manager] Testlauf: %s war schneller, Gegenprobe läuft."), tuneLabel(variants[best].ExpertCache)), "info")
		again, ok := measure(variants[best].ExpertCache)
		if !ok {
			return
		}
		current, ok := measure(variants[0].ExpertCache)
		if !ok {
			return
		}
		if !confirmsWin(current, again) {
			a.emitLog(tr("[manager] Test run: the advantage was gone in the second check.", "[manager] Testlauf: In der Gegenprobe war der Vorsprung weg."), "info")
			best = 0
		}
	}
	chosen := variants[best]
	ms := Measurement{
		At: time.Now().Format(time.RFC3339), Version: version, Mode: "full",
		MaxContext: form.MaxContext, Slots: form.Slots, Vision: !strings.EqualFold(form.Vision, "off"),
		ExpertCache: chosen.ExpertCache, Points: chosen.Points, Variants: variants,
	}
	a.mu.Lock()
	if a.state.Measurements == nil {
		a.state.Measurements = map[string]Measurement{}
	}
	a.state.Measurements[m.FileName] = ms
	a.mu.Unlock()
	if best > 0 {
		if chosen.ExpertCache > 0 {
			a.storeLearned(m.FileName, "expert-cache", chosen.ExpertCache)
		} else {
			a.forgetLearnedExpertCache(m.FileName)
		}
		prog.Changed = true
	} else {
		a.saveState()
	}
	a.emitLog(fmt.Sprintf(tr("[manager] Test run finished: %s uses %s.", "[manager] Testlauf fertig: für %s gilt %s."), m.Alias, tuneLabel(chosen.ExpertCache)), "ok")
	prog.Done = true
	finish(prog)
}

func tuneLabel(expertCache int) string {
	if expertCache == 0 {
		return tr("the default split", "Standard-Aufteilung")
	}
	return fmt.Sprintf("expert-cache %d", expertCache)
}

// tuneVariant runs one server with the given expert-cache and measures it. The
// first variant settles the prompt sizes; the others read the same ones.
func (a *App) tuneVariant(ctx context.Context, exe string, form ServerConfigForm, m LocalModel, expertCache int, first bool, depths *[]int, texts *[]string, phase func(int)) ([]TunePoint, error) {
	dir, err := os.MkdirTemp("", "basalt-testlauf-")
	if err != nil {
		return nil, err
	}
	defer os.RemoveAll(dir)
	cfgPath := filepath.Join(dir, "test.json")
	cfg, err := a.buildConfigMap(form, cfgPath)
	if err != nil {
		return nil, err
	}
	entry := cfg["models"].([]map[string]interface{})[0]
	if expertCache > 0 {
		entry["expert-cache"] = expertCache
	} else if strings.TrimSpace(form.ExpertCache) == "" {
		delete(entry, "expert-cache") // the stored limit: this variant runs without it
	}
	delete(entry, "idle-unload")
	delete(entry, "expert-profile-save")
	if engine, ok := cfg["engine"].(map[string]interface{}); ok {
		// Test texts must not land in the user's conversation cache on disk.
		delete(engine, "conversation-cache-disk-mib")
		delete(engine, "conversation-cache-dir")
		delete(engine, "expert-profile-save")
	}
	data, err := json.MarshalIndent(cfg, "", "  ")
	if err != nil {
		return nil, err
	}
	if err := os.WriteFile(cfgPath, data, 0600); err != nil {
		return nil, err
	}

	args := append([]string{"serve", "--config", cfgPath}, splitCLIArgs(strings.TrimSpace(form.ExtraFlags))...)
	cmd := exec.Command(exe, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow | createNewProcessGroup}
	out, err := cmd.StdoutPipe()
	if err != nil {
		return nil, err
	}
	cmd.Stderr = cmd.Stdout
	if err := cmd.Start(); err != nil {
		return nil, err
	}

	lines := make(chan string, 4096)
	exited := make(chan struct{})
	go func() {
		defer close(exited)
		sc := bufio.NewScanner(out)
		sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
		for sc.Scan() {
			a.emitLog(sc.Text(), "info")
			select {
			case lines <- sc.Text():
			default:
			}
		}
		_ = cmd.Wait()
	}()
	defer func() {
		sendCtrlBreak(cmd.Process.Pid)
		select {
		case <-exited:
		case <-time.After(5 * time.Second):
			killProcessTree(cmd)
			select {
			case <-exited:
			case <-time.After(5 * time.Second):
			}
		}
		time.Sleep(4 * time.Second) // the engine process needs a moment to hand its memory back
	}()

	var tail []string
	waitFor := func(match func(string) bool, limit time.Duration) error {
		timer := time.NewTimer(limit)
		defer timer.Stop()
		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case l := <-lines:
				tail = append(tail, l)
				if match(l) {
					return nil
				}
			case <-exited:
				for len(lines) > 0 {
					l := <-lines
					tail = append(tail, l)
				}
				f := explainFailure(tail, 1, form.Port)
				return errors.New(f.Title + " " + f.Detail)
			case <-timer.C:
				return errors.New(tr("Timed out waiting for Basalt.", "Zeitüberschreitung beim Warten auf Basalt."))
			}
		}
	}
	if err := waitFor(reWeightsReady.MatchString, tuneStartTimeout); err != nil {
		return nil, err
	}

	alias, _ := entry["alias"].(string)
	url := fmt.Sprintf("http://127.0.0.1:%d/v1/chat/completions", form.Port)
	// Right after loading, file cache and expert cache are cold, the first variant's
	// most of all. One request that is not counted puts every variant on equal terms.
	var pt TunePoint
	isDone := func(l string) bool {
		p, ok := parseDoneLine(l)
		pt = p
		return ok
	}
	if err := tuneAsk(ctx, url, alias, tunePrompt(999, min(tuneWarmupTokens, form.MaxContext/2), 4.5)); err != nil {
		return nil, err
	}
	if err := waitFor(isDone, 30*time.Second); err != nil {
		return nil, err
	}

	var points []TunePoint
	charsPerToken := 4.5
	for i := 0; i < len(*depths); i++ {
		want := (*depths)[i]
		if first && len(points) > 0 {
			prev := points[len(points)-1]
			if limit := int(prev.ReadTPS * tuneReadBudget); want > limit {
				want = limit
			}
			if want < prev.PromptTokens*3/2 { // nothing new to learn from it
				*depths = (*depths)[:i]
				break
			}
			(*depths)[i] = want
		}
		phase(i + 1)
		if first {
			*texts = append(*texts, tunePrompt(int64(1000+i), want, charsPerToken))
		}
		if i >= len(*texts) {
			break
		}
		text := (*texts)[i]
		if err := tuneAsk(ctx, url, alias, text); err != nil {
			return points, err
		}
		if err := waitFor(isDone, 30*time.Second); err != nil {
			return points, err
		}
		if first && i == 0 && pt.PromptTokens > 0 {
			charsPerToken = float64(len(text)) / float64(pt.PromptTokens)
		}
		points = append(points, pt)
	}
	return points, nil
}

func tuneAsk(ctx context.Context, url, alias, text string) error {
	body, _ := json.Marshal(map[string]interface{}{
		"model":      alias,
		"max_tokens": tuneAnswerTokens,
		"messages":   []map[string]string{{"role": "user", "content": text}},
	})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Minute)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	answer, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode != http.StatusOK {
		msg := string(answer)
		if len(msg) > 200 {
			msg = msg[:200]
		}
		return fmt.Errorf(tr("Basalt answered with %d: %s", "Basalt antwortet mit %d: %s"), resp.StatusCode, msg)
	}
	return nil
}
