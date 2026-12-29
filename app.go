package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	wailsRuntime "github.com/wailsapp/wails/v2/pkg/runtime"
)

var multiPartBasaltRe = regexp.MustCompile(`(?i)^(.+)-(\d{2,})\.basalt$`)

func parseMultiPartBasalt(fileName string) (base string, partNum int, isMulti bool) {
	m := multiPartBasaltRe.FindStringSubmatch(fileName)
	if len(m) != 3 {
		return "", 0, false
	}
	n, err := strconv.Atoi(m[2])
	if err != nil || n <= 0 {
		return "", 0, false
	}
	return strings.ToLower(m[1]), n, true
}

// modelPlan asks the engine for its memory plan of one model on the first card.
func modelPlan(exe, path, reclaimSpec string, extra ...string) map[string]interface{} {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	args := append([]string{"--model", path, "--serve", "--gpu", "0"}, extra...)
	if reclaimSpec != "" {
		args = append(args, "--plan-reclaim-mib", reclaimSpec)
	}
	cmd := exec.CommandContext(ctx, exe, append(args, "--gpu-plan")...)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.Output()
	var plan map[string]interface{}
	if err != nil || json.Unmarshal(out, &plan) != nil {
		return nil
	}
	return plan
}

// drafterMinContext: with less context than this beside the drafter, a dense
// model runs without it, if that at least doubles the context.
const drafterMinContext = 65536

// drafterTooBig compares the engine's plans with and without the drafter.
func drafterTooBig(with, without *ModelPlanSummary, kv string) bool {
	starts := func(p *ModelPlanSummary) int {
		if p == nil {
			return 0
		}
		return p.LargestContext[kv].Starts
	}
	w, wo := starts(with), starts(without)
	return w < drafterMinContext && wo > 0 && wo >= w*2
}

func parsePlanKVAndMemory(plan map[string]interface{}) ([]string, string, *ModelPlanSummary) {
	var supportedKV []string
	var defaultKV string

	if kvObj, ok := plan["kv"].(map[string]interface{}); ok {
		if arr, ok := kvObj["supported"].([]interface{}); ok {
			for _, v := range arr {
				if s, ok := v.(string); ok && s != "" {
					supportedKV = append(supportedKV, s)
				}
			}
		}
		if d, ok := kvObj["default"].(string); ok {
			defaultKV = d
		}
	}

	memObj, ok := plan["memory"].(map[string]interface{})
	if !ok || memObj == nil {
		return supportedKV, defaultKV, nil
	}

	summary := &ModelPlanSummary{
		LargestContext: map[string]ContextLimitInfo{},
	}
	if v, ok := memObj["verdict"].(string); ok {
		summary.Verdict = v
	}
	if v, ok := memObj["why"].(string); ok {
		summary.Why = v
	}
	if expObj, ok := memObj["experts"].(map[string]interface{}); ok {
		if t, ok := expObj["total"].(float64); ok {
			summary.TotalExperts = int(t)
		}
		if b, ok := expObj["bytes"].(float64); ok && b > 0 {
			summary.ExpertTotalBytes = int64(b)
		}
	}
	if cards, ok := memObj["cards"].([]interface{}); ok && len(cards) > 0 {
		var sumExp, sumFull int
		var sumUsed, sumTotal float64
		for _, c := range cards {
			cm, ok := c.(map[string]interface{})
			if !ok {
				continue
			}
			if exp, ok := cm["experts"].(map[string]interface{}); ok {
				if cnt, ok := exp["count"].(float64); ok {
					sumExp += int(cnt)
				}
				if fl, ok := exp["full"].(float64); ok {
					sumFull += int(fl)
				}
				if sh, ok := exp["share"].(float64); ok && summary.VRAMShare == 0 {
					summary.VRAMShare = sh
				}
			}
			if u, ok := cm["used"].(float64); ok {
				sumUsed += u
			}
			if tot, ok := cm["total"].(float64); ok {
				sumTotal += tot
			}
		}
		summary.VRAMExperts = sumExp
		summary.VRAMExpertsFull = sumFull
		if summary.TotalExperts > 0 {
			summary.VRAMShare = math.Round((float64(sumExp)/float64(summary.TotalExperts))*1000) / 1000
		}
		summary.CardUsedMiB = int(math.Round(sumUsed / (1024 * 1024)))
		summary.CardTotalMiB = int(math.Round(sumTotal / (1024 * 1024)))
	}
	if hostObj, ok := memObj["host"].(map[string]interface{}); ok {
		if he, ok := hostObj["experts"].(float64); ok {
			summary.HostExperts = int(he)
		}
		if ht, ok := hostObj["total"].(float64); ok {
			summary.HostTotalGiB = math.Round((ht/(1024*1024*1024))*10) / 10
		}
		if ha, ok := hostObj["available"].(float64); ok {
			summary.HostAvailableGiB = math.Round((ha/(1024*1024*1024))*10) / 10
		}
	}
	if lcObj, ok := memObj["largest_context"].(map[string]interface{}); ok {
		for kvName, raw := range lcObj {
			if m, ok := raw.(map[string]interface{}); ok {
				info := ContextLimitInfo{}
				if s, ok := m["starts"].(float64); ok {
					info.Starts = int(s)
				}
				if f, ok := m["fits"].(float64); ok {
					info.Fits = int(f)
				}
				summary.LargestContext[kvName] = info
			}
		}
	}
	return supportedKV, defaultKV, summary
}

