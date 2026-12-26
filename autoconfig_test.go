package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func deepSeekModel(dir string) LocalModel {
	m := LocalModel{
		Path:      filepath.Join(dir, "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt"),
		FileName:  "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt",
		Arch:      "deepseek41",
		ModelName: "DeepSeek-V4.1-Flash",
		SizeGB:    260.0,
		SpecDefault: 6,
	}
	m.ComputeCapabilities()
	return m
}

func TestAutoFormPerModel(t *testing.T) {
	qw, ms := qwenModel(t.TempDir()), mistralModel(t.TempDir())
	app, tmp := fitTestApp(t, qw, ms)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	app.hwInfo.RAMTotalGB = 61
	app.hwInfo.GPU.TotalMiB = 16303
	ms.SizeGB = 59.2
	app.localModels[1].SizeGB = 59.2

	f := app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}})
	if f.MaxContext != 262144 || f.Slots != 4 || f.CacheRAMMiB != 8192 || f.VRAMReserveMiB != 0 {
		t.Errorf("qwen defaults: ctx=%d slots=%d cache=%d reserve=%d", f.MaxContext, f.Slots, f.CacheRAMMiB, f.VRAMReserveMiB)
	}
	if !f.MediaCache || f.ConvCacheEviction != "value" || f.ConvIdleSeconds != "300" {
		t.Errorf("lossless speed defaults missing: media=%v evict=%q idle=%q", f.MediaCache, f.ConvCacheEviction, f.ConvIdleSeconds)
	}

	// Mistral 59.2 GB on 61 GiB RAM is tight RAM: 1 slot, 131K ctx, 0 RAM cache, 2048 reserve, lean checkpoints
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{ms.Path}})
	if f.Slots != 1 || f.MaxContext != 131072 || f.CacheRAMMiB != 0 || f.RAMReserveMiB != 2048 || f.PromptCache != "3" || f.CheckpointPoolMiB != "1024" {
		t.Errorf("tight RAM mistral defaults: slots=%d ctx=%d cache=%d ramRes=%d pc=%q cp=%q",
			f.Slots, f.MaxContext, f.CacheRAMMiB, f.RAMReserveMiB, f.PromptCache, f.CheckpointPoolMiB)
	}

	// the user's choice and pins win
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}, Pins: []string{"vramReserveMib"}, VRAMReserveMiB: 1500,
		ModelOverrides: map[string]ModelOverride{qw.FileName: {MaxContext: 65536, Slots: 2, Vision: "off"}}})
	if f.MaxContext != 65536 || f.Slots != 2 || f.Vision != "off" || f.VRAMReserveMiB != 1500 {
		t.Errorf("choice lost: %+v", f.ModelOverrides)
	}

	// other presets are left alone
	if g := app.autoForm(ServerConfigForm{Preset: "light", MaxContext: 1234, SelectedModelPaths: []string{qw.Path}}); g.MaxContext != 1234 {
		t.Error("only the auto preset is worked out")
	}

	// Model larger than RAM
	app.localModels[0].SizeGB = 260
	f = app.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{qw.Path}})
	if f.PLE != "direct" || f.CacheRAMMiB != 0 || f.Slots != 1 {
		t.Errorf("model larger than RAM: ple=%s cache=%d slots=%d", f.PLE, f.CacheRAMMiB, f.Slots)
	}
	if info := app.GetAutoInfo(f); info.Error != "" || len(info.Items) == 0 || !info.LargerThanRAM || !info.TightRAM {
		t.Errorf("auto info: %+v", info)
	}
}

