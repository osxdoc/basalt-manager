package main

import (
	"archive/zip"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestIsSemverNewer(t *testing.T) {
	cases := []struct {
		cand, cur string
		want      bool
	}{
		{"v0.8.0", "v0.7.2", true},
		{"v0.7.3", "v0.7.2", true},
		{"v0.7.2", "v0.7.2", false},
		{"v0.7.1", "v0.7.2", false},
		{"v1.0.0", "basalt 0.7.2 (windows-x64)", true},
	}
	for _, tc := range cases {
		if got := isSemverNewer(tc.cand, tc.cur); got != tc.want {
			t.Errorf("isSemverNewer(%q, %q) = %v, want %v", tc.cand, tc.cur, got, tc.want)
		}
	}
}

func TestParseProbeSuggestions(t *testing.T) {
	line := "  suggested: --pool-workers 4 --prefill-cpu-share 0.35 --adapt-every 12 --adapt-swaps 2 --adapt-decay 0.85"
	got := parseProbeSuggestions(line)
	if got["pool-workers"] != 4 {
		t.Fatalf("expected pool-workers=4, got %v", got["pool-workers"])
	}
	if got["prefill-cpu-share"] != 0.35 {
		t.Fatalf("expected prefill-cpu-share=0.35, got %v", got["prefill-cpu-share"])
	}
	if got["adapt-every"] != 12 || got["adapt-swaps"] != 2 || got["adapt-decay"] != 0.85 {
		t.Fatalf("unexpected adapt values: %+v", got)
	}
}

func TestBuildConfigMap(t *testing.T) {
	tmp := t.TempDir()
	modelPath := filepath.Join(tmp, "models", "Qwen4-35B-A3B-NVFP4.basalt")
	lm := LocalModel{
		Path:      modelPath,
		FileName:  "Qwen4-35B-A3B-NVFP4.basalt",
		SizeGB:    34.4,
		Arch:      "qwen4exp",
		ModelName: "Qwen4-35B-A3B",
	}
	lm.ComputeCapabilities()

	app := &App{
		basaltDir:   tmp,
		modelsDir:   filepath.Join(tmp, "models"),
		localModels: []LocalModel{lm},
		state: AppState{
			ProbeOverrides: map[string]map[string]interface{}{
				"Qwen4-35B-A3B-NVFP4.basalt": {"pool-workers": 4},
			},
		},
	}

	form := ServerConfigForm{
		SelectedModelPaths: []string{modelPath},
		Preset:             "coding",
		MaxContext:         262144,
		KV:                 "auto",
		Slots:              4,
		Vision:             "dynamic",
		PLE:                "ram",
		Drafter:            "auto",
		VRAMReserveMiB:     768,
		RAMReserveMiB:      4096,
		CacheRAMMiB:        8192,
		CacheDiskMiB:       32768,
		Port:               8080,
		LAN:                true,
	}

	cfgPath := filepath.Join(tmp, "basalt_config.json")
	cfg, err := app.buildConfigMap(form, cfgPath)
	if err != nil {
		t.Fatalf("buildConfigMap failed: %v", err)
	}
	if cfg["version"] != 2 {
		t.Fatalf("expected version 2, got %v", cfg["version"])
	}
	models := cfg["models"].([]map[string]interface{})
	if len(models) != 1 {
		t.Fatalf("expected 1 model, got %d", len(models))
	}
	m0 := models[0]
	if m0["model"] != "models/Qwen4-35B-A3B-NVFP4.basalt" {
		t.Errorf("unexpected relative model path: %v", m0["model"])
	}
	if m0["kv"] != "int8" {
		t.Errorf("expected kv=int8, got %v", m0["kv"])
	}
	if m0["pool-workers"] != 4 {
		t.Errorf("expected probe override pool-workers=4, got %v", m0["pool-workers"])
	}
	if m0["ple-io"] != "ram" {
		t.Errorf("expected ple-io=ram, got %v", m0["ple-io"])
	}

	// Verify auto PLE + stall-seconds for Flash-Next and Hy4-flash on 64 GB RAM
	fnPath := filepath.Join(tmp, "models", "Qwen3.8-FN-UD-IQ3_XXS.basalt")
	fnModel := LocalModel{
		Path:      fnPath,
		FileName:  "Qwen3.8-FN-UD-IQ3_XXS.basalt",
		SizeGB:    87.6,
		Arch:      "qwen4exp",
		ModelName: "Qwen3.8-Flash-Next",
	}
	fnModel.ComputeCapabilities()
	hyPath := filepath.Join(tmp, "models", "Hy4-flash-NVFP4.basalt")
	hyModel := LocalModel{
		Path:      hyPath,
		FileName:  "Hy4-flash-NVFP4.basalt",
		SizeGB:    158.7,
		Arch:      "hy4flash",
		ModelName: "Hy4-flash",
	}
	hyModel.ComputeCapabilities()
	app.localModels = []LocalModel{lm, fnModel, hyModel}
	app.hwInfo = HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 16303},
		RAMTotalGB: 61.4,
	}
	formAuto := form
	formAuto.SelectedModelPaths = []string{modelPath, fnPath, hyPath}
	formAuto.PLE = "auto"
	cfgAuto, err := app.buildConfigMap(formAuto, cfgPath)
	if err != nil {
		t.Fatalf("buildConfigMap auto failed: %v", err)
	}
	ms := cfgAuto["models"].([]map[string]interface{})
	if ms[0]["ple-io"] != "ram" {
		t.Errorf("Qwen4-35B-A3B auto ple-io = %v, want ram", ms[0]["ple-io"])
	}
	if _, hasPLE := ms[1]["ple-io"]; hasPLE {
		t.Errorf("Qwen3.8-Flash-Next should not emit ple-io")
	}
	if ms[1]["stall-seconds"] != 180 {
		t.Errorf("Qwen3.8-Flash-Next stall-seconds = %v, want 180", ms[1]["stall-seconds"])
	}
	if ms[2]["ple-io"] != "direct" {
		t.Errorf("Hy4-flash on 64 GB auto ple-io = %v, want direct", ms[2]["ple-io"])
	}
}

func TestHardwareFitRecommendations(t *testing.T) {
	app := &App{}
	hw16x64 := HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 16303},
		RAMTotalGB: 61.4, // typical Windows 64 GB usable GiB
	}
	cases16x64 := []struct {
		entry    CatalogEntryRaw
		wantLvl  string
		wantFile string
	}{
		{CatalogEntryRaw{ID: "Qwen4-35B-A3B", ExpertsInRAM: true}, "ideal", "Qwen4-35B-A3B-NVFP4.basalt"},
		{CatalogEntryRaw{ID: "Qwen3.8-Flash-Next", ExpertsInRAM: true}, "ideal", "Qwen3.8-FN-UD-IQ3_XXS.basalt"},
		{CatalogEntryRaw{ID: "Gemma-4-26B-A4B", ExpertsInRAM: true}, "ideal", "Gemma-4-26B-A4B-it-NVFP4-F8.basalt"},
		{CatalogEntryRaw{ID: "Inkling-2-Mini", ExpertsInRAM: true}, "ideal", "Inkling-2-Mini-NVFP4-MX8.basalt"},
		{CatalogEntryRaw{ID: "Gemma-4-12B", ExpertsInRAM: false}, "ideal", "Gemma-4-12B-it-F8.basalt"},
		{CatalogEntryRaw{ID: "Qwen3.8-27B", ExpertsInRAM: false}, "no", "Qwen3.8-27B-QUASAR-NVFP4.basalt"},
		{CatalogEntryRaw{ID: "Qwen3.6-35B-A3B", ExpertsInRAM: false}, "no", "Qwen3.6-35B-A3B-NVFP4.basalt"},
		{CatalogEntryRaw{ID: "Gemma-4-31B", ExpertsInRAM: false}, "no", "Gemma-4-31B-it-NVFP4-F8.basalt"},
		{CatalogEntryRaw{ID: "Hy4-flash", ExpertsInRAM: true}, "hard", "Hy4-flash-NVFP4.basalt"},
		{CatalogEntryRaw{ID: "GLM-5.3-Flash", ExpertsInRAM: true}, "hard", ""},
		{CatalogEntryRaw{ID: "DeepSeek-V4.1-Flash-1214", ExpertsInRAM: true}, "hard", "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt"},
		{CatalogEntryRaw{ID: "DeepSeek-V4.1-Flash", ExpertsInRAM: true}, "hard", "DeepSeek-V4.1-Flash-1017-UD-IQ1_M.basalt"},
		{CatalogEntryRaw{ID: "DeepSeek-V4.1-Flash-1017-STQ", ExpertsInRAM: true}, "hard", "DeepSeek-V4.1-Flash-1017-STQ-1.75bpw-Q8Trunk.basalt"},
		{CatalogEntryRaw{ID: "ERNIE-5.5-Flash", ExpertsInRAM: true}, "no", "ERNIE-5.5-Flash-Preview-MXFP4.basalt"},
	}
	for _, tc := range cases16x64 {
		txt, lvl := app.hardwareFitFor(tc.entry, hw16x64)
		if lvl != tc.wantLvl {
			t.Errorf("16GB+64GB %s: got level %q (%q), want %q", tc.entry.ID, lvl, txt, tc.wantLvl)
		}
		gotFile := recommendedDefaultFile(tc.entry.ID, catalogHints[tc.entry.ID], hw16x64)
		if gotFile != tc.wantFile {
			t.Errorf("16GB+64GB %s defaultFile: got %q, want %q", tc.entry.ID, gotFile, tc.wantFile)
		}
	}

	// Verify 32 GB VRAM + 128 GB RAM upgrades Flash-Next to NVFP4-DQ6_K and unlocks 27B/31B
	hw32x128 := HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 32607},
		RAMTotalGB: 121.0,
	}
	if _, lvl := app.hardwareFitFor(CatalogEntryRaw{ID: "Qwen3.8-27B", ExpertsInRAM: false}, hw32x128); lvl != "ideal" {
		t.Errorf("32GB+128GB Qwen3.8-27B expected ideal, got %q", lvl)
	}
	if f := recommendedDefaultFile("Qwen3.8-Flash-Next", catalogHints["Qwen3.8-Flash-Next"], hw32x128); f != "Qwen3.8-FN-NVFP4-DQ6_K.basalt" {
		t.Errorf("32GB+128GB Flash-Next defaultFile = %q, want NVFP4-DQ6_K", f)
	}
}