type App struct {
	ctx context.Context

	mu               sync.RWMutex
	exeDir           string
	stateFile        string
	basaltDir        string
	modelsDir        string
	state            AppState
	installedVersion string
	localModels      []LocalModel
	scanMu           sync.Mutex // one scan at a time: the engine's memory plans take graphics memory from each other
	lastScan         string     // what the last scan saw (scanSignature)
	hwInfo               HardwareInfo
	latestRelease        *ReleaseInfo
	latestManagerRelease *ManagerReleaseInfo

	procMu        sync.Mutex
	serverCmd     *exec.Cmd
	serverDone    chan struct{}
	auxCmd        *exec.Cmd
	serverPort    int
	serverWebPort int
	serverAPIKey  string

	dlMu     sync.Mutex
	dlActive bool
	dlCancel context.CancelFunc

	updMu     sync.Mutex
	updActive bool

	mgrUpdMu     sync.Mutex
	mgrUpdActive bool

	proxyMu     sync.Mutex
	proxyPort   int
	proxyServer *http.Server

	stopPoll chan struct{}
	engineUp atomic.Bool // a server answers; see activity.go

	fitMu         sync.Mutex
	activeFit     []activeFitModel
	lastStartForm *ServerConfigForm
	fitRestarts   int
	fitHandled    bool
	narrowWarned  bool // the slow-prompt hint was given for this server process
	otherRAMWarned bool // the other-programs RAM hint was given for this server process
	// a restart with adapted values is on its way: its exit is not a failure
	fitRestartPending bool
	serverTail        []string

	tuneMu     sync.Mutex
	tuneCancel context.CancelFunc
	tuneDone   chan struct{}

	planMu      sync.Mutex
	planCache   map[livePlanKey]livePlanResult
	planPending map[livePlanKey]bool
	slotLimits  map[slotLimitKey]map[string]ContextLimitInfo

	hfMu           sync.RWMutex
	hfFilesCache   map[string]hfFilesCacheEntry
	hfEnrichCancel context.CancelFunc
}

type livePlanKey struct {
	FileName   string
	MaxContext int
	Slots      int
	KV         string
	Vision     bool
	Spec       int
	GPU        string
}

type slotLimitKey struct {
	FileName string
	Slots    int
	Vision   bool
	Spec     int
	GPU      string
}

type livePlanResult struct {
	Summary *ModelPlanSummary
	At      time.Time
}

