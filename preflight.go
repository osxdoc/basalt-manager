package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func findCUDA13DLL() string {
	// Basalt v0.8.0 links cudart statically; Windows needs cublas64_13.dll + cublasLt64_13.dll.
	candidates := []string{"cublas64_13.dll", "cublasLt64_13.dll"}
	pathDirs := filepath.SplitList(os.Getenv("PATH"))
	if cudaPath := os.Getenv("CUDA_PATH"); cudaPath != "" {
		pathDirs = append([]string{
			filepath.Join(cudaPath, "bin"),
			filepath.Join(cudaPath, "bin", "x64"),
		}, pathDirs...)
	}
	for _, dir := range pathDirs {
		if dir == "" {
			continue
		}
		for _, dll := range candidates {
			full := filepath.Join(dir, dll)
			if fileExists(full) {
				return full
			}
		}
	}
	return ""
}

type basaltDoctorOutput struct {
	Schema int  `json:"schema"`
	OK     bool `json:"ok"`
	Checks []struct {
		ID      string `json:"id"`
		Status  string `json:"status"`
		Message string `json:"message"`
	} `json:"checks"`
}

type basaltConfigCheckOutput struct {
	File   string `json:"file"`
	OK     bool   `json:"ok"`
	Errors []struct {
		Path    string `json:"path"`
		Message string `json:"message"`
	} `json:"errors"`
}

func (a *App) runBasaltConfigCheck(exe, cfgPath string) (*basaltConfigCheckOutput, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "config", "check", cfgPath, "--json")
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, _ := cmd.Output()
	if len(out) == 0 {
		return nil, false
	}
	var res basaltConfigCheckOutput
	if err := json.Unmarshal(out, &res); err != nil {
		return nil, false
	}
	return &res, true
}

func (a *App) runBasaltDoctor(exe, cfgPath, modelsDir string) (*basaltDoctorOutput, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	args := []string{"doctor", "--json"}
	if cfgPath != "" {
		args = append(args, "--config", cfgPath)
	}
	if modelsDir != "" {
		args = append(args, "--models-dir", modelsDir)
	}
	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, _ := cmd.Output()
	if len(out) == 0 {
		return nil, false
	}
	var res basaltDoctorOutput
	if err := json.Unmarshal(out, &res); err != nil || res.Schema == 0 {
		return nil, false
	}
	return &res, true
}

func formatCtxShort(toks int) string {
	if toks >= 1048576 {
		return fmt.Sprintf("%.1fM", float64(toks)/1048576.0)
	}
	if toks >= 1024 {
		return fmt.Sprintf("%dK", toks/1024)
	}
	return strconv.Itoa(toks)
}

func (a *App) runModelMemoryDryRun(exe string, m LocalModel, form ServerConfigForm, hw HardwareInfo, reclaimMiB string) (*ModelPlanSummary, string) {
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()

	gpuVal := strings.TrimSpace(form.GPU)
	if gpuVal == "" {
		gpuVal = "0"
	}
	kvVal := m.BestKV(form.KV, form.Preset == "light")
	ctxVal := form.MaxContext
	if ctxVal < 1024 {
		ctxVal = 131072
	}
	if m.MaxContextCap > 0 && ctxVal > m.MaxContextCap && strings.TrimSpace(form.RopeScaling) == "" {
		ctxVal = m.MaxContextCap
	}

	args := []string{
		"--model", m.Path,
		"--gpu", gpuVal,
		"--kv", kvVal,
		"--max-context", strconv.Itoa(ctxVal),
	}
	if isMultiGPUSpec(gpuVal) {
		if gm := strings.ToLower(strings.TrimSpace(form.GPUMode)); gm != "" {
			args = append(args, "--gpu-mode", gm)
		}
		if gs := strings.TrimSpace(form.GPUShare); gs != "" {
			args = append(args, "--gpu-share", gs)
		}
	}
	if m.SupportsMultiSlot && form.Slots > 1 {
		args = append(args, "--max-running", strconv.Itoa(form.Slots))
	}
	if kvPoolVal, ok, _ := kvPoolFor(m, form.KVPool); ok {
		args = append(args, "--kv-pool", fmt.Sprintf("%v", kvPoolVal))
	}
	if m.SupportsPLE {
		args = append(args, "--ple-io", resolvePLEMode(m, form.PLE, hw))
	}
	if form.VRAMReserveMiB > 0 {
		args = append(args, "--vram-reserve-mib", strconv.Itoa(form.VRAMReserveMiB))
	}
	if strings.TrimSpace(reclaimMiB) != "" {
		args = append(args, "--plan-reclaim-mib", strings.TrimSpace(reclaimMiB))
	}
	args = append(args, "--gpu-plan")

	cmd := exec.CommandContext(ctx, exe, args...)
	cmd.Dir = a.basaltDir
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.Output()
	if err != nil || len(out) == 0 {
		return nil, ""
	}
	var plan map[string]interface{}
	if json.Unmarshal(out, &plan) != nil {
		return nil, ""
	}
	if errStr, _ := plan["error"].(string); errStr != "" {
		return nil, errStr
	}
	_, _, summary := parsePlanKVAndMemory(plan)
	return summary, ""
}

