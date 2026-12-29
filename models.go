package main

import (
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
)

const (
	AppTitle               = "Basalt Manager"
	AppVersion             = "2.16.0"
	GitHubRepo             = "jesdga95/basalt"
	GitHubLatestAPI        = "https://api.github.com/repos/" + GitHubRepo + "/releases/latest"
	GitHubReleasesAPI      = "https://api.github.com/repos/" + GitHubRepo + "/releases?per_page=6"
	GitHubReleasesUI       = "https://github.com/" + GitHubRepo + "/releases"
	GitHubModelsRawURL     = "https://raw.githubusercontent.com/" + GitHubRepo + "/main/docs/models/models.json"
	ManagerGitHubRepo      = "osxdoc/basalt-manager"
	ManagerGitHubLatestAPI = "https://api.github.com/repos/" + ManagerGitHubRepo + "/releases/latest"
	ManagerGitHubUI        = "https://github.com/" + ManagerGitHubRepo + "/releases"
)

var (
	basaltReleaseDirs        = []string{"bin", "serve", "docs"}
	basaltReleaseDataSubdirs = []string{"bench", "draft-vocab", "profiles"}
	basaltReleaseFiles       = []string{"README.md", "pyproject.toml", "uv.lock", "requirements.txt", "LICENSE", "THIRD_PARTY_LICENSES"}
	basaltProtectedToolFiles = map[string]bool{
		"download_model.py": true,
	}
)

var archKVOptions = map[string][]string{
	"qwen4exp":    {"int8", "fp16", "nvfp4", "k8v4", "k8v5"},
	"qwen35":      {"int8", "fp16", "nvfp4", "k8v5"},
	"qwen35moe":   {"int8", "fp16", "nvfp4", "k8v5"},
	"inkling2":    {"int8", "fp8", "fp16", "nvfp4"},
	"gemma4":      {"fp8", "fp16", "nvfp4"},
	"deepseek41":  {"fp8", "fp16"},
	"hy4flash":    {"fp8", "fp16", "int8", "nvfp4", "f32"},
	"ernie55":     {"fp8", "fp16"},
	"glm5next":    {"fp16"},
	"mistral5":    {"fp8", "int8"},
	"museglimmer": {"int8", "nvfp4", "fp8", "fp16"},
}

var archMaxCtx = map[string]int{
	"qwen4exp":    1048576,
	"qwen35":      262144,
	"qwen35moe":   262144,
	"inkling2":    1048576,
	"gemma4":      262144,
	"deepseek41":  1048576,
	"hy4flash":    1048576,
	"ernie55":     1048576,
	"glm5next":    1048576,
	"mistral5":    1048576,
	"museglimmer": 1048576,
}

type CatalogHint struct {
	SizeGB      float64 `json:"sizeGb"`
	MinVRAMGB   float64 `json:"minVramGb"`
	RecRAMGB    float64 `json:"recRamGb"`
	DefaultFile string  `json:"defaultFile"`
	Note        string  `json:"note"`
	Pack        string  `json:"pack,omitempty"` // used when docs/models/models.json names no pack
}

var communityCatalogEntries = []CatalogEntryRaw{
	{
		ID:           "Qwen4-35B-A3B-STQ",
		Name:         "Qwen4 35B A3B STQ-Trellis (8/12/16 GB VRAM)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image", "video"},
		MaxGPUs:      1,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/florian862-art/Qwen4-35B-A3B-STQ-Basalt",
		Packs: []string{
			"Qwen4-35B-A3B-STQ-2.000bpw-6GB-8GB.basalt",
			"Qwen4-35B-A3B-STQ-2.500bpw-8GB.basalt",
			"Qwen4-35B-A3B-STQ-2.750bpw-12GB.basalt",
			"Qwen4-35B-A3B-STQ-3.000bpw-16GB.basalt",
			"Qwen4-35B-A3B-STQ-4.000bpw-24GB.basalt",
		},
		Guide: "qwen4-35b-a3b.md",
	},
	{
		ID:           "Qwen4-35B-A3B-Unbound",
		Name:         "Qwen4 35B A3B Unbound (Uncensored)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image", "video"},
		MaxGPUs:      1,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/nokeepai/Qwen4-35B-A3B-Unbound-Basalt",
		Packs: []string{
			"Qwen4-35B-A3B-Unbound-NVFP4.basalt",
			"Qwen4-35B-A3B-Unbound-NVFP4-PLE-Q8_0.basalt",
			"Qwen4-35B-A3B-Unbound-MXFP8.basalt",
			"Qwen4-35B-A3B-Unbound-MXFP8-PLE-Q8_0.basalt",
		},
		Guide: "qwen4-35b-a3b.md",
	},
	{
		ID:           "Qwen4-35B-A3B-Abliterated",
		Name:         "Qwen4 35B A3B Abliterated (SC117)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image", "video"},
		MaxGPUs:      1,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/SC117/Qwen4-35B-A3B-abliterated-Basalt",
		Packs: []string{
			"Qwen4-35B-A3B-abliterated-NVFP4.basalt",
			"Qwen4-35B-A3B-abliterated-MXFP8.basalt",
		},
		Guide: "qwen4-35b-a3b.md",
	},
	{
		ID:           "DeepSeek-V4.1-Flash-1214",
		Name:         "DeepSeek V4.1 Flash 1214 (official v0.8.0)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image"},
		MaxGPUs:      5,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/jesdga/DeepSeek-V4.1-Flash-1214-Basalt",
		Packs: []string{
			"DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt",
			"DeepSeek-V4.1-Flash-1214-01.basalt",
			"DeepSeek-V4.1-Flash-1214-02.basalt",
		},
		Guide: "deepseek41.md",
	},
	{
		ID:           "DeepSeek-V4.1-Flash-1017-STQ",
		Name:         "DeepSeek V4.1 Flash 1017 STQ-Trellis (Community)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image"},
		MaxGPUs:      5,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/florian862-art/DeepSeek-V4.1-Flash-1017-STQ-Basalt",
		Packs: []string{
			"DeepSeek-V4.1-Flash-1017-STQ-1.75bpw-Q8Trunk.basalt",
			"DeepSeek-V4.1-Flash-1017-STQ-2.750bpw.basalt",
			"DeepSeek-V4.1-Flash-1017-STQ-FullLoopCoda.basalt",
		},
		Guide: "deepseek41.md",
	},
	{
		ID:           "Hy4.1-flash-STQ",
		Name:         "Hy4.1-flash STQ-Trellis (Community)",
		Type:         "moe",
		MaxContext:   1048576,
		Input:        []string{"text", "image"},
		MaxGPUs:      4,
		ExpertsInRAM: true,
		Pack:         "https://huggingface.co/florian862-art/Hy4.1-flash-STQ-Basalt",
		Packs: []string{
			"Hy4.1-Flash-STQ-3.000bpw-exp.basalt",
			"Hy4.1-Flash-STQ-3.500bpw-exp.basalt",
			"Hy4.1-Flash-STQ-4.000bpw-exp.basalt",
		},
		Guide: "hy41-flash.md",
	},
	{
		ID:           "Muse-Glimmer-1.5-30B-STQ",
		Name:         "Muse Glimmer 1.5 STQ-Trellis (12/16/24 GB VRAM)",
		Type:         "dense",
		MaxContext:   1048576,
		Input:        []string{"text", "image", "video"},
		MaxGPUs:      8,
		ExpertsInRAM: false,
		Pack:         "https://huggingface.co/florian862-art/Muse-Glimmer-1.5-30B-STQ-Basalt",
		Packs: []string{
			"Muse-Glimmer-1.5-30B-STQ-2.00bpw-Attn2.50.basalt",
			"Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt",
			"Muse-Glimmer-1.5-30B-STQ-3.00bpw-Attn3.50.basalt",
			"Muse-Glimmer-1.5-30B-STQ-3.50bpw-Attn4.00.basalt",
		},
		Guide: "museglimmer.md",
	},
}