func (a *App) cachedSlotLimits(fileName string, slots int, vision bool, spec int, gpu string) map[string]ContextLimitInfo {
	if strings.TrimSpace(gpu) == "" {
		gpu = "0"
	}
	sKey := slotLimitKey{FileName: fileName, Slots: slots, Vision: vision, Spec: spec, GPU: gpu}
	a.planMu.Lock()
	defer a.planMu.Unlock()
	if a.slotLimits == nil {
		return nil
	}
	return a.slotLimits[sKey]
}

func (a *App) lookupOrScheduleLivePlan(m LocalModel, maxCtx, slots int, kv string, vision bool, spec int, gpu string) (summary *ModelPlanSummary, limits map[string]ContextLimitInfo, pending bool) {
	if strings.TrimSpace(gpu) == "" {
		gpu = "0"
	}
	if slots < 1 {
		slots = 1
	}
	key := livePlanKey{FileName: m.FileName, MaxContext: maxCtx, Slots: slots, KV: kv, Vision: vision, Spec: spec, GPU: gpu}
	sKey := slotLimitKey{FileName: m.FileName, Slots: slots, Vision: vision, Spec: spec, GPU: gpu}
	exe := a.basaltExe()

	a.planMu.Lock()
	if a.planCache == nil {
		a.planCache = map[livePlanKey]livePlanResult{}
	}
	if a.planPending == nil {
		a.planPending = map[livePlanKey]bool{}
	}
	if a.slotLimits == nil {
		a.slotLimits = map[slotLimitKey]map[string]ContextLimitInfo{}
	}
	sLimits := a.slotLimits[sKey]
	if res, ok := a.planCache[key]; ok && time.Since(res.At) < 3*time.Minute {
		a.planMu.Unlock()
		return res.Summary, sLimits, false
	}
	canRun := a.ctx != nil && !a.tuning() && fileExists(exe) && fileExists(m.Path)
	if !canRun {
		a.planMu.Unlock()
		return nil, sLimits, false
	}
	if a.planPending[key] {
		a.planMu.Unlock()
		return nil, sLimits, true
	}
	a.planPending[key] = true
	a.planMu.Unlock()

	go func() {
		a.scanMu.Lock()
		defer a.scanMu.Unlock()

		args := []string{"--max-context", strconv.Itoa(maxCtx), "--kv", kv}
		if slots > 1 && m.SupportsMultiSlot {
			args = append(args, "--max-running", strconv.Itoa(slots))
		}
		if vision && m.SupportsVision {
			args = append(args, "--vision")
		}
		if spec == 0 {
			args = append(args, "--spec", "0")
		}
		reclaim := queryBasaltReclaimMiB()
		plan := modelPlan(exe, m.Path, reclaim, args...)
		_, _, sum := parsePlanKVAndMemory(plan)

		a.planMu.Lock()
		delete(a.planPending, key)
		if sum != nil {
			a.planCache[key] = livePlanResult{Summary: sum, At: time.Now()}
			if len(sum.LargestContext) > 0 {
				a.slotLimits[sKey] = sum.LargestContext
			}
		}
		a.planMu.Unlock()

		a.emitEvent("auto:plan", m.Path)
	}()

	return nil, sLimits, true
}

func NewApp() *App {
	a := &App{
		serverPort: 8080,
		stopPoll:   make(chan struct{}),
	}
	a.initPaths()
	return a
}

func (a *App) initPaths() {
	exePath, err := os.Executable()
	exeDir := "."
	if err == nil {
		exeDir = filepath.Dir(exePath)
	}
	if wd, err := os.Getwd(); err == nil {
		// If running via wails dev inside manager-app, resolve parent basalt folder if present
		if !fileExists(filepath.Join(exeDir, "bin", "basalt.exe")) {
			if fileExists(filepath.Join(wd, "bin", "basalt.exe")) {
				exeDir = wd
			} else if fileExists(filepath.Join(filepath.Dir(wd), "bin", "basalt.exe")) {
				exeDir = filepath.Dir(wd)
			}
		}
	}

	a.exeDir = exeDir
	a.stateFile = filepath.Join(exeDir, "manager_state.json")
	a.state = a.loadState()
	a.initLanguage()

	a.basaltDir = a.state.BasaltDir
	if a.basaltDir == "" || (!fileExists(filepath.Join(a.basaltDir, "bin", "basalt.exe")) && fileExists(filepath.Join(exeDir, "bin", "basalt.exe"))) {
		a.basaltDir = exeDir
	}

	a.modelsDir = a.state.ModelsDir
	if a.modelsDir == "" || (!dirExists(a.modelsDir) && dirExists(filepath.Join(a.basaltDir, "models"))) {
		a.modelsDir = filepath.Join(a.basaltDir, "models")
	}

	if a.state.ProbeOverrides == nil {
		a.state.ProbeOverrides = map[string]map[string]interface{}{}
	}
}

