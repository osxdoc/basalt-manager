package main

import (
	"os"
	"path/filepath"
	"testing"
)

func museModel(dir string) LocalModel {
	m := LocalModel{Path: filepath.Join(dir, "Muse-Glimmer-1.5-30B-NVFP4.basalt"), FileName: "Muse-Glimmer-1.5-30B-NVFP4.basalt", Arch: "museglimmer", ModelName: "Muse-Glimmer-1.5-30B"}
	m.ComputeCapabilities()
	return m
}

func TestMuseGlimmerConfig(t *testing.T) {
	dir := t.TempDir()
	m := museModel(dir)
	if m.MaxContextCap != 1048576 || !m.SupportsVision || !m.SupportsMultiSlot || m.SupportsPLE || m.SupportsDrafterChoice {
		t.Fatalf("capabilities: %+v", m)
	}
	if kv := m.BestKV("auto", false); kv != "int8" {
		t.Errorf("auto kv = %s", kv)
	}
	if kv := m.BestKV("nvfp4", false); kv != "nvfp4" {
		t.Errorf("kv nvfp4 = %s", kv)
	}
	a := &App{basaltDir: dir, localModels: []LocalModel{m}}
	cfg, err := a.buildConfigMap(ServerConfigForm{
		SelectedModelPaths: []string{m.Path}, MaxContext: 1048576, Slots: 4, KV: "nvfp4",
		Vision: "cpu", GPU: "0,1", GPUMode: "peer", Port: 8080,
	}, filepath.Join(dir, "configs", "x.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	for k, want := range map[string]interface{}{"kv": "nvfp4", "vision": "dynamic", "gpu-mode": "split", "max-context": 1048576, "max-running": 4} {
		if e[k] != want {
			t.Errorf("%s = %v, want %v", k, e[k], want)
		}
	}
}

func TestMuseGlimmerCatalog(t *testing.T) {
	dir := t.TempDir()
	docs := filepath.Join(dir, "docs", "models")
	if err := os.MkdirAll(docs, 0755); err != nil {
		t.Fatal(err)
	}
	// v0.10.0 ships this entry without a pack
	js := `{"models":[{"id":"Muse-Glimmer-1.5-30B","name":"Muse Glimmer 1.5","type":"dense","maxContext":1048576,"input":["text"],"maxGpus":1,"expertsInRam":false,"pack":null,"guide":"museglimmer.md"}]}`
	if err := os.WriteFile(filepath.Join(docs, "models.json"), []byte(js), 0644); err != nil {
		t.Fatal(err)
	}
	a := &App{basaltDir: dir, hwInfo: HardwareInfo{RAMTotalGB: 61}}
	a.hwInfo.GPU.TotalMiB = 16303
	for _, c := range a.LoadCatalog() {
		if c.ID != "Muse-Glimmer-1.5-30B" {
			continue
		}
		if c.RepoID != "jesdga/Muse-Glimmer-1.5-Basalt" || c.DefaultFile == "" || c.FitLevel != "no" {
			t.Errorf("entry on a 16 GB card: %+v", c)
		}
		return
	}
	t.Fatal("Muse Glimmer is missing from the catalog")
}

func TestNarrowPromptWarning(t *testing.T) {
	if !isNarrowPromptWarning("[server] mistral5: no room for prompt buffers and staging, reading in decode windows") {
		t.Error("v0.10.0 warning not recognised")
	}
	if isNarrowPromptWarning("prompt path: 782 MiB short after 0 lends (472 experts a layer off the card)") {
		t.Error("the shortfall line is handled elsewhere")
	}
}

func TestForgetLearnedExpertCache(t *testing.T) {
	a := &App{stateFile: filepath.Join(t.TempDir(), "s.json")}
	a.state.FitOverrides = map[string]map[string]interface{}{
		"a.basalt": {"expert-cache": 870, "ram-reserve-mib": 2048},
		"b.basalt": {"expert-cache": 870},
	}
	a.forgetLearnedExpertCache("a.basalt")
	a.forgetLearnedExpertCache("b.basalt")
	if _, ok := learnedExpertCacheFor(a.state.FitOverrides, "a.basalt"); ok {
		t.Error("limit still stored")
	}
	if r, ok := fitRAMReserveFor(a.state.FitOverrides, "a.basalt"); !ok || r != 2048 {
		t.Error("the other values must stay")
	}
	if _, ok := a.state.FitOverrides["b.basalt"]; ok {
		t.Error("empty entry left behind")
	}
}