var catalogHints = map[string]CatalogHint{
	"Qwen4-35B-A3B": {
		SizeGB: 34.4, MinVRAMGB: 12, RecRAMGB: 48,
		DefaultFile: "Qwen4-35B-A3B-NVFP4.basalt",
		Note:        "Top all-rounder and coding (DFlash 2 / MTP / DMTP, 1M ctx, vision/video, PLE in RAM). NVFP4 (34.4 GB) is ideal for 16 GB VRAM + 48-64 GB RAM; 8-bit MXFP8 for 32-96 GB VRAM (peer too). Tip for 16 GB VRAM: see also Qwen4 STQ-Trellis (all experts in VRAM).",
	},
	"Qwen4-35B-A3B-STQ": {
		SizeGB: 28.5, MinVRAMGB: 8, RecRAMGB: 24,
		DefaultFile: "Qwen4-35B-A3B-STQ-3.000bpw-16GB.basalt",
		Note:        "Officially documented STQ-Trellis (v8) community packs by florian862-art (1.5–4.0 bpw per expert, Q8 trunk, DFlash 2 + MTP + vision/video). 3.000bpw-16GB (11.39 GiB experts) fits almost completely in 16 GB VRAM (256K ctx with --kv nvfp4). Variants for 16 GB, 12 GB and 8 GB VRAM (single GPU).",
	},
	"Qwen4-35B-A3B-Unbound": {
		SizeGB: 34.4, MinVRAMGB: 16, RecRAMGB: 48,
		DefaultFile: "Qwen4-35B-A3B-Unbound-NVFP4.basalt",
		Note:        "Uncensored #1 (nokeepai v1.3): low-drift tuning without refusals (~0.2%), 0% Chinese language leakage, strong at writing/RP and coding. Full Qwen4 stack (NVFP4, dense_i8, BF16 vision/video, 1207 MTP + DFlash 2, 1M ctx). Default: IQ4_NL PLE (34.4 GB, ideal for 16 GB VRAM + 48-64 GB RAM); PLE-Q8_0 (44.6 GB) is on Hugging Face too.",
	},
	"Qwen4-35B-A3B-Abliterated": {
		SizeGB: 34.4, MinVRAMGB: 16, RecRAMGB: 48,
		DefaultFile: "Qwen4-35B-A3B-abliterated-NVFP4.basalt",
		Note:        "Uncensored #2 (SC117 tensor transplant): pure L8-L33 abliteration directly on the official jesdga pack without style fine-tuning (vision/video, MTP + DFlash 2, 1M ctx kept byte-identical). Default: NVFP4 (34.4 GB, ideal for 16 GB VRAM + 48-64 GB RAM); MXFP8 (61.9 GB for 32-96 GB VRAM) is on Hugging Face too.",
	},
	"DeepSeek-V4.1-Flash-1214": {
		SizeGB: 260.0, MinVRAMGB: 16, RecRAMGB: 128,
		DefaultFile: "DeepSeek-V4.1-Flash-1214-UD-IQ1_M.basalt",
		Note:        "Official 1214 release (Basalt v0.8.0): UD-IQ1_M (260 GB on disk, ~121 GiB active incl. DSpark drafter and vision; Engram stays on NVMe with --ple-io direct). Also runs on 16 GB VRAM + 64 GB RAM with NVMe spill (1 slot, --kv fp8, conversation cache RAM = 0, optional --route-prior 0.1). A native MXFP4/MXFP8 pack (511 GB, 2 parts v3) is on Hugging Face too.",
	},
	"DeepSeek-V4.1-Flash-1017-STQ": {
		SizeGB: 272.8, MinVRAMGB: 16, RecRAMGB: 128,
		DefaultFile: "DeepSeek-V4.1-Flash-1017-STQ-1.75bpw-Q8Trunk.basalt",
		Note:        "Officially documented STQ-Trellis v8 pack (florian862-art): 1.75 bpw (~121 GiB active, Q8 trunk, DSpark + vision, clearly better quality, KLD 0.2153 vs. 0.2779 for UD-IQ1_M). Runs on 64 GB RAM with NVMe spill, from 128 GB RAM without any spill.",
	},
	"Qwen3.8-Flash-Next": {
		SizeGB: 87.6, MinVRAMGB: 16, RecRAMGB: 64,
		DefaultFile: "Qwen3.8-FN-UD-IQ3_XXS.basalt",
		Note:        "125B+51B MoE (6B active, MTP, vision/video). The n-gram table stays on the SSD. On 64 GB RAM, UD-IQ3_XXS (~45 GiB experts, 0 spill), UD-IQ4_XS (~1-5 GiB spill) or EXL3 3.18 bpw run very fast (~75-170 tok/s). NVFP4-DQ6_K from 96-128 GB RAM.",
	},
	"Gemma-4-26B-A4B": {
		SizeGB: 18.4, MinVRAMGB: 16, RecRAMGB: 32,
		DefaultFile: "Gemma-4-26B-A4B-it-NVFP4-F8.basalt",
		Note:        "Very fast MoE with vision and strong reasoning (83-108/128 experts directly in 16 GB VRAM with --kv fp8, >140-220 tok/s).",
	},
	"Inkling-2-Mini": {
		SizeGB: 19.6, MinVRAMGB: 16, RecRAMGB: 32,
		DefaultFile: "Inkling-2-Mini-NVFP4-MX8.basalt",
		Note:        "Strong 26B/3.4B coding and tool MoE (DSpark, 1M ctx, vision). Fits almost completely in 16 GB VRAM, the rest sits in RAM.",
	},
	"Gemma-4-12B": {
		SizeGB: 14.4, MinVRAMGB: 16, RecRAMGB: 16,
		DefaultFile: "Gemma-4-12B-it-F8.basalt",
		Note:        "Dense, fits 100% in 16 GB VRAM (up to ~192K ctx with --kv fp8, no RAM offload, text only).",
	},
	"Qwen3.8-27B": {
		SizeGB: 21.2, MinVRAMGB: 24, RecRAMGB: 24,
		DefaultFile: "Qwen3.8-27B-QUASAR-NVFP4.basalt",
		Note:        "Dense without RAM offload: 16.0 GiB VRAM with DFlash-2 (14.0 GiB without) + KV cache. Not usable on a 16 GB desktop GPU -> needs >= 24 GB VRAM.",
	},
	"Qwen3.6-35B-A3B": {
		SizeGB: 22.6, MinVRAMGB: 24, RecRAMGB: 32,
		DefaultFile: "Qwen3.6-35B-A3B-NVFP4.basalt",
		Note:        "Deprecated in Basalt v0.12.0 and no longer included in prebuilt releases (build from source with -DBASALT_MODELS=qwen35moe). Use Qwen4-35B-A3B instead.",
	},
	"Gemma-4-31B": {
		SizeGB: 26.1, MinVRAMGB: 32, RecRAMGB: 32,
		DefaultFile: "Gemma-4-31B-it-NVFP4-F8.basalt",
		Note:        "Dense, GPU only (20.6 GiB weights + KV) -> needs >= 32 GB VRAM.",
	},
	"Hy4.1-flash": {
		SizeGB: 158.8, MinVRAMGB: 16, RecRAMGB: 96,
		DefaultFile: "Hy4.1-flash-NVFP4.basalt",
		Note:        "New in Basalt v0.12.0: Tencent's Hy4.1-flash with DFly2.1 drafter, vision and 1M context. NVFP4 loads ~85.4 GiB + 59 GiB Engram (direct from SSD by default). Smaller community STQ-Trellis packs (3.000–4.000 bpw) are also available.",
	},
	"Hy4.1-flash-STQ": {
		SizeGB: 131.3, MinVRAMGB: 16, RecRAMGB: 96,
		DefaultFile: "Hy4.1-Flash-STQ-3.000bpw-exp.basalt",
		Note:        "Officially documented STQ-Trellis v8 packs by florian862-art (3.000/3.500/4.000 bpw, 60.9–78.2 GiB active + 59 GiB Engram on SSD with --ple-io direct). Runs on 1 GPU, 2-GPU split, or multi-GPU peer.",
	},
	"Hy4-flash": {
		SizeGB: 158.7, MinVRAMGB: 16, RecRAMGB: 96,
		DefaultFile: "Hy4-flash-NVFP4.basalt",
		Note:        "NVFP4: 78 GiB experts + 59 GiB Engram (128 GB RAM). On 64 GB RAM only the community hybrid Q4_K/Q3_K (~71 GiB) with ~20-25 GiB SSD spill (noticeably slower than Flash-Next).",
	},
	"GLM-5.3-Flash": {
		SizeGB: 93.3, MinVRAMGB: 16, RecRAMGB: 96,
		DefaultFile: "",
		Note:        "78 GiB experts (UD-IQ1_S, strong quality loss, KLD 0.75); no ready-made HF pack (GGUF conversion). Not recommended on 64 GB RAM.",
	},
	"DeepSeek-V4.1-Flash": {
		SizeGB: 260.0, MinVRAMGB: 16, RecRAMGB: 128,
		DefaultFile: "DeepSeek-V4.1-Flash-1017-UD-IQ1_M.basalt",
		Note:        "Older 1017 checkpoint (for newer quality see DeepSeek-V4.1-Flash-1214 above): UD-IQ1_M (~121 GiB active, Engram stays on NVMe). Runs on 64 GB RAM with NVMe spill; 0% spill from 128 GB RAM.",
	},
	"ERNIE-5.5-Flash": {
		SizeGB: 166.7, MinVRAMGB: 16, RecRAMGB: 192,
		DefaultFile: "ERNIE-5.5-Flash-Preview-MXFP4.basalt",
		Note:        "152.6 GiB loaded (192 GB RAM recommended). Not usable on 64 GB RAM.",
	},
	"Mistral-5-Nano": {
		SizeGB: 59.2, MinVRAMGB: 16, RecRAMGB: 64,
		DefaultFile: "Mistral-5-Nano-Preview-MXFP4.basalt",
		Note:        "New in Basalt v0.9.0: 95B/7B MoE (MXFP4/MXFP8, 55.15 GiB, 1M context, vision with --vision dynamic, MTP drafter --spec 4, up to 64 slots). Runs on 16-32 GB VRAM + 64 GB RAM and with up to 5 peers (--gpu-mode peer; no layer split). Since v0.10.0 faster attention and drafter, long prompts run in passes.",
	},
	"Muse-Glimmer-1.5-30B": {
		SizeGB: 19.3, MinVRAMGB: 24, RecRAMGB: 32,
		DefaultFile: "Muse-Glimmer-1.5-30B-NVFP4.basalt",
		Note:        "New in Basalt v0.10.0: Meta's dense 30B model (NVFP4, 1M context, vision/video with --vision dynamic, DFlash-2 drafter --spec 16, up to 64 slots, --kv nvfp4). 14.6 GiB of weights plus 1.7 GiB of drafter must fit on the card, no RAM offload: needs >= 24 GB VRAM or two 16 GB cards (--gpu-mode split). For one 12 or 16 GB card see Muse Glimmer STQ.",
		Pack:        "https://huggingface.co/jesdga/Muse-Glimmer-1.5-Basalt",
	},
	"Muse-Glimmer-1.5-30B-STQ": {
		SizeGB: 13.3, MinVRAMGB: 12, RecRAMGB: 16,
		DefaultFile: "Muse-Glimmer-1.5-30B-STQ-2.50bpw-Attn3.00.basalt",
		Note:        "Officially documented dense STQ packs by florian862-art (Basalt v0.11.0). 2.50bpw fits on a 16 GB card under Windows with drafter and pictures, 3.00bpw and 3.50bpw only without the drafter (--spec 0). 2.00bpw for 12 GB, 3.50bpw for 24 GB. Dense, no RAM offload.",
	},
}

