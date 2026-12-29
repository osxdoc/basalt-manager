package main

import (
	"context"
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

func TestCountBasaltVersionsAndMultiPartAnnotation(t *testing.T) {
	paths := []string{
		"DeepSeek-V4.1-Flash-1214-01.basalt",
		"DeepSeek-V4.1-Flash-1214-02.basalt",
		"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt",
		"README.md",
	}
	if got := countBasaltVersions(paths); got != 2 {
		t.Fatalf("expected 2 versions for 2-part + 1 standalone, got %d", got)
	}
	if got := countBasaltVersions([]string{"Solo-Model-01.basalt"}); got != 1 {
		t.Fatalf("expected 1 version for lone -01.basalt, got %d", got)
	}
	if got := countBasaltVersions([]string{"A.basalt", "B.basalt", "C.basalt"}); got != 3 {
		t.Fatalf("expected 3 versions for 3 standalone files, got %d", got)
	}

	files := []HFFile{
		{Path: "DeepSeek-V4.1-Flash-1214-01.basalt", FileName: "DeepSeek-V4.1-Flash-1214-01.basalt", SizeBytes: 288_792_511_757},
		{Path: "DeepSeek-V4.1-Flash-1214-02.basalt", FileName: "DeepSeek-V4.1-Flash-1214-02.basalt", SizeBytes: 221_954_725_700},
		{Path: "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt", FileName: "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt", SizeBytes: 259_957_052_610},
		{Path: "Lone-Pack-01.basalt", FileName: "Lone-Pack-01.basalt", SizeBytes: 15_000_000_000},
	}
	minB, maxB, verCount, label := annotateAndSummarizeHFFiles(files)
	if verCount != 3 {
		t.Fatalf("expected 3 logical versions, got %d", verCount)
	}
	wantGroup := int64(288_792_511_757 + 221_954_725_700)
	if files[0].PartNum != 1 || files[0].PartsCount != 2 || files[0].GroupSizeBytes != wantGroup {
		t.Fatalf("unexpected part 1 metadata: %+v", files[0])
	}
	if files[1].PartNum != 2 || files[1].PartsCount != 2 || files[1].GroupSizeBytes != wantGroup {
		t.Fatalf("unexpected part 2 metadata: %+v", files[1])
	}
	if files[2].PartsCount != 0 || files[3].PartsCount != 0 {
		t.Fatalf("standalone or lone -01 file should not be grouped: %+v / %+v", files[2], files[3])
	}
	if minB != 15_000_000_000 || maxB != wantGroup {
		t.Fatalf("unexpected size range: min=%d max=%d wantMax=%d", minB, maxB, wantGroup)
	}
	if label != "15.0 – 510.7 GB" {
		t.Fatalf("unexpected label: %q", label)
	}
}

func TestFormatSizeRange(t *testing.T) {
	cases := []struct {
		min, max int64
		want     string
	}{
		{0, 0, ""},
		{34_400_000_000, 0, "34.40 GB"},
		{34_400_000_000, 34_400_000_000, "34.40 GB"},
		{34_400_000_000, 61_900_000_000, "34.4 – 61.9 GB"},
		{34_410_000_000, 34_440_000_000, "34.41 – 34.44 GB"},
		{500_000_000, 2_500_000_000, "500.0 MB – 2.50 GB"},
	}
	for _, c := range cases {
		if got := formatSizeRange(c.min, c.max); got != c.want {
			t.Errorf("formatSizeRange(%d, %d) = %q, want %q", c.min, c.max, got, c.want)
		}
	}
}

func TestSearchHFBasaltModelsVersionCountAndCachedSizes(t *testing.T) {
	treeHits := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/api/models":
			_, _ = w.Write([]byte(`[
				{"id":"jesdga/DeepSeek-V4.1-Flash-1214-Basalt","downloads":500,"likes":10,"lastModified":"2026-12-18T00:00:00Z","siblings":[
					{"rfilename":"DeepSeek-V4.1-Flash-1214-01.basalt"},
					{"rfilename":"DeepSeek-V4.1-Flash-1214-02.basalt"},
					{"rfilename":"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt"}
				]}
			]`))
		case "/api/models/jesdga/DeepSeek-V4.1-Flash-1214-Basalt/tree/main":
			treeHits++
			_, _ = w.Write([]byte(`[
				{"type":"file","path":"DeepSeek-V4.1-Flash-1214-01.basalt","size":130,"lfs":{"size":288792511757}},
				{"type":"file","path":"DeepSeek-V4.1-Flash-1214-02.basalt","size":130,"lfs":{"size":221954725700}},
				{"type":"file","path":"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt","size":130,"lfs":{"size":259957052610}}
			]`))
		default:
			w.WriteHeader(http.StatusNotFound)
		}
	}))
	defer srv.Close()

	origBase := hfAPIBase
	hfAPIBase = srv.URL
	defer func() { hfAPIBase = origBase }()

	a := &App{}
	repos, err := a.SearchHFBasaltModels("deepseek", "downloads")
	if err != nil {
		t.Fatal(err)
	}
	if len(repos) != 1 || repos[0].BasaltCount != 3 || repos[0].VersionCount != 2 {
		t.Fatalf("unexpected initial search summary: %+v", repos)
	}
	if repos[0].MinSizeBytes != 0 || repos[0].SizeLabel != "" {
		t.Fatalf("expected uncached repo to have empty size initially, got %+v", repos[0])
	}

	upd, err := a.fetchHFRepoSizeUpdate(context.Background(), "jesdga/DeepSeek-V4.1-Flash-1214-Basalt")
	if err != nil {
		t.Fatal(err)
	}
	if upd.VersionCount != 2 || upd.MinSizeBytes != 259_957_052_610 || upd.MaxSizeBytes != 288_792_511_757+221_954_725_700 {
		t.Fatalf("unexpected repo size update: %+v", upd)
	}
	if treeHits != 1 {
		t.Fatalf("expected 1 tree fetch, got %d", treeHits)
	}

	// Second FetchHFFiles and SearchHFBasaltModels should both hit the cache.
	files, err := a.FetchHFFiles("jesdga/DeepSeek-V4.1-Flash-1214-Basalt")
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 3 || treeHits != 1 {
		t.Fatalf("expected cached FetchHFFiles with 1 tree hit, got len=%d hits=%d", len(files), treeHits)
	}
	repos2, err := a.SearchHFBasaltModels("deepseek", "downloads")
	if err != nil {
		t.Fatal(err)
	}
	if repos2[0].MinSizeBytes != 259_957_052_610 || repos2[0].MaxSizeBytes != 288_792_511_757+221_954_725_700 || repos2[0].SizeLabel != "260.0 – 510.7 GB" {
		t.Fatalf("expected cached sizes in search result, got %+v", repos2[0])
	}
}