func (a *App) loadState() AppState {
	var st AppState
	raw, err := os.ReadFile(a.stateFile)
	if err == nil {
		_ = json.Unmarshal(raw, &st)
	}
	if st.ProbeOverrides == nil {
		st.ProbeOverrides = map[string]map[string]interface{}{}
	}
	// Older builds learned vram-reserve-mib for the prompt path; it does not help, drop it
	for k, fo := range st.FitOverrides {
		delete(fo, "vram-reserve-mib")
		if len(fo) == 0 {
			delete(st.FitOverrides, k)
		}
	}
	// Older builds keyed end_apps by exe name instead of full program path; drop those
	for k := range st.EndApps {
		if !strings.ContainsAny(k, `\/`) {
			delete(st.EndApps, k)
		}
	}
	if len(st.EndApps) == 0 {
		st.EndApps = nil
	}
	return st
}

func (a *App) saveState() {
	a.mu.RLock()
	st := AppState{
		BasaltDir:      a.basaltDir,
		ModelsDir:      a.modelsDir,
		ProbeOverrides: a.state.ProbeOverrides,
		FitOverrides:   a.state.FitOverrides,
		SavedForm:      a.state.SavedForm,
		Measurements:   a.state.Measurements,
		Language:       a.state.Language,
		EndApps:        a.state.EndApps,

		ActiveConfigSHA: a.state.ActiveConfigSHA,
	}
	stateFile := a.stateFile
	a.mu.RUnlock()

	if data, err := json.MarshalIndent(st, "", "  "); err == nil {
		_ = os.WriteFile(stateFile, append(data, '\n'), 0644)
	}
}

func (a *App) SaveFormState(form ServerConfigForm) error {
	cp := form
	a.mu.Lock()
	a.state.SavedForm = &cp
	a.mu.Unlock()
	a.saveState()
	return nil
}

func (a *App) hasProbeBinary() bool {
	return fileExists(filepath.Join(a.basaltDir, "bin", "basalt-probe.exe"))
}

func (a *App) hasUVLock() bool {
	return fileExists(filepath.Join(a.basaltDir, "uv.lock"))
}

func (a *App) basaltExe() string {
	a.mu.RLock()
	defer a.mu.RUnlock()
	return filepath.Join(a.basaltDir, "bin", "basalt.exe")
}

func (a *App) emitEvent(name string, data interface{}) {
	if a.ctx != nil {
		wailsRuntime.EventsEmit(a.ctx, name, data)
	}
}

func (a *App) startup(ctx context.Context) {
	a.ctx = ctx
	cleanupPreviousManagerExe()
	a.startWebUIProxy()
	a.hwInfo = collectHardwareInfo()
	a.RefreshVersion()
	a.ScanLocalModels()

	go a.startPollers()
	go a.followActivity()
}

func (a *App) beforeClose(ctx context.Context) bool {
	a.procMu.Lock()
	running := a.serverCmd != nil
	a.procMu.Unlock()

	if a.tuning() {
		a.CancelTune()
	}
	if running {
		res, err := wailsRuntime.MessageDialog(ctx, wailsRuntime.MessageDialogOptions{
			Type:          wailsRuntime.QuestionDialog,
			Title:         AppTitle,
			Message:       tr("The Basalt server is still running.\nStop the server and close the manager?", "Der Basalt-Server läuft noch.\nServer beenden und Manager schließen?"),
			Buttons:       []string{tr("Yes", "Ja"), tr("No", "Nein")},
			DefaultButton: tr("Yes", "Ja"),
			CancelButton:  tr("No", "Nein"),
		})
		if err == nil && (res == "No" || res == "Cancel") {
			return true // prevent close
		}
		_ = a.StopServer()
	}
	return false
}