// packSizesGB: download sizes (GB) of packs the catalog picks for other hardware
// than the one in catalogHints.
var packSizesGB = map[string]float64{
	"Qwen3.8-FN-NVFP4-DQ6_K.basalt":                    131.7,
	"Qwen4-35B-A3B-STQ-2.750bpw-12GB.basalt":           27.5,
	"Qwen4-35B-A3B-STQ-2.500bpw-8GB.basalt":            26.5,
	"Muse-Glimmer-1.5-30B-STQ-2.00bpw-Attn2.50.basalt": 11.7,
	"Muse-Glimmer-1.5-30B-STQ-3.50bpw-Attn4.00.basalt": 16.5,
	"Hy4.1-Flash-STQ-3.000bpw-exp.basalt":              131.3,
	"Hy4.1-Flash-STQ-3.500bpw-exp.basalt":              140.6,
	"Hy4.1-Flash-STQ-4.000bpw-exp.basalt":              149.9,
}

// AppState matches the existing manager_state.json format for 100% compatibility.
type AppState struct {
	BasaltDir      string                            `json:"basalt_dir"`
	ModelsDir      string                            `json:"models_dir"`
	ProbeOverrides map[string]map[string]interface{} `json:"probe_overrides"`
	// FitOverrides: per model file, values learned from this machine's start failures (e.g. vram-reserve-mib)
	FitOverrides map[string]map[string]interface{} `json:"fit_overrides,omitempty"`
	SavedForm    *ServerConfigForm                 `json:"saved_form,omitempty"`
	// Measurements: per model file, the result of the last test run
	Measurements map[string]Measurement `json:"measurements,omitempty"`
	// Language: "en" or "de"; empty follows Windows
	Language string `json:"language,omitempty"`
	// EndApps: the user's last choice per background program (full lower-case path)
	EndApps map[string]bool `json:"end_apps,omitempty"`
	// ActiveConfigSHA: SHA-256 of the gui_active.json this manager wrote last.
	// Basalt's web console can edit that file since v0.11.0.
	ActiveConfigSHA string `json:"active_config_sha,omitempty"`
}