func TestProtectedToolsMergeAndUnzipSafe(t *testing.T) {
	tmp := t.TempDir()
	srcTools := filepath.Join(tmp, "src_tools")
	dstTools := filepath.Join(tmp, "dst_tools")
	_ = os.MkdirAll(srcTools, 0755)
	_ = os.MkdirAll(dstTools, 0755)

	_ = os.WriteFile(filepath.Join(srcTools, "download_model.py"), []byte("NEW"), 0644)
	_ = os.WriteFile(filepath.Join(srcTools, "tokenizer.py"), []byte("NEW_TOK"), 0644)
	_ = os.WriteFile(filepath.Join(dstTools, "download_model.py"), []byte("USER_KEPT"), 0644)

	if err := copyDirMerge(srcTools, dstTools, basaltProtectedToolFiles); err != nil {
		t.Fatalf("copyDirMerge failed: %v", err)
	}

	gotDL, _ := os.ReadFile(filepath.Join(dstTools, "download_model.py"))
	if string(gotDL) != "USER_KEPT" {
		t.Fatalf("protected download_model.py was overwritten: %q", string(gotDL))
	}
	gotTok, _ := os.ReadFile(filepath.Join(dstTools, "tokenizer.py"))
	if string(gotTok) != "NEW_TOK" {
		t.Fatalf("tokenizer.py was not updated: %q", string(gotTok))
	}

	// Test unzipSafe rejects path traversal
	badZip := filepath.Join(tmp, "bad.zip")
	f, _ := os.Create(badZip)
	zw := zip.NewWriter(f)
	w, _ := zw.Create("../escape.txt")
	_, _ = w.Write([]byte("evil"))
	_ = zw.Close()
	_ = f.Close()

	if err := unzipSafe(badZip, filepath.Join(tmp, "out")); err == nil {
		t.Fatalf("expected unzipSafe to reject zip-slip path")
	}
}

func TestRealWorkspaceCatalogAndHardware(t *testing.T) {
	parent := filepath.Dir(".")
	absParent, _ := filepath.Abs(filepath.Join(parent, ".."))
	if !fileExists(filepath.Join(absParent, "docs", "models", "models.json")) {
		t.Skip("workspace models.json not found in parent dir")
	}
	hw := collectHardwareInfo()
	if hw.RAMTotalGB <= 0 {
		t.Errorf("expected positive system RAM, got %v", hw.RAMTotalGB)
	}
	app := &App{
		basaltDir: absParent,
		modelsDir: filepath.Join(absParent, "models"),
		hwInfo:    hw,
	}
	ver := app.RefreshVersion()
	if ver == "" || ver == "not found" {
		t.Errorf("expected installed basalt version, got %q", ver)
	}
	cat := app.LoadCatalog()
	if len(cat) == 0 {
		t.Errorf("expected non-empty catalog from docs/models/models.json")
	}
	t.Logf("Detected Basalt=%s | GPU=%s (%d/%d MiB) | RAM=%.1f/%.1f GiB | Catalog=%d models",
		ver, hw.GPU.Name, hw.GPU.UsedMiB, hw.GPU.TotalMiB, hw.RAMUsedGB, hw.RAMTotalGB, len(cat))
}