func (a *App) shutdown(ctx context.Context) {
	select {
	case <-a.stopPoll:
	default:
		close(a.stopPoll)
	}
	a.hfMu.Lock()
	if a.hfEnrichCancel != nil {
		a.hfEnrichCancel()
		a.hfEnrichCancel = nil
	}
	a.hfMu.Unlock()
	a.CancelTune()
	_ = a.StopServer()
	_ = a.StopAuxTool()
	_ = a.CancelDownload()
	a.stopWebUIProxy()
	a.saveState()
}

func (a *App) startPollers() {
	hwTicker := time.NewTicker(2500 * time.Millisecond)
	srvTicker := time.NewTicker(1500 * time.Millisecond)
	defer hwTicker.Stop()
	defer srvTicker.Stop()

	for {
		select {
		case <-a.stopPoll:
			return
		case <-hwTicker.C:
			hw := collectHardwareInfo()
			a.mu.Lock()
			a.hwInfo = hw
			a.mu.Unlock()
			a.emitEvent("hw:update", hw)
		case <-srvTicker.C:
			tel := a.GetServerTelemetry()
			a.engineUp.Store(tel.HealthState == "ready" || tel.HealthState == "busy")
			a.emitEvent("server:telemetry", tel)
		}
	}
}

// ------------------------------------------------------------------ Exposed Wails Methods

func (a *App) GetInitialBundle() InitialBundle {
	hw := collectHardwareInfo()
	a.mu.Lock()
	a.hwInfo = hw
	a.mu.Unlock()

	ver := a.RefreshVersion()
	models := a.ScanLocalModels()
	catalog := a.LoadCatalog()

	a.mu.RLock()
	defer a.mu.RUnlock()

	return InitialBundle{
		AppVersion:       AppVersion,
		BasaltDir:        a.basaltDir,
		ModelsDir:        a.modelsDir,
		InstalledVersion: ver,
		HasBasalt:        fileExists(a.basaltExe()),
		HasProbe:         a.hasProbeBinary(),
		HasUVLock:        a.hasUVLock(),
		WebUIProxyPort:   a.GetWebUIProxyPort(),
		SavedForm:        a.state.SavedForm,
		Profiles:         a.ListConfigProfiles(),
		ProbeOverrides:   a.state.ProbeOverrides,
		Hardware:         hw,
		Server:           a.GetServerTelemetry(),
		LocalModels:      models,
		Catalog:          catalog,
	}
}

func (a *App) GetServerTelemetry() ServerTelemetry {
	a.procMu.Lock()
	procRunning := a.serverCmd != nil
	port := a.serverPort
	webPort := a.serverWebPort
	apiKey := a.serverAPIKey
	a.procMu.Unlock()
	if apiKey == "" || webPort == 0 {
		a.mu.RLock()
		if a.state.SavedForm != nil {
			if apiKey == "" {
				apiKey = strings.TrimSpace(a.state.SavedForm.APIKey)
			}
			if !procRunning && webPort == 0 {
				if wp, ok := parseOptInt(a.state.SavedForm.WebPort); ok && wp > 0 && wp <= 65535 && wp != port {
					webPort = wp
				}
			}
		}
		a.mu.RUnlock()
	}
	return pollBasaltServerTelemetry(port, webPort, apiKey, procRunning)
}

func (a *App) SetMonitorPort(port int) {
	if port > 0 && port <= 65535 {
		a.procMu.Lock()
		if a.serverCmd == nil {
			a.serverPort = port
		}
		a.procMu.Unlock()
	}
}

