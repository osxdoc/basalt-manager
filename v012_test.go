package main

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
)

func v012Model(dir, file, arch, name string) LocalModel {
	m := LocalModel{
		Path:      filepath.Join(dir, "models", file),
		FileName:  file,
		SizeGB:    30,
		Arch:      arch,
		ModelName: name,
	}
	m.ComputeCapabilities()
	return m
}

func TestV012AdapterConfigAndCLI(t *testing.T) {
	dir := t.TempDir()
	qw := v012Model(dir, "Qwen4-35B-A3B-NVFP4.basalt", "qwen4exp", "Qwen4-35B-A3B")
	ge := v012Model(dir, "Gemma-4-26B-A4B-it-NVFP4-F8.basalt", "gemma4", "Gemma-4-26B-A4B")
	app, tmp := fitTestApp(t, qw, ge)

	// 1. Plain string form
	formStr := ServerConfigForm{
		SelectedModelPaths: []string{qw.Path},
		GPU:                "0",
		Adapter:            "loras/style",
	}
	cfg, err := app.buildConfigMap(formStr, filepath.Join(tmp, "a.json"))
	if err != nil {
		t.Fatal(err)
	}
	m0 := cfg["models"].([]map[string]interface{})[0]
	if m0["adapter"] != "loras/style" {
		t.Errorf("adapter string = %v, want loras/style", m0["adapter"])
	}

	// 2. Object form with scale, layers, mode, decode-only
	formObj := ServerConfigForm{
		SelectedModelPaths: []string{qw.Path},
		GPU:                "0",
		Adapter:            "cvec.gguf",
		AdapterScale:       "0.8",
		AdapterLayers:      "12 29",
		AdapterMode:        "project",
		AdapterDecodeOnly:  true,
	}
	cfg, err = app.buildConfigMap(formObj, filepath.Join(tmp, "b.json"))
	if err != nil {
		t.Fatal(err)
	}
	m0 = cfg["models"].([]map[string]interface{})[0]
	spec, ok := m0["adapter"].(map[string]interface{})
	if !ok {
		t.Fatalf("expected adapter object, got %T (%v)", m0["adapter"], m0["adapter"])
	}
	if spec["file"] != "cvec.gguf" || spec["scale"] != 0.8 || spec["mode"] != "project" || spec["decode-only"] != true {
		t.Errorf("unexpected adapter spec: %+v", spec)
	}
	if !reflect.DeepEqual(spec["layers"], []int{12, 29}) {
		t.Errorf("adapter layers = %v, want [12 29]", spec["layers"])
	}
	if got := formatAdapterCLIArg(spec); got != "cvec.gguf,scale=0.8,layers=12-29,mode=project,decode-only=1" {
		t.Errorf("formatAdapterCLIArg = %q", got)
	}
	direct := buildDirectCLIArgs(qw, cfg, nil)
	foundFlag := false
	for i := 0; i+1 < len(direct); i++ {
		if direct[i] == "--adapter" && direct[i+1] == "cvec.gguf,scale=0.8,layers=12-29,mode=project,decode-only=1" {
			foundFlag = true
		}
	}
	if !foundFlag {
		t.Errorf("direct CLI missing formatted --adapter: %v", direct)
	}

	// 3. Unsupported arch drops adapter with fit note
	formBad := ServerConfigForm{
		SelectedModelPaths: []string{ge.Path},
		GPU:                "0",
		Adapter:            "loras/style",
	}
	cfg, err = app.buildConfigMap(formBad, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	if _, has := cfg["models"].([]map[string]interface{})[0]["adapter"]; has {
		t.Errorf("gemma4 must not emit adapter")
	}
	notes := modelFitNotes(ge, formBad)
	foundNote := false
	for _, n := range notes {
		if n.Setting == "adapter" {
			foundNote = true
		}
	}
	if !foundNote {
		t.Errorf("expected adapter fit note for gemma4, got %+v", notes)
	}

	// 4. Profile save/load roundtrip preserves adapter object
	saved, err := app.SaveConfigProfile("v012-adapter", formObj)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadConfigProfile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if loaded.Adapter != "cvec.gguf" || loaded.AdapterScale != "0.8" || loaded.AdapterLayers != "12 29" || loaded.AdapterMode != "project" || !loaded.AdapterDecodeOnly {
		t.Errorf("roundtrip adapter mismatch: %+v", loaded)
	}

	// 5. Profile loader skips adapter alias entries (entries with "base")
	withBase := `{
  "version": 2,
  "models": [
    { "alias": "base-ad", "base": "Qwen4", "adapter": "ignored.gguf" },
    { "alias": "Qwen4", "model": "models/Qwen4-35B-A3B-NVFP4.basalt", "max-context": 65536, "kv-resident": 20480 }
  ]
}`
	baseCfgPath := filepath.Join(tmp, "configs", "with_base.json")
	if err := os.MkdirAll(filepath.Dir(baseCfgPath), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(baseCfgPath, []byte(withBase), 0644); err != nil {
		t.Fatal(err)
	}
	lp, err := app.LoadConfigProfile(baseCfgPath)
	if err != nil {
		t.Fatal(err)
	}
	if lp.MaxContext != 65536 || lp.KVResident != "20480" || lp.Adapter != "" {
		t.Errorf("expected base adapter entry skipped and real model parsed as index 0, got ctx=%d kvRes=%q adapter=%q", lp.MaxContext, lp.KVResident, lp.Adapter)
	}

	// 6. Legacy control-vector keys migrate into adapter fields
	legacy := `{
  "version": 2,
  "engine": {
    "control-vector": "old.gguf",
    "control-vector-layer-range": [4, 20],
    "cvec-mode": "project"
  },
  "models": [{ "model": "models/Qwen4-35B-A3B-NVFP4.basalt" }]
}`
	legacyPath := filepath.Join(tmp, "configs", "legacy_cvec.json")
	if err := os.WriteFile(legacyPath, []byte(legacy), 0644); err != nil {
		t.Fatal(err)
	}
	ll, err := app.LoadConfigProfile(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if ll.Adapter != "old.gguf" || ll.AdapterLayers != "4 20" || ll.AdapterMode != "project" {
		t.Errorf("legacy cvec migration failed: adapter=%q layers=%q mode=%q", ll.Adapter, ll.AdapterLayers, ll.AdapterMode)
	}
}

func TestV012KVResidentPerArch(t *testing.T) {
	dir := t.TempDir()
	qw := v012Model(dir, "Qwen4-35B-A3B-NVFP4.basalt", "qwen4exp", "Qwen4-35B-A3B")
	mis := v012Model(dir, "Mistral-5-Nano-Preview-MXFP4.basalt", "mistral5", "Mistral-5-Nano")
	muse := v012Model(dir, "Muse-Glimmer-1.5-30B-NVFP4.basalt", "museglimmer", "Muse-Glimmer-1.5-30B")

	cases := []struct {
		name   string
		m      LocalModel
		val    string
		wantOK bool
		want   interface{}
	}{
		{"qwen numeric", qw, "20480", true, 20480},
		{"qwen rejects host", qw, "host", false, nil},
		{"qwen rejects auto", qw, "auto", false, nil},
		{"mistral host", mis, "host", true, "host"},
		{"mistral rejects auto", mis, "auto", false, nil},
		{"mistral rejects numeric", mis, "20480", false, nil},
		{"muse host", muse, "host", true, "host"},
		{"muse auto", muse, "auto", true, "auto"},
		{"muse rejects numeric", muse, "20480", false, nil},
	}
	for _, tc := range cases {
		got, ok, note := kvResidentFor(tc.m, ServerConfigForm{KVResident: tc.val})
		if ok != tc.wantOK || got != tc.want {
			t.Errorf("%s: got (%v, %v, %q), want (%v, %v)", tc.name, got, ok, note, tc.want, tc.wantOK)
		}
		if !tc.wantOK && note == "" {
			t.Errorf("%s: expected explanatory note", tc.name)
		}
	}
}

func TestV012TerseLogColorsLateEditAndDiff(t *testing.T) {
	dir := t.TempDir()
	qw := v012Model(dir, "Qwen4-35B-A3B-NVFP4.basalt", "qwen4exp", "Qwen4-35B-A3B")
	app, tmp := fitTestApp(t, qw)

	form := ServerConfigForm{
		SelectedModelPaths: []string{qw.Path},
		GPU:                "0",
		Terse:              true,
		LateEditCheckpoint: true,
		LogColors:          "off",
		Adapter:            "loras/test",
		KVResident:         "20480",
	}
	cfgPath := filepath.Join(tmp, "configs", "v012.json")
	cfg, err := app.buildConfigMap(form, cfgPath)
	if err != nil {
		t.Fatal(err)
	}
	eng := cfg["engine"].(map[string]interface{})
	srv := cfg["server"].(map[string]interface{})
	m0 := cfg["models"].([]map[string]interface{})[0]

	if eng["terse"] != true || eng["late-edit-checkpoint"] != true {
		t.Errorf("expected terse and late-edit-checkpoint in engine, got %+v", eng)
	}
	if srv["log-colors"] != "off" {
		t.Errorf("expected server.log-colors=off, got %v", srv["log-colors"])
	}
	if !engineFlagSupportedByArch("terse", "qwen4exp") || engineFlagSupportedByArch("terse", "mistral5") {
		t.Errorf("terse arch support mismatch")
	}
	if !engineFlagSupportedByArch("late-edit-checkpoint", "mistral5") || !engineFlagSupportedByArch("late-edit-checkpoint", "museglimmer") || engineFlagSupportedByArch("late-edit-checkpoint", "qwen4exp") {
		t.Errorf("late-edit-checkpoint arch support mismatch")
	}
	if !engineFlagSupportedByArch("mmap-experts", "mistral5") || engineFlagSupportedByArch("suffix-draft", "mistral5") || engineFlagSupportedByArch("suffix-draft", "museglimmer") {
		t.Errorf("v0.12.0 arch support mismatch for mistral5/museglimmer")
	}
	if !engineFlagSupportedByArch("expert-profile-save", "deepseek41") || !engineFlagSupportedByArch("ple-row-cache", "deepseek41") || !engineFlagSupportedByArch("prompt-cache-every", "museglimmer") {
		t.Errorf("v0.12.0 arch support mismatch for deepseek41/museglimmer")
	}
	if m0["adapter"] != "loras/test" || m0["kv-resident"] != 20480 {
		t.Errorf("expected adapter & kv-resident on model entry, got %+v", m0)
	}

	diff := buildConfigDiff(form, form, qw, HardwareInfo{RAMTotalGB: 64}, cfg, nil, nil, nil)
	seen := map[string]bool{}
	for _, d := range diff {
		seen[d.Key] = true
	}
	for _, k := range []string{"terse", "log-colors", "adapter", "kv-resident"} {
		if !seen[k] {
			t.Errorf("expected %q in config diff", k)
		}
	}

	saved, err := app.SaveConfigProfile("v012-flags", form)
	if err != nil {
		t.Fatal(err)
	}
	loaded, err := app.LoadConfigProfile(saved)
	if err != nil {
		t.Fatal(err)
	}
	if !loaded.Terse || !loaded.LateEditCheckpoint || loaded.LogColors != "off" {
		t.Errorf("roundtrip mismatch: terse=%v lateEdit=%v logColors=%q", loaded.Terse, loaded.LateEditCheckpoint, loaded.LogColors)
	}
}

func TestV012KVOptionsProfileSaveDMTPAndBenchNotes(t *testing.T) {
	dir := t.TempDir()
	ge := v012Model(dir, "Gemma-4-26B-A4B-it-NVFP4-F8.basalt", "gemma4", "Gemma-4-26B-A4B")
	hy := v012Model(dir, "Hy4.1-flash-NVFP4.basalt", "hy4flash", "Hy4.1-flash")
	ds := v012Model(dir, "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt", "deepseek41", "DeepSeek-V4.1-Flash")
	qw := v012Model(dir, "Qwen4-35B-A3B-NVFP4.basalt", "qwen4exp", "Qwen4-35B-A3B")
	q36 := v012Model(dir, "Qwen3.6-35B-A3B-NVFP4.basalt", "qwen35moe", "Qwen3.6-35B-A3B")

	if !ge.SupportsNVFP4KV || ge.BestKV("nvfp4", false) != "nvfp4" {
		t.Errorf("gemma4 should support nvfp4 KV")
	}
	if !hy.SupportsNVFP4KV || hy.BestKV("auto", false) != "fp8" || hy.BestKV("int8", false) != "int8" || hy.BestKV("nvfp4", false) != "nvfp4" {
		t.Errorf("hy4flash KV mismatch: nvfp4=%v auto=%s int8=%s", hy.SupportsNVFP4KV, hy.BestKV("auto", false), hy.BestKV("int8", false))
	}
	if !ds.SupportsProfileSave || ds.SupportsAdaptive {
		t.Errorf("deepseek41 should set SupportsProfileSave=true and SupportsAdaptive=false")
	}

	app, tmp := fitTestApp(t, ds, qw, q36)
	dsForm := ServerConfigForm{
		SelectedModelPaths: []string{ds.Path},
		GPU:                "0",
		ModelOverrides:     map[string]ModelOverride{ds.FileName: {LearnProfile: true}},
	}
	cfg, err := app.buildConfigMap(dsForm, filepath.Join(tmp, "ds.json"))
	if err != nil {
		t.Fatal(err)
	}
	if eps, ok := cfg["models"].([]map[string]interface{})[0]["expert-profile-save"].(string); !ok || !strings.Contains(eps, "learned-") {
		t.Errorf("deepseek41 LearnProfile should write expert-profile-save, got %v", cfg["models"].([]map[string]interface{})[0]["expert-profile-save"])
	}

	for _, mode := range []string{"split", "tensor"} {
		qwForm := ServerConfigForm{SelectedModelPaths: []string{qw.Path}, GPU: "0,1", GPUMode: mode, Drafter: "dmtp"}
		cfg, err := app.buildConfigMap(qwForm, filepath.Join(tmp, "qw.json"))
		if err != nil {
			t.Fatal(err)
		}
		if _, has := cfg["models"].([]map[string]interface{})[0]["drafter"]; has {
			t.Errorf("dmtp must be dropped in gpu-mode %s", mode)
		}
		if notes := modelFitNotes(qw, qwForm); len(notes) == 0 || notes[0].Setting != "drafter" {
			t.Errorf("expected drafter fit note in gpu-mode %s, got %+v", mode, notes)
		}
	}

	args, err := buildBenchArgs(qw, BenchOptions{Community: true, Submitter: "tester", Notes: "cold run"}, ServerConfigForm{}, HardwareInfo{})
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(args, " ")
	if !strings.Contains(joined, "--notes cold run") {
		t.Errorf("expected --notes in bench args, got %v", args)
	}

	f := explainFailure([]string{"error: architecture qwen35moe not built in this binary"}, 78, 8080)
	if !strings.Contains(f.Title, "Qwen3.6-35B-A3B") {
		t.Errorf("expected Qwen3.6 deprecation failure message, got %+v", f)
	}

	pf := app.RunPreflightCheck(ServerConfigForm{SelectedModelPaths: []string{q36.Path}, Port: 8080})
	foundDep := false
	for _, it := range pf.Items {
		if strings.Contains(it.Title, "Qwen3.6-35B-A3B") {
			foundDep = true
		}
	}
	if !foundDep {
		t.Errorf("expected preflight deprecation warning for qwen35moe, got %+v", pf.Items)
	}
}

func TestV012CatalogHy41AndDeepSeekDedup(t *testing.T) {
	entries := []CatalogEntryRaw{
		{
			ID: "DeepSeek-V4.1-Flash", Name: "DeepSeek V4.1 Flash", Type: "moe",
			MaxContext: 1048576, Input: []string{"text", "image"}, MaxGPUs: 5, ExpertsInRAM: true,
			Pack: "https://huggingface.co/jesdga/DeepSeek-V4.1-Flash-1214-Basalt",
			Packs: []string{"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt"}, Guide: "deepseek41.md",
		},
		{
			ID: "Hy4.1-flash", Name: "Hy4.1-flash", Type: "moe",
			MaxContext: 1048576, Input: []string{"text", "image"}, MaxGPUs: 4, ExpertsInRAM: true,
			Pack: "https://huggingface.co/jesdga/Hy4.1-flash-Basalt",
			Packs: []string{"Hy4.1-flash-NVFP4.basalt"}, Guide: "hy41-flash.md",
		},
		{
			ID: "Qwen3.6-35B-A3B", Name: "Qwen3.6 35B A3B", Type: "moe",
			MaxContext: 262144, Input: []string{"text", "image", "video"}, MaxGPUs: 1, ExpertsInRAM: false,
			Pack: "https://huggingface.co/jesdga/Qwen3.6-35B-A3B-Basalt", Successor: "Qwen4-35B-A3B", Guide: "qwen36-35b-a3b.md",
		},
	}
	hw := HardwareInfo{GPU: GPUInfo{TotalMiB: 16384}, RAMTotalGB: 128}
	locals := []LocalModel{{FileName: "Hy4.1-Flash-STQ-4.000bpw-exp.basalt"}}
	items := (&App{}).buildCatalogFromEntries(entries, hw, locals)

	byID := map[string]CatalogItem{}
	for _, it := range items {
		byID[it.ID] = it
	}
	if _, dup := byID["DeepSeek-V4.1-Flash-1214"]; dup {
		t.Errorf("official v0.12.0 DeepSeek 1214 entry should not duplicate community DeepSeek-V4.1-Flash-1214")
	}
	if ds := byID["DeepSeek-V4.1-Flash"]; ds.DefaultFile != "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt" {
		t.Errorf("DeepSeek defaultFile = %q, want 1214", ds.DefaultFile)
	}
	if hy, ok := byID["Hy4.1-flash"]; !ok || hy.Installed {
		t.Errorf("Hy4.1-flash should be present and not marked installed by STQ file: %+v", hy)
	}
	if hys, ok := byID["Hy4.1-flash-STQ"]; !ok || !hys.Installed || hys.DefaultFile != "Hy4.1-Flash-STQ-4.000bpw-exp.basalt" || hys.SizeGB != 149.9 {
		t.Errorf("Hy4.1-flash-STQ mismatch: %+v", hys)
	}
	if q36 := byID["Qwen3.6-35B-A3B"]; q36.FitLevel != "no" || !strings.Contains(q36.FitText, "Qwen4-35B-A3B") {
		t.Errorf("Qwen3.6 should be marked deprecated with successor, got %+v", q36)
	}
}