func TestAllV073OptionsAndBasaltConfigValidation(t *testing.T) {
	parent, _ := filepath.Abs("..")
	serveConfigPy := filepath.Join(parent, "serve", "config.py")
	basaltExe := filepath.Join(parent, "bin", "basalt.exe")

	tmp := t.TempDir()
	modelPath := filepath.Join(tmp, "models", "Qwen4-35B-A3B-NVFP4.basalt")
	lm := LocalModel{
		Path:      modelPath,
		FileName:  "Qwen4-35B-A3B-NVFP4.basalt",
		SizeGB:    34.4,
		Arch:      "qwen4exp",
		ModelName: "Qwen4-35B-A3B",
	}
	lm.ComputeCapabilities()

	app := &App{
		basaltDir:   parent,
		modelsDir:   filepath.Join(tmp, "models"),
		localModels: []LocalModel{lm},
		hwInfo: HardwareInfo{
			GPU:        GPUInfo{TotalMiB: 16303},
			RAMTotalGB: 61.4,
		},
	}

	fitOff := false
	form := ServerConfigForm{
		SelectedModelPaths:      []string{modelPath},
		Preset:                  "coding",
		MaxContext:              262144,
		KV:                      "int8",
		Slots:                   4,
		Vision:                  "0",
		VisionExe:               "bin/basalt-vision.exe",
		MediaCache:              true,
		VideoMaxTokens:          "12288",
		PLE:                     "ram",
		Drafter:                 "dmtp",
		Spec:                    "8",
		VRAMReserveMiB:          512,
		RAMReserveMiB:           4096,
		CacheRAMMiB:             4096,
		CacheDiskMiB:            16384,
		Port:                    8080,
		IdleUnload:              300,
		LAN:                     true,
		Lazy:                    true,
		VRAMElastic:             true,
		VRAMSegmentMiB:          "256",
		Debug:                   true,
		GPU:                     "0,1",
		GPUMode:                 "peer",
		GPUShare:                "3,1",
		PeerReserveMiB:          "600",
		PeerExclusive:           true,
		PeerAdaptSwaps:          "32",
		PoolWorkers:             "6",
		PoolAffinity:            "auto",
		ReasoningEffort:         "high",
		ReasoningBudgetTokens:   "4096",
		ThinkingLoopTokens:      "128",
		ThinkingMaxCodeblocks:   "6",
		ThinkingTemperature:     "0.6",
		AnswerRoom:              "2048",
		ScriptFilter:            "ban-latin",
		ForceCallOnReopen:       true,
		Grammar:                 "off",
		GBNFGrammar:             "on",
		MoreSamplers:            "on",
		Temperature:             "0.7",
		TopP:                    "0.95",
		TopK:                    "40",
		MinP:                    "0.05",
		PresencePenalty:         "0.1",
		FrequencyPenalty:        "0.1",
		RepetitionPenalty:       "1.05",
		PenaltyLastN:            "128",
		Seed:                    "42",
		TFS:                     "0.95",
		Typical:                 "0.95",
		TopA:                    "0.1",
		XTCThreshold:            "0.1",
		XTCProbability:          "0.2",
		DynatempMin:             "0.5",
		DynatempMax:             "1.2",
		DynatempExponent:        "1.0",
		SmoothingFactor:         "0.2",
		SmoothingCurve:          "1.0",
		KVPool:                  "300k",
		KVResident:              "20480",
		RopeScaling:             "yarn",
		RopeScale:               "2",
		RopeFreqBase:            "1000000",
		RopeFreqScale:           "0.5",
		YarnOrigCtx:             "262144",
		YarnExtFactor:           "1.0",
		YarnAttnFactor:          "1.0",
		YarnBetaFast:            "32",
		YarnBetaSlow:            "1",
		ExpertMode:              "mmap-cpu",
		ResidentBudgetGiB:       "32",
		ExpertCache:             "120",
		ExpertProfile:           "data/profiles/qwen4exp-40x256.prof",
		ExpertProfileSave:       "configs/learned.prof",
		ExpertProfileSaveEvery:  "15",
		PLERowCache:             "524288",
		PLEInflight:             "128",
		AdaptEvery:              "2",
		AdaptSwaps:              "64",
		AdaptDecay:              "0.85",
		Prefill:                 "auto:16384",
		PrefillCPUShare:         "0.5",
		ShortRead:               "64",
		NoPromptSkip:            true,
		SuffixDraft:             "3",
		MTPMaxT:                 "6",
		MTPWindow:               "32768",
		DMTPWeights:             "bf16",
		DraftExperts:            "64",
		DraftVocab:              "none",
		RelaxedDrafting:         "0.5",
		RouteTailSkip:           "6",
		RoutePrior:              "1.5",
		ConvCacheEviction:       "value",
		ConvCacheSlots:          "6",
		ConvCacheMinFreeMiB:     "3072",
		ConvCacheMinTokens:      "1024",
		ConvCachePrefaultMiB:    "512",
		ConvCacheDiskQueueMiB:   "2048",
		ConvCacheDiskMinTokens:  "8192",
		ConvCacheDir:            "configs/conv_cache",
		PromptCache:             "6",
		CheckpointPoolMiB:       "4096",
		PromptCacheEvery:        "16384",
		PromptCacheRoot:         "2048",
		TurnToken:               "248045",
		TailRoleToken:           "-1",
		ImageURLHosts:           "img.example.com,cdn.example.com:8443",
		ImageDirs:               "models",
		ImageRemoteOnly:         true,
		HealthLoading:           "503",
		FitMaxTokens:            &fitOff,
		MaxLoadedModels:         "2",
		MaxQueue:                "16",
		QueueTimeout:            "45",
		WebHost:                 "127.0.0.1",
		WebPort:                 "8081",
		APIKeyFile:              "secret.key",
		AllowedHosts:            "localhost,mybox.local",
		CORSOrigins:             "https://ui.local",
		SessionHeaders:          "x-custom-session",
		MaxPayloadMiB:           "128",
		MinFreeVRAMMiB:          "2048",
		StallSeconds:            "120",
		RequestLines:            true,
		TotalsFile:              "none",
		TotalsReset:             true,
		CostIn:                  "0.5",
		CostOut:                 "1.5",
		CostCacheWrite:          "0.6",
		CostCacheHit:            "0.1",
		ControlVector:           "cvec.gguf",
		ControlVectorScaled:     "cvec.gguf:0.5",
		ControlVectorLayerRange: "5 35",
		CvecMode:                "project",
		CvecDir:                 "per-layer",
		GapWarnings:             "all",
		TraceRing:               "15",
		TraceDir:                "basalt-traces",
		TraceGapMs:              "250",
		DecodeTiming:            true,
		Profile:                 true,
		WaitStats:               true,
		Reproducible:            true,
		DraftLog:                "draft.log",
	}

	cfgPath := filepath.Join(tmp, "full_test_config.json")
	cfg, err := app.buildConfigMap(form, cfgPath)
	if err != nil {
		t.Fatalf("buildConfigMap failed: %v", err)
	}
	srv := cfg["server"].(map[string]interface{})
	eng := cfg["engine"].(map[string]interface{})
	m0 := cfg["models"].([]map[string]interface{})[0]

	if srv["health-loading"] != "503" {
		t.Errorf("expected server.health-loading=503, got %v", srv["health-loading"])
	}
	if srv["max-loaded-models"] != 2 || srv["max-queue"] != 16 || srv["queue-timeout"] != 45.0 || srv["web-port"] != 8081 || srv["web-host"] != "127.0.0.1" {
		t.Errorf("expected v0.8.0 server keys, got %+v", srv)
	}
	if srv["thinking-temperature"] != 0.6 {
		t.Errorf("expected server.thinking-temperature=0.6, got %v", srv["thinking-temperature"])
	}
	if eng["script-filter"] != "ban-latin" {
		t.Errorf("expected engine.script-filter=ban-latin, got %v", eng["script-filter"])
	}
	if eng["thinking-max-codeblocks"] != 6 {
		t.Errorf("expected engine.thinking-max-codeblocks=6, got %v", eng["thinking-max-codeblocks"])
	}
	if m0["drafter"] != "dmtp" {
		t.Errorf("expected models[0].drafter=dmtp, got %v", m0["drafter"])
	}
	if m0["kv-pool"] != "300k" {
		t.Errorf("expected models[0].kv-pool=300k, got %v", m0["kv-pool"])
	}
	if eng["dmtp-weights"] != "bf16" {
		t.Errorf("expected engine.dmtp-weights=bf16, got %v", eng["dmtp-weights"])
	}
	if m0["gpu-mode"] != "peer" {
		t.Errorf("expected models[0].gpu-mode=peer, got %v", m0["gpu-mode"])
	}
	if _, hasFit := m0["fit-max-tokens"]; hasFit {
		t.Errorf("expected fit-max-tokens omitted when explicitly false")
	}

	cliArgs, _ := app.buildServeCLIArgs(form, cfgPath, false)
	joined := ""
	for _, a := range cliArgs {
		joined += a + " "
	}
	if !containsAll(joined, []string{"--api-key-file", "secret.key", "--totals-reset", "--debug"}) {
		t.Errorf("unexpected CLI args: %v", cliArgs)
	}

	// Live validation against real Basalt v0.8.0 `basalt.exe config check --json` if present in workspace!
	if fileExists(serveConfigPy) && fileExists(basaltExe) {
		raw, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(cfgPath, raw, 0644); err != nil {
			t.Fatalf("write test config: %v", err)
		}
		cmd := exec.Command(basaltExe, "config", "check", cfgPath, "--json")
		cmd.Dir = parent
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Basalt v0.8.0 config check rejected generated config!\nError: %v\nOutput: %s", err, string(out))
		}
		var cc basaltConfigCheckOutput
		if err := json.Unmarshal(out, &cc); err != nil || !cc.OK {
			t.Fatalf("Basalt v0.8.0 config check failed: %s", string(out))
		}
		t.Logf("Basalt v0.8.0 config check passed: %s", strings.TrimSpace(string(out)))
	}
}

func containsAll(hay string, needles []string) bool {
	for _, n := range needles {
		found := false
		for i := 0; i+len(n) <= len(hay); i++ {
			if hay[i:i+len(n)] == n {
				found = true
				break
			}
		}
		if !found {
			return false
		}
	}
	return true
}

