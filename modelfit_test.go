package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func fitTestApp(t *testing.T, models ...LocalModel) (*App, string) {
	t.Helper()
	tmp := t.TempDir()
	app := &App{
		basaltDir:   tmp,
		localModels: models,
	}
	return app, tmp
}

func mistralModel(dir string) LocalModel {
	m := LocalModel{
		Path:      filepath.Join(dir, "models", "Mistral-5-Nano-Preview-MXFP4.basalt"),
		FileName:  "Mistral-5-Nano-Preview-MXFP4.basalt",
		SizeGB:    20,
		Arch:      "mistral5",
		ModelName: "Mistral-5-Nano",
	}
	m.ComputeCapabilities()
	return m
}

func qwenModel(dir string) LocalModel {
	m := LocalModel{
		Path:      filepath.Join(dir, "models", "Qwen4-35B-A3B-NVFP4.basalt"),
		FileName:  "Qwen4-35B-A3B-NVFP4.basalt",
		SizeGB:    34.4,
		Arch:      "qwen4exp",
		ModelName: "Qwen4-35B-A3B",
	}
	m.ComputeCapabilities()
	return m
}

func TestKVPoolDroppedForMistral5(t *testing.T) {
	dir := t.TempDir()
	mis, qw := mistralModel(dir), qwenModel(dir)
	app, tmp := fitTestApp(t, mis, qw)

	for _, kv := range []string{"full", "300k", "off"} {
		form := ServerConfigForm{
			SelectedModelPaths: []string{mis.Path, qw.Path},
			GPU:                "0",
			KVPool:             kv,
			Slots:              4,
		}
		cfg, err := app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
		if err != nil {
			t.Fatalf("buildConfigMap: %v", err)
		}
		models := cfg["models"].([]map[string]interface{})
		for _, e := range models {
			_, has := e["kv-pool"]
			isMistral := strings.Contains(e["alias"].(string), "Mistral")
			if isMistral && has {
				t.Errorf("kv-pool=%s: Mistral entry must not carry kv-pool, got %v", kv, e["kv-pool"])
			}
			if !isMistral && !has {
				t.Errorf("kv-pool=%s: Qwen entry should keep kv-pool", kv)
			}
		}
		notes := modelFitNotes(mis, form)
		if len(notes) != 1 || notes[0].Setting != "kv-pool" {
			t.Errorf("kv-pool=%s: expected one kv-pool note for Mistral, got %+v", kv, notes)
		}
		if n := modelFitNotes(qw, form); len(n) != 0 {
			t.Errorf("kv-pool=%s: expected no notes for Qwen, got %+v", kv, n)
		}
	}
}

func TestKVPoolDefaultGivesNoNote(t *testing.T) {
	mis := mistralModel(t.TempDir())
	for _, kv := range []string{"", "on", "auto"} {
		if n := modelFitNotes(mis, ServerConfigForm{GPU: "0", KVPool: kv}); len(n) != 0 {
			t.Errorf("kv-pool=%q: expected no notes, got %+v", kv, n)
		}
	}
}

func TestMistral5SplitBecomesPeerAndVisionDynamic(t *testing.T) {
	mis := mistralModel(t.TempDir())
	app, tmp := fitTestApp(t, mis)
	form := ServerConfigForm{
		SelectedModelPaths: []string{mis.Path},
		GPU:                "0,1",
		GPUMode:            "split",
		Vision:             "cpu",
	}
	cfg, err := app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatalf("buildConfigMap: %v", err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["gpu-mode"] != "peer" {
		t.Errorf("expected gpu-mode=peer, got %v", e["gpu-mode"])
	}
	if e["vision"] != "dynamic" {
		t.Errorf("expected vision=dynamic, got %v", e["vision"])
	}
	if n := modelFitNotes(mis, form); len(n) != 2 {
		t.Errorf("expected gpu-mode and vision notes, got %+v", n)
	}
}

func TestIsKVFloorFitError(t *testing.T) {
	if !isKVFloorFitError("mistral5: --kv-pool N|full: the pool holds one conversation; no floor") {
		t.Error("expected kv-pool error to match")
	}
	if isKVFloorFitError("model file not found") {
		t.Error("unrelated error must not match")
	}
}

func TestTensorMode(t *testing.T) {
	dir := t.TempDir()
	mis, qw := mistralModel(dir), qwenModel(dir)
	muse := LocalModel{Path: filepath.Join(dir, "models", "Muse.basalt"), FileName: "Muse.basalt", Arch: "museglimmer", ModelName: "Muse"}
	muse.ComputeCapabilities()
	app, tmp := fitTestApp(t, mis, qw, muse)
	form := ServerConfigForm{
		SelectedModelPaths: []string{mis.Path, qw.Path, muse.Path},
		GPU:                "0,1", GPUMode: "tensor", Vision: "dynamic", Slots: 4,
	}
	cfg, err := app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})
	if e[0]["gpu-mode"] != "tensor" || e[0]["vision"] != "dynamic" || e[0]["max-running"] != nil {
		t.Errorf("Mistral in tensor mode supports vision=dynamic and takes one slot, got %+v", e[0])
	}
	if e[1]["gpu-mode"] != "tensor" || e[1]["vision"] != "dynamic" || e[1]["max-running"] != 4 {
		t.Errorf("Qwen4 keeps vision and slots in tensor mode, got %+v", e[1])
	}
	if e[2]["gpu-mode"] != "split" {
		t.Errorf("a model without tensor mode falls back, got %+v", e[2])
	}
	if n := modelFitNotes(mis, form); len(n) != 1 || n[0].Setting != "max-running" {
		t.Errorf("expected only max-running note, got %+v", n)
	}
	form.GPU = "0" // one card: the mode is not written and limits nothing
	cfg, _ = app.buildConfigMap(form, filepath.Join(tmp, "c.json"))
	if e := cfg["models"].([]map[string]interface{})[0]; e["vision"] != "dynamic" || e["gpu-mode"] != nil {
		t.Errorf("one card must keep vision, got %+v", e)
	}
}

