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
		add("err", "Basalt Binary fehlt", fmt.Sprintf("%s nicht gefunden.", exe))
	} else {
		add("ok", "Basalt Engine bereit", fmt.Sprintf("%s (%s)", a.installedVersion, exe))
	}

	// 2. Selected models
	if len(form.SelectedModelPaths) == 0 {
		add("err", "Kein Modell ausgewählt", "Bitte mindestens ein lokales .basalt Modell anhaken.")
	} else {
		add("ok", "Modelle gewählt", fmt.Sprintf("%d lokale(s) Modell(e) im Router aktiv.", len(form.SelectedModelPaths)))
	}

	// 3. Consistency checks (also works offline without basalt.exe)
	gpuSpec := strings.TrimSpace(form.GPU)
	if isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) == "" {
		add("err", "Multi-GPU ohne gpu-mode", fmt.Sprintf("gpu=%q benennt mehrere Karten — Basalt verlangt dazu gpu-mode (peer, split oder pool).", gpuSpec))
	} else if !isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) != "" {
		add("warn", "gpu-mode bei Single-GPU ignoriert", "gpu-mode wird erst ab 2 GPUs (z. B. gpu=0,1 oder all) in die Config geschrieben.")
	}

	if strings.TrimSpace(form.WebHost) != "" && strings.TrimSpace(form.WebPort) == "" {
		add("warn", "web-host ohne web-port ignoriert", "Basalt verlangt --web-port, damit --web-host aktiv wird.")
	}
	if wp, ok := parseOptInt(form.WebPort); ok && wp > 0 {
		port := form.Port
		if port <= 0 {
			port = 8080
		}
		if wp == port {
			add("err", "web-port entspricht API-Port", fmt.Sprintf("--web-port (%d) muss sich vom API-Port (%d) unterscheiden.", wp, port))
		}
	}
	if mlm, ok := parseOptInt(form.MaxLoadedModels); ok && mlm > 1 && len(form.SelectedModelPaths) < 2 {
		add("warn", "max-loaded-models > 1 mit nur 1 Modell", "Mehrere gleichzeitig geladene Modelle benötigen mindestens 2 Modelle auf getrennten GPUs.")
	}

	extSamplerSet := strings.TrimSpace(form.TFS) != "" || strings.TrimSpace(form.Typical) != "" ||
		strings.TrimSpace(form.TopA) != "" || strings.TrimSpace(form.XTCProbability) != "" ||
		strings.TrimSpace(form.SmoothingFactor) != "" || strings.TrimSpace(form.DynatempMin) != ""
	if extSamplerSet && !strings.EqualFold(strings.TrimSpace(form.MoreSamplers), "on") {
		add("err", "Erweiterte Sampler ohne --more-samplers on", "TFS/Typical/Top-A/XTC/Dynatemp/Smoothing benötigen im Tab 'Sampling & Grammatik' die Option more-samplers = on.")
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
				add("ok", "Basalt Config-Check", "Alle Keys, Werte & Engine-Flags durch 'basalt config check' validiert.")
			} else {
				for _, ce := range cc.Errors {
					place := ce.Path
					if place == "" {
						place = "config"
					}
					add("err", fmt.Sprintf("Config-Fehler (%s)", place), ce.Message)
				}
			}
		}
	}

	if hasExe {
		if doc, ok := a.runBasaltDoctor(exe, tmpCfgPath, modelsDir); ok {
			doctorRan = true
			idLabels := map[string]string{
				"driver":    "Doctor: NVIDIA Treiber",
				"gpu":       "Doctor: Blackwell GPU",
				"cublas":    "Doctor: CUDA 13 cuBLAS",
				"ram":       "Doctor: System-RAM",
				"python":    "Doctor: Python / uv.lock",
				"config":    "Doctor: Konfiguration",
				"model":     "Doctor: Modelldateien",
				"port":      "Doctor: API-Port",
				"web_port":  "Doctor: WebUI-Port",
				"disk":      "Doctor: Festplattenspeicher",
				"arguments": "Doctor: CLI-Argumente",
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
			add("ok", fmt.Sprintf("Port %d", port), "Wird aktuell vom laufenden Basalt-Server genutzt.")
		} else {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				add("err", fmt.Sprintf("Port %d bereits belegt", port), "Ein anderer Prozess belegt diesen Port — bitte Port ändern oder Prozess beenden.")
			} else {
				_ = ln.Close()
				add("ok", fmt.Sprintf("Port %d frei", port), "TCP-Port ist verfügbar.")
			}
		}

		if dll := findCUDA13DLL(); dll != "" {
			add("ok", "CUDA 13 cuBLAS gefunden", dll)
		} else {
			add("warn", "CUDA 13 cuBLAS DLL nicht im PATH", "cublas64_13.dll nicht direkt in PATH/CUDA_PATH gefunden — falls Basalt nicht startet, CUDA 13 bin\\x64 in PATH aufnehmen.")
		}
	}

	// 5. FFmpeg check (needed for Video input on Qwen4 / Flash-Next / 27B)
	if ff, err := exec.LookPath("ffmpeg.exe"); err == nil {
		add("ok", "FFmpeg verfügbar (Video)", ff)
	} else if ff, err := exec.LookPath("ffmpeg"); err == nil {
		add("ok", "FFmpeg verfügbar (Video)", ff)
	} else {
		add("warn", "FFmpeg nicht gefunden", "Für Text & Bilder nicht nötig; Video-Eingaben (Qwen4/Flash-Next/27B) benötigen FFmpeg 6–9 im PATH.")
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
			add("warn", fmt.Sprintf("%s: %s angepasst", m.Alias, fn.Setting), fn.Detail)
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
				add("err", fmt.Sprintf("GPU-Plan (%s)", m.Alias), planErr)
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
					parts = append(parts, fmt.Sprintf("VRAM: %d/%d Experten (%.1f%%), Host-RAM: %d Experten",
						summary.VRAMExperts, summary.TotalExperts, summary.VRAMShare*100.0, summary.HostExperts))
				}
				if summary.CardTotalMiB > 0 {
					parts = append(parts, fmt.Sprintf("GPU-Belegung: %.1f / %.1f GiB",
						float64(summary.CardUsedMiB)/1024.0, float64(summary.CardTotalMiB)/1024.0))
				}
				if summary.HostTotalGiB > 0 {
					parts = append(parts, fmt.Sprintf("Host-RAM-Bedarf: %.1f GiB", summary.HostTotalGiB))
				}
				if len(summary.LargestContext) > 0 {
					var ctxParts []string
					for _, k := range []string{"fp16", "int8", "fp8", "nvfp4"} {
						if lc, ok := summary.LargestContext[k]; ok && lc.Starts > 0 {
							ctxParts = append(ctxParts, fmt.Sprintf("%s: %s", k, formatCtxShort(lc.Starts)))
						}
					}
					if len(ctxParts) > 0 {
						parts = append(parts, "Max-Kontext ("+strings.Join(ctxParts, ", ")+")")
					}
				}
				if summary.Why != "" {
					parts = append(parts, summary.Why)
				}
				add(lvl, fmt.Sprintf("GPU-Speicherplan (%s · %s)", m.Alias, strings.ToUpper(summary.Verdict)), strings.Join(parts, " | "))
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
				add("warn", "RAM-Budget knapp", fmt.Sprintf("Geschätzt ~%.1f GiB RAM-Bedarf für %s inkl. Conv-Cache & Reserve (System: %.1f GiB, aktuell frei: %.1f GiB).", ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			} else {
				add("ok", "RAM-Budget plausibel", fmt.Sprintf("Geschätzt ~%.1f GiB RAM-Bedarf für %s bei %.1f GiB System-RAM (frei: %.1f GiB).", ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			}
		}
	}

	return report
}