type ContextLimitInfo struct {
	Starts int `json:"starts"`
	Fits   int `json:"fits"`
}

type ModelPlanSummary struct {
	Verdict          string                      `json:"verdict"`
	Why              string                      `json:"why,omitempty"`
	VRAMExperts      int                         `json:"vramExperts"`
	VRAMExpertsFull  int                         `json:"vramExpertsFull,omitempty"`
	TotalExperts     int                         `json:"totalExperts"`
	ExpertTotalBytes int64                       `json:"expertTotalBytes,omitempty"`
	VRAMShare        float64                     `json:"vramShare"`
	HostExperts      int                         `json:"hostExperts"`
	CardUsedMiB      int                         `json:"cardUsedMib"`
	CardTotalMiB     int                         `json:"cardTotalMib"`
	HostTotalGiB     float64                     `json:"hostTotalGib"`
	HostAvailableGiB float64                     `json:"hostAvailableGib,omitempty"`
	LargestContext   map[string]ContextLimitInfo `json:"largestContext,omitempty"`
}

type LocalModel struct {
	Path                  string                 `json:"path"`
	FileName              string                 `json:"fileName"`
	Alias                 string                 `json:"alias"`
	SizeGB                float64                `json:"sizeGb"`
	PartsCount            int                    `json:"partsCount,omitempty"`
	Arch                  string                 `json:"arch"`
	ModelName             string                 `json:"modelName"`
	SpecDefault           int                    `json:"specDefault"`
	Dense                 bool                   `json:"dense,omitempty"` // no routed experts: the whole model is on the card
	DrafterTooBig         bool                   `json:"drafterTooBig,omitempty"` // the card holds a useful context only without the drafter
	// ContextRefused: the engine refused this context in the larger KV format, although its plan allowed it
	ContextRefused        int                    `json:"-"`
	SupportedKV           []string               `json:"supportedKv,omitempty"`
	DefaultKV             string                 `json:"defaultKv,omitempty"`
	SupportsPLE           bool                   `json:"supportsPle"`
	SupportsDrafterChoice bool                   `json:"supportsDrafterChoice"`
	SupportsVision        bool                   `json:"supportsVision"`
	SupportsMultiSlot     bool                   `json:"supportsMultiSlot"`
	SupportsNVFP4KV       bool                   `json:"supportsNvfp4Kv"`
	SupportsAdaptive      bool                   `json:"supportsAdaptive"`
	SupportsProfileSave   bool                   `json:"supportsProfileSave"`
	SupportsRelaxedDraft  bool                   `json:"supportsRelaxedDraft"`
	SupportsLossyRouting  bool                   `json:"supportsLossyRouting"`
	MaxContextCap         int                    `json:"maxContextCap"`
	PlanSummary           *ModelPlanSummary      `json:"planSummary,omitempty"`
	PlanRaw               map[string]interface{} `json:"planRaw,omitempty"`
}

func isQwen4_35B(modelName, fileName string) bool {
	norm := strings.ToLower(modelName + " " + fileName)
	compact := strings.NewReplacer("-", "", "_", "", ".", "", " ", "").Replace(norm)
	return strings.Contains(compact, "qwen435b")
}

func appendVariantTagIfMissing(baseAlias, fileName string) string {
	lowAlias := strings.ToLower(baseAlias)
	lowFile := strings.ToLower(fileName)
	variants := []struct {
		needle string
		suffix string
	}{
		{"stq", "-STQ"},
		{"unbound", "-Unbound"},
		{"abliterated", "-Abliterated"},
		{"uncensored", "-Uncensored"},
		{"heretic", "-Heretic"},
	}
	for _, v := range variants {
		if strings.Contains(lowFile, v.needle) && !strings.Contains(lowAlias, v.needle) {
			return baseAlias + v.suffix
		}
	}
	return baseAlias
}

func (m *LocalModel) ComputeCapabilities() {
	stem := strings.TrimSuffix(m.FileName, filepath.Ext(m.FileName))
	if m.ModelName != "" {
		m.Alias = appendVariantTagIfMissing(m.ModelName, m.FileName)
	} else {
		m.Alias = stem
	}
	n := strings.ToLower(m.Alias)
	if m.ModelName == "" {
		n = strings.ToLower(stem)
	}

	qwen4_35b := isQwen4_35B(m.ModelName, m.FileName)
	m.SupportsPLE = qwen4_35b || m.Arch == "deepseek41" || m.Arch == "hy4flash"
	m.SupportsDrafterChoice = qwen4_35b

	if m.Arch == "ernie55" || m.Arch == "glm5next" {
		m.SupportsVision = false
	} else if m.Arch == "gemma4" && strings.Contains(n, "12b") {
		m.SupportsVision = false
	} else {
		m.SupportsVision = true
	}

	m.SupportsMultiSlot = m.Arch != "ernie55" && m.Arch != "glm5next"
	m.SupportsAdaptive = m.Arch == "qwen4exp"
	m.SupportsProfileSave = m.Arch == "qwen4exp" || m.Arch == "deepseek41"
	m.Dense = m.PlanSummary != nil && m.PlanSummary.TotalExperts == 0
	m.SupportsRelaxedDraft = m.Arch == "qwen4exp"
	m.SupportsLossyRouting = m.Arch == "qwen4exp" || m.Arch == "deepseek41" || m.Arch == "hy4flash" || m.Arch == "ernie55"

	kvList := m.SupportedKV
	if len(kvList) == 0 {
		kvList = archKVOptions[m.Arch]
	}
	m.SupportsNVFP4KV = false
	for _, v := range kvList {
		if v == "nvfp4" {
			m.SupportsNVFP4KV = true
			break
		}
	}

	if m.Arch == "qwen4exp" {
		if qwen4_35b {
			m.MaxContextCap = 1048576
		} else {
			m.MaxContextCap = 262144
		}
	} else if capVal, ok := archMaxCtx[m.Arch]; ok {
		m.MaxContextCap = capVal
	} else {
		m.MaxContextCap = 262144
	}
}