func TestResolvePLEModeAccuracy(t *testing.T) {
	dir := t.TempDir()
	ds := deepSeekModel(dir)
	if got := resolvePLEMode(ds, "auto", HardwareInfo{RAMTotalGB: 128}); got != "direct" {
		t.Errorf("DeepSeek on 128 GB RAM must stay direct (139 GiB Engram), got %s", got)
	}
	if got := resolvePLEMode(ds, "auto", HardwareInfo{RAMTotalGB: 256}); got != "ram" {
		t.Errorf("DeepSeek on 256 GB RAM should use ram, got %s", got)
	}
	stq := qwenModel(dir)
	stq.FileName = "Qwen4-35B-A3B-STQ-3.000bpw-16GB.basalt"
	stq.SizeGB = 26.6
	stq.ComputeCapabilities()
	if got := resolvePLEMode(stq, "auto", HardwareInfo{RAMTotalGB: 32}); got != "ram" {
		t.Errorf("Qwen4 STQ on 32 GB RAM should use ram, got %s", got)
	}
}

func TestAutoKVFallbackAndSpeedModes(t *testing.T) {
	dir := t.TempDir()
	qw := qwenModel(dir)
	qw.PlanSummary = &ModelPlanSummary{
		VRAMExperts:     6000,
		VRAMExpertsFull: 4200,
		TotalExperts:    10240,
		VRAMShare:       0.58,
		LargestContext: map[string]ContextLimitInfo{
			"int8":  {Starts: 847872},
			"nvfp4": {Starts: 1048576},
		},
	}
	ds := deepSeekModel(dir)
	ms := mistralModel(dir)
	app, tmp := fitTestApp(t, qw, ds, ms)
	app.hwInfo.RAMTotalGB = 61
	app.hwInfo.GPU.TotalMiB = 16303
	app.hwInfo.CPUCores = 8

	// 1M context on Qwen4 auto-switches from int8 to nvfp4 so it starts
	if kv, switched := qw.BestKVForContext("auto", false, 1048576); kv != "nvfp4" || !switched {
		t.Errorf("expected auto-switch to nvfp4 for 1M context, got %s (switched=%v)", kv, switched)
	}

	// Qwen4 speedMode=fast -> kv=nvfp4, no lossy routing/relaxed-drafting
	fFast := app.autoForm(ServerConfigForm{
		Preset: autoPreset, SelectedModelPaths: []string{qw.Path},
		ModelOverrides: map[string]ModelOverride{qw.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic", SpeedMode: "fast", LearnProfile: true}},
	})
	cfg, err := app.buildConfigMap(fFast, filepath.Join(tmp, "configs", "fast.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["kv"] != "nvfp4" {
		t.Errorf("Qwen4 fast mode kv=%v, want nvfp4", e["kv"])
	}
	if _, has := e["relaxed-drafting"]; has {
		t.Error("fast mode must not enable relaxed-drafting")
	}
	if eps, ok := e["expert-profile-save"].(string); !ok || !strings.Contains(eps, "learned-") {
		t.Errorf("LearnProfile should set expert-profile-save, got %v", e["expert-profile-save"])
	}

	// Qwen4 speedMode=max -> kv=nvfp4 + relaxed-drafting=0.5 + route-tail-skip=9
	fMax := app.autoForm(ServerConfigForm{
		Preset: autoPreset, SelectedModelPaths: []string{qw.Path},
		ModelOverrides: map[string]ModelOverride{qw.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic", SpeedMode: "max"}},
	})
	cfg, err = app.buildConfigMap(fMax, filepath.Join(tmp, "configs", "max.json"))
	if err != nil {
		t.Fatal(err)
	}
	e = cfg["models"].([]map[string]interface{})[0]
	if e["kv"] != "nvfp4" || e["relaxed-drafting"] != 0.5 || e["route-tail-skip"] != 9 {
		t.Errorf("Qwen4 max mode got kv=%v rd=%v rts=%v", e["kv"], e["relaxed-drafting"], e["route-tail-skip"])
	}

	// DeepSeek speedMode=max -> route-prior=0.1 + route-tail-skip=5 (no relaxed-drafting!)
	fDS := app.autoForm(ServerConfigForm{
		Preset: autoPreset, SelectedModelPaths: []string{ds.Path},
		ModelOverrides: map[string]ModelOverride{ds.FileName: {MaxContext: 131072, Slots: 1, Vision: "dynamic", SpeedMode: "max"}},
	})
	cfg, err = app.buildConfigMap(fDS, filepath.Join(tmp, "configs", "ds.json"))
	if err != nil {
		t.Fatal(err)
	}
	e = cfg["models"].([]map[string]interface{})[0]
	if e["route-prior"] != 0.1 || e["route-tail-skip"] != 5 {
		t.Errorf("DeepSeek max mode got rp=%v rts=%v", e["route-prior"], e["route-tail-skip"])
	}
	if _, has := e["relaxed-drafting"]; has {
		t.Error("DeepSeek does not accept relaxed-drafting")
	}

	// Mistral ignores speedMode cleanly (stays balanced, no unsupported flags)
	fMS := app.autoForm(ServerConfigForm{
		Preset: autoPreset, SelectedModelPaths: []string{ms.Path},
		ModelOverrides: map[string]ModelOverride{ms.FileName: {MaxContext: 131072, Slots: 1, Vision: "dynamic", SpeedMode: "max"}},
	})
	cfg, err = app.buildConfigMap(fMS, filepath.Join(tmp, "configs", "ms.json"))
	if err != nil {
		t.Fatal(err)
	}
	e = cfg["models"].([]map[string]interface{})[0]
	for _, forbidden := range []string{"relaxed-drafting", "route-prior", "route-tail-skip", "expert-profile-save"} {
		if _, has := e[forbidden]; has {
			t.Errorf("Mistral must not receive %s", forbidden)
		}
	}
}

func TestBottleneckWarningsAndHints(t *testing.T) {
	dir := t.TempDir()
	qw := qwenModel(dir)
	qw.SpecDefault = 8
	ms := mistralModel(dir)
	ms.SizeGB = 59.2
	app, tmp := fitTestApp(t, qw, ms)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	app.hwInfo.RAMTotalGB = 61
	app.hwInfo.GPU.TotalMiB = 16303
	app.hwInfo.CPUCores = 8
	app.state.ProbeOverrides = map[string]map[string]interface{}{
		qw.FileName: {"pool-workers": 4},
	}

	info := app.GetAutoInfo(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		Spec:               "6",
		ResidentBudgetGiB:  "30",
		KVPool:             "full",
	})
	if len(info.Warnings) < 4 {
		t.Errorf("expected 4 bottleneck warnings (probe pool-workers, spec, resident-budget, kv-pool), got %d: %v", len(info.Warnings), info.Warnings)
	}
	if !info.HasLearned {
		t.Error("expected HasLearned=true when probe_overrides exist")
	}

	// Multi-slot hint on tight-RAM Mistral
	msInfo := app.GetAutoInfo(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{ms.Path},
		ModelOverrides:     map[string]ModelOverride{ms.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic"}},
	})
	if msInfo.SlotsHint == "" || msInfo.ContextHint == "" {
		t.Errorf("expected slots & context hints for tight Mistral, got slots=%q ctx=%q", msInfo.SlotsHint, msInfo.ContextHint)
	}
}

func TestLearnProfileHiddenWhenAllExpertsInVRAM(t *testing.T) {
	dir := t.TempDir()
	qw := qwenModel(dir)
	qw.PlanSummary = &ModelPlanSummary{
		VRAMExperts:     10240,
		VRAMExpertsFull: 10240,
		TotalExperts:    10240,
		VRAMShare:       1.0,
	}
	app, tmp := fitTestApp(t, qw)
	app.stateFile = filepath.Join(tmp, "manager_state.json")

	form := ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		ModelOverrides: map[string]ModelOverride{
			qw.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic", LearnProfile: true},
		},
	}
	info := app.GetAutoInfo(form)
	if info.CanLearnProfile || info.LearnProfile {
		t.Errorf("expected CanLearnProfile=false and LearnProfile=false when 100%% experts fit in VRAM, got can=%v learn=%v",
			info.CanLearnProfile, info.LearnProfile)
	}
	cfg, err := app.buildConfigMap(app.autoForm(form), filepath.Join(tmp, "configs", "full_vram.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if _, has := e["expert-profile-save"]; has {
		t.Errorf("expected expert-profile-save omitted when all experts fit in VRAM, got %v", e["expert-profile-save"])
	}

	// Experts spill at full context even if all fit at start -> keep toggle visible.
	app.localModels[0].PlanSummary.VRAMExpertsFull = 8000
	info = app.GetAutoInfo(form)
	if !info.CanLearnProfile || !info.LearnProfile {
		t.Errorf("expected toggle visible when experts spill at full context, got can=%v learn=%v",
			info.CanLearnProfile, info.LearnProfile)
	}

	// Partial VRAM share -> keep toggle visible.
	app.localModels[0].PlanSummary.VRAMExperts = 5940
	app.localModels[0].PlanSummary.VRAMExpertsFull = 5940
	app.localModels[0].PlanSummary.VRAMShare = 0.58
	info = app.GetAutoInfo(form)
	if !info.CanLearnProfile || !info.LearnProfile {
		t.Errorf("expected toggle visible when VRAMShare < 0.99, got can=%v learn=%v",
			info.CanLearnProfile, info.LearnProfile)
	}
}

func TestRealBasaltConfigCheckForSpeedModes(t *testing.T) {
	realDir, err := filepath.Abs("..")
	if err != nil {
		t.Fatal(err)
	}
	exe := filepath.Join(realDir, "bin", "basalt.exe")
	if !fileExists(exe) {
		t.Skip("bin/basalt.exe not present")
	}
	models := []struct {
		file  string
		modes []string
	}{
		{"Qwen4-35B-A3B-NVFP4.basalt", []string{"balanced", "fast", "max"}},
		{"Mistral-5-Nano-Preview-MXFP4.basalt", []string{"balanced"}},
		{"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt", []string{"balanced", "fast", "max"}},
	}
	app := &App{basaltDir: realDir, modelsDir: filepath.Join(realDir, "models")}
	app.hwInfo = collectHardwareInfo()
	scanned := app.ScanLocalModels()
	byFile := map[string]LocalModel{}
	for _, m := range scanned {
		byFile[m.FileName] = m
	}

	tmp := t.TempDir()
	for _, tc := range models {
		m, ok := byFile[tc.file]
		if !ok {
			continue
		}
		for _, mode := range tc.modes {
			form := app.autoForm(ServerConfigForm{
				Preset:             autoPreset,
				SelectedModelPaths: []string{m.Path},
				ModelOverrides: map[string]ModelOverride{
					m.FileName: {
						MaxContext:   131072,
						Slots:        1,
						Vision:       "dynamic",
						SpeedMode:    mode,
						LearnProfile: mode == "fast",
					},
				},
			})
			cfgPath := filepath.Join(tmp, m.Arch+"_"+mode+".json")
			cfg, err := app.buildConfigMap(form, cfgPath)
			if err != nil {
				t.Fatalf("%s (%s) buildConfigMap: %v", tc.file, mode, err)
			}
			raw, _ := json.MarshalIndent(cfg, "", "  ")
			if err := os.WriteFile(cfgPath, raw, 0644); err != nil {
				t.Fatal(err)
			}
			cc, ran := app.runBasaltConfigCheck(exe, cfgPath)
			if !ran {
				t.Fatalf("basalt config check did not run for %s (%s)", tc.file, mode)
			}
			if !cc.OK {
				t.Errorf("basalt config check failed for %s (%s): %+v\nconfig:\n%s", tc.file, mode, cc.Errors, string(raw))
			}
		}
	}
}

func TestAutoFormRespectsPinnedMediaCache(t *testing.T) {
	qw := qwenModel(t.TempDir())
	app, _ := fitTestApp(t, qw)
	app.hwInfo.RAMTotalGB = 61
	app.hwInfo.GPU.TotalMiB = 16303

	// Without pin, autoForm enables mediaCache when vision is on.
	fAuto := app.autoForm(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		MediaCache:         false,
	})
	if !fAuto.MediaCache {
		t.Fatal("expected autoForm to enable mediaCache by default when vision is on")
	}

	// With pin, autoForm must keep mediaCache=false.
	fPinned := app.autoForm(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		Pins:               []string{"mediaCache"},
		MediaCache:         false,
	})
	if fPinned.MediaCache {
		t.Fatal("expected autoForm to respect pinned mediaCache=false")
	}
}

