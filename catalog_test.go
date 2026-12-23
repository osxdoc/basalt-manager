package main

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRefreshCatalogOnlineUpdatesDiskAndInstalledState(t *testing.T) {
	tmp := t.TempDir()
	modelsDir := filepath.Join(tmp, "models")
	catDir := filepath.Join(tmp, "docs", "models")
	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(catDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "Qwen4-35B-A3B-NVFP4.basalt"), []byte("dummy"), 0644); err != nil {
		t.Fatal(err)
	}

	remoteJSON := `{"models":[
		{"id":"Qwen4-35B-A3B","name":"Qwen4 35B A3B","type":"moe","maxContext":1048576,"input":["text","image"],"maxGpus":8,"expertsInRam":true,"pack":"https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt","guide":"qwen4-35b-a3b.md"},
		{"id":"Future-Model-99B","name":"Future Model 99B","type":"moe","maxContext":262144,"input":["text"],"maxGpus":2,"expertsInRam":true,"pack":"https://huggingface.co/jesdga/Future-Model-99B-Basalt","guide":"future.md"}
	]}`

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(remoteJSON))
	}))
	defer srv.Close()

	origURL := catalogRemoteURL
	catalogRemoteURL = srv.URL
	defer func() { catalogRemoteURL = origURL }()

	a := &App{
		basaltDir: tmp,
		modelsDir: modelsDir,
		hwInfo: HardwareInfo{
			GPU:        GPUInfo{TotalMiB: 16384},
			RAMTotalGB: 64,
		},
	}

	res := a.RefreshCatalog()
	if !res.Online || res.Error != "" {
		t.Fatalf("expected online refresh without error, got online=%v err=%q", res.Online, res.Error)
	}
	if len(res.LocalModels) != 1 || res.LocalModels[0].FileName != "Qwen4-35B-A3B-NVFP4.basalt" {
		t.Fatalf("expected 1 local model, got %+v", res.LocalModels)
	}

	var sawFuture, sawQwenInstalled bool
	for _, item := range res.Catalog {
		if item.ID == "Future-Model-99B" {
			sawFuture = true
		}
		if item.ID == "Qwen4-35B-A3B" && item.Installed {
			sawQwenInstalled = true
		}
	}
	if !sawFuture {
		t.Fatalf("expected Future-Model-99B in refreshed catalog")
	}
	if !sawQwenInstalled {
		t.Fatalf("expected Qwen4-35B-A3B to be marked installed")
	}

	saved, err := os.ReadFile(filepath.Join(catDir, "models.json"))
	if err != nil {
		t.Fatalf("expected models.json written to disk: %v", err)
	}
	if !strings.Contains(string(saved), "Future-Model-99B") {
		t.Fatalf("saved models.json missing new entry")
	}
}

func TestRefreshCatalogFallsBackToLocalOnError(t *testing.T) {
	tmp := t.TempDir()
	modelsDir := filepath.Join(tmp, "models")
	catDir := filepath.Join(tmp, "docs", "models")
	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(catDir, 0755); err != nil {
		t.Fatal(err)
	}
	localJSON := `{"models":[{"id":"Local-Only-Model","name":"Local Only","type":"moe","maxContext":131072,"input":["text"],"maxGpus":1,"expertsInRam":true,"pack":"https://huggingface.co/jesdga/Local-Only-Basalt","guide":"local.md"}]}`
	catFile := filepath.Join(catDir, "models.json")
	if err := os.WriteFile(catFile, []byte(localJSON), 0644); err != nil {
		t.Fatal(err)
	}

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	origURL := catalogRemoteURL
	catalogRemoteURL = srv.URL
	defer func() { catalogRemoteURL = origURL }()

	a := &App{
		basaltDir: tmp,
		modelsDir: modelsDir,
		hwInfo: HardwareInfo{
			GPU:        GPUInfo{TotalMiB: 16384},
			RAMTotalGB: 64,
		},
	}

	res := a.RefreshCatalog()
	if res.Online {
		t.Fatalf("expected Online=false on HTTP 500")
	}
	if res.Error == "" {
		t.Fatalf("expected non-empty error on HTTP 500")
	}

	foundLocal := false
	for _, item := range res.Catalog {
		if item.ID == "Local-Only-Model" {
			foundLocal = true
		}
	}
	if !foundLocal {
		t.Fatalf("expected fallback to local models.json")
	}

	after, err := os.ReadFile(catFile)
	if err != nil || string(after) != localJSON {
		t.Fatalf("local models.json should remain untouched on error")
	}
}