func (m *LocalModel) BestKV(requested string, preferCompact bool) string {
	valid := m.SupportedKV
	if len(valid) == 0 {
		var ok bool
		valid, ok = archKVOptions[m.Arch]
		if !ok {
			valid = []string{"int8", "fp8", "fp16"}
		}
	}
	req := strings.ToLower(strings.TrimSpace(requested))
	// Migrate removed Basalt v0.7 q4_0 spelling cleanly to nvfp4 (v0.8.0 removed --kv q4_0)
	if req == "q4_0" {
		req = "nvfp4"
	}
	if req != "" && req != "auto" {
		for _, v := range valid {
			if v == req {
				return req
			}
		}
	}
	if preferCompact {
		for _, v := range valid {
			if v == "nvfp4" {
				return "nvfp4"
			}
		}
	}
	if m.Arch == "mistral5" {
		for _, pref := range []string{"fp8", "int8"} {
			for _, v := range valid {
				if v == pref {
					return pref
				}
			}
		}
	}
	if m.Arch == "hy4flash" {
		for _, pref := range []string{"fp8", "fp16", "int8", "nvfp4"} {
			for _, v := range valid {
				if v == pref {
					return pref
				}
			}
		}
	}
	for _, pref := range []string{"int8", "fp8", "fp16"} {
		for _, v := range valid {
			if v == pref {
				return pref
			}
		}
	}
	return valid[0]
}

// BestKVForContext picks the KV format for a given context length. When the
// requested KV is "auto" and the default format cannot start at maxCtx, by the
// plan or by an earlier refusal, it switches to nvfp4 if that holds more. This
// also applies when the plan sees too little room for both: the larger format
// would be the worse choice then.
func (m *LocalModel) BestKVForContext(requested string, preferCompact bool, maxCtx int) (kv string, autoSwitched bool) {
	// On Muse Glimmer 1.5, nvfp4 is ~5% slower than int8 and only needed for huge context,
	// so preferCompact (speed mode) does not force nvfp4 there unless maxCtx requires it.
	compact := preferCompact && m.Arch != "museglimmer"
	kv = m.BestKV(requested, compact)
	req := strings.ToLower(strings.TrimSpace(requested))
	auto := req == "" || req == "auto"
	if auto && kv != "nvfp4" && m.SupportsNVFP4KV && m.ContextRefused > 0 && maxCtx >= m.ContextRefused {
		return "nvfp4", true
	}
	if auto && m.PlanSummary != nil && maxCtx > 0 {
		if lc, ok := m.PlanSummary.LargestContext[kv]; ok && lc.Starts > 0 && maxCtx > lc.Starts {
			if nv, ok := m.PlanSummary.LargestContext["nvfp4"]; ok && nv.Starts > lc.Starts {
				return "nvfp4", true
			}
		}
	}
	return kv, false
}

