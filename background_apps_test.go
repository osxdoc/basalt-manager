package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestGroupAppsKeepsWhatMustRun(t *testing.T) {
	const pf, pf86 = `c:\program files\`, `c:\program files (x86)\`
	shared := map[string]bool{`c:\program files`: true, `c:\program files (x86)`: true}
	procs := []appProc{
		{pid: 10, path: `c:\windows\explorer.exe`, gpuMiB: 200, window: true, created: 1},
		// a launcher in a subfolder, with helpers above it
		{pid: 20, ppid: 10, path: pf + `lghub\system_tray\lghub_system_tray.exe`, gpuMiB: 35, ramMiB: 90, created: 2},
		{pid: 21, ppid: 20, path: pf + `lghub\lghub_agent.exe`, ramMiB: 110, created: 3},
		// the tray icon belongs to a child, the watcher above it goes too
		{pid: 30, ppid: 10, path: pf + `steelseries\gg\steelseriesggez.exe`, created: 2},
		{pid: 31, ppid: 30, path: pf + `steelseries\gg\steelseriesgg.exe`, created: 3},
		// a game started from its launcher
		{pid: 40, ppid: 10, path: pf86 + `steam\steam.exe`, created: 2},
		{pid: 41, ppid: 40, path: pf86 + `steam\bin\cef\steamwebhelper.exe`, gpuMiB: 50, created: 3},
		{pid: 42, ppid: 40, path: pf86 + `steam\steamapps\common\game\game.exe`, gpuMiB: 5000, window: true, created: 4},
		// protected: security, driver, the engine, the manager with its web view
		{pid: 50, ppid: 10, path: pf + `riot vanguard\vgtray.exe`, gpuMiB: 30, created: 2},
		{pid: 51, ppid: 10, path: pf + `nvidia corporation\nvidia app\cef\nvidia overlay.exe`, gpuMiB: 118, created: 2},
		{pid: 52, ppid: 10, path: `d:\other\basalt.exe`, gpuMiB: 9000, created: 2},
		{pid: 60, ppid: 10, path: `c:\basalt\basalt-manager.exe`, created: 2},
		{pid: 61, ppid: 60, path: pf86 + `microsoft\edgewebview\msedgewebview2.exe`, gpuMiB: 66, created: 3},
		// no tray icon and hardly any graphics memory
		{pid: 70, ppid: 10, path: pf + `nodejs\node.exe`, gpuMiB: 3, created: 2},
		// its parent's number was reused by a younger process
		{pid: 80, ppid: 21, path: pf + `lghub\other.exe`, gpuMiB: 25, created: 1},
	}
	tray := map[string]bool{
		`c:\windows\explorer.exe`: true, procs[1].path: true, procs[4].path: true, procs[5].path: true, procs[8].path: true,
	}
	got := map[string]BackgroundApp{}
	for _, a := range groupApps(procs, tray, 60, `c:\windows`, `c:\basalt`, shared) {
		got[filepath.Base(a.ID)] = a
	}
	want := map[string]struct {
		n, gpu int
		end    bool
	}{
		"lghub_system_tray.exe": {2, 35, true},
		"steelseriesggez.exe":   {2, 0, true},
		"steam.exe":             {2, 50, false},
		"game.exe":              {1, 5000, false},
		"other.exe":             {1, 25, true},
	}
	if len(got) != len(want) {
		t.Errorf("got %d programs, want %d: %+v", len(got), len(want), got)
	}
	for name, w := range want {
		if a := got[name]; a.Processes != w.n || a.GPUMiB != w.gpu || a.End != w.end {
			t.Errorf("%s: %+v, want %+v", name, a, w)
		}
	}
}

func TestManagerParentIsNotOffered(t *testing.T) {
	procs := []appProc{
		{pid: 1, path: `c:\tools\term\term.exe`, gpuMiB: 80, created: 1},
		{pid: 2, ppid: 1, path: `c:\basalt\basalt-manager.exe`, created: 2},
	}
	if got := groupApps(procs, nil, 2, `c:\windows`, `c:\basalt`, nil); len(got) != 0 {
		t.Fatalf("the program the manager runs in was offered: %+v", got)
	}
}

func TestEndChoicesAreKeptButNotForOpenWindows(t *testing.T) {
	apps := []BackgroundApp{
		{ID: `c:\a\signal.exe`, End: true},
		{ID: `c:\a\msiafterburner.exe`, Note: keepAppReason("msiafterburner.exe")},
		{ID: `c:\a\editor.exe`, Note: "A window is open"},
	}
	applyEndChoices(apps, map[string]bool{
		`c:\a\signal.exe`:         false,
		`c:\a\msiafterburner.exe`: true,
		`c:\a\editor.exe`:         true,
	})
	if apps[0].End || !apps[1].End || apps[2].End {
		t.Fatalf("%+v", apps)
	}
}

func TestEndChoicesDistinguishSameExeInDifferentDirs(t *testing.T) {
	choices := recordEndChoices(nil, []string{`d:\tools\beta\app.exe`}, []string{`c:\tools\alpha\app.exe`})
	if v, ok := choices[`c:\tools\alpha\app.exe`]; !ok || v {
		t.Fatalf("alpha choice missing or wrong: %+v", choices)
	}
	if v, ok := choices[`d:\tools\beta\app.exe`]; !ok || !v {
		t.Fatalf("beta choice missing or wrong: %+v", choices)
	}
	if _, ok := choices["app.exe"]; ok {
		t.Fatalf("expected full path keys, found exe name key: %+v", choices)
	}

	apps := []BackgroundApp{
		{ID: `c:\tools\alpha\app.exe`, End: true},
		{ID: `d:\tools\beta\app.exe`, End: true},
		{ID: `e:\tools\gamma\app.exe`, End: true},
	}
	applyEndChoices(apps, choices)
	if apps[0].End || !apps[1].End || !apps[2].End {
		t.Fatalf("same exe names affected each other: %+v", apps)
	}

	keepApps := []BackgroundApp{
		{ID: `c:\a\claude.exe`, Note: keepAppReason("claude.exe")},
		{ID: `d:\b\claude.exe`, Note: keepAppReason("claude.exe")},
	}
	applyEndChoices(keepApps, recordEndChoices(nil, []string{`c:\a\claude.exe`}, nil))
	if !keepApps[0].End || keepApps[1].End {
		t.Fatalf("keepAppReason exe choices collided across dirs: %+v", keepApps)
	}
}

func TestLoadStateDropsLegacyExeNameEndApps(t *testing.T) {
	path := filepath.Join(t.TempDir(), "manager_state.json")
	data := []byte(`{"end_apps": {"signal.exe": false, "c:\\a\\signal.exe": true}}`)
	if err := os.WriteFile(path, data, 0644); err != nil {
		t.Fatal(err)
	}
	st := (&App{stateFile: path}).loadState()
	if _, ok := st.EndApps["signal.exe"]; ok {
		t.Fatalf("legacy exe-name key was kept: %+v", st.EndApps)
	}
	if v, ok := st.EndApps[`c:\a\signal.exe`]; !ok || !v {
		t.Fatalf("full-path key was not preserved: %+v", st.EndApps)
	}
}

func TestCardShortNamesTheMissingMemory(t *testing.T) {
	line := "[server] error: Muse-Glimmer-1.5-30B-STQ did not load: --max-context 262144 needs 3193 MiB, 3033 MiB available; lower --max-context"
	if f := explainFailure([]string{line}, 1, 8080); f.ShortMiB != 160 || f.Action != "smaller" || !strings.Contains(f.Title, "160 MiB") {
		t.Fatalf("%+v", f)
	}
	if f := explainFailure([]string{qwenRefusal}, 1, 8080); f.ShortMiB != 12104-9650 {
		t.Fatalf("%+v", f)
	}
}

// Ends only a process this test starts itself.
func TestEndAppStopsOwnProcess(t *testing.T) {
	cmd := exec.Command(filepath.Join(os.Getenv("SystemRoot"), "System32", "ping.exe"), "-n", "60", "127.0.0.1")
	if err := cmd.Start(); err != nil {
		t.Skip(err)
	}
	done := make(chan error, 1)
	go func() { done <- cmd.Wait() }()
	if reason := endApp(BackgroundApp{pids: []uint32{uint32(cmd.Process.Pid)}}); reason != "" {
		_ = cmd.Process.Kill()
		t.Fatal(reason)
	}
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the process still runs")
	}
}