func TestStripJSONCommentsAndProfilesAndOverrides(t *testing.T) {
	// 1. JSONC comment stripping preserves URLs inside strings
	jsonc := `{
  // Basalt v0.7.3 comment
  "version": 2,
  "server": { "cors-origin": ["https://example.com//path"], "port": 8080 } // trailing
}`
	clean := stripJSONLineComments([]byte(jsonc))
	var parsed map[string]interface{}
	if err := json.Unmarshal(clean, &parsed); err != nil {
		t.Fatalf("stripJSONLineComments produced invalid JSON: %v\n%s", err, string(clean))
	}

	// 2. Per-model overrides + Profile Save/List/Load/Delete roundtrip
	tmp := t.TempDir()
	m1Path := filepath.Join(tmp, "models", "Qwen4-35B-A3B-NVFP4.basalt")
	m2Path := filepath.Join(tmp, "models", "Qwen3.8-FN-UD-IQ3_XXS.basalt")
	m1 := LocalModel{Path: m1Path, FileName: "Qwen4-35B-A3B-NVFP4.basalt", SizeGB: 34.4, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B"}
	m1.ComputeCapabilities()
	m2 := LocalModel{Path: m2Path, FileName: "Qwen3.8-FN-UD-IQ3_XXS.basalt", SizeGB: 87.6, Arch: "qwen4exp", ModelName: "Qwen3.8-Flash-Next"}
	m2.ComputeCapabilities()

	app := &App{
		basaltDir:   tmp,
		modelsDir:   filepath.Join(tmp, "models"),
		localModels: []LocalModel{m1, m2},
		hwInfo:      HardwareInfo{GPU: GPUInfo{TotalMiB: 16303}, RAMTotalGB: 61.4},
	}

	form := ServerConfigForm{
		SelectedModelPaths: []string{m1Path, m2Path},
		MaxContext:         262144,
		KV:                 "int8",
		Slots:              4,
		Vision:             "dynamic",
		PLE:                "ram",
		Port:               8081,
		HealthLoading:      "503",
		ScriptFilter:       "auto",
		ModelOverrides: map[string]ModelOverride{
			"Qwen3.8-FN-UD-IQ3_XXS.basalt": {
				Alias:           "FlashNext-Custom",
				MaxContext:      131072,
				Slots:           1,
				Temperature:     "0.5",
				ReasoningEffort: "medium",
			},
		},
	}

	savedPath, err := app.SaveConfigProfile("my-dual-router", form)
	if err != nil {
		t.Fatalf("SaveConfigProfile failed: %v", err)
	}
	profiles := app.ListConfigProfiles()
	if len(profiles) != 1 || profiles[0].Name != "my-dual-router" || profiles[0].ModelCount != 2 {
		t.Fatalf("unexpected ListConfigProfiles: %+v", profiles)
	}

	loaded, err := app.LoadConfigProfile(savedPath)
	if err != nil {
		t.Fatalf("LoadConfigProfile failed: %v", err)
	}
	if loaded.Port != 8081 || loaded.HealthLoading != "503" || loaded.ScriptFilter != "auto" {
		t.Errorf("loaded profile mismatch: port=%d health=%q script=%q", loaded.Port, loaded.HealthLoading, loaded.ScriptFilter)
	}
	ov, ok := loaded.ModelOverrides["Qwen3.8-FN-UD-IQ3_XXS.basalt"]
	if !ok || ov.Alias != "FlashNext-Custom" || ov.MaxContext != 131072 || ov.Temperature != "0.5" || ov.ReasoningEffort != "medium" {
		t.Errorf("loaded per-model override mismatch: %+v (ok=%v)", ov, ok)
	}

	if err := app.DeleteConfigProfile(savedPath); err != nil {
		t.Fatalf("DeleteConfigProfile failed: %v", err)
	}
	if len(app.ListConfigProfiles()) != 0 {
		t.Fatalf("expected profile to be deleted")
	}

	// 3. Preflight catches multi-GPU without gpu-mode and extended sampler without more-samplers
	rep := app.RunPreflightCheck(ServerConfigForm{
		SelectedModelPaths: []string{m1Path},
		GPU:                "0,1",
		TFS:                "0.95",
	})
	if !rep.HasErrors {
		t.Fatalf("expected preflight errors for multi-GPU without gpu-mode & tfs without more-samplers")
	}
}

func TestQwen4UncensoredCatalogAndOptions(t *testing.T) {
	parent, _ := filepath.Abs("..")
	if !fileExists(filepath.Join(parent, "docs", "models", "models.json")) {
		t.Skip("workspace models.json not found in parent dir")
	}

	hw16x64 := HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 16303},
		RAMTotalGB: 61.4,
	}
	hw16x48 := HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 16303},
		RAMTotalGB: 47.0,
	}

	// 1. Catalog includes both uncensored Qwen4 packs & stock install doesn't falsely mark them installed
	app := &App{
		basaltDir: parent,
		modelsDir: filepath.Join(parent, "models"),
		hwInfo:    hw16x64,
		localModels: []LocalModel{
			{
				Path:      filepath.Join(parent, "models", "Qwen4-35B-A3B-NVFP4.basalt"),
				FileName:  "Qwen4-35B-A3B-NVFP4.basalt",
				SizeGB:    34.4,
				Arch:      "qwen4exp",
				ModelName: "Qwen4-35B-A3B",
			},
		},
	}
	cat := app.LoadCatalog()
	byID := map[string]CatalogItem{}
	for _, it := range cat {
		byID[it.ID] = it
	}

	stock, okStock := byID["Qwen4-35B-A3B"]
	unbound, okUnbound := byID["Qwen4-35B-A3B-Unbound"]
	ablit, okAblit := byID["Qwen4-35B-A3B-Abliterated"]
	if !okStock || !okUnbound || !okAblit {
		t.Fatalf("missing Qwen4 catalog entries: stock=%v unbound=%v abliterated=%v", okStock, okUnbound, okAblit)
	}
	if !stock.Installed {
		t.Errorf("expected stock Qwen4-35B-A3B to be marked installed")
	}
	if unbound.Installed {
		t.Errorf("stock Qwen4-35B-A3B must NOT mark Unbound as installed")
	}
	if ablit.Installed {
		t.Errorf("stock Qwen4-35B-A3B must NOT mark Abliterated as installed")
	}
	if unbound.RepoID != "nokeepai/Qwen4-35B-A3B-Unbound-Basalt" || unbound.DefaultFile != "Qwen4-35B-A3B-Unbound-NVFP4.basalt" || unbound.FitLevel != "ideal" {
		t.Errorf("unexpected Unbound catalog item: %+v", unbound)
	}
	if ablit.RepoID != "SC117/Qwen4-35B-A3B-abliterated-Basalt" || ablit.DefaultFile != "Qwen4-35B-A3B-abliterated-NVFP4.basalt" || ablit.FitLevel != "ideal" {
		t.Errorf("unexpected Abliterated catalog item: %+v", ablit)
	}

	// Verify alternate HF files (PLE-Q8_0 & MXFP8) also mark the right variant installed
	if !isCatalogEntryInstalled("Qwen4-35B-A3B-Unbound", unbound.DefaultFile, []string{"qwen4-35b-a3b-unbound-nvfp4-ple-q8_0.basalt"}) {
		t.Errorf("expected PLE-Q8_0 file to match Qwen4-35B-A3B-Unbound")
	}
	if !isCatalogEntryInstalled("Qwen4-35B-A3B-Abliterated", ablit.DefaultFile, []string{"qwen4-35b-a3b-abliterated-mxfp8.basalt"}) {
		t.Errorf("expected MXFP8 file to match Qwen4-35B-A3B-Abliterated")
	}
	if isCatalogEntryInstalled("Qwen4-35B-A3B", stock.DefaultFile, []string{"qwen4-35b-a3b-unbound-nvfp4.basalt", "qwen4-35b-a3b-abliterated-nvfp4.basalt"}) {
		t.Errorf("uncensored files must NOT mark stock Qwen4-35B-A3B as installed")
	}

	// 2. Capabilities, distinct aliases, and PLE-IO auto selection across all 4 variants
	tmp := t.TempDir()
	stockM := LocalModel{Path: filepath.Join(tmp, "models", "Qwen4-35B-A3B-NVFP4.basalt"), FileName: "Qwen4-35B-A3B-NVFP4.basalt", SizeGB: 34.4, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B"}
	unboundM := LocalModel{Path: filepath.Join(tmp, "models", "Qwen4-35B-A3B-Unbound-NVFP4.basalt"), FileName: "Qwen4-35B-A3B-Unbound-NVFP4.basalt", SizeGB: 34.4, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B"}
	unboundQ8M := LocalModel{Path: filepath.Join(tmp, "models", "Qwen4-35B-A3B-Unbound-NVFP4-PLE-Q8_0.basalt"), FileName: "Qwen4-35B-A3B-Unbound-NVFP4-PLE-Q8_0.basalt", SizeGB: 44.6, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B-Unbound"}
	ablitM := LocalModel{Path: filepath.Join(tmp, "models", "Qwen4-35B-A3B-abliterated-NVFP4.basalt"), FileName: "Qwen4-35B-A3B-abliterated-NVFP4.basalt", SizeGB: 34.4, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B"}
	ablitMXM := LocalModel{Path: filepath.Join(tmp, "models", "Qwen4-35B-A3B-abliterated-MXFP8.basalt"), FileName: "Qwen4-35B-A3B-abliterated-MXFP8.basalt", SizeGB: 61.9, Arch: "qwen4exp", ModelName: "Qwen4-35B-A3B"}

	for _, m := range []*LocalModel{&stockM, &unboundM, &unboundQ8M, &ablitM, &ablitMXM} {
		m.ComputeCapabilities()
		if !m.SupportsPLE || !m.SupportsDrafterChoice || !m.SupportsVision || !m.SupportsMultiSlot || m.MaxContextCap != 1048576 {
			t.Errorf("capabilities mismatch for %s: %+v", m.FileName, m)
		}
	}
	if stockM.Alias != "Qwen4-35B-A3B" {
		t.Errorf("stock alias = %q, want Qwen4-35B-A3B", stockM.Alias)
	}
	if unboundM.Alias != "Qwen4-35B-A3B-Unbound" {
		t.Errorf("unbound alias = %q, want Qwen4-35B-A3B-Unbound", unboundM.Alias)
	}
	if ablitM.Alias != "Qwen4-35B-A3B-Abliterated" {
		t.Errorf("abliterated alias = %q, want Qwen4-35B-A3B-Abliterated", ablitM.Alias)
	}

	if got := resolvePLEMode(unboundM, "auto", hw16x48); got != "ram" {
		t.Errorf("Unbound NVFP4 on 48GB auto PLE = %q, want ram", got)
	}
	if got := resolvePLEMode(unboundQ8M, "auto", hw16x48); got != "direct" {
		t.Errorf("Unbound PLE-Q8_0 on 48GB auto PLE = %q, want direct", got)
	}
	if got := resolvePLEMode(unboundQ8M, "auto", hw16x64); got != "ram" {
		t.Errorf("Unbound PLE-Q8_0 on 64GB auto PLE = %q, want ram", got)
	}
	if got := resolvePLEMode(ablitMXM, "auto", hw16x64); got != "direct" {
		t.Errorf("Abliterated MXFP8 on 64GB auto PLE = %q, want direct", got)
	}

	// 3. Build multi-model config with Stock + Unbound + Abliterated and validate with Basalt serve/config.py
	app.localModels = []LocalModel{stockM, unboundM, ablitM, ablitMXM}
	form := ServerConfigForm{
		SelectedModelPaths: []string{stockM.Path, unboundM.Path, ablitM.Path},
		Preset:             "coding",
		MaxContext:         262144,
		KV:                 "auto",
		Slots:              4,
		Vision:             "dynamic",
		PLE:                "auto",
		Drafter:            "dflash2",
		VRAMReserveMiB:     768,
		RAMReserveMiB:      4096,
		CacheRAMMiB:        8192,
		CacheDiskMiB:       32768,
		Port:               8080,
		LAN:                true,
	}
	cfgPath := filepath.Join(tmp, "qwen4_uncensored_test.json")
	cfg, err := app.buildConfigMap(form, cfgPath)
	if err != nil {
		t.Fatalf("buildConfigMap failed: %v", err)
	}
	ms := cfg["models"].([]map[string]interface{})
	if len(ms) != 3 {
		t.Fatalf("expected 3 models, got %d", len(ms))
	}
	wantAliases := []string{"Qwen4-35B-A3B", "Qwen4-35B-A3B-Unbound", "Qwen4-35B-A3B-Abliterated"}
	for i, wantA := range wantAliases {
		if ms[i]["alias"] != wantA {
			t.Errorf("model[%d].alias = %v, want %q", i, ms[i]["alias"], wantA)
		}
		if ms[i]["kv"] != "int8" || ms[i]["ple-io"] != "ram" || ms[i]["vision"] != "dynamic" || ms[i]["drafter"] != "dflash2" || ms[i]["max-running"] != 4 {
			t.Errorf("model[%d] options mismatch: %+v", i, ms[i])
		}
	}

	serveConfigPy := filepath.Join(parent, "serve", "config.py")
	basaltExe := filepath.Join(parent, "bin", "basalt.exe")
	if fileExists(serveConfigPy) && fileExists(basaltExe) {
		raw, _ := json.MarshalIndent(cfg, "", "  ")
		if err := os.WriteFile(cfgPath, raw, 0644); err != nil {
			t.Fatalf("write config: %v", err)
		}
		py := app.findPythonExe()
		pyScript := `import sys; sys.path.insert(0, sys.argv[1]); from serve.config import build_parser, load_config_file, engine_flags_of, check_engine_flags
ap = build_parser()
cf = load_config_file(sys.argv[2], ap)
known = engine_flags_of(sys.argv[3])
for m in cf.models:
    check_engine_flags(m.shared_words, known, "engine")
    check_engine_flags(m.own_words, known, "model")
print("OK_UNCENSORED_VALIDATED", len(cf.models), len(known))`
		cmd := exec.Command(py, "-c", pyScript, parent, cfgPath, basaltExe)
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("Basalt serve/config.py rejected uncensored Qwen4 config!\nError: %v\nOutput: %s", err, string(out))
		}
		t.Logf("Basalt serve/config.py validation passed: %s", string(out))
	}
}

func TestSelectBasaltRootPIDs(t *testing.T) {
	procs := map[int]procInspectInfo{
		2464:  {PID: 2464, ParentPID: 2024, Name: "basalt.exe", CmdLine: `C:\Apps\basalt\bin\basalt.exe serve --config configs\gui_active.json`},
		14232: {PID: 14232, ParentPID: 2464, Name: "python.exe", CmdLine: `python -m serve.server --engine-bin C:\Apps\basalt\bin\basalt.exe --config configs\gui_active.json`},
		9999:  {PID: 9999, ParentPID: 1000, Name: "python.exe", CmdLine: `python -m http.server 8080`},
		4808:  {PID: 4808, ParentPID: 1000, Name: "Basalt-Manager.exe", CmdLine: `C:\Apps\basalt\Basalt-Manager.exe`},
	}

	got := selectBasaltRootPIDs([]int{14232, 9999, 4808}, procs)
	if len(got) != 1 || got[0] != 2464 {
		t.Fatalf("selectBasaltRootPIDs = %v, want [2464]", got)
	}

	// Standalone python serve.server without parent basalt.exe
	delete(procs, 2464)
	gotStandalone := selectBasaltRootPIDs([]int{14232}, procs)
	if len(gotStandalone) != 1 || gotStandalone[0] != 14232 {
		t.Fatalf("selectBasaltRootPIDs standalone = %v, want [14232]", gotStandalone)
	}
}

func TestWebUIProxyInjectsAPIKeyAndPersistsKey(t *testing.T) {
	var seenAuth, seenOrigin, seenHost, seenXFF string
	backend := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		seenOrigin = r.Header.Get("Origin")
		seenHost = r.Host
		seenXFF = r.Header.Get("X-Forwarded-For")
		if r.URL.Path == "/" || r.URL.Path == "/api-monitor" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			w.Header().Set("Content-Security-Policy", "frame-ancestors 'self' http://localhost:* https://localhost:* http://127.0.0.1:* https://127.0.0.1:*")
			w.Header().Set("X-Frame-Options", "DENY")
			_, _ = w.Write([]byte(`<!doctype html><html><head><title>Basalt</title></head><body>OK</body></html>`))
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"ok":true}`))
	}))
	defer backend.Close()

	u, err := url.Parse(backend.URL)
	if err != nil {
		t.Fatalf("parse backend url: %v", err)
	}
	port, _ := strconv.Atoi(u.Port())

	tmp := t.TempDir()
	app := &App{
		stateFile:  filepath.Join(tmp, "manager_state.json"),
		serverPort: port,
	}
	if err := app.SaveAPIKey(`test-key"test</script>`); err != nil {
		t.Fatalf("SaveAPIKey failed: %v", err)
	}
	// Verify saved to manager_state.json
	loaded := app.loadState()
	if loaded.SavedForm == nil || loaded.SavedForm.APIKey != `test-key"test</script>` {
		t.Fatalf("SaveAPIKey did not persist key to state file: %+v", loaded.SavedForm)
	}

	app.startWebUIProxy()
	defer app.stopWebUIProxy()
	proxyPort := app.GetWebUIProxyPort()
	if proxyPort <= 0 {
		t.Fatalf("expected non-zero proxy port")
	}

	// 1. HTML Dashboard & Monitor get sessionStorage script injected safely
	for _, path := range []string{"/", "/api-monitor"} {
		resp, err := http.Get("http://127.0.0.1:" + strconv.Itoa(proxyPort) + path)
		if err != nil {
			t.Fatalf("GET %s via proxy failed: %v", path, err)
		}
		bodyBytes, _ := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		body := string(bodyBytes)
		if !strings.Contains(body, `sessionStorage.setItem("basalt.key"`) {
			t.Errorf("%s missing sessionStorage injection: %s", path, body)
		}
		if strings.Contains(body, `test-key"test</script>`) || !strings.Contains(body, `test-key\"test\u003c/script\u003e`) {
			t.Errorf("%s did not properly escape key in script: %s", path, body)
		}
		if seenAuth != `Bearer test-key"test</script>` {
			t.Errorf("%s expected Authorization header, got %q", path, seenAuth)
		}
		if seenXFF != "" {
			t.Errorf("%s must not send X-Forwarded-For, got %q", path, seenXFF)
		}
		if csp := resp.Header.Get("Content-Security-Policy"); csp != "" {
			t.Errorf("%s must strip Content-Security-Policy for Wails WebView2 framing, got %q", path, csp)
		}
		if xfo := resp.Header.Get("X-Frame-Options"); xfo != "" {
			t.Errorf("%s must strip X-Frame-Options for Wails WebView2 framing, got %q", path, xfo)
		}
	}

	// 2. Same-origin API POST rewrites Origin to backend host so OWN_PAGE_ROUTES pass
	req, _ := http.NewRequest("POST", "http://127.0.0.1:"+strconv.Itoa(proxyPort)+"/api/monitor/clear", strings.NewReader(`{}`))
	req.Header.Set("Origin", "http://127.0.0.1:"+strconv.Itoa(proxyPort))
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST via proxy failed: %v", err)
	}
	_ = resp.Body.Close()
	if seenOrigin != "http://"+u.Host {
		t.Errorf("expected rewritten Origin http://%s, got %q", u.Host, seenOrigin)
	}
	if seenHost != u.Host {
		t.Errorf("expected Host %s, got %q", u.Host, seenHost)
	}
}