type ServerConfigForm struct {
	// Basis-Einstellungen
	SelectedModelPaths []string `json:"selectedModelPaths"`
	Preset             string   `json:"preset"`
	Pins               []string `json:"pins,omitempty"` // base settings the user fixed (preset "auto" leaves them alone)
	MaxContext         int      `json:"maxContext"`
	KV                 string   `json:"kv"`
	Slots              int      `json:"slots"`
	Vision             string   `json:"vision"`
	PLE                string   `json:"ple"`
	Drafter            string   `json:"drafter"`
	VRAMReserveMiB     int      `json:"vramReserveMib"`
	RAMReserveMiB      int      `json:"ramReserveMib"`
	CacheRAMMiB        int      `json:"cacheRamMib"`
	CacheDiskMiB       int      `json:"cacheDiskMib"`
	Port               int      `json:"port"`
	IdleUnload         int      `json:"idleUnload"`
	APIKey             string   `json:"apiKey"`
	ExtraFlags         string   `json:"extraFlags"`
	LAN                bool     `json:"lan"`
	OpenBrowser        bool     `json:"openBrowser"`
	Lazy               bool     `json:"lazy"`
	VRAMElastic        bool     `json:"vramElastic"`
	Debug              bool     `json:"debug"`

	// Multi-GPU & Hardware
	GPU            string `json:"gpu,omitempty"`
	GPUMode        string `json:"gpuMode,omitempty"`
	GPUShare       string `json:"gpuShare,omitempty"`
	PeerReserveMiB string `json:"peerReserveMib,omitempty"`
	PeerExclusive  bool   `json:"peerExclusive,omitempty"`
	PeerAdaptSwaps string `json:"peerAdaptSwaps,omitempty"`
	NoPromptSplit  bool   `json:"noPromptSplit,omitempty"`
	PoolWorkers    string `json:"poolWorkers,omitempty"`
	PoolAffinity   string `json:"poolAffinity,omitempty"`

	// Reasoning, Thinking & Script Guard (v0.7.0 - v0.9.0)
	ReasoningEffort       string `json:"reasoningEffort,omitempty"`
	Terse                 bool   `json:"terse,omitempty"`
	ReasoningBudgetTokens string `json:"reasoningBudgetTokens,omitempty"`
	ReasoningWrapUp       string `json:"reasoningWrapUp,omitempty"`
	ThinkingLoopTokens    string `json:"thinkingLoopTokens,omitempty"`
	ThinkingMaxCodeblocks string `json:"thinkingMaxCodeblocks,omitempty"`
	ThinkingTemperature   string `json:"thinkingTemperature,omitempty"`
	AnswerRoom            string `json:"answerRoom,omitempty"`
	ScriptFilter          string `json:"scriptFilter,omitempty"`
	ForceCallOnReopen     bool   `json:"forceCallOnReopen,omitempty"`

	// Sampling & Grammatik
	Grammar           string `json:"grammar,omitempty"`
	GBNFGrammar       string `json:"gbnfGrammar,omitempty"`
	MoreSamplers      string `json:"moreSamplers,omitempty"`
	Temperature       string `json:"temperature,omitempty"`
	TopP              string `json:"topP,omitempty"`
	TopK              string `json:"topK,omitempty"`
	MinP              string `json:"minP,omitempty"`
	PresencePenalty   string `json:"presencePenalty,omitempty"`
	FrequencyPenalty  string `json:"frequencyPenalty,omitempty"`
	RepetitionPenalty string `json:"repetitionPenalty,omitempty"`
	PenaltyLastN      string `json:"penaltyLastN,omitempty"`
	Seed              string `json:"seed,omitempty"`
	TFS               string `json:"tfs,omitempty"`
	Typical           string `json:"typical,omitempty"`
	TopA              string `json:"topA,omitempty"`
	XTCThreshold      string `json:"xtcThreshold,omitempty"`
	XTCProbability    string `json:"xtcProbability,omitempty"`
	DynatempMin       string `json:"dynatempMin,omitempty"`
	DynatempMax       string `json:"dynatempMax,omitempty"`
	DynatempExponent  string `json:"dynatempExponent,omitempty"`
	SmoothingFactor   string `json:"smoothingFactor,omitempty"`
	SmoothingCurve    string `json:"smoothingCurve,omitempty"`

	// KV-Cache, Slots & RoPE / YaRN
	KVPool         string `json:"kvPool,omitempty"`
	KVResident     string `json:"kvResident,omitempty"`
	KVDisk         string `json:"kvDisk,omitempty"`
	RopeScaling    string `json:"ropeScaling,omitempty"`
	RopeScale      string `json:"ropeScale,omitempty"`
	RopeFreqBase   string `json:"ropeFreqBase,omitempty"`
	RopeFreqScale  string `json:"ropeFreqScale,omitempty"`
	YarnOrigCtx    string `json:"yarnOrigCtx,omitempty"`
	YarnExtFactor  string `json:"yarnExtFactor,omitempty"`
	YarnAttnFactor string `json:"yarnAttnFactor,omitempty"`
	YarnBetaFast   string `json:"yarnBetaFast,omitempty"`
	YarnBetaSlow   string `json:"yarnBetaSlow,omitempty"`

	// Expert-Cache, Speicher, PLE, Adaptive & Prefill
	ExpertMode             string `json:"expertMode,omitempty"`
	ResidentBudgetGiB      string `json:"residentBudgetGib,omitempty"`
	ExpertCache            string `json:"expertCache,omitempty"`
	VRAMSegmentMiB         string `json:"vramSegmentMib,omitempty"`
	ExpertProfile          string `json:"expertProfile,omitempty"`
	ExpertProfileSave      string `json:"expertProfileSave,omitempty"`
	ExpertProfileSaveEvery string `json:"expertProfileSaveEvery,omitempty"`
	SharedExpertArena      string `json:"sharedExpertArena,omitempty"`
	PLERowCache            string `json:"pleRowCache,omitempty"`
	PLEInflight            string `json:"pleInflight,omitempty"`
	AdaptEvery             string `json:"adaptEvery,omitempty"`
	AdaptSwaps             string `json:"adaptSwaps,omitempty"`
	AdaptDecay             string `json:"adaptDecay,omitempty"`
	Prefill                string `json:"prefill,omitempty"`
	PrefillCPUShare        string `json:"prefillCpuShare,omitempty"`
	ShortRead              string `json:"shortRead,omitempty"`
	NoPromptSkip           bool   `json:"noPromptSkip,omitempty"`

	// Drafting & Speculation
	Spec            string `json:"spec,omitempty"`
	SuffixDraft     string `json:"suffixDraft,omitempty"`
	MTPMaxT         string `json:"mtpMaxT,omitempty"`
	MTPWindow       string `json:"mtpWindow,omitempty"`
	DMTPWeights     string `json:"dmtpWeights,omitempty"`
	DraftExperts    string `json:"draftExperts,omitempty"`
	DraftVocab      string `json:"draftVocab,omitempty"`
	RelaxedDrafting string `json:"relaxedDrafting,omitempty"`
	RouteTailSkip   string `json:"routeTailSkip,omitempty"`
	RoutePrior      string `json:"routePrior,omitempty"`

	// Conversation-Cache & Checkpoints (v0.7.1 - v0.9.0)
	ConvIdleSeconds        string `json:"convIdleSeconds,omitempty"`
	ConvCacheEviction      string `json:"convCacheEviction,omitempty"`
	ConvCacheParkMode      string `json:"convCacheParkMode,omitempty"`
	ConvCachePageLock      string `json:"convCachePageLock,omitempty"`
	ConvCacheSlots         string `json:"convCacheSlots,omitempty"`
	ConvCacheMinFreeMiB    string `json:"convCacheMinFreeMib,omitempty"`
	ConvCacheMinTokens     string `json:"convCacheMinTokens,omitempty"`
	ConvCachePrefaultMiB   string `json:"convCachePrefaultMib,omitempty"`
	ConvCacheDiskQueueMiB  string `json:"convCacheDiskQueueMib,omitempty"`
	ConvCacheDiskMinTokens string `json:"convCacheDiskMinTokens,omitempty"`
	ConvCacheDir           string `json:"convCacheDir,omitempty"`
	PromptCache            string `json:"promptCache,omitempty"`
	CheckpointPoolMiB      string `json:"checkpointPoolMib,omitempty"`
	PromptCacheEvery       string `json:"promptCacheEvery,omitempty"`
	LateEditCheckpoint     bool   `json:"lateEditCheckpoint,omitempty"`
	PromptCacheRoot        string `json:"promptCacheRoot,omitempty"`
	TurnToken              string `json:"turnToken,omitempty"`
	TailRoleToken          string `json:"tailRoleToken,omitempty"`

	// Vision, Video & Medien
	VisionExe       string `json:"visionExe,omitempty"`
	MediaCache      bool   `json:"mediaCache,omitempty"`
	VisionCacheMiB  string `json:"visionCacheMib,omitempty"`
	VideoMaxTokens  string `json:"videoMaxTokens,omitempty"`
	ImageURLHosts   string `json:"imageUrlHosts,omitempty"`
	ImageDirs       string `json:"imageDirs,omitempty"`
	ImageRemoteOnly bool   `json:"imageRemoteOnly,omitempty"`

	// Server, Netzwerk, Sicherheit, Kosten & Health (v0.7.3 - v0.9.0)
	HealthLoading   string `json:"healthLoading,omitempty"`
	FitMaxTokens    *bool  `json:"fitMaxTokens,omitempty"`
	PoolSpread      bool   `json:"poolSpread,omitempty"`
	MaxLoadedModels string `json:"maxLoadedModels,omitempty"`
	MaxQueue        string `json:"maxQueue,omitempty"`
	QueueTimeout    string `json:"queueTimeout,omitempty"`
	WebHost         string `json:"webHost,omitempty"`
	WebPort         string `json:"webPort,omitempty"`
	APIKeyFile      string `json:"apiKeyFile,omitempty"`
	AllowedHosts    string `json:"allowedHosts,omitempty"`
	CORSOrigins     string `json:"corsOrigins,omitempty"`
	SessionHeaders  string `json:"sessionHeaders,omitempty"`
	MaxPayloadMiB   string `json:"maxPayloadMib,omitempty"`
	MinFreeVRAMMiB  string `json:"minFreeVramMib,omitempty"`
	StallSeconds    string `json:"stallSeconds,omitempty"`
	RequestLines    bool   `json:"requestLines,omitempty"`
	LogColors       string `json:"logColors,omitempty"`
	IdleSleep       string `json:"idleSleep,omitempty"`
	ModelCacheMiB   string `json:"modelCacheMib,omitempty"`
	TotalsFile      string `json:"totalsFile,omitempty"`
	TotalsReset     bool   `json:"totalsReset,omitempty"`
	CostIn          string `json:"costIn,omitempty"`
	CostOut         string `json:"costOut,omitempty"`
	CostCacheWrite  string `json:"costCacheWrite,omitempty"`
	CostCacheHit    string `json:"costCacheHit,omitempty"`

	// Adapters (LoRA & control vectors, v0.12.0) & Diagnose / Flight Recorder
	Adapter           string `json:"adapter,omitempty"`
	AdapterScale      string `json:"adapterScale,omitempty"`
	AdapterLayers     string `json:"adapterLayers,omitempty"`
	AdapterMode       string `json:"adapterMode,omitempty"`
	AdapterDecodeOnly bool   `json:"adapterDecodeOnly,omitempty"`
	GapWarnings       string `json:"gapWarnings,omitempty"`
	TraceRing               string `json:"traceRing,omitempty"`
	TraceDir                string `json:"traceDir,omitempty"`
	TraceGapMs              string `json:"traceGapMs,omitempty"`
	DecodeTiming            bool   `json:"decodeTiming,omitempty"`
	Profile                 bool   `json:"profile,omitempty"`
	WaitStats               bool   `json:"waitStats,omitempty"`
	Reproducible            bool   `json:"reproducible,omitempty"`
	DraftLog                string `json:"draftLog,omitempty"`

	// Per-model overrides for the multi-model router (key = file name, e.g. Qwen4-35B-A3B-NVFP4.basalt)
	ModelOverrides map[string]ModelOverride `json:"modelOverrides,omitempty"`
}

