package main

import (
	"os/exec"
	"path/filepath"
	"testing"
)

func TestParsePromptShort(t *testing.T) {
	short, off, ok := parsePromptShort("12-18 22:24:22 basalt mistral5: warning: prompt path: 970 MiB short after 0 lends (447 experts a layer off the card)")
	if !ok || short != 970 || off != 447 {
		t.Errorf("got %d %d %v", short, off, ok)
	}
	if _, _, ok := parsePromptShort("[server] error: engine reported mistral5: no room on the card for the prompt path (970 MiB short)"); ok {
		t.Error("the error line carries no off-card count and must not match")
	}
}

func TestSuggestedExpertCache(t *testing.T) {
	l := archExpertLayout["mistral5"]
	// measured: 65 on the card, 970 MiB short -> 39 a layer (the tested 40 worked with room to spare)
	per, blobs, ok := suggestedExpertCache(l, 447, 970)
	if !ok || per != 39 || blobs != 39*29 {
		t.Errorf("got %d %d %v", per, blobs, ok)
	}
	if _, _, ok := suggestedExpertCache(l, 500, 970); ok {
		t.Error("too few experts left must not suggest a cache")
	}
}

func TestLearnedValuesWrittenIntoModelEntry(t *testing.T) {
	dir := t.TempDir()
	mis, qw := mistralModel(dir), qwenModel(dir)
	app, tmp := fitTestApp(t, mis, qw)
	app.state.FitOverrides = map[string]map[string]interface{}{
		mis.FileName: {"expert-cache": float64(1131), "resident-budget-gib": 37.0}, // as read back from JSON
	}
	form := ServerConfigForm{SelectedModelPaths: []string{mis.Path, qw.Path}, GPU: "0", ResidentBudgetGiB: "30"}
	cfg, err := app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatalf("buildConfigMap: %v", err)
	}
	e := cfg["models"].([]map[string]interface{})
	if e[0]["expert-cache"] != 1131 || e[0]["resident-budget-gib"] != 37.0 {
		t.Errorf("Mistral entry should carry learned values, got cache=%v budget=%v", e[0]["expert-cache"], e[0]["resident-budget-gib"])
	}
	if _, has := e[1]["expert-cache"]; has {
		t.Error("Qwen entry must stay auto")
	}
	if _, has := e[1]["resident-budget-gib"]; has {
		t.Error("Qwen entry must keep the engine budget")
	}
	// a smaller explicit form count wins
	form.ExpertCache = "800"
	cfg, _ = app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if _, has := cfg["models"].([]map[string]interface{})[0]["expert-cache"]; has {
		t.Error("learned cache above the form's count must not be written")
	}
}

func TestHandleServerLineLearnsExpertCacheOncePerProcess(t *testing.T) {
	dir := t.TempDir()
	mis := mistralModel(dir)
	app, tmp := fitTestApp(t, mis)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	cmd := &exec.Cmd{}
	app.serverCmd = cmd
	app.activeFit = []activeFitModel{{FileName: mis.FileName, Arch: "mistral5", Alias: mis.Alias}}
	app.fitRestarts = fitMaxAutoRestarts // no restart in the test
	app.state.FitOverrides = map[string]map[string]interface{}{mis.FileName: {"vram-reserve-mib": 3584}}

	app.handleServerLine(cmd, "[server] error: engine reported mistral5: no room on the card for the prompt path (970 MiB short)")
	app.handleServerLine(cmd, "basalt mistral5: warning: prompt path: 970 MiB short after 0 lends (447 experts a layer off the card)")
	app.handleServerLine(cmd, "basalt mistral5: warning: prompt path: 400 MiB short after 0 lends (480 experts a layer off the card)")
	if ec, ok := learnedExpertCacheFor(app.state.FitOverrides, mis.FileName); !ok || ec != 1131 {
		t.Errorf("expected learned 1131 from the first warning only, got %v,%v", ec, ok)
	}
	if _, has := app.state.FitOverrides[mis.FileName]["vram-reserve-mib"]; has {
		t.Error("the old learned reserve must be dropped")
	}

	// a line from a replaced process is ignored
	app.fitHandled = false
	app.handleServerLine(&exec.Cmd{}, "basalt mistral5: warning: prompt path: 100 MiB short after 0 lends (300 experts a layer off the card)")
	if ec, _ := learnedExpertCacheFor(app.state.FitOverrides, mis.FileName); ec != 1131 {
		t.Errorf("stale process line must not change the cache, got %d", ec)
	}
}

func TestRAMReserveAndSlotsStayPerModel(t *testing.T) {
	dir := t.TempDir()
	mis, qw := mistralModel(dir), qwenModel(dir)
	app, tmp := fitTestApp(t, mis, qw)
	app.state.FitOverrides = map[string]map[string]interface{}{mis.FileName: {"ram-reserve-mib": float64(2048)}}
	form := ServerConfigForm{
		SelectedModelPaths: []string{mis.Path, qw.Path}, GPU: "0", Slots: 4, RAMReserveMiB: 4096,
		ModelOverrides: map[string]ModelOverride{mis.FileName: {Slots: 1}},
	}
	cfg, err := app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})
	if e[0]["ram-reserve-mib"] != 2048 {
		t.Errorf("Mistral reserve: got %v", e[0]["ram-reserve-mib"])
	}
	if _, has := e[0]["max-running"]; has {
		t.Errorf("Mistral should run one slot, got %v", e[0]["max-running"])
	}
	if _, has := e[1]["ram-reserve-mib"]; has || e[1]["max-running"] != 4 {
		t.Errorf("Qwen must keep the form values, got %v", e[1])
	}
	if eng := cfg["engine"].(map[string]interface{}); eng["ram-reserve-mib"] != 4096 {
		t.Errorf("engine reserve changed: %v", eng["ram-reserve-mib"])
	}
}