func TestBuildBenchArgsAndCommunityPreset(t *testing.T) {
	parent, _ := filepath.Abs("..")
	modelPath := filepath.Join(parent, "models", "Qwen4-35B-A3B-NVFP4.basalt")
	lm := LocalModel{
		Path:      modelPath,
		FileName:  "Qwen4-35B-A3B-NVFP4.basalt",
		SizeGB:    34.4,
		Arch:      "qwen4exp",
		ModelName: "Qwen4-35B-A3B",
	}
	lm.ComputeCapabilities()
	hw := HardwareInfo{
		GPU:        GPUInfo{TotalMiB: 16303},
		RAMTotalGB: 61.4,
	}
	form := ServerConfigForm{
		KV:             "int8",
		PLE:            "auto",
		VRAMReserveMiB: 768,
		GPU:            "0,1",
		GPUMode:        "peer",
		GPUShare:       "3,1",
	}

	// 1. Standard benchmark includes fixtures, prefill, reps, seed and engine args after --
	stdArgs, err := buildBenchArgs(lm, BenchOptions{
		Tests:         "conv,struct,prose",
		PrefillDepths: "16k,32k",
		Reps:          2,
		Seed:          "42",
	}, form, hw)
	if err != nil {
		t.Fatalf("buildBenchArgs standard failed: %v", err)
	}
	joinedStd := strings.Join(stdArgs, " ")
	if !containsAll(joinedStd, []string{"--model", "--gpu 0,1", "--gpu-mode peer", "--gpu-share 3,1", "-t conv,struct,prose", "-p 16k,32k", "-r 2", "--seed 42", " -- ", "--kv int8", "--vram-reserve-mib 768", "--ple-io ram"}) {
		t.Fatalf("unexpected standard bench args: %v", stdArgs)
	}

	// 2. Community preset requires submitter
	if _, err := buildBenchArgs(lm, BenchOptions{Community: true}, form, hw); err == nil {
		t.Fatalf("expected error for --community without submitter")
	}

	// 3. Community preset strictly omits -t, -p, -r, --seed, -- and engine args
	commArgs, err := buildBenchArgs(lm, BenchOptions{
		Tests:         "conv,struct",
		PrefillDepths: "16k",
		Reps:          3,
		Seed:          "99",
		Community:     true,
		Submitter:     "testuser",
		CommunityDir:  "docs/community",
	}, form, hw)
	if err != nil {
		t.Fatalf("buildBenchArgs community failed: %v", err)
	}
	for _, a := range commArgs {
		if a == "--" || a == "-t" || a == "-p" || a == "-r" || a == "--seed" || a == "--kv" || a == "--ple-io" || a == "--vram-reserve-mib" {
			t.Fatalf("forbidden flag %q in --community bench args: %v", a, commArgs)
		}
	}
	joinedComm := strings.Join(commArgs, " ")
	if !containsAll(joinedComm, []string{"--model", "--community", "--submitter testuser", "--community-dir docs/community", "--gpu 0,1", "--gpu-mode peer"}) {
		t.Fatalf("unexpected community bench args: %v", commArgs)
	}

	// 4. Live validation against real bin/basalt-bench.exe --print-command (single GPU)
	benchExe := filepath.Join(parent, "bin", "basalt-bench.exe")
	if fileExists(benchExe) && fileExists(modelPath) {
		singleForm := ServerConfigForm{KV: "int8", PLE: "auto", VRAMReserveMiB: 768}
		liveArgs, err := buildBenchArgs(lm, BenchOptions{
			Community: true,
			Submitter: "testuser",
		}, singleForm, hw)
		if err != nil {
			t.Fatalf("buildBenchArgs live community failed: %v", err)
		}
		liveArgs = append(liveArgs, "--print-command")
		cmd := exec.Command(benchExe, liveArgs...)
		cmd.Dir = parent
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("real basalt-bench.exe --community --print-command rejected args %v!\nError: %v\nOutput: %s", liveArgs, err, string(out))
		}
		t.Logf("basalt-bench.exe --community --print-command passed: %s", strings.TrimSpace(string(out)))
	}

	// 5. Verify Qwen4-35B-A3B STQ 12 GB VRAM fit (v0.7.3 / v0.8.0)
	app := &App{}
	hw12x48 := HardwareInfo{GPU: GPUInfo{TotalMiB: 12288}, RAMTotalGB: 47.0}
	if txt, lvl := app.hardwareFitFor(CatalogEntryRaw{ID: "Qwen4-35B-A3B", ExpertsInRAM: true}, hw12x48); lvl != "ideal" {
		t.Errorf("12GB+48GB Qwen4-35B-A3B expected ideal, got %q (%q)", lvl, txt)
	}
}