type ModelOverride struct {
	Alias           string `json:"alias,omitempty"`
	MaxContext      int    `json:"maxContext,omitempty"`
	KV              string `json:"kv,omitempty"`
	Slots           int    `json:"slots,omitempty"`
	Vision          string `json:"vision,omitempty"`
	PLE             string `json:"ple,omitempty"`
	Drafter         string `json:"drafter,omitempty"`
	Spec            string `json:"spec,omitempty"`
	GPU             string `json:"gpu,omitempty"`
	GPUMode         string `json:"gpuMode,omitempty"`
	GPUShare        string `json:"gpuShare,omitempty"`
	StallSeconds    string `json:"stallSeconds,omitempty"`
	IdleUnload      int    `json:"idleUnload,omitempty"`
	Temperature     string `json:"temperature,omitempty"`
	ReasoningEffort string `json:"reasoningEffort,omitempty"`
	SpeedMode       string `json:"speedMode,omitempty"`    // "", "balanced", "fast", "max"
	LearnProfile    bool   `json:"learnProfile,omitempty"` // qwen4exp: persist learned expert profile
}

type BenchOptions struct {
	Tests         string `json:"tests"`         // e.g. "conv,struct,prose" or "conv,struct,prose,grammar"
	PrefillDepths string `json:"prefillDepths"` // e.g. "16k,32k"
	Reps          int    `json:"reps"`          // -r N
	Seed          string `json:"seed"`          // --seed N
	Community     bool   `json:"community"`     // --community
	Submitter     string `json:"submitter"`     // --submitter NAME
	Notes         string `json:"notes,omitempty"` // --notes TEXT (v0.12.0)
	CommunityDir  string `json:"communityDir"`  // --community-dir DIR
}

type ConfigProfileSummary struct {
	Name       string `json:"name"`
	Path       string `json:"path"`
	IsDefault  bool   `json:"isDefault"`
	ModelCount int    `json:"modelCount"`
	UpdatedAt  string `json:"updatedAt"`
}

type PreflightItem struct {
	Level  string `json:"level"` // ok, warn, err
	Title  string `json:"title"`
	Detail string `json:"detail"`
}

type PreflightReport struct {
	HasErrors bool            `json:"hasErrors"`
	Items     []PreflightItem `json:"items"`
}

type ConfigDiffEntry struct {
	Key           string `json:"key"`           // config key / flag name without leading dashes
	Flag          string `json:"flag"`          // CLI flag, e.g. "--kv", "--debug"
	Scope         string `json:"scope"`         // "model", "engine", "server", "cli"
	BasaltDefault string `json:"basaltDefault"` // Basalt's built-in default
	Effective     string `json:"effective"`     // Effective value passed by Manager
	Source        string `json:"source"`        // "auto" | "learned" | "user" | "fit"
	Reason        string `json:"reason"`        // Plain-language explanation (EN/DE via tr)
}

type ConfigPreview struct {
	JSON          string            `json:"json"`
	CLIArgs       []string          `json:"cliArgs"`
	Executable    string            `json:"executable"`
	StartCommand  string            `json:"startCommand"`
	DirectCommand string            `json:"directCommand"`
	Diff          []ConfigDiffEntry `json:"diff"`
}

type GPUInfo struct {
	Name      string `json:"name"`
	FreeMiB   int    `json:"freeMib"`
	TotalMiB  int    `json:"totalMib"`
	UsedMiB   int    `json:"usedMib"`
	TempC     int    `json:"tempC"`
	PowerW    string `json:"powerW"`
	UtilPct   int    `json:"utilPct"`
	HasNvidia bool   `json:"hasNvidia"`
}

type HardwareInfo struct {
	GPU        GPUInfo   `json:"gpu"`
	GPUs       []GPUInfo `json:"gpus,omitempty"`
	RAMFreeGB  float64   `json:"ramFreeGb"`
	RAMTotalGB float64   `json:"ramTotalGb"`
	RAMUsedGB  float64   `json:"ramUsedGb"`
	CPUCores   int       `json:"cpuCores,omitempty"`
	CPULogical int       `json:"cpuLogical,omitempty"`
}

type ServerTelemetry struct {
	Running      bool     `json:"running"`
	Port         int      `json:"port"`
	WebPort      int      `json:"webPort,omitempty"`
	APIKey       string   `json:"apiKey"`
	HealthState  string   `json:"healthState"` // offline, starting, loading, ready, busy
	ActiveModel  string   `json:"activeModel"`
	LoadedModels []string `json:"loadedModels,omitempty"`
	LoadPercent  float64  `json:"loadPercent"`
	TokensPerS   float64  `json:"tokensPerS"`
	Phase        string   `json:"phase"`
	PromptTokens int      `json:"promptTokens"`
	MaxContext   int      `json:"maxContext"`
}

type LogEntry struct {
	Timestamp string `json:"timestamp"`
	Message   string `json:"message"`
	Level     string `json:"level"` // info, ok, warn, err, accent
}

type CatalogEntryRaw struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	MaxContext   int      `json:"maxContext"`
	Input        []string `json:"input"`
	MaxGPUs      int      `json:"maxGpus"`
	ExpertsInRAM bool     `json:"expertsInRam"`
	Pack         string   `json:"pack"`
	Packs        []string `json:"packs,omitempty"`
	Guide        string   `json:"guide"`
	Successor    string   `json:"successor,omitempty"`
}

type CatalogItem struct {
	ID           string   `json:"id"`
	Name         string   `json:"name"`
	Type         string   `json:"type"`
	MaxContext   int      `json:"maxContext"`
	CtxLabel     string   `json:"ctxLabel"`
	Input        []string `json:"input"`
	MaxGPUs      int      `json:"maxGpus"`
	ExpertsInRAM bool     `json:"expertsInRam"`
	Pack         string   `json:"pack"`
	Packs        []string `json:"packs,omitempty"`
	RepoID       string   `json:"repoId"`
	Guide        string   `json:"guide"`
	SizeGB       float64  `json:"sizeGb"`
	SizeLabel    string   `json:"sizeLabel"`
	DefaultFile  string   `json:"defaultFile"`
	VersionCount int      `json:"versionCount"`
	Note         string   `json:"note"`
	FitText      string   `json:"fitText"`
	FitLevel     string   `json:"fitLevel"` // ideal, tight, hard, no
	Installed    bool     `json:"installed"`
}

