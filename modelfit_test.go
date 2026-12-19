package main

import (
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
