package main

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/sys/windows/registry"
)

// Background apps: programs beside the clock and others that hold graphics
// memory. The user picks which of them end, to make room for a model. Windows,
// drivers, security software, Basalt and the manager are never offered.

const (
	gpuAppMinMiB   = 20 // programs without a tray icon are listed from this much graphics memory
	endAppWait     = 3 * time.Second
	endAppSettle   = 1500 * time.Millisecond
	webviewProcess = "msedgewebview2.exe"
)

// BackgroundApp is one program with all its processes.
type BackgroundApp struct {
	ID        string `json:"id"` // path of the main program, lower case
	Name      string `json:"name"`
	GPUMiB    int    `json:"gpuMib"`
	RAMMiB    int    `json:"ramMib"`
	Processes int    `json:"processes"`
	End       bool   `json:"end"`            // chosen in advance
	Note      string `json:"note,omitempty"` // why it is not chosen in advance

	pids []uint32 // the main process first
}

// EndAppsResult is what the interface tells the user afterwards.
type EndAppsResult struct {
	Ended       []string `json:"ended"`
	Failed      []string `json:"failed"` // "name: reason"
	GPUFreedMiB int      `json:"gpuFreedMib"`
	RAMFreedGB  float64  `json:"ramFreedGb"`
}

type appProc struct {
	pid, ppid uint32
	created   int64
	path      string // lower case
	gpuMiB    int
	ramMiB    int
	window    bool
}

// keepAppReason names programs that are only ended when the user picks them.
func keepAppReason(exeName string) string {
	switch exeName {
	case "msiafterburner.exe", "fancontrol.exe":
		return tr("Controls fans or clock speeds", "Steuert Lüfter oder Takt")
	case "claude.exe", "docker desktop.exe":
		return tr("May be working on something", "Arbeitet vielleicht gerade an etwas")
	}
	return ""
}