type CatalogRefreshResult struct {
	Catalog     []CatalogItem `json:"catalog"`
	LocalModels []LocalModel  `json:"localModels"`
	Online      bool          `json:"online"`
	Error       string        `json:"error,omitempty"`
}

type HFFile struct {
	Path           string `json:"path"`
	FileName       string `json:"fileName"`
	SizeBytes      int64  `json:"sizeBytes"`
	SizeLabel      string `json:"sizeLabel"`
	PartNum        int    `json:"partNum,omitempty"`
	PartsCount     int    `json:"partsCount,omitempty"`
	GroupSizeBytes int64  `json:"groupSizeBytes,omitempty"`
	GroupSizeLabel string `json:"groupSizeLabel,omitempty"`
	Installed      bool   `json:"installed"`
}

type HFRepoSummary struct {
	RepoID       string `json:"repoId"`
	Author       string `json:"author"`
	Name         string `json:"name"`
	Downloads    int    `json:"downloads"`
	Likes        int    `json:"likes"`
	LastModified string `json:"lastModified"`
	BasaltCount  int    `json:"basaltCount"`
	VersionCount int    `json:"versionCount"`
	MinSizeBytes int64  `json:"minSizeBytes,omitempty"`
	MaxSizeBytes int64  `json:"maxSizeBytes,omitempty"`
	SizeLabel    string `json:"sizeLabel,omitempty"`
	URL          string `json:"url"`
}

type HFRepoSizeUpdate struct {
	RepoID       string   `json:"repoId"`
	BasaltCount  int      `json:"basaltCount"`
	VersionCount int      `json:"versionCount"`
	MinSizeBytes int64    `json:"minSizeBytes"`
	MaxSizeBytes int64    `json:"maxSizeBytes"`
	SizeLabel    string   `json:"sizeLabel"`
	Files        []HFFile `json:"files,omitempty"`
}

type DownloadProgress struct {
	Active          bool    `json:"active"`
	RepoID          string  `json:"repoId"`
	FileName        string  `json:"fileName"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Percent         float64 `json:"percent"`
	SpeedMBs        float64 `json:"speedMbs"`
	ETASeconds      int     `json:"etaSeconds"`
	Status          string  `json:"status"`
	Error           string  `json:"error,omitempty"`
	Done            bool    `json:"done"`
}

type ReleaseAsset struct {
	Name               string `json:"name"`
	Size               int64  `json:"size"`
	BrowserDownloadURL string `json:"browser_download_url"`
}

type ReleaseInfo struct {
	TagName          string        `json:"tagName"`
	Name             string        `json:"name"`
	Body             string        `json:"body"`
	PublishedAt      string        `json:"publishedAt"`
	HTMLURL          string        `json:"htmlUrl"`
	Asset            *ReleaseAsset `json:"asset,omitempty"`
	ManifestAsset    *ReleaseAsset `json:"manifestAsset,omitempty"`
	InstalledVersion string        `json:"installedVersion"`
	IsNewer          bool          `json:"isNewer"`
	Error            string        `json:"error,omitempty"`
}

type UpdateProgress struct {
	Active          bool    `json:"active"`
	Stage           string  `json:"stage"`
	Percent         float64 `json:"percent"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Done            bool    `json:"done"`
	Tag             string  `json:"tag"`
	ReqChanged      bool    `json:"reqChanged"`
	HasUVLock       bool    `json:"hasUvLock"`
	VerifiedSHA256  bool    `json:"verifiedSha256"`
	Error           string  `json:"error,omitempty"`
}

type ManagerReleaseInfo struct {
	TagName          string        `json:"tagName"`
	Name             string        `json:"name"`
	Body             string        `json:"body"`
	PublishedAt      string        `json:"publishedAt"`
	HTMLURL          string        `json:"htmlUrl"`
	ExeAsset         *ReleaseAsset `json:"exeAsset,omitempty"`
	ChecksumsAsset   *ReleaseAsset `json:"checksumsAsset,omitempty"`
	InstalledVersion string        `json:"installedVersion"`
	IsNewer          bool          `json:"isNewer"`
	Error            string        `json:"error,omitempty"`
}

type ManagerUpdateProgress struct {
	Active          bool    `json:"active"`
	Stage           string  `json:"stage"`
	Percent         float64 `json:"percent"`
	DownloadedBytes int64   `json:"downloadedBytes"`
	TotalBytes      int64   `json:"totalBytes"`
	Done            bool    `json:"done"`
	Restarting      bool    `json:"restarting"`
	Tag             string  `json:"tag"`
	VerifiedSHA256  bool    `json:"verifiedSha256"`
	Error           string  `json:"error,omitempty"`
}

type ProbeResultEvent struct {
	ModelAlias string                 `json:"modelAlias"`
	ModelFile  string                 `json:"modelFile"`
	ExitCode   int                    `json:"exitCode"`
	Found      map[string]interface{} `json:"found"`
}

type InitialBundle struct {
	AppVersion       string                            `json:"appVersion"`
	BasaltDir        string                            `json:"basaltDir"`
	ModelsDir        string                            `json:"modelsDir"`
	InstalledVersion string                            `json:"installedVersion"`
	HasBasalt        bool                              `json:"hasBasalt"`
	HasProbe         bool                              `json:"hasProbe"`
	HasUVLock        bool                              `json:"hasUvLock"`
	WebUIProxyPort   int                               `json:"webuiProxyPort"`
	SavedForm        *ServerConfigForm                 `json:"savedForm,omitempty"`
	Profiles         []ConfigProfileSummary            `json:"profiles"`
	ProbeOverrides   map[string]map[string]interface{} `json:"probeOverrides"`
	Hardware         HardwareInfo                      `json:"hardware"`
	Server           ServerTelemetry                   `json:"server"`
	LocalModels      []LocalModel                      `json:"localModels"`
	Catalog          []CatalogItem                     `json:"catalog"`
}

var semverNumRe = regexp.MustCompile(`\d+`)

func parseSemver(tag string) []int {
	matches := semverNumRe.FindAllString(tag, -1)
	if len(matches) == 0 {
		return []int{0}
	}
	nums := make([]int, len(matches))
	for i, m := range matches {
		v, _ := strconv.Atoi(m)
		nums[i] = v
	}
	return nums
}

func isSemverNewer(candidate, current string) bool {
	a := parseSemver(candidate)
	b := parseSemver(current)
	maxLen := len(a)
	if len(b) > maxLen {
		maxLen = len(b)
	}
	for i := 0; i < maxLen; i++ {
		va, vb := 0, 0
		if i < len(a) {
			va = a[i]
		}
		if i < len(b) {
			vb = b[i]
		}
		if va != vb {
			return va > vb
		}
	}
	return false
}