func (a *App) RefreshVersion() string {
	ver := tr("not found", "nicht gefunden")
	exe := a.basaltExe()
	if fileExists(exe) {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		cmd := exec.CommandContext(ctx, exe, "--version")
		cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
		out, err := cmd.Output()
		if err == nil {
			lines := strings.Split(strings.TrimSpace(string(out)), "\n")
			if len(lines) > 0 && strings.TrimSpace(lines[0]) != "" {
				ver = strings.TrimSpace(lines[0])
			}
		} else {
			ver = fmt.Sprintf(tr("Error (%v)", "Fehler (%v)"), err)
		}
	}
	a.mu.Lock()
	a.installedVersion = ver
	a.mu.Unlock()
	return ver
}

// scanSignature names everything a scan depends on except free memory.
func scanSignature(exe, modelsDir string) string {
	var b strings.Builder
	b.WriteString(exe + "|" + modelsDir)
	if st, err := os.Stat(exe); err == nil {
		fmt.Fprintf(&b, "|%d %d", st.Size(), st.ModTime().UnixNano())
	}
	entries, _ := os.ReadDir(modelsDir)
	for _, e := range entries {
		if st, err := e.Info(); err == nil {
			fmt.Fprintf(&b, "|%s %d %d", e.Name(), st.Size(), st.ModTime().UnixNano())
		}
	}
	return b.String()
}

// ScanLocalModels reads the models folder and asks the engine for each model's
// plan. A caller that had to wait for a running scan takes over its result when
// nothing changed; the manager asks several times while it opens.
func (a *App) ScanLocalModels() []LocalModel {
	waited := !a.scanMu.TryLock()
	if waited {
		a.scanMu.Lock()
	}
	defer a.scanMu.Unlock()
	a.mu.RLock()
	sig := scanSignature(filepath.Join(a.basaltDir, "bin", "basalt.exe"), a.modelsDir)
	last := a.localModels
	a.mu.RUnlock()
	if waited && last != nil && sig == a.lastScan {
		return append([]LocalModel{}, last...)
	}
	a.lastScan = sig
	return a.scanLocalModels()
}

func (a *App) scanLocalModels() []LocalModel {
	a.mu.RLock()
	modelsDir := a.modelsDir
	exe := filepath.Join(a.basaltDir, "bin", "basalt.exe")
	a.mu.RUnlock()

	var found []LocalModel
	reclaimSpec := ""
	if fileExists(exe) {
		reclaimSpec = queryBasaltReclaimMiB()
	}
	entries, err := os.ReadDir(modelsDir)
	if err == nil {
		sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
		// Pre-aggregate v0.8.0 multi-part packs (NAME-01.basalt, NAME-02.basalt, ...):
		// Basalt requires passing part 1 only and refuses any part > 1 with "not part 1".
		partTotalBytes := map[string]int64{}
		partCounts := map[string]int{}
		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".basalt") {
				continue
			}
			if base, pNum, ok := parseMultiPartBasalt(e.Name()); ok && pNum >= 1 {
				if info, iErr := e.Info(); iErr == nil {
					partTotalBytes[base] += info.Size()
					partCounts[base]++
				}
			}
		}

		for _, e := range entries {
			if e.IsDir() || !strings.HasSuffix(strings.ToLower(e.Name()), ".basalt") {
				continue
			}
			base, pNum, isMulti := parseMultiPartBasalt(e.Name())
			if isMulti && pNum > 1 {
				// Non-first shard of a multi-part pack; belongs to *-01.basalt
				continue
			}
			fullPath := filepath.Join(modelsDir, e.Name())
			info, err := e.Info()
			if err != nil {
				continue
			}
			sizeBytes := info.Size()
			partsCount := 1
			if isMulti && pNum == 1 && partCounts[base] > 1 {
				sizeBytes = partTotalBytes[base]
				partsCount = partCounts[base]
			}
			lm := LocalModel{
				Path:       fullPath,
				FileName:   e.Name(),
				SizeGB:     float64(sizeBytes) / 1e9,
				PartsCount: partsCount,
				Arch:       "unknown",
			}

			if fileExists(exe) {
				if plan := modelPlan(exe, fullPath, reclaimSpec); plan != nil {
					if arch, ok := plan["arch"].(string); ok && arch != "" {
						lm.Arch = arch
					}
					if name, ok := plan["model"].(string); ok && name != "" {
						lm.ModelName = name
					}
					if sp, ok := plan["spec"].(float64); ok {
						lm.SpecDefault = int(sp)
					}
					supportedKV, defaultKV, summary := parsePlanKVAndMemory(plan)
					lm.SupportedKV = supportedKV
					lm.DefaultKV = defaultKV
					lm.PlanSummary = summary
					lm.PlanRaw = plan
					if lm.Arch == "museglimmer" && lm.SpecDefault > 0 {
						// A dense model has nothing to move to RAM: the drafter competes
						// with the context for the card. Plan both ways, with pictures.
						_, _, with := parsePlanKVAndMemory(modelPlan(exe, fullPath, reclaimSpec, "--vision"))
						_, _, without := parsePlanKVAndMemory(modelPlan(exe, fullPath, reclaimSpec, "--vision", "--spec", "0"))
						kv := lm.BestKV("auto", false)
						if with != nil {
							lm.PlanSummary = with
						}
						if drafterTooBig(with, without, kv) {
							lm.DrafterTooBig, lm.PlanSummary = true, without
						}
					}
				}
			}

			lm.ComputeCapabilities()
			found = append(found, lm)
		}
	}

	if found == nil {
		found = []LocalModel{}
	}

	a.mu.Lock()
	a.localModels = found
	a.mu.Unlock()

	a.planMu.Lock()
	a.planCache = map[livePlanKey]livePlanResult{}
	a.planPending = map[livePlanKey]bool{}
	a.slotLimits = map[slotLimitKey]map[string]ContextLimitInfo{}
	a.planMu.Unlock()

	return found
}

