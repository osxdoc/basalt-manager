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

func TestParseObservedRAMAndRAMLowStop(t *testing.T) {
	cases := []struct {
		line string
		want float64
	}{
		{"12-20 11:44:45 basalt mistral5: weights: 4.28 GiB on the card, experts (MXFP4) 3.25 GiB on the cards (36 of 512 a layer), 45.32 GiB in RAM, embedding 1.50 GiB in RAM; context 262144", 45.32},
		{"12-19 21:16:08 basalt deepseek41: RAM expert tier 29.8 GiB (93 of 384 experts per layer) loaded in 13.9 s", 29.8},
		{"12-20 00:33:26 basalt generate: resident RAM mode: 17.55 GiB of experts in RAM (page-locked), 5984 in the GPU cache", 17.55},
		{"[server] auto pool=7 ram-experts=34.5GiB", 34.5},
	}
	for _, tc := range cases {
		got, ok := parseObservedRAMExpertsGiB(tc.line)
		if !ok || got != tc.want {
			t.Errorf("parseObservedRAMExpertsGiB(%q) = %v, %v; want %v", tc.line, got, ok, tc.want)
		}
	}

	free, guard, lower, other, ok := parseRAMLowStop("[server] error: engine reported RAM low (2029 MiB free < 2048 MiB guard): request stopped; lower --resident-budget-gib")
	if !ok || !lower || free != 2029 || guard != 2048 || other != 0 {
		t.Fatalf("budget stop: got free=%d guard=%d lower=%v other=%d ok=%v", free, guard, lower, other, ok)
	}
	free, guard, lower, other, ok = parseRAMLowStop("12-15 23:10:16 basalt: error: RAM critical (851 MiB free < 1024 MiB hard floor): request stopped; other programs took 6307 MiB since the engine was ready")
	if !ok || lower || free != 851 || guard != 1024 || other != 6307 {
		t.Fatalf("other-programs stop: got free=%d guard=%d lower=%v other=%d ok=%v", free, guard, lower, other, ok)
	}
	if _, _, _, _, ok := parseRAMLowStop("12-20 11:56:52 basalt: warning: RAM low: 2047 MiB free < 2048 MiB guard"); ok {
		t.Error("plain RAM low warning must not trigger a budget stop")
	}
}

func TestHandleServerLineLearnsRAMBudgetOnRAMLowStop(t *testing.T) {
	dir := t.TempDir()
	mis := mistralModel(dir)
	app, tmp := fitTestApp(t, mis)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	cmd := &exec.Cmd{}
	app.serverCmd = cmd
	app.activeFit = []activeFitModel{{FileName: mis.FileName, Arch: "mistral5", Alias: mis.Alias}}
	app.fitRestarts = fitMaxAutoRestarts // no restart in the test

	// Engine reports 45.32 GiB of experts in RAM at startup
	app.handleServerLine(cmd, "12-20 11:44:45 basalt mistral5: weights: 4.28 GiB on the card, experts (MXFP4) 3.25 GiB on the cards (36 of 512 a layer), 45.32 GiB in RAM, embedding 1.50 GiB in RAM; context 262144")
	// Both [server] and basalt: emit the same stop; only the first must act
	app.handleServerLine(cmd, "[server] error: engine reported RAM low (2029 MiB free < 2048 MiB guard): request stopped; lower --resident-budget-gib")
	app.handleServerLine(cmd, "12-20 11:56:23 basalt: error: RAM low (2029 MiB free < 2048 MiB guard): request stopped; lower --resident-budget-gib")

	b, ok := learnedBudgetFor(app.state.FitOverrides, mis.FileName)
	if !ok || b != 42.8 {
		t.Fatalf("expected learned budget 42.8 GiB, got %v (ok=%v)", b, ok)
	}

	// Lowered learned budget must override even a larger explicit form budget
	cfg, err := app.buildConfigMap(ServerConfigForm{
		SelectedModelPaths: []string{mis.Path}, GPU: "0", ResidentBudgetGiB: "45",
	}, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["resident-budget-gib"] != 42.8 {
		t.Errorf("lowered learned budget must override larger form value, got %v", e["resident-budget-gib"])
	}
}

func TestHandleServerLineOtherProgramsDoesNotShrinkBudget(t *testing.T) {
	dir := t.TempDir()
	mis := mistralModel(dir)
	app, tmp := fitTestApp(t, mis)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	cmd := &exec.Cmd{}
	app.serverCmd = cmd
	app.activeFit = []activeFitModel{{FileName: mis.FileName, Arch: "mistral5", Alias: mis.Alias, ObservedRAMGiB: 45.32}}
	app.fitRestarts = fitMaxAutoRestarts

	app.handleServerLine(cmd, "12-15 23:10:19 basalt: error: RAM low (1184 MiB free < 2560 MiB guard): request stopped; other programs took 5768 MiB since the engine was ready")
	if b, ok := learnedBudgetFor(app.state.FitOverrides, mis.FileName); ok {
		t.Errorf("other-programs RAM low must not store a lowered budget, got %v", b)
	}
	if !app.otherRAMWarned {
		t.Error("expected otherRAMWarned to be set")
	}
}