func TestKVDiskOnlyWhereAccepted(t *testing.T) {
	dir := t.TempDir()
	mis, qw := mistralModel(dir), qwenModel(dir)
	app, tmp := fitTestApp(t, mis, qw)
	ok := ServerConfigForm{SelectedModelPaths: []string{qw.Path}, GPU: "0", KV: "int8", KVDisk: "D:/kv", KVResident: "20480", Slots: 1, CacheRAMMiB: 8192}
	cfg, err := app.buildConfigMap(ok, filepath.Join(tmp, "c.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["kv-disk"] != "D:/kv" || e["conversation-cache-mib"] != 0 || e["conversation-cache-disk-mib"] != 0 {
		t.Errorf("expected kv-disk without conversation parking, got %+v", e)
	}
	fp16 := ok
	fp16.KV = "fp16"
	if d, n := kvDiskFor(qw, fp16); d != "D:/kv" || n != "" {
		t.Errorf("fp16: kv-disk should be accepted in v0.12.0, got %q %q", d, n)
	}
	few, slots, kv := ok, ok, ok
	few.KVResident, slots.Slots, kv.KV = "4096", 4, "nvfp4"
	for name, f := range map[string]ServerConfigForm{"kv-resident": few, "slots": slots, "kv": kv} {
		if d, n := kvDiskFor(qw, f); d != "" || n == "" {
			t.Errorf("%s: kv-disk must be left out with a note, got %q %q", name, d, n)
		}
	}
	if d, n := kvDiskFor(mis, ok); d != "" || n == "" {
		t.Errorf("Mistral takes no kv-disk, got %q %q", d, n)
	}
}

func TestConsoleEditsAreKept(t *testing.T) {
	app, tmp := fitTestApp(t)
	cfg := filepath.Join(tmp, "gui_active.json")
	kept := func() []string { f, _ := filepath.Glob(filepath.Join(tmp, "web-console-*.json")); return f }
	if err := os.WriteFile(cfg, []byte("{}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	app.keepConsoleEdits(cfg) // nothing known about the file yet
	app.state.ActiveConfigSHA = configSHA([]byte("{}\n"))
	app.keepConsoleEdits(cfg) // unchanged
	if len(kept()) != 0 {
		t.Fatalf("no copy expected, got %v", kept())
	}
	if err := os.WriteFile(cfg, []byte("{\"version\":2}\n"), 0644); err != nil {
		t.Fatal(err)
	}
	app.keepConsoleEdits(cfg)
	if f := kept(); len(f) != 1 {
		t.Fatalf("expected one copy, got %v", f)
	} else if b, _ := os.ReadFile(f[0]); string(b) != "{\"version\":2}\n" {
		t.Errorf("copy differs: %q", b)
	}
}

func TestPageFileFailure(t *testing.T) {
	f := explainFailure([]string{"RAM load check: 900 MiB available", "error: commit charge used up while loading; make the page file larger"}, 1, 8080)
	if !strings.Contains(f.Title, "page file") {
		t.Errorf("expected the page file to be named, got %+v", f)
	}
}