func (a *App) SaveProbeOverrides(modelFile string, values map[string]interface{}) map[string]map[string]interface{} {
	a.mu.Lock()
	if a.state.ProbeOverrides == nil {
		a.state.ProbeOverrides = map[string]map[string]interface{}{}
	}
	a.state.ProbeOverrides[modelFile] = values
	a.mu.Unlock()
	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[probe] Values for %s applied and saved.", "[probe] Werte für %s übernommen & gespeichert!"), modelFile), "ok")
	return a.state.ProbeOverrides
}

func (a *App) ClearProbeOverrides(modelFiles []string) map[string]map[string]interface{} {
	a.mu.Lock()
	removed := false
	for _, key := range modelFiles {
		if _, ok := a.state.ProbeOverrides[key]; ok {
			delete(a.state.ProbeOverrides, key)
			removed = true
		}
		base := filepath.Base(key)
		if _, ok := a.state.ProbeOverrides[base]; ok {
			delete(a.state.ProbeOverrides, base)
			removed = true
		}
	}
	for _, key := range modelFiles {
		for _, k := range []string{key, filepath.Base(key)} {
			if _, ok := a.state.FitOverrides[k]; ok {
				delete(a.state.FitOverrides, k)
				removed = true
			}
		}
	}
	res := a.state.ProbeOverrides
	a.mu.Unlock()

	if removed {
		a.saveState()
		a.emitLog(tr("[probe] Saved probe values for the selected models deleted.", "[probe] Gespeicherte Probe-Werte für ausgewählte Modelle gelöscht."), "warn")
	}
	return res
}

// ResetModelTuning removes all learned fit overrides, legacy probe overrides
// and stored test run measurements for one model file.
func (a *App) ResetModelTuning(fileName string) error {
	keys := []string{fileName, filepath.Base(fileName)}
	a.mu.Lock()
	for _, k := range keys {
		delete(a.state.FitOverrides, k)
		delete(a.state.ProbeOverrides, k)
		delete(a.state.Measurements, k)
	}
	a.mu.Unlock()
	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[manager] Reset learned tuning values for %s.", "[manager] Gelernte Optimierungswerte für %s zurückgesetzt."), filepath.Base(fileName)), "info")
	return nil
}