func TestBuildConfigDiffAndCommands(t *testing.T) {
	// Quote paths with spaces correctly for Windows command line.
	quoted := formatWindowsCmdLine(`C:\Program Files\Basalt\bin\basalt.exe`, []string{"serve", "--config", `C:\My Models\gui_active.json`, "--debug"})
	wantQuoted := `"C:\Program Files\Basalt\bin\basalt.exe" serve --config "C:\My Models\gui_active.json" --debug`
	if quoted != wantQuoted {
		t.Fatalf("formatWindowsCmdLine got %q, want %q", quoted, wantQuoted)
	}

	dir := t.TempDir()
	qw := qwenModel(dir)
	ms := mistralModel(dir)
	app, tmp := fitTestApp(t, qw, ms)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	app.hwInfo.RAMTotalGB = 61
	app.hwInfo.GPU.TotalMiB = 16303
	app.state.FitOverrides = map[string]map[string]interface{}{
		qw.FileName: {"expert-cache": 4200},
	}

	form := ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		KVPool:             "full",
		Grammar:            "off",
		Temperature:        "0.7",
		Debug:              true,
		LAN:                true,
		ExtraFlags:         "--request-lines",
	}

	info := app.GetAutoInfo(form)
	if info.Error != "" {
		t.Fatalf("GetAutoInfo error: %s", info.Error)
	}
	if !strings.Contains(info.StartCommand, "serve --config") || !strings.Contains(info.StartCommand, "--debug") {
		t.Errorf("unexpected StartCommand: %s", info.StartCommand)
	}
	if !strings.Contains(info.DirectCommand, "--no-grammar") || !strings.Contains(info.DirectCommand, "--temperature 0.7") {
		t.Errorf("unexpected DirectCommand: %s", info.DirectCommand)
	}

	preview, err := app.PreviewConfig(form)
	if err != nil {
		t.Fatalf("PreviewConfig error: %v", err)
	}
	if preview.StartCommand != info.StartCommand || preview.DirectCommand != info.DirectCommand {
		t.Errorf("PreviewConfig and GetAutoInfo commands diverge")
	}

	byKey := map[string]ConfigDiffEntry{}
	for _, d := range preview.Diff {
		byKey[d.Key] = d
	}
	if d, ok := byKey["expert-cache"]; !ok || d.Source != "learned" || d.Effective != "4200" {
		t.Errorf("expected learned expert-cache=4200, got %+v", d)
	}
	if d, ok := byKey["kv"]; !ok || d.Source != "auto" || d.BasaltDefault != "fp16" || d.Effective != "int8" {
		t.Errorf("expected auto kv fp16->int8, got %+v", d)
	}
	if d, ok := byKey["grammar"]; !ok || d.Source != "user" || d.Flag != "--no-grammar" {
		t.Errorf("expected user --no-grammar, got %+v", d)
	}
	if d, ok := byKey["api-key"]; !ok || d.Source != "auto" {
		t.Errorf("expected auto api-key for LAN without explicit key, got %+v", d)
	}
	if d, ok := byKey["fit-max-tokens"]; !ok || d.Source != "auto" {
		t.Errorf("expected auto fit-max-tokens, got %+v", d)
	}
	if d, ok := byKey["debug"]; !ok || d.Source != "user" {
		t.Errorf("expected user debug flag, got %+v", d)
	}

	// Mistral 5 Nano: kv-pool=full is dropped as a fit note, and DirectCommand must not include qwen4exp-only flags.
	msForm := ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{ms.Path},
		KVPool:             "full",
		ExpertMode:         "resident",
	}
	msPreview, err := app.PreviewConfig(msForm)
	if err != nil {
		t.Fatalf("Mistral PreviewConfig error: %v", err)
	}
	if strings.Contains(msPreview.DirectCommand, "--resident-experts") {
		t.Errorf("Mistral DirectCommand must not include --resident-experts: %s", msPreview.DirectCommand)
	}
	hasFit := false
	for _, d := range msPreview.Diff {
		if d.Key == "kv-pool" && d.Source == "fit" {
			hasFit = true
		}
	}
	if !hasFit {
		t.Errorf("expected kv-pool fit note in Mistral diff, got %+v", msPreview.Diff)
	}
}