func TestV080ReleaseTreeAndMultiPartAndCacheClear(t *testing.T) {
	// 1. Updater copies data/flags.toml, pyproject.toml, uv.lock while protecting download_model.py
	tmp := t.TempDir()
	src := filepath.Join(tmp, "src")
	dst := filepath.Join(tmp, "dst")
	_ = os.MkdirAll(filepath.Join(src, "bin"), 0755)
	_ = os.MkdirAll(filepath.Join(src, "data", "profiles"), 0755)
	_ = os.MkdirAll(filepath.Join(src, "tools"), 0755)
	_ = os.MkdirAll(filepath.Join(dst, "tools"), 0755)

	_ = os.WriteFile(filepath.Join(src, "bin", "basalt.exe"), []byte("BIN"), 0644)
	_ = os.WriteFile(filepath.Join(src, "data", "flags.toml"), []byte("flags=1"), 0644)
	_ = os.WriteFile(filepath.Join(src, "data", "profiles", "p.prof"), []byte("PROF"), 0644)
	_ = os.WriteFile(filepath.Join(src, "pyproject.toml"), []byte("[project]"), 0644)
	_ = os.WriteFile(filepath.Join(src, "uv.lock"), []byte("version = 1"), 0644)
	_ = os.WriteFile(filepath.Join(src, "tools", "download_model.py"), []byte("OVERWRITE"), 0644)
	_ = os.WriteFile(filepath.Join(dst, "tools", "download_model.py"), []byte("USER_SCRIPT"), 0644)

	if err := applyBasaltReleaseTree(src, dst); err != nil {
		t.Fatalf("applyBasaltReleaseTree failed: %v", err)
	}
	for _, rel := range []string{"data/flags.toml", "data/profiles/p.prof", "pyproject.toml", "uv.lock"} {
		if !fileExists(filepath.Join(dst, filepath.FromSlash(rel))) {
			t.Errorf("expected %s to be copied by updater", rel)
		}
	}
	dlContent, _ := os.ReadFile(filepath.Join(dst, "tools", "download_model.py"))
	if string(dlContent) != "USER_SCRIPT" {
		t.Errorf("protected download_model.py overwritten: %q", string(dlContent))
	}

	// 2. Multi-part pack parsing & scanning (v0.8.0 format v3)
	if base, part, ok := parseMultiPartBasalt("DeepSeek-V4.1-Flash-1214-01.basalt"); !ok || part != 1 || base != "deepseek-v4.1-flash-1214" {
		t.Errorf("parseMultiPartBasalt part 1 mismatch: base=%q part=%d ok=%v", base, part, ok)
	}
	if _, part, ok := parseMultiPartBasalt("DeepSeek-V4.1-Flash-1214-02.basalt"); !ok || part != 2 {
		t.Errorf("parseMultiPartBasalt part 2 mismatch: part=%d ok=%v", part, ok)
	}
	if _, _, ok := parseMultiPartBasalt("Qwen4-35B-A3B-NVFP4.basalt"); ok {
		t.Errorf("single-file pack must not match multi-part regex")
	}

	modelsDir := filepath.Join(tmp, "models")
	_ = os.MkdirAll(modelsDir, 0755)
	_ = os.WriteFile(filepath.Join(modelsDir, "BigPack-01.basalt"), make([]byte, 1000), 0644)
	_ = os.WriteFile(filepath.Join(modelsDir, "BigPack-02.basalt"), make([]byte, 2000), 0644)
	scanApp := &App{basaltDir: filepath.Join(tmp, "nobin"), modelsDir: modelsDir}
	scanned := scanApp.ScanLocalModels()
	if len(scanned) != 1 || scanned[0].FileName != "BigPack-01.basalt" || scanned[0].PartsCount != 2 {
		t.Fatalf("expected 1 multi-part model with PartsCount=2, got %+v", scanned)
	}

	// 3. KV migration q4_0 -> nvfp4 and kv-pool floor parsing
	lm := LocalModel{Arch: "qwen4exp"}
	if got := lm.BestKV("q4_0", false); got != "nvfp4" {
		t.Errorf("legacy q4_0 should migrate to nvfp4, got %q", got)
	}
	if v, ok := parseKVPoolValue("off"); !ok || v != "full" {
		t.Errorf("legacy kv-pool=off should map to full, got %v (%v)", v, ok)
	}
	if v, ok := parseKVPoolValue("300000"); !ok || v != 300000 {
		t.Errorf("kv-pool=300000 expected int 300000, got %#v (%v)", v, ok)
	}
	if v, ok := parseKVPoolValue("300k"); !ok || v != "300k" {
		t.Errorf("kv-pool=300k expected string 300k, got %#v (%v)", v, ok)
	}

	// 4. Qwen4 STQ & DeepSeek 1214 catalog entries + VRAM-tier default file
	hw16 := HardwareInfo{GPU: GPUInfo{TotalMiB: 16303}, RAMTotalGB: 61.4}
	hw12 := HardwareInfo{GPU: GPUInfo{TotalMiB: 12288}, RAMTotalGB: 32.0}
	hw8 := HardwareInfo{GPU: GPUInfo{TotalMiB: 8192}, RAMTotalGB: 32.0}
	if f := recommendedDefaultFile("Qwen4-35B-A3B-STQ", catalogHints["Qwen4-35B-A3B-STQ"], hw16); f != "Qwen4-35B-A3B-STQ-3.000bpw-16GB.basalt" {
		t.Errorf("16GB STQ default = %q", f)
	}
	if f := recommendedDefaultFile("Qwen4-35B-A3B-STQ", catalogHints["Qwen4-35B-A3B-STQ"], hw12); f != "Qwen4-35B-A3B-STQ-2.750bpw-12GB.basalt" {
		t.Errorf("12GB STQ default = %q", f)
	}
	if f := recommendedDefaultFile("Qwen4-35B-A3B-STQ", catalogHints["Qwen4-35B-A3B-STQ"], hw8); f != "Qwen4-35B-A3B-STQ-2.500bpw-8GB.basalt" {
		t.Errorf("8GB STQ default = %q", f)
	}
	if !isCatalogEntryInstalled("Qwen4-35B-A3B-STQ", "", []string{"qwen4-35b-a3b-stq-3.000bpw-16gb.basalt"}) {
		t.Errorf("STQ file should mark Qwen4-35B-A3B-STQ installed")
	}
	if isCatalogEntryInstalled("Qwen4-35B-A3B", "", []string{"qwen4-35b-a3b-stq-3.000bpw-16gb.basalt"}) {
		t.Errorf("STQ file must NOT mark stock Qwen4-35B-A3B installed")
	}

	// 5. LiveClearCache hits POST /v1/cache/clear on webPort when split
	var hitPath string
	webSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hitPath = r.URL.Path
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"status":"ok","conversations":2,"ram_mib":512,"disk_conversations":3,"disk_mib":1024}`))
	}))
	defer webSrv.Close()
	wu, _ := url.Parse(webSrv.URL)
	wPort, _ := strconv.Atoi(wu.Port())
	liveApp := &App{serverPort: 8080, serverWebPort: wPort}
	msg, err := liveApp.LiveClearCache()
	if err != nil {
		t.Fatalf("LiveClearCache failed: %v", err)
	}
	if hitPath != "/v1/cache/clear" || !strings.Contains(msg, "512 MiB") || !strings.Contains(msg, "1024 MiB") {
		t.Errorf("unexpected LiveClearCache result: path=%q msg=%q", hitPath, msg)
	}
}

func TestV090FeaturesMistral5AndReclaim(t *testing.T) {
	// 1. Mistral 5 Nano capabilities, KV validation, catalog fit & installed matching
	tmp := t.TempDir()
	m5Path := filepath.Join(tmp, "models", "Mistral-5-Nano-Preview-MXFP4.basalt")
	m5 := LocalModel{
		Path:      m5Path,
		FileName:  "Mistral-5-Nano-Preview-MXFP4.basalt",
		SizeGB:    59.2,
		Arch:      "mistral5",
		ModelName: "Mistral-5-Nano",
	}
	m5.ComputeCapabilities()
	if m5.MaxContextCap != 1048576 {
		t.Errorf("mistral5 MaxContextCap = %d, want 1048576", m5.MaxContextCap)
	}
	if !m5.SupportsVision || !m5.SupportsMultiSlot || m5.SupportsPLE {
		t.Errorf("unexpected mistral5 capabilities: vision=%v multiSlot=%v ple=%v", m5.SupportsVision, m5.SupportsMultiSlot, m5.SupportsPLE)
	}
	if got := m5.BestKV("fp16", false); got != "fp8" {
		t.Errorf("mistral5 BestKV(fp16) = %q, want fp8 (fp16 unsupported)", got)
	}
	if got := m5.BestKV("int8", false); got != "int8" {
		t.Errorf("mistral5 BestKV(int8) = %q, want int8", got)
	}
	if !isCatalogEntryInstalled("Mistral-5-Nano", "", []string{"mistral-5-nano-preview-mxfp4.basalt"}) {
		t.Errorf("Mistral-5-Nano file should match catalog entry")
	}

	app := &App{
		basaltDir:   tmp,
		modelsDir:   filepath.Join(tmp, "models"),
		localModels: []LocalModel{m5},
		hwInfo:      HardwareInfo{GPU: GPUInfo{TotalMiB: 16303}, RAMTotalGB: 61.4},
	}
	if _, lvl := app.hardwareFitFor(CatalogEntryRaw{ID: "Mistral-5-Nano", ExpertsInRAM: true}, app.hwInfo); lvl != "ideal" {
		t.Errorf("16GB+64GB Mistral-5-Nano expected ideal, got %q", lvl)
	}
	if def := recommendedDefaultFile("Mistral-5-Nano", catalogHints["Mistral-5-Nano"], app.hwInfo); def != "Mistral-5-Nano-Preview-MXFP4.basalt" {
		t.Errorf("Mistral-5-Nano defaultFile = %q", def)
	}

	// 2. parsePeerReserveMiB: single int, list array, whitespace, invalid
	if v, ok := parsePeerReserveMiB("600"); !ok || v != 600 {
		t.Errorf("parsePeerReserveMiB(600) = %#v (%v), want 600", v, ok)
	}
	if v, ok := parsePeerReserveMiB(" 600 , 1200 "); !ok {
		t.Errorf("parsePeerReserveMiB list failed")
	} else if arr, isArr := v.([]int); !isArr || len(arr) != 2 || arr[0] != 600 || arr[1] != 1200 {
		t.Errorf("parsePeerReserveMiB list = %#v, want []int{600, 1200}", v)
	}
	if _, ok := parsePeerReserveMiB("600, -1"); ok {
		t.Errorf("parsePeerReserveMiB should reject negative value")
	}
	if _, ok := parsePeerReserveMiB("abc"); ok {
		t.Errorf("parsePeerReserveMiB should reject non-integer")
	}

	// 3. Mistral 5 forced vision=dynamic + all 4 new v0.9.0 flags + peer-reserve-mib list + profile roundtrip
	form := ServerConfigForm{
		SelectedModelPaths: []string{m5Path},
		MaxContext:         131072,
		KV:                 "fp16",
		Slots:              4,
		Vision:             "cpu",
		VisionExe:          "bin/basalt-vision.exe",
		GPU:                "0,1",
		GPUMode:            "peer",
		PeerReserveMiB:     "600, 1200",
		NoPromptSplit:      true,
		ReasoningWrapUp:    "bare",
		ConvIdleSeconds:    "300",
		PoolSpread:         true,
	}
	cfgPath := filepath.Join(tmp, "v090_config.json")
	cfg, err := app.buildConfigMap(form, cfgPath)
	if err != nil {
		t.Fatalf("buildConfigMap v0.9.0 failed: %v", err)
	}
	m0 := cfg["models"].([]map[string]interface{})[0]
	eng := cfg["engine"].(map[string]interface{})
	srv := cfg["server"].(map[string]interface{})
	if m0["vision"] != "dynamic" {
		t.Errorf("mistral5 vision = %v, want dynamic", m0["vision"])
	}
	if _, hasExe := m0["vision-exe"]; hasExe {
		t.Errorf("mistral5 must not emit vision-exe")
	}
	if m0["kv"] != "fp8" {
		t.Errorf("mistral5 kv = %v, want fp8", m0["kv"])
	}
	if arr, ok := eng["peer-reserve-mib"].([]int); !ok || len(arr) != 2 || arr[0] != 600 || arr[1] != 1200 {
		t.Errorf("engine.peer-reserve-mib = %#v, want []int{600, 1200}", eng["peer-reserve-mib"])
	}
	if eng["no-prompt-split"] != true {
		t.Errorf("engine.no-prompt-split = %v, want true", eng["no-prompt-split"])
	}
	if eng["reasoning-wrap-up"] != "bare" {
		t.Errorf("engine.reasoning-wrap-up = %v, want bare", eng["reasoning-wrap-up"])
	}
	if eng["conversation-idle-seconds"] != 300 {
		t.Errorf("engine.conversation-idle-seconds = %v, want 300", eng["conversation-idle-seconds"])
	}
	if srv["pool-spread"] != true {
		t.Errorf("server.pool-spread = %v, want true", srv["pool-spread"])
	}

	// Profile Save -> Load roundtrip preserves all new v0.9.0 options
	savedPath, err := app.SaveConfigProfile("v090-test", form)
	if err != nil {
		t.Fatalf("SaveConfigProfile failed: %v", err)
	}
	loaded, err := app.LoadConfigProfile(savedPath)
	if err != nil {
		t.Fatalf("LoadConfigProfile failed: %v", err)
	}
	if !loaded.NoPromptSplit || !loaded.PoolSpread || loaded.ReasoningWrapUp != "bare" || loaded.ConvIdleSeconds != "300" || loaded.PeerReserveMiB != "600, 1200" {
		t.Errorf("profile roundtrip mismatch: noPromptSplit=%v poolSpread=%v wrapUp=%q idle=%q peerRes=%q",
			loaded.NoPromptSplit, loaded.PoolSpread, loaded.ReasoningWrapUp, loaded.ConvIdleSeconds, loaded.PeerReserveMiB)
	}

	// 4. Preflight reports that mistral5 split becomes peer and vision=cpu becomes dynamic
	splitForm := form
	splitForm.GPUMode = "split"
	report := app.RunPreflightCheck(splitForm)
	foundSplitWarn := false
	foundVisionWarn := false
	for _, it := range report.Items {
		if it.Level == "warn" && strings.Contains(it.Title, "gpu-mode adjusted") {
			foundSplitWarn = true
		}
		if it.Level == "warn" && strings.Contains(it.Title, "vision adjusted") {
			foundVisionWarn = true
		}
	}
	if !foundSplitWarn || !foundVisionWarn {
		t.Errorf("expected mistral5 split warn (%v) and vision warn (%v), got %+v", foundSplitWarn, foundVisionWarn, report.Items)
	}

	// 5. formatBasaltReclaimMiB sums basalt.exe + basalt-vision.exe and ignores Basalt-Manager.exe & other apps
	gpuUUIDs := map[string]int{
		"GPU-AAA": 0,
		"GPU-BBB": 1,
	}
	csv := strings.Join([]string{
		"GPU-BBB, C:\\Apps\\basalt\\bin\\basalt.exe, 3100",
		"GPU-AAA, C:\\Apps\\basalt\\bin\\basalt.exe, 14000",
		"GPU-AAA, C:\\Apps\\basalt\\bin\\basalt-vision.exe, 512",
		"GPU-AAA, C:\\Apps\\basalt\\Basalt-Manager.exe, 180",
		"GPU-AAA, C:\\Windows\\explorer.exe, 250",
		"GPU-UNKNOWN, C:\\Apps\\basalt\\bin\\basalt.exe, 999",
	}, "\n")
	if got := formatBasaltReclaimMiB(gpuUUIDs, csv); got != "0:14512,1:3100" {
		t.Errorf("formatBasaltReclaimMiB = %q, want %q", got, "0:14512,1:3100")
	}

	// 6. Optional live validation against installed basalt.exe when >= v0.9.0
	parent, _ := filepath.Abs("..")
	basaltExe := filepath.Join(parent, "bin", "basalt.exe")
	if fileExists(basaltExe) {
		wsApp := &App{basaltDir: parent}
		ver := wsApp.RefreshVersion()
		if !isSemverNewer("v0.9.0", ver) {
			raw, _ := json.MarshalIndent(cfg, "", "  ")
			_ = os.WriteFile(cfgPath, raw, 0644)
			cmd := exec.Command(basaltExe, "config", "check", cfgPath, "--json")
			cmd.Dir = parent
			out, err := cmd.CombinedOutput()
			if err != nil {
				t.Fatalf("Basalt %s config check rejected v0.9.0 config!\nError: %v\nOutput: %s", ver, err, string(out))
			}
			t.Logf("Basalt %s config check passed v0.9.0 config: %s", ver, strings.TrimSpace(string(out)))
		} else {
			t.Logf("Skipping live v0.9.0 config check (installed Basalt is %s < v0.9.0)", ver)
		}
	}
}

func TestUseBasaltDirChecksAndMovesModelsFolder(t *testing.T) {
	root := t.TempDir()
	good, stray := filepath.Join(root, "basalt"), filepath.Join(root, "downloads")
	for _, d := range []string{filepath.Join(good, "bin"), filepath.Join(stray, "models")} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.WriteFile(filepath.Join(good, "bin", "basalt.exe"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a := &App{basaltDir: stray, modelsDir: filepath.Join(stray, "models"), stateFile: filepath.Join(root, "state.json")}
	if a.useBasaltDir(stray) == nil {
		t.Fatal("a folder without bin\\basalt.exe must be refused")
	}
	if err := a.useBasaltDir(good); err != nil || a.basaltDir != good || a.modelsDir != filepath.Join(good, "models") {
		t.Fatalf("got %v, %s, %s", err, a.basaltDir, a.modelsDir)
	}
	// a models folder with packs in it stays
	own := filepath.Join(stray, "models")
	if err := os.WriteFile(filepath.Join(own, "x.basalt"), nil, 0o644); err != nil {
		t.Fatal(err)
	}
	a.modelsDir = own
	if err := a.useBasaltDir(good); err != nil || a.modelsDir != own {
		t.Fatalf("got %v, %s", err, a.modelsDir)
	}
}
