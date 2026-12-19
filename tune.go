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

// Test run: starts the model a few times on a port of its own,
// reads a short, a long and a very long text with each variant, and keeps the
// fastest one for this model file.
//
// What varies is how many experts the card holds (expert-cache). It is the one
// setting that trades writing speed against room for reading long prompts, and
// it has no value that is right for every card. Speeds come from the engine's
// own "done" line, not from client timing.

const (
	tuneStartTimeout = 15 * time.Minute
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
	Points      []TunePoint `json:"points"`
	Seconds     float64     `json:"seconds"`
	Error       string      `json:"error,omitempty"`
}

// Measurement is the result of a test run, kept per model file.
type Measurement struct {
	At          string        `json:"at"`
	Version     string        `json:"version"`
	MaxContext  int           `json:"maxContext"`
	Slots       int           `json:"slots"`
	Vision      bool          `json:"vision"`
	ExpertCache int           `json:"expertCache"`
	Points      []TunePoint   `json:"points"`
	Variants    []TuneVariant `json:"variants"`
}

// TuneProgress is sent to the interface while a test run is going on.
type TuneProgress struct {
	Active    bool   `json:"active"`
	FileName  string `json:"fileName"`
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

// confirmsWin says whether the challenger was clearly faster in the second round.
func confirmsWin(current, challenger TuneVariant) bool {
	return pickVariant([]TuneVariant{current, challenger}) == 1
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

// StartTune begins a test run for the form's model. Progress comes as "tune:progress".
func (a *App) StartTune(form ServerConfigForm) error {
	form.Preset = autoPreset
	form = a.autoForm(form)
	selected, _ := a.selectedLocalModels(form)
	if len(selected) == 0 {
		return errors.New(tr("Model not found.", "Modell nicht gefunden."))
	}
	if !fileExists(a.basaltExe()) {
		return errors.New(tr("bin\\basalt.exe not found.", "bin\\basalt.exe nicht gefunden."))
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
		a.runTune(ctx, selected[0], form)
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

func (a *App) runTune(ctx context.Context, m LocalModel, form ServerConfigForm) {
	prog := TuneProgress{Active: true, FileName: m.FileName, Variant: 1, Variants: 1}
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
		candidates = tuneCandidates(learned, onCard, total, archExpertLayout[m.Arch].Layers)
	}
	prog.Variants = len(candidates)
	a.emitLog(fmt.Sprintf(tr("[manager] Test run for %s: %d setting(s), context %d.", "[manager] Testlauf für %s: %d Einstellung(en), Kontext %d."), m.Alias, len(candidates), form.MaxContext), "accent")

	var variants []TuneVariant
	depths := []int{4000, min(32000, form.MaxContext*8/10), form.MaxContext * 8 / 10}
	var texts []string // the first variant writes them, the others read the same ones
	// measure runs one setting; false means the user cancelled.
	measure := func(ec int) (TuneVariant, bool) {
		prog.Variant, prog.Phase = len(variants)+1, 0
		a.emitEvent("tune:progress", prog)
		v := TuneVariant{ExpertCache: ec}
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
		At: time.Now().Format(time.RFC3339), Version: version,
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
	if engine, ok := cfg["engine"].(map[string]interface{}); ok {
		// Test texts must not land in the user's conversation cache on disk.
		delete(engine, "conversation-cache-disk-mib")
		delete(engine, "conversation-cache-dir")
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