func TestCatalogItemVersionCountFromPacks(t *testing.T) {
	entries := []CatalogEntryRaw{
		{
			ID:         "Qwen4-35B-A3B",
			Name:       "Qwen4 35B A3B",
			Type:       "moe",
			MaxContext: 1048576,
			Pack:       "https://huggingface.co/jesdga/Qwen4-35B-A3B-Basalt",
			Packs:      []string{"Qwen4-35B-A3B-NVFP4.basalt", "Qwen4-35B-A3B-MXFP8.basalt"},
		},
		{
			ID:         "Gemma-4-12B",
			Name:       "Gemma 4 12B",
			Type:       "dense",
			MaxContext: 262144,
			Pack:       "https://huggingface.co/jesdga/Gemma-4-Basalt",
		},
	}
	items := (&App{}).buildCatalogFromEntries(entries, HardwareInfo{GPU: GPUInfo{TotalMiB: 16384}, RAMTotalGB: 64}, nil)
	got := map[string]int{}
	for _, it := range items {
		got[it.ID] = it.VersionCount
	}
	if got["Qwen4-35B-A3B"] != 2 {
		t.Errorf("Qwen4-35B-A3B VersionCount = %d, want 2", got["Qwen4-35B-A3B"])
	}
	if got["Qwen4-35B-A3B-STQ"] != 5 {
		t.Errorf("Qwen4-35B-A3B-STQ VersionCount = %d, want 5", got["Qwen4-35B-A3B-STQ"])
	}
	if got["DeepSeek-V4.1-Flash-1214"] != 2 {
		t.Errorf("DeepSeek-V4.1-Flash-1214 VersionCount = %d, want 2 (1 standalone + 1 two-part)", got["DeepSeek-V4.1-Flash-1214"])
	}
	if got["Gemma-4-12B"] != 1 {
		t.Errorf("Gemma-4-12B VersionCount = %d, want 1 (fallback to defaultFile)", got["Gemma-4-12B"])
	}
}