func TestReloadLocalModelsPicksUpNewFiles(t *testing.T) {
	tmp := t.TempDir()
	modelsDir := filepath.Join(tmp, "models")
	if err := os.MkdirAll(modelsDir, 0755); err != nil {
		t.Fatal(err)
	}

	a := &App{
		basaltDir: tmp,
		modelsDir: modelsDir,
	}

	if got := a.ReloadLocalModels(); len(got) != 0 {
		t.Fatalf("expected 0 models initially, got %d", len(got))
	}
	if err := os.WriteFile(filepath.Join(modelsDir, "New-Model.basalt"), []byte("x"), 0644); err != nil {
		t.Fatal(err)
	}
	got := a.ReloadLocalModels()
	if len(got) != 1 || got[0].FileName != "New-Model.basalt" {
		t.Fatalf("expected New-Model.basalt after reload, got %+v", got)
	}
}

func TestNormalizeHFRepoInput(t *testing.T) {
	cases := map[string]string{
		"jesdga/Qwen4-35B-A3B-Basalt":                                                  "jesdga/Qwen4-35B-A3B-Basalt",
		"https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt":                           "jesdga/Qwen4-35B-A3B-Basalt",
		"https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt/blob/main/foo.basalt":      "jesdga/Qwen4-35B-A3B-Basalt",
		"https://huggingface.co/florian862-art/Qwen4-35B-A3B-STQ-Basalt.git":           "florian862-art/Qwen4-35B-A3B-STQ-Basalt",
		"qwen4":                                                                        "",
		"not a repo / id":                                                              "",
	}
	for in, want := range cases {
		if got := normalizeHFRepoInput(in); got != want {
			t.Errorf("normalizeHFRepoInput(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestSearchHFBasaltModelsAndFetchFiles(t *testing.T) {
	var seenSearch, seenSort string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api/models":
			seenSearch = r.URL.Query().Get("search")
			seenSort = r.URL.Query().Get("sort")
			_, _ = w.Write([]byte(`[
				{"id":"jesdga/Qwen4-35B-A3B-Basalt","downloads":1234,"likes":55,"lastModified":"2026-12-20T00:00:00Z","siblings":[{"rfilename":"README.md"},{"rfilename":"Qwen4-35B-A3B-NVFP4.basalt"},{"rfilename":"sub/Qwen4-MXFP8.basalt"}]},
				{"id":"someone/Basalt-Dataset-NoFiles","downloads":999,"likes":1,"siblings":[{"rfilename":"README.md"},{"rfilename":"weights.gguf"}]}
			]`))
		case r.URL.Path == "/api/models/jesdga/Qwen4-35B-A3B-Basalt/tree/main":
			_, _ = w.Write([]byte(`[
				{"type":"file","path":"README.md","size":1234},
				{"type":"file","path":"Qwen4-35B-A3B-NVFP4.basalt","size":130,"lfs":{"size":34384266513}},
				{"type":"file","path":"sub/Qwen4-MXFP8.basalt","size":61000000000}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origBase := hfAPIBase
	hfAPIBase = srv.URL
	defer func() { hfAPIBase = origBase }()

	tmp := t.TempDir()
	modelsDir := filepath.Join(tmp, "models")
	_ = os.MkdirAll(modelsDir, 0755)
	_ = os.WriteFile(filepath.Join(modelsDir, "Qwen4-35B-A3B-NVFP4.basalt"), []byte("x"), 0644)

	a := &App{
		modelsDir:   modelsDir,
		localModels: []LocalModel{{FileName: "Qwen4-35B-A3B-NVFP4.basalt"}},
	}

	repos, err := a.SearchHFBasaltModels("qwen4", "lastModified")
	if err != nil {
		t.Fatalf("SearchHFBasaltModels failed: %v", err)
	}
	if seenSearch != "qwen4 basalt" || seenSort != "lastModified" {
		t.Fatalf("unexpected query params: search=%q sort=%q", seenSearch, seenSort)
	}
	if len(repos) != 1 || repos[0].RepoID != "jesdga/Qwen4-35B-A3B-Basalt" || repos[0].BasaltCount != 2 {
		t.Fatalf("unexpected search results: %+v", repos)
	}

	files, err := a.FetchHFFiles("https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt")
	if err != nil {
		t.Fatalf("FetchHFFiles failed: %v", err)
	}
	if len(files) != 2 {
		t.Fatalf("expected 2 .basalt files, got %d", len(files))
	}
	if files[0].FileName != "Qwen4-35B-A3B-NVFP4.basalt" || files[0].SizeBytes != 34384266513 || !files[0].Installed {
		t.Fatalf("unexpected first file: %+v", files[0])
	}
	if files[1].Path != "sub/Qwen4-MXFP8.basalt" || files[1].Installed {
		t.Fatalf("unexpected second file: %+v", files[1])
	}
}

func TestMuseGlimmerSTQCatalog(t *testing.T) {
	entries := []CatalogEntryRaw{{ID: "Muse-Glimmer-1.5-30B", Name: "Muse Glimmer 1.5", Type: "dense", MaxContext: 1048576, Pack: "https://huggingface.co/jesdga/Muse-Glimmer-1.5-Basalt"}}
	for _, c := range []struct {
		vramMiB int
		file    string
		size    float64
		fit     string
	}{
		{8192, "Muse-Glimmer-1.5-30B-STQ-2.00bpw-Attn2.50.basalt", 11.7, "no"},
		{12288, "Muse-Glimmer-1.5-30B-STQ-2.00bpw-Attn2.50.basalt", 11.7, "ideal"},
		{16303, "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt", 13.3, "ideal"},
		{24576, "Muse-Glimmer-1.5-30B-STQ-3.50bpw-Attn4.00.basalt", 16.5, "ideal"},
	} {
		hw := HardwareInfo{GPU: GPUInfo{TotalMiB: c.vramMiB}, RAMTotalGB: 64}
		local := []LocalModel{{FileName: "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt"}}
		found := false
		for _, it := range (&App{}).buildCatalogFromEntries(entries, hw, local) {
			switch it.ID {
			case "Muse-Glimmer-1.5-30B-STQ":
				found = true
				if it.DefaultFile != c.file || it.SizeGB != c.size || it.FitLevel != c.fit || !it.Installed || it.RepoID != "florian862-art/Muse-Glimmer-1.5-30B-STQ-Basalt" {
					t.Errorf("%d MiB: %+v", c.vramMiB, it)
				}
			case "Muse-Glimmer-1.5-30B":
				if it.Installed {
					t.Error("the STQ pack is not the official one")
				}
			}
		}
		if !found {
			t.Error("Muse Glimmer STQ is missing")
		}
	}
}

func TestDrafterTooBig(t *testing.T) {
	plan := func(n int) *ModelPlanSummary {
		return &ModelPlanSummary{LargestContext: map[string]ContextLimitInfo{"int8": {Starts: n}}}
	}
	for _, c := range []struct {
		with, without *ModelPlanSummary
		want          bool
	}{
		{plan(16384), plan(262144), true},
		{nil, plan(131072), true}, // does not start with the drafter
		{plan(196608), plan(500000), false},
		{nil, nil, false}, // does not fit at all
	} {
		if got := drafterTooBig(c.with, c.without, "int8"); got != c.want {
			t.Errorf("%+v / %+v: %v", c.with, c.without, got)
		}
	}
}

func TestDrafterOffWhenTooBig(t *testing.T) {
	dir := t.TempDir()
	m := museModel(dir)
	m.DrafterTooBig = true
	m.PlanSummary = &ModelPlanSummary{LargestContext: map[string]ContextLimitInfo{"int8": {Starts: 200000}}}
	a := &App{basaltDir: dir, localModels: []LocalModel{m}, hwInfo: HardwareInfo{GPU: GPUInfo{TotalMiB: 16303}, RAMTotalGB: 64}}
	form := a.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{m.Path}, Port: 8080})
	cfg, err := a.buildConfigMap(form, filepath.Join(dir, "configs", "x.json"))
	if err != nil {
		t.Fatal(err)
	}
	e := cfg["models"].([]map[string]interface{})[0]
	if e["spec"] != 0 || e["max-context"] != 131072 || e["max-running"] != nil {
		t.Errorf("got spec %v, context %v, slots %v", e["spec"], e["max-context"], e["max-running"])
	}
	if form := a.autoForm(ServerConfigForm{Preset: autoPreset, SelectedModelPaths: []string{m.Path}, GPU: "0,1"}); form.Drafter != "auto" {
		t.Error("two cards have room for the drafter")
	}
}