func TestChangeImpactHintsAndDynamicTips(t *testing.T) {
	dir := t.TempDir()
	qw := qwenModel(dir)
	qw.SizeGB = 34.4
	qw.PlanSummary = &ModelPlanSummary{
		Verdict:          "ram",
		VRAMExperts:      6200,
		VRAMExpertsFull:  5800,
		TotalExperts:     10240,
		VRAMShare:        0.60,
		HostTotalGiB:     19.0,
		HostAvailableGiB: 15.0, // simulate momentary RAM spike at boot
	}
	ms := mistralModel(dir)
	ms.SizeGB = 59.2
	ms.PlanSummary = &ModelPlanSummary{
		Verdict:         "ram",
		VRAMExperts:     2552,
		VRAMExpertsFull: 1943,
		TotalExperts:    14848,
		VRAMShare:       0.17,
		HostTotalGiB:    51.0,
		LargestContext: map[string]ContextLimitInfo{
			"fp8":  {Starts: 1048576},
			"int8": {Starts: 1048576},
		},
	}
	mg := LocalModel{
		Path:        filepath.Join(dir, "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt"),
		FileName:    "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt",
		Arch:        "museglimmer",
		ModelName:   "Muse-Glimmer-1.5-30B",
		SizeGB:      13.3,
		SpecDefault: 16,
		SupportedKV: []string{"fp16", "fp8", "int8", "nvfp4"},
		DefaultKV:   "fp16",
		PlanSummary: &ModelPlanSummary{
			Verdict: "fits",
			LargestContext: map[string]ContextLimitInfo{
				"int8":  {Starts: 169984},
				"nvfp4": {Starts: 300032},
			},
		},
	}
	mg.ComputeCapabilities()

	app, tmp := fitTestApp(t, qw, ms, mg)
	app.stateFile = filepath.Join(tmp, "manager_state.json")
	app.hwInfo.RAMTotalGB = 61.4
	app.hwInfo.GPU.TotalMiB = 16303

	// 1. Stabilized isTightRAM: Qwen4 (19 GiB host total on 61.4 GB RAM) must NOT look tight just because HostAvailableGiB dipped to 15.
	if isTightRAM(qw, app.hwInfo) {
		t.Error("expected isTightRAM=false for Qwen4 when physical RAMTotalGB is 61.4 GB")
	}

	// 2. Mistral switched to 4 slots -> SlotsHint mentions recommendation (1) and 804 MiB total state.
	msInfo := app.GetAutoInfo(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{ms.Path},
		ModelOverrides: map[string]ModelOverride{
			ms.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic"},
		},
	})
	if !strings.Contains(msInfo.SlotsHint, "804") || !strings.Contains(msInfo.SlotsHint, "1") {
		t.Errorf("expected Mistral 4-slot hint with 804 MiB and recommended 1, got %q", msInfo.SlotsHint)
	}
	if msInfo.SlotsTip == "" || msInfo.ContextTip == "" || msInfo.VisionTip == "" || msInfo.SpeedTip == "" {
		t.Errorf("expected dynamic tips to be populated, got slots=%q ctx=%q vis=%q spd=%q",
			msInfo.SlotsTip, msInfo.ContextTip, msInfo.VisionTip, msInfo.SpeedTip)
	}

	// 3. Muse Glimmer 262K @ 4 slots with cached verdict="no" live plan -> PlanWarning and ContextHint set.
	sKey := slotLimitKey{FileName: mg.FileName, Slots: 4, Vision: true, Spec: 16, GPU: "0"}
	pKey := livePlanKey{FileName: mg.FileName, MaxContext: 262144, Slots: 4, KV: "nvfp4", Vision: true, Spec: 16, GPU: "0"}
	app.slotLimits = map[slotLimitKey]map[string]ContextLimitInfo{
		sKey: {
			"int8":  {Starts: 106496},
			"nvfp4": {Starts: 180224},
		},
	}
	app.planCache = map[livePlanKey]livePlanResult{
		pKey: {
			Summary: &ModelPlanSummary{
				Verdict: "no",
				Why:     "--max-context 262144 needs 3505 MiB, 3214 MiB available",
				LargestContext: map[string]ContextLimitInfo{
					"int8":  {Starts: 106496},
					"nvfp4": {Starts: 180224},
				},
			},
			At: time.Now(),
		},
	}
	mgInfo := app.GetAutoInfo(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{mg.Path},
		ModelOverrides: map[string]ModelOverride{
			mg.FileName: {MaxContext: 262144, Slots: 4, Vision: "dynamic"},
		},
	})
	if mgInfo.PlanWarning == "" {
		t.Error("expected PlanWarning for Muse Glimmer 262K @ 4 slots with verdict=no")
	}
	if mgInfo.ContextHint == "" || mgInfo.SlotsHint == "" {
		t.Errorf("expected ContextHint and SlotsHint for Muse Glimmer 262K @ 4 slots, got ctx=%q slots=%q", mgInfo.ContextHint, mgInfo.SlotsHint)
	}

	// 4. Muse Glimmer 131K @ 4 slots auto-switches KV to nvfp4 using slotLimits in both GetAutoInfo and buildConfigMap.
	mg131Form := ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{mg.Path},
		ModelOverrides: map[string]ModelOverride{
			mg.FileName: {MaxContext: 131072, Slots: 4, Vision: "dynamic"},
		},
	}
	mg131Info := app.GetAutoInfo(mg131Form)
	if !strings.Contains(mg131Info.ContextHint, "nvfp4") {
		t.Errorf("expected 131K @ 4 slots to mention nvfp4 auto-switch, got %q", mg131Info.ContextHint)
	}
	cfg, err := app.buildConfigMap(app.autoForm(mg131Form), filepath.Join(tmp, "configs", "mg131.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["kv"] != "nvfp4" {
		t.Errorf("expected buildConfigMap to switch Muse Glimmer 131K @ 4 slots to nvfp4, got %v", e["kv"])
	}

	// 5. Qwen4: Vision turned off gives VisionHint; context lowered gives ContextHint with recommendation.
	qwInfo := app.GetAutoInfo(ServerConfigForm{
		Preset:             autoPreset,
		SelectedModelPaths: []string{qw.Path},
		ModelOverrides: map[string]ModelOverride{
			qw.FileName: {MaxContext: 131072, Slots: 4, Vision: "off"},
		},
	})
	if qwInfo.VisionHint == "" {
		t.Error("expected VisionHint when turning vision off on Qwen4")
	}
	if !strings.Contains(qwInfo.ContextHint, "256K") {
		t.Errorf("expected ContextHint mentioning recommended 256K when lowered to 128K, got %q", qwInfo.ContextHint)
	}
}