func (a *App) RunPreflightCheck(form ServerConfigForm) PreflightReport {
	report := PreflightReport{Items: []PreflightItem{}}
	add := func(level, title, detail string) {
		if level == "err" {
			report.HasErrors = true
		}
		report.Items = append(report.Items, PreflightItem{
			Level:  level,
			Title:  title,
			Detail: detail,
		})
	}

	// 1. Basalt binary
	exe := a.basaltExe()
	hasExe := fileExists(exe)
	if !hasExe {
		add("err", "Basalt binary is missing", fmt.Sprintf("%s not found.", exe))
	} else {
		add("ok", "Basalt engine ready", fmt.Sprintf("%s (%s)", a.installedVersion, exe))
	}

	// 2. Selected models
	if len(form.SelectedModelPaths) == 0 {
		add("err", "No model selected", "Please tick at least one local .basalt model.")
	} else {
		add("ok", "Models selected", fmt.Sprintf("%d local model(s) active in the router.", len(form.SelectedModelPaths)))
	}

	// 3. Consistency checks (also works offline without basalt.exe)
	gpuSpec := strings.TrimSpace(form.GPU)
	if isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) == "" {
		add("err", "Multi-GPU without gpu-mode", fmt.Sprintf("gpu=%q names several cards. Basalt then requires gpu-mode (peer, split or pool).", gpuSpec))
	} else if !isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) != "" {
		add("warn", "gpu-mode ignored with a single GPU", "gpu-mode is only written to the config with 2 or more GPUs (e.g. gpu=0,1 or all).")
	}

	if strings.TrimSpace(form.WebHost) != "" && strings.TrimSpace(form.WebPort) == "" {
		add("warn", "web-host ignored without web-port", "Basalt needs --web-port for --web-host to take effect.")
	}
	if wp, ok := parseOptInt(form.WebPort); ok && wp > 0 {
		port := form.Port
		if port <= 0 {
			port = 8080
		}
		if wp == port {
			add("err", "web-port equals the API port", fmt.Sprintf("--web-port (%d) must differ from the API port (%d).", wp, port))
		}
	}
	if mlm, ok := parseOptInt(form.MaxLoadedModels); ok && mlm > 1 && len(form.SelectedModelPaths) < 2 {
		add("warn", "max-loaded-models > 1 with only 1 model", "Several models loaded at once need at least 2 models on separate GPUs.")
	}

	extSamplerSet := strings.TrimSpace(form.TFS) != "" || strings.TrimSpace(form.Typical) != "" ||
		strings.TrimSpace(form.TopA) != "" || strings.TrimSpace(form.XTCProbability) != "" ||
		strings.TrimSpace(form.SmoothingFactor) != "" || strings.TrimSpace(form.DynatempMin) != ""
	if extSamplerSet && !strings.EqualFold(strings.TrimSpace(form.MoreSamplers), "on") {
		add("err", "Extended samplers without --more-samplers on", "TFS/Typical/Top-A/XTC/Dynatemp/Smoothing need the option more-samplers = on.")
	}

	// 4. Native Basalt v0.8.0 config check + doctor --json (if binary available)
	a.mu.RLock()
	modelsDir := a.modelsDir
	hw := a.hwInfo
	modelsCopy := make([]LocalModel, len(a.localModels))
	copy(modelsCopy, a.localModels)
	a.mu.RUnlock()

	doctorRan := false
	var tmpCfgPath string
	if hasExe && len(form.SelectedModelPaths) > 0 {
		if tmpDir, err := os.MkdirTemp("", "basalt_preflight_*"); err == nil {
			defer os.RemoveAll(tmpDir)
			candidate := filepath.Join(tmpDir, "preflight_config.json")
			if cfgMap, err := a.buildConfigMap(form, candidate); err == nil {
				if raw, err := json.MarshalIndent(cfgMap, "", "  "); err == nil {
					if os.WriteFile(candidate, raw, 0644) == nil {
						tmpCfgPath = candidate
					}
				}
			}
		}
	}

	if hasExe && tmpCfgPath != "" {
		if cc, ok := a.runBasaltConfigCheck(exe, tmpCfgPath); ok {
			if cc.OK {
				add("ok", "Basalt config check", "All keys, values and engine flags validated by 'basalt config check'.")
			} else {
				for _, ce := range cc.Errors {
					place := ce.Path
					if place == "" {
						place = "config"
					}
					add("err", fmt.Sprintf("Config error (%s)", place), ce.Message)
				}
			}
		}
	}

	if hasExe {
		if doc, ok := a.runBasaltDoctor(exe, tmpCfgPath, modelsDir); ok {
			doctorRan = true
			idLabels := map[string]string{
				"driver":    "Doctor: NVIDIA driver",
				"gpu":       "Doctor: Blackwell GPU",
				"cublas":    "Doctor: CUDA 13 cuBLAS",
				"ram":       "Doctor: system RAM",
				"python":    "Doctor: Python / uv.lock",
				"config":    "Doctor: configuration",
				"model":     "Doctor: model files",
				"port":      "Doctor: API port",
				"web_port":  "Doctor: web UI port",
				"disk":      "Doctor: disk space",
				"arguments": "Doctor: CLI arguments",
			}
			for _, chk := range doc.Checks {
				lvl := "ok"
				if chk.Status == "warn" {
					lvl = "warn"
				} else if chk.Status == "fail" {
					lvl = "err"
				}
				title := idLabels[chk.ID]
				if title == "" {
					title = "Doctor: " + chk.ID
				}
				add(lvl, title, chk.Message)
			}
		}
	}

	// Fallback port & cuBLAS checks when running against pre-v0.8.0 Basalt or in unit tests without binary
	if !doctorRan {
		port := form.Port
		if port <= 0 {
			port = 8080
		}
		a.procMu.Lock()
		srvRunning := a.serverCmd != nil
		srvPort := a.serverPort
		a.procMu.Unlock()
		if srvRunning && srvPort == port {
			add("ok", fmt.Sprintf("Port %d", port), "Currently used by the running Basalt server.")
		} else {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				add("err", fmt.Sprintf("Port %d already in use", port), "Another process uses this port. Change the port or end that process.")
			} else {
				_ = ln.Close()
				add("ok", fmt.Sprintf("Port %d free", port), "The TCP port is available.")
			}
		}

		if dll := findCUDA13DLL(); dll != "" {
			add("ok", "CUDA 13 cuBLAS found", dll)
		} else {
			add("warn", "CUDA 13 cuBLAS DLL not in PATH", "cublas64_13.dll not found directly in PATH/CUDA_PATH. If Basalt does not start, add CUDA 13 bin\\x64 to PATH.")
		}
	}

	// 5. FFmpeg check (needed for Video input on Qwen4 / Flash-Next / 27B)
	if ff, err := exec.LookPath("ffmpeg.exe"); err == nil {
		add("ok", "FFmpeg available (video)", ff)
	} else if ff, err := exec.LookPath("ffmpeg"); err == nil {
		add("ok", "FFmpeg available (video)", ff)
	} else {
		add("warn", "FFmpeg not found", "Not needed for text and images; video input (Qwen4/Flash-Next/27B) needs FFmpeg 6–9 in PATH.")
	}

	// 6. Native --gpu-plan dry-run memory check (Basalt v0.8.0) with fallback estimate
	selSet := map[string]bool{}
	for _, p := range form.SelectedModelPaths {
		selSet[strings.ToLower(filepath.Clean(p))] = true
	}
	var selectedModels []LocalModel
	for _, m := range modelsCopy {
		if selSet[strings.ToLower(filepath.Clean(m.Path))] {
			selectedModels = append(selectedModels, m)
		}
	}

	// Model fit: settings the selected models refuse are dropped or adapted in the config
	for _, m := range selectedModels {
		for _, fn := range modelFitNotes(m, form) {
			add("warn", fmt.Sprintf("%s: %s adjusted", m.Alias, fn.Setting), fn.Detail)
		}
	}

	plannedAny := false
	if hasExe && len(selectedModels) > 0 {
		reclaimMiB := queryBasaltReclaimMiB()
		limit := len(selectedModels)
		if limit > 3 {
			limit = 3
		}
		for _, m := range selectedModels[:limit] {
			if !fileExists(m.Path) {
				continue
			}
			summary, planErr := a.runModelMemoryDryRun(exe, m, form, hw, reclaimMiB)
			if planErr != "" {
				plannedAny = true
				add("err", fmt.Sprintf("GPU plan (%s)", m.Alias), planErr)
				continue
			}
			if summary != nil {
				plannedAny = true
				lvl := "ok"
				if summary.Verdict == "no" || summary.Verdict == "refused" || summary.Verdict == "fail" {
					lvl = "err"
				} else if summary.Verdict == "disk" || summary.Verdict == "ssd" {
					lvl = "warn"
				}
				var parts []string
				if summary.TotalExperts > 0 {
					parts = append(parts, fmt.Sprintf("VRAM: %d/%d experts (%.1f%%), host RAM: %d experts",
						summary.VRAMExperts, summary.TotalExperts, summary.VRAMShare*100.0, summary.HostExperts))
				}
				if summary.CardTotalMiB > 0 {
					parts = append(parts, fmt.Sprintf("GPU use: %.1f / %.1f GiB",
						float64(summary.CardUsedMiB)/1024.0, float64(summary.CardTotalMiB)/1024.0))
				}
				if summary.HostTotalGiB > 0 {
					parts = append(parts, fmt.Sprintf("Host RAM needed: %.1f GiB", summary.HostTotalGiB))
				}
				if len(summary.LargestContext) > 0 {
					var ctxParts []string
					for _, k := range []string{"fp16", "int8", "fp8", "nvfp4"} {
						if lc, ok := summary.LargestContext[k]; ok && lc.Starts > 0 {
							ctxParts = append(ctxParts, fmt.Sprintf("%s: %s", k, formatCtxShort(lc.Starts)))
						}
					}
					if len(ctxParts) > 0 {
						parts = append(parts, "Max context ("+strings.Join(ctxParts, ", ")+")")
					}
				}
				if summary.Why != "" {
					parts = append(parts, summary.Why)
				}
				add(lvl, fmt.Sprintf("GPU memory plan (%s · %s)", m.Alias, strings.ToUpper(summary.Verdict)), strings.Join(parts, " | "))
			}
		}
	}

	if !plannedAny && len(selectedModels) > 0 && hw.RAMTotalGB > 0 {
		var maxModelGB float64
		var maxModelName string
		for _, m := range selectedModels {
			if m.SizeGB > maxModelGB {
				maxModelGB = m.SizeGB
				maxModelName = m.Alias
			}
		}
		if maxModelGB > 0 {
			vramGB := float64(hw.GPU.TotalMiB) / 1024.0
			ramNeededGB := (maxModelGB - vramGB*0.75) + float64(form.CacheRAMMiB+form.RAMReserveMiB)/1024.0
			if ramNeededGB < 0 {
				ramNeededGB = 0
			}
			if ramNeededGB > hw.RAMTotalGB*0.95 {
				add("warn", "RAM budget tight", fmt.Sprintf("Estimated ~%.1f GiB RAM needed for %s incl. conversation cache and reserve (system: %.1f GiB, free now: %.1f GiB).", ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			} else {
				add("ok", "RAM budget plausible", fmt.Sprintf("Estimated ~%.1f GiB RAM needed for %s with %.1f GiB system RAM (free: %.1f GiB).", ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			}
		}
	}

	return report
}