func insideDir(path, dir string) bool {
	return dir != "" && (path == dir || strings.HasPrefix(path, strings.TrimSuffix(dir, `\`)+`\`))
}

// sharedDirs hold many unrelated programs, so a common one proves nothing.
func sharedDirs() map[string]bool {
	out := map[string]bool{}
	for _, env := range []string{"ProgramFiles", "ProgramFiles(x86)", "ProgramW6432", "ProgramData", "LOCALAPPDATA", "APPDATA", "USERPROFILE", "PUBLIC"} {
		if d := strings.ToLower(os.Getenv(env)); d != "" {
			out[filepath.Clean(d)] = true
		}
	}
	if d := strings.ToLower(os.Getenv("LOCALAPPDATA")); d != "" {
		out[filepath.Join(d, "programs")] = true
	}
	if d := strings.ToLower(os.Getenv("USERPROFILE")); d != "" {
		out[filepath.Join(d, "downloads")] = true
		out[filepath.Join(d, "desktop")] = true
	}
	return out
}

// sameApp reports whether two programs lie in the same install folder. Games
// below a launcher's folder are programs of their own.
func sameApp(a, b string, shared map[string]bool) bool {
	if a == b {
		return true
	}
	outer, inner := filepath.Dir(a), filepath.Dir(b)
	if len(outer) > len(inner) {
		outer, inner = inner, outer
	}
	if shared[outer] || len(outer) <= 3 || !insideDir(inner, outer) {
		return false
	}
	rest := strings.TrimPrefix(inner, outer) + `\`
	return !strings.Contains(rest, `\steamapps\`) && !strings.Contains(rest, `\games\`)
}

// protectedApp lists what must keep running, whatever the user picks.
func protectedApp(path, windowsDir, basaltDir string) bool {
	if path == "" || insideDir(path, windowsDir) || insideDir(path, basaltDir) {
		return true
	}
	if n := filepath.Base(path); strings.HasPrefix(n, "basalt") || n == "explorer.exe" {
		return true
	}
	for _, part := range []string{`\nvidia corporation\`, `\riot vanguard\`, `\windows defender`, `\microsoft security client\`} {
		if strings.Contains(path, part) {
			return true
		}
	}
	return false
}

// groupApps turns the process list into programs. tray holds the paths Windows
// keeps for icons beside the clock; self is the manager's own process.
func groupApps(procs []appProc, tray map[string]bool, self uint32, windowsDir, basaltDir string, shared map[string]bool) []BackgroundApp {
	byPID := make(map[uint32]*appProc, len(procs))
	for i := range procs {
		byPID[procs[i].pid] = &procs[i]
	}
	// Windows reuses process numbers: a real parent is older than its child.
	parent := func(p *appProc) *appProc {
		q := byPID[p.ppid]
		if q == nil || q == p || q.created > p.created {
			return nil
		}
		return q
	}
	mine := map[uint32]bool{}
	for p := byPID[self]; p != nil && !mine[p.pid]; p = parent(p) {
		mine[p.pid] = true
	}
	blocked := func(p *appProc) bool { return mine[p.pid] || protectedApp(p.path, windowsDir, basaltDir) }

	children := map[uint32][]*appProc{}
	for i := range procs {
		if q := parent(&procs[i]); q != nil {
			children[q.pid] = append(children[q.pid], &procs[i])
		}
	}
	isWebview := func(p *appProc) bool { return filepath.Base(p.path) == webviewProcess }

	roots := map[string]bool{}
	for i := range procs {
		p := &procs[i]
		if !tray[p.path] && p.gpuMiB < gpuAppMinMiB {
			continue
		}
		for q := parent(p); q != nil && (isWebview(p) || (!blocked(q) && sameApp(p.path, q.path, shared))); q = parent(p) {
			p = q
		}
		if !blocked(p) && !isWebview(p) {
			roots[p.path] = true
		}
	}
	// A main program may be the only one of its processes that was launched by the shell.
	for path := range roots {
		for i := range procs {
			if procs[i].path == path && mine[procs[i].pid] {
				delete(roots, path)
			}
		}
	}

	var out []BackgroundApp
	taken := map[uint32]bool{}
	paths := make([]string, 0, len(roots))
	for path := range roots {
		paths = append(paths, path)
	}
	sort.Strings(paths)
	for _, path := range paths {
		app := BackgroundApp{ID: path}
		window, startedOther := false, false
		var add func(p *appProc)
		add = func(p *appProc) {
			if taken[p.pid] {
				return
			}
			taken[p.pid] = true
			app.pids = append(app.pids, p.pid)
			app.GPUMiB += p.gpuMiB
			app.RAMMiB += p.ramMiB
			window = window || p.window
			for _, c := range children[p.pid] {
				if !blocked(c) && (isWebview(c) || sameApp(path, c.path, shared)) {
					add(c)
				} else if c.window {
					startedOther = true
				}
			}
		}
		var same []*appProc
		for i := range procs {
			if procs[i].path == path {
				same = append(same, &procs[i])
			}
		}
		sort.Slice(same, func(i, j int) bool { return same[i].created < same[j].created })
		for _, p := range same {
			add(p)
		}
		if len(app.pids) == 0 {
			continue
		}
		app.Processes = len(app.pids)
		app.Note = keepAppReason(filepath.Base(path))
		if startedOther {
			app.Note = tr("Another open program was started from it", "Ein anderes offenes Programm wurde daraus gestartet")
		}
		if window {
			app.Note = tr("A window is open", "Ein Fenster ist offen")
		}
		app.End = app.Note == ""
		out = append(out, app)
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].GPUMiB != out[j].GPUMiB {
			return out[i].GPUMiB > out[j].GPUMiB
		}
		return out[i].RAMMiB > out[j].RAMMiB
	})
	return out
}

// ---------------------------------------------------------------- Windows

var (
	user32                      = syscall.NewLazyDLL("user32.dll")
	procSendMessageTimeout      = user32.NewProc("SendMessageTimeoutW")
	procGetWindowTextLength     = user32.NewProc("GetWindowTextLengthW")
	procGetWindowLong           = user32.NewProc("GetWindowLongW")
	procGetProcessMemoryInfo    = kernel32.NewProc("K32GetProcessMemoryInfo")
	pdh                         = syscall.NewLazyDLL("pdh.dll")
	pdhOpenQuery                = pdh.NewProc("PdhOpenQueryW")
	pdhAddEnglishCounter        = pdh.NewProc("PdhAddEnglishCounterW")
	pdhCollectQueryData         = pdh.NewProc("PdhCollectQueryData")
	pdhGetFormattedCounterArray = pdh.NewProc("PdhGetFormattedCounterArrayW")
	pdhCloseQuery               = pdh.NewProc("PdhCloseQuery")

	enumMu    sync.Mutex
	enumFound []windows.HWND
	enumCB    = syscall.NewCallback(func(h windows.HWND, _ uintptr) uintptr {
		enumFound = append(enumFound, h)
		return 1
	})
)

func topWindows() []windows.HWND {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumFound = nil
	_ = windows.EnumWindows(enumCB, nil)
	return enumFound
}

// openWindow reports a window the user can see or bring back from the taskbar.
func openWindow(h windows.HWND) bool {
	if !windows.IsWindowVisible(h) {
		return false
	}
	if n, _, _ := procGetWindowTextLength.Call(uintptr(h)); n == 0 {
		return false
	}
	const gwlExStyle, wsExToolWindow, wsExNoActivate = ^uintptr(19), 0x80, 0x08000000
	if ex, _, _ := procGetWindowLong.Call(uintptr(h), gwlExStyle); ex&(wsExToolWindow|wsExNoActivate) != 0 {
		return false
	}
	var cloaked uint32
	if windows.DwmGetWindowAttribute(h, windows.DWMWA_CLOAKED, unsafe.Pointer(&cloaked), 4) == nil && cloaked != 0 {
		return false
	}
	return true
}

// gpuMemoryByPID reads Windows' own counters: nvidia-smi names no amount per
// program on Windows.
func gpuMemoryByPID() map[uint32]int {
	out := map[uint32]int{}
	var query, counter uintptr
	if r, _, _ := pdhOpenQuery.Call(0, 0, uintptr(unsafe.Pointer(&query))); r != 0 {
		return out
	}
	defer pdhCloseQuery.Call(query)
	name, _ := windows.UTF16PtrFromString(`\GPU Process Memory(*)\Dedicated Usage`)
	if r, _, _ := pdhAddEnglishCounter.Call(query, uintptr(unsafe.Pointer(name)), 0, uintptr(unsafe.Pointer(&counter))); r != 0 {
		return out
	}
	if r, _, _ := pdhCollectQueryData.Call(query); r != 0 {
		return out
	}
	type item struct {
		name   *uint16
		status uint32
		value  int64
	}
	const fmtLarge = 0x400
	var size, count uint32
	pdhGetFormattedCounterArray.Call(counter, fmtLarge, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), 0)
	if size == 0 || size > 1<<24 {
		return out
	}
	buf := make([]item, size/uint32(unsafe.Sizeof(item{}))+1) // the names stand behind the items
	if r, _, _ := pdhGetFormattedCounterArray.Call(counter, fmtLarge, uintptr(unsafe.Pointer(&size)), uintptr(unsafe.Pointer(&count)), uintptr(unsafe.Pointer(&buf[0]))); r != 0 {
		return out
	}
	bytes := map[uint32]int64{}
	for _, it := range buf[:min(int(count), len(buf))] {
		var pid uint32
		if it.status > 1 || it.name == nil {
			continue
		}
		if _, err := fmt.Sscanf(windows.UTF16PtrToString(it.name), "pid_%d_", &pid); err == nil {
			bytes[pid] += it.value
		}
	}
	for pid, b := range bytes {
		out[pid] = int(b >> 20)
	}
	return out
}

// trayPaths reads the programs Windows 11 keeps for "Other system tray icons".
func trayPaths() map[string]bool {
	out := map[string]bool{}
	const base = `Control Panel\NotifyIconSettings`
	k, err := registry.OpenKey(registry.CURRENT_USER, base, registry.ENUMERATE_SUB_KEYS)
	if err != nil {
		return out
	}
	defer k.Close()
	names, _ := k.ReadSubKeyNames(-1)
	for _, n := range names {
		sub, err := registry.OpenKey(registry.CURRENT_USER, base+`\`+n, registry.QUERY_VALUE)
		if err != nil {
			continue
		}
		p, _, err := sub.GetStringValue("ExecutablePath")
		sub.Close()
		if err != nil || p == "" {
			continue
		}
		if strings.HasPrefix(p, "{") { // a known folder stands as its id
			end := strings.Index(p, "}")
			id, err := windows.GUIDFromString(p[:end+1])
			if err != nil {
				continue
			}
			dir, err := windows.KnownFolderPath((*windows.KNOWNFOLDERID)(&id), 0)
			if err != nil {
				continue
			}
			p = dir + p[end+1:]
		}
		out[strings.ToLower(filepath.Clean(p))] = true
	}
	return out
}

func listProcs() []appProc {
	var session uint32
	if windows.ProcessIdToSessionId(uint32(os.Getpid()), &session) != nil {
		return nil
	}
	snap, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snap)
	gpu := gpuMemoryByPID()
	open := map[uint32]bool{}
	for _, h := range topWindows() {
		if openWindow(h) {
			var pid uint32
			_, _ = windows.GetWindowThreadProcessId(h, &pid)
			open[pid] = true
		}
	}
	var procs []appProc
	e := windows.ProcessEntry32{Size: uint32(unsafe.Sizeof(windows.ProcessEntry32{}))}
	for err = windows.Process32First(snap, &e); err == nil; err = windows.Process32Next(snap, &e) {
		var s uint32
		if windows.ProcessIdToSessionId(e.ProcessID, &s) != nil || s != session {
			continue
		}
		p := appProc{pid: e.ProcessID, ppid: e.ParentProcessID, gpuMiB: gpu[e.ProcessID], window: open[e.ProcessID]}
		if h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, p.pid); err == nil {
			p.path, p.created = procIdentity(h)
			// PROCESS_MEMORY_COUNTERS: size, page faults, peak and current working set, …
			mem := struct {
				cb, faults uint32
				sizes      [8]uintptr
			}{}
			mem.cb = uint32(unsafe.Sizeof(mem))
			if r, _, _ := procGetProcessMemoryInfo.Call(uintptr(h), uintptr(unsafe.Pointer(&mem)), uintptr(mem.cb)); r != 0 {
				p.ramMiB = int(mem.sizes[1] >> 20)
			}
			windows.CloseHandle(h)
		}
		procs = append(procs, p)
	}
	return procs
}

func procIdentity(h windows.Handle) (path string, created int64) {
	buf := make([]uint16, 1024)
	n := uint32(len(buf))
	if windows.QueryFullProcessImageName(h, 0, &buf[0], &n) == nil {
		path = strings.ToLower(windows.UTF16ToString(buf[:n]))
	}
	var c, x, k, u windows.Filetime
	if windows.GetProcessTimes(h, &c, &x, &k, &u) == nil {
		created = c.Nanoseconds()
	}
	return path, created
}

// programName is the description in the exe, or its file name.
func programName(path string) string {
	fallback := strings.TrimSuffix(filepath.Base(path), filepath.Ext(path))
	size, err := windows.GetFileVersionInfoSize(path, nil)
	if err != nil || size == 0 {
		return fallback
	}
	buf := make([]byte, size)
	if windows.GetFileVersionInfo(path, 0, size, unsafe.Pointer(&buf[0])) != nil {
		return fallback
	}
	var langs *[2]uint16
	var n uint32
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), `\VarFileInfo\Translation`, unsafe.Pointer(&langs), &n) != nil || n < 4 {
		return fallback
	}
	var text *uint16
	key := fmt.Sprintf(`\StringFileInfo\%04x%04x\FileDescription`, langs[0], langs[1])
	if windows.VerQueryValue(unsafe.Pointer(&buf[0]), key, unsafe.Pointer(&text), &n) != nil || n == 0 {
		return fallback
	}
	if s := strings.TrimSpace(windows.UTF16PtrToString(text)); s != "" {
		return s
	}
	return fallback
}

func (a *App) scanBackgroundApps() []BackgroundApp {
	a.mu.RLock()
	basaltDir := strings.ToLower(filepath.Clean(a.basaltDir))
	a.mu.RUnlock()
	windowsDir := strings.ToLower(filepath.Clean(os.Getenv("SystemRoot")))
	apps := groupApps(listProcs(), trayPaths(), uint32(os.Getpid()), windowsDir, basaltDir, sharedDirs())
	for i := range apps {
		apps[i].Name = programName(apps[i].ID)
	}
	return apps
}

// GetBackgroundApps lists what could be ended, most graphics memory first. The
// user's last choice is kept per program, but an open window always asks anew.
func (a *App) GetBackgroundApps() []BackgroundApp {
	apps := a.scanBackgroundApps()
	a.mu.RLock()
	defer a.mu.RUnlock()
	applyEndChoices(apps, a.state.EndApps)
	if apps == nil {
		apps = []BackgroundApp{}
	}
	return apps
}

func applyEndChoices(apps []BackgroundApp, choices map[string]bool) {
	for i := range apps {
		if v, ok := choices[apps[i].ID]; ok && (apps[i].End || apps[i].Note == keepAppReason(filepath.Base(apps[i].ID))) {
			apps[i].End = v
		}
	}
}

func recordEndChoices(prev map[string]bool, end, keep []string) map[string]bool {
	choices := make(map[string]bool, len(prev)+len(end)+len(keep))
	for k, v := range prev {
		choices[k] = v
	}
	for _, id := range keep {
		if id != "" {
			choices[id] = false
		}
	}
	for _, id := range end {
		if id != "" {
			choices[id] = true
		}
	}
	return choices
}

// EndBackgroundApps ends the chosen programs and remembers the choice. Each is
// asked to close as at a Windows shutdown, and stopped if it is still there
// after a few seconds. One that reports unsaved work is left alone.
func (a *App) EndBackgroundApps(end, keep []string) (EndAppsResult, error) {
	res := EndAppsResult{Ended: []string{}, Failed: []string{}}
	if a.tuning() {
		return res, errors.New(tr("A test run is in progress. Cancel it first.", "Es läuft gerade ein Testlauf. Brich ihn zuerst ab."))
	}
	want := make(map[string]bool, len(end))
	for _, id := range end {
		want[id] = true
	}
	a.mu.Lock()
	a.state.EndApps = recordEndChoices(a.state.EndApps, end, keep) // saveState may read the old map
	a.mu.Unlock()
	a.saveState()

	var apps []BackgroundApp
	for _, app := range a.scanBackgroundApps() { // fresh: process numbers may have changed since the dialog opened
		if want[app.ID] {
			apps = append(apps, app)
		}
	}
	if len(apps) == 0 {
		return res, nil
	}
	gpuBefore := usedGPUMiB()
	ramBefore, _ := getSystemRAMGB()

	reasons := make([]string, len(apps))
	var wg sync.WaitGroup
	for i := range apps {
		wg.Add(1)
		go func() {
			defer wg.Done()
			reasons[i] = endApp(apps[i])
		}()
	}
	wg.Wait()
	time.Sleep(endAppSettle)

	back := map[string]bool{}
	for _, p := range listProcs() {
		back[p.path] = true
	}
	for i, app := range apps {
		if reasons[i] == "" && back[app.ID] {
			reasons[i] = tr("starts itself again", "startet sich selbst neu")
		}
		if reasons[i] == "" {
			res.Ended = append(res.Ended, app.Name)
		} else {
			res.Failed = append(res.Failed, app.Name+": "+reasons[i])
		}
	}
	ramAfter, _ := getSystemRAMGB()
	res.GPUFreedMiB = max(0, gpuBefore-usedGPUMiB())
	res.RAMFreedGB = max(0, round1(ramAfter-ramBefore))
	if len(res.Ended) > 0 {
		a.emitLog(fmt.Sprintf(tr("[manager] Ended: %s (%d MiB of graphics memory freed).", "[manager] Beendet: %s (%d MiB Grafikspeicher frei geworden)."), strings.Join(res.Ended, ", "), res.GPUFreedMiB), "ok")
	}
	for _, f := range res.Failed {
		a.emitLog(tr("[manager] Not ended: ", "[manager] Nicht beendet: ")+f, "warn")
	}
	return res, nil
}

func usedGPUMiB() int {
	sum := 0
	for _, g := range queryAllGPUs() {
		sum += g.UsedMiB
	}
	return sum
}

// endApp returns "" when every process is gone, otherwise the reason.
func endApp(app BackgroundApp) string {
	type running struct {
		h       windows.Handle
		canKill bool
	}
	var procs []running
	member := map[uint32]bool{}
	for _, pid := range app.pids {
		h, err := windows.OpenProcess(windows.PROCESS_TERMINATE|windows.SYNCHRONIZE, false, pid)
		canKill := err == nil
		if err != nil {
			if h, err = windows.OpenProcess(windows.SYNCHRONIZE, false, pid); err != nil {
				if errors.Is(err, windows.ERROR_ACCESS_DENIED) {
					return tr("runs with administrator rights", "läuft mit Administratorrechten")
				}
				continue // already gone
			}
		}
		defer windows.CloseHandle(h)
		procs = append(procs, running{h, canKill})
		member[pid] = true
	}
	for _, p := range procs {
		if !p.canKill {
			return tr("runs with administrator rights", "läuft mit Administratorrechten")
		}
	}

	const wmQueryEndSession, wmEndSession, endSessionCloseApp, smtoAbortIfHung = 0x11, 0x16, 1, 2
	send := func(h windows.HWND, msg, w uintptr) (result uintptr, answered bool) {
		r, _, _ := procSendMessageTimeout.Call(uintptr(h), msg, w, endSessionCloseApp, smtoAbortIfHung, 1000, uintptr(unsafe.Pointer(&result)))
		return result, r != 0
	}
	var asked []windows.HWND
	refused := false
	for _, h := range topWindows() {
		var pid uint32
		_, _ = windows.GetWindowThreadProcessId(h, &pid)
		if !member[pid] {
			continue
		}
		if ok, answered := send(h, wmQueryEndSession, 0); answered {
			asked = append(asked, h)
			refused = refused || ok == 0
		}
	}
	for _, h := range asked {
		ending := uintptr(1)
		if refused {
			ending = 0 // tells the program that it keeps running after all
		}
		send(h, wmEndSession, ending)
	}
	if refused {
		return tr("does not want to close, perhaps because of unsaved work", "möchte nicht schließen, vielleicht wegen ungespeicherter Arbeit")
	}

	deadline := time.Now().Add(endAppWait)
	for _, p := range procs {
		left := max(0, time.Until(deadline).Milliseconds())
		if ev, _ := windows.WaitForSingleObject(p.h, uint32(left)); ev == windows.WAIT_OBJECT_0 {
			continue
		}
		_ = windows.TerminateProcess(p.h, 1)
	}
	for _, p := range procs {
		if ev, _ := windows.WaitForSingleObject(p.h, 2000); ev != windows.WAIT_OBJECT_0 {
			return tr("could not be ended", "ließ sich nicht beenden")
		}
	}
	return ""
}