// useBasaltDir switches to another Basalt install. The models folder moves along
// unless the old one holds models.
func (a *App) useBasaltDir(dir string) error {
	if !fileExists(filepath.Join(dir, "bin", "basalt.exe")) {
		return fmt.Errorf(tr("There is no bin\\basalt.exe in %s. Please choose the folder you unpacked Basalt into.", "In %s liegt keine bin\\basalt.exe. Bitte den Ordner wählen, in den du Basalt entpackt hast."), dir)
	}
	a.mu.Lock()
	a.basaltDir = dir
	if packs, _ := filepath.Glob(filepath.Join(a.modelsDir, "*.basalt")); len(packs) == 0 {
		a.modelsDir = filepath.Join(dir, "models")
	}
	a.mu.Unlock()
	a.saveState()
	return nil
}

func (a *App) ChooseBasaltDir() (string, error) {
	chosen, err := wailsRuntime.OpenDirectoryDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title:            tr("Choose the Basalt folder (the one with bin\\basalt.exe)", "Basalt-Ordner wählen (mit bin\\basalt.exe)"),
		DefaultDirectory: a.basaltDir,
	})
	if err != nil || chosen == "" {
		return "", err
	}
	if err := a.useBasaltDir(chosen); err != nil {
		return "", err
	}
	ver := a.RefreshVersion()
	a.emitEvent("probe:available", a.hasProbeBinary())
	a.emitLog(fmt.Sprintf(tr("[manager] Basalt folder changed: %s (%s)", "[manager] Basalt-Ordner geändert: %s (%s)"), chosen, ver), "accent")
	return chosen, nil
}

func (a *App) ChooseModelsDir() (string, error) {
	chosen, err := wailsRuntime.OpenDirectoryDialog(a.ctx, wailsRuntime.OpenDialogOptions{
		Title:            tr("Choose the folder for .basalt models", "Ordner für .basalt Modelle wählen"),
		DefaultDirectory: a.modelsDir,
	})
	if err != nil || chosen == "" {
		return a.modelsDir, err
	}
	a.mu.Lock()
	a.modelsDir = chosen
	a.mu.Unlock()
	a.saveState()
	a.emitLog(fmt.Sprintf(tr("[manager] Models folder changed: %s", "[manager] Models-Ordner geändert: %s"), chosen), "accent")
	return chosen, nil
}

func (a *App) SetPaths(basaltDir, modelsDir string) error {
	a.mu.Lock()
	if strings.TrimSpace(basaltDir) != "" {
		a.basaltDir = strings.TrimSpace(basaltDir)
	}
	if strings.TrimSpace(modelsDir) != "" {
		a.modelsDir = strings.TrimSpace(modelsDir)
	}
	a.mu.Unlock()
	a.saveState()
	a.RefreshVersion()
	a.emitEvent("probe:available", a.hasProbeBinary())
	return nil
}

func (a *App) OpenExternalURL(targetURL string) {
	if a.ctx != nil && targetURL != "" {
		wailsRuntime.BrowserOpenURL(a.ctx, targetURL)
	}
}

func (a *App) OpenModelsDir() {
	a.mu.RLock()
	dir := a.modelsDir
	a.mu.RUnlock()
	_ = os.MkdirAll(dir, 0755)
	cmd := exec.Command("explorer.exe", dir)
	_ = cmd.Start()
}

func (a *App) OpenBasaltBinDir() {
	a.mu.RLock()
	dir := filepath.Join(a.basaltDir, "bin")
	a.mu.RUnlock()
	_ = os.MkdirAll(dir, 0755)
	cmd := exec.Command("explorer.exe", dir)
	_ = cmd.Start()
}

func (a *App) OpenModelDoc(guide string) error {
	if guide == "" {
		return nil
	}
	a.mu.RLock()
	docPath := filepath.Join(a.basaltDir, "docs", "models", guide)
	a.mu.RUnlock()
	if !fileExists(docPath) {
		return fmt.Errorf(tr("Documentation not found: %s", "Dokumentation nicht gefunden: %s"), docPath)
	}
	cmd := exec.Command("cmd", "/C", "start", "", docPath)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	return cmd.Start()
}
