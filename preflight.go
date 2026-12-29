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

	ov, hasOv := lookupOverride(form, m)

	gpuVal := strings.TrimSpace(form.GPU)
	if hasOv && strings.TrimSpace(ov.GPU) != "" {
		gpuVal = strings.TrimSpace(ov.GPU)
	}
	if gpuVal == "" {
		gpuVal = "0"
	}
	ctxVal := effectiveContext(m, form)
	slots := effectiveSlots(m, formSlotsFor(m, form))
	oneSlotOnly := tensorOneSlot(m, writtenGPUMode(m, form))
	if oneSlotOnly {
		slots = 1
	}
	kvReq := strings.TrimSpace(form.KV)
	if hasOv && strings.TrimSpace(ov.KV) != "" {
		kvReq = strings.TrimSpace(ov.KV)
	}
	preferCompact := form.Preset == "light" || (hasOv && (ov.SpeedMode == "fast" || ov.SpeedMode == "max"))
	kvVal, _ := m.BestKVForContext(kvReq, preferCompact, ctxVal)

	args := []string{
		"--model", m.Path,
		"--serve",
		"--gpu", gpuVal,
		"--kv", kvVal,
		"--max-context", strconv.Itoa(ctxVal),
	}
	if isMultiGPUSpec(gpuVal) {
		gm := strings.ToLower(strings.TrimSpace(form.GPUMode))
		if hasOv && strings.TrimSpace(ov.GPUMode) != "" {
			gm = strings.ToLower(strings.TrimSpace(ov.GPUMode))
		}
		if gm != "" {
			gm, _ = gpuModeFor(m, gm)
			args = append(args, "--gpu-mode", gm)
		}
		gs := strings.TrimSpace(form.GPUShare)
		if hasOv && strings.TrimSpace(ov.GPUShare) != "" {
			gs = strings.TrimSpace(ov.GPUShare)
		}
		if gs != "" {
			args = append(args, "--gpu-share", gs)
		}
	}
	if m.SupportsMultiSlot && slots > 1 {
		args = append(args, "--max-running", strconv.Itoa(slots))
	}
	if kvPoolVal, ok, _ := kvPoolFor(m, form.KVPool); ok {
		args = append(args, "--kv-pool", fmt.Sprintf("%v", kvPoolVal))
	}
	if m.SupportsPLE {
		pleReq := form.PLE
		if hasOv && strings.TrimSpace(ov.PLE) != "" {
			pleReq = ov.PLE
		}
		args = append(args, "--ple-io", resolvePLEMode(m, pleReq, hw))
	}
	visionReq := form.Vision
	if hasOv && strings.TrimSpace(ov.Vision) != "" {
		visionReq = ov.Vision
	}
	if v, _ := visionFor(m, visionReq); v == "dynamic" {
		// Bare engine switch plans the dynamic image encoder's buffers/headroom.
		args = append(args, "--vision")
	}
	if kvResVal, ok, _ := kvResidentFor(m, form); ok {
		args = append(args, "--kv-resident", fmt.Sprintf("%v", kvResVal))
	}
	drafterReq := form.Drafter
	if hasOv && strings.TrimSpace(ov.Drafter) != "" {
		drafterReq = ov.Drafter
	}
	if drafterReq == "off" {
		args = append(args, "--spec", "0")
	} else {
		if (drafterReq == "dflash2" || drafterReq == "mtp") && m.SupportsDrafterChoice {
			args = append(args, "--drafter", drafterReq)
		} else if drafterReq == "dmtp" && m.Arch == "qwen4exp" {
			if d, _ := drafterFor(m, form, "dmtp"); d != "" {
				args = append(args, "--drafter", d)
			}
		}
		specStr := form.Spec
		if hasOv && strings.TrimSpace(ov.Spec) != "" {
			specStr = ov.Spec
		}
		if sv, ok := parseOptInt(specStr); ok && sv >= 0 {
			args = append(args, "--spec", strconv.Itoa(sv))
		}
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
		add("err", tr("Basalt binary is missing", "Basalt Binary fehlt"), fmt.Sprintf(tr("%s not found.", "%s nicht gefunden."), exe))
	} else {
		add("ok", tr("Basalt engine ready", "Basalt Engine bereit"), fmt.Sprintf("%s (%s)", a.installedVersion, exe))
	}

	// 2. Selected models
	if len(form.SelectedModelPaths) == 0 {
		add("err", tr("No model selected", "Kein Modell ausgewählt"), tr("Please tick at least one local .basalt model.", "Bitte mindestens ein lokales .basalt Modell anhaken."))
	} else {
		add("ok", tr("Models selected", "Modelle gewählt"), fmt.Sprintf(tr("%d local model(s) active in the router.", "%d lokale(s) Modell(e) im Router aktiv."), len(form.SelectedModelPaths)))
	}

	// 3. Consistency checks (also works offline without basalt.exe)
	gpuSpec := strings.TrimSpace(form.GPU)
	if isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) == "" {
		add("err", tr("Multi-GPU without gpu-mode", "Multi-GPU ohne gpu-mode"), fmt.Sprintf(tr("gpu=%q names several cards. Basalt then requires gpu-mode (peer, split or pool).", "gpu=%q benennt mehrere Karten — Basalt verlangt dazu gpu-mode (peer, split oder pool)."), gpuSpec))
	} else if !isMultiGPUSpec(gpuSpec) && strings.TrimSpace(form.GPUMode) != "" {
		add("warn", tr("gpu-mode ignored with a single GPU", "gpu-mode bei Single-GPU ignoriert"), tr("gpu-mode is only written to the config with 2 or more GPUs (e.g. gpu=0,1 or all).", "gpu-mode wird erst ab 2 GPUs (z. B. gpu=0,1 oder all) in die Config geschrieben."))
	}

	if strings.TrimSpace(form.WebHost) != "" && strings.TrimSpace(form.WebPort) == "" {
		add("warn", tr("web-host ignored without web-port", "web-host ohne web-port ignoriert"), tr("Basalt needs --web-port for --web-host to take effect.", "Basalt verlangt --web-port, damit --web-host aktiv wird."))
	}
	if wp, ok := parseOptInt(form.WebPort); ok && wp > 0 {
		port := form.Port
		if port <= 0 {
			port = 8080
		}
		if wp == port {
			add("err", tr("web-port equals the API port", "web-port entspricht API-Port"), fmt.Sprintf(tr("--web-port (%d) must differ from the API port (%d).", "--web-port (%d) muss sich vom API-Port (%d) unterscheiden."), wp, port))
		}
	}
	if mlm, ok := parseOptInt(form.MaxLoadedModels); ok && mlm > 1 && len(form.SelectedModelPaths) < 2 {
		add("warn", tr("max-loaded-models > 1 with only 1 model", "max-loaded-models > 1 mit nur 1 Modell"), tr("Several models loaded at once need at least 2 models on separate GPUs.", "Mehrere gleichzeitig geladene Modelle benötigen mindestens 2 Modelle auf getrennten GPUs."))
	}

	extSamplerSet := strings.TrimSpace(form.TFS) != "" || strings.TrimSpace(form.Typical) != "" ||
		strings.TrimSpace(form.TopA) != "" || strings.TrimSpace(form.XTCProbability) != "" ||
		strings.TrimSpace(form.SmoothingFactor) != "" || strings.TrimSpace(form.DynatempMin) != ""
	if extSamplerSet && !strings.EqualFold(strings.TrimSpace(form.MoreSamplers), "on") {
		add("err", tr("Extended samplers without --more-samplers on", "Erweiterte Sampler ohne --more-samplers on"), tr("TFS/Typical/Top-A/XTC/Dynatemp/Smoothing need the option more-samplers = on.", "TFS/Typical/Top-A/XTC/Dynatemp/Smoothing benötigen im Tab 'Sampling & Grammatik' die Option more-samplers = on."))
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
				add("ok", tr("Basalt config check", "Basalt Config-Check"), tr("All keys, values and engine flags validated by 'basalt config check'.", "Alle Keys, Werte & Engine-Flags durch 'basalt config check' validiert."))
			} else {
				for _, ce := range cc.Errors {
					place := ce.Path
					if place == "" {
						place = "config"
					}
					add("err", fmt.Sprintf(tr("Config error (%s)", "Config-Fehler (%s)"), place), ce.Message)
				}
			}
		}
	}

	if hasExe {
		if doc, ok := a.runBasaltDoctor(exe, tmpCfgPath, modelsDir); ok {
			doctorRan = true
			idLabels := map[string]string{
				"driver":    tr("Doctor: NVIDIA driver", "Doctor: NVIDIA Treiber"),
				"gpu":       "Doctor: Blackwell GPU",
				"cublas":    "Doctor: CUDA 13 cuBLAS",
				"ram":       tr("Doctor: system RAM", "Doctor: System-RAM"),
				"python":    "Doctor: Python / uv.lock",
				"config":    tr("Doctor: configuration", "Doctor: Konfiguration"),
				"model":     tr("Doctor: model files", "Doctor: Modelldateien"),
				"port":      tr("Doctor: API port", "Doctor: API-Port"),
				"web_port":  tr("Doctor: web UI port", "Doctor: WebUI-Port"),
				"disk":      tr("Doctor: disk space", "Doctor: Festplattenspeicher"),
				"arguments": tr("Doctor: CLI arguments", "Doctor: CLI-Argumente"),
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
			add("ok", fmt.Sprintf("Port %d", port), tr("Currently used by the running Basalt server.", "Wird aktuell vom laufenden Basalt-Server genutzt."))
		} else {
			ln, err := net.Listen("tcp", fmt.Sprintf("127.0.0.1:%d", port))
			if err != nil {
				add("err", fmt.Sprintf(tr("Port %d already in use", "Port %d bereits belegt"), port), tr("Another process uses this port. Change the port or end that process.", "Ein anderer Prozess belegt diesen Port — bitte Port ändern oder Prozess beenden."))
			} else {
				_ = ln.Close()
				add("ok", fmt.Sprintf(tr("Port %d free", "Port %d frei"), port), tr("The TCP port is available.", "TCP-Port ist verfügbar."))
			}
		}

		if dll := findCUDA13DLL(); dll != "" {
			add("ok", tr("CUDA 13 cuBLAS found", "CUDA 13 cuBLAS gefunden"), dll)
		} else {
			add("warn", tr("CUDA 13 cuBLAS DLL not in PATH", "CUDA 13 cuBLAS DLL nicht im PATH"), tr("cublas64_13.dll not found directly in PATH/CUDA_PATH. If Basalt does not start, add CUDA 13 bin\\x64 to PATH.", "cublas64_13.dll nicht direkt in PATH/CUDA_PATH gefunden — falls Basalt nicht startet, CUDA 13 bin\\x64 in PATH aufnehmen."))
		}
	}

	// 5. FFmpeg check (needed for Video input on Qwen4 / Flash-Next / 27B / Muse Glimmer)
	if ff, err := exec.LookPath("ffmpeg.exe"); err == nil {
		add("ok", tr("FFmpeg available (video)", "FFmpeg verfügbar (Video)"), ff)
	} else if ff, err := exec.LookPath("ffmpeg"); err == nil {
		add("ok", tr("FFmpeg available (video)", "FFmpeg verfügbar (Video)"), ff)
	} else {
		add("warn", tr("FFmpeg not found", "FFmpeg nicht gefunden"), tr("Not needed for text and images; video input (Qwen4/Flash-Next/27B/Muse Glimmer) needs FFmpeg 6–9 in PATH.", "Für Text & Bilder nicht nötig; Video-Eingaben (Qwen4/Flash-Next/27B/Muse Glimmer) benötigen FFmpeg 6–9 im PATH."))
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
		if m.Arch == "qwen35moe" {
			add("warn", tr("Qwen3.6-35B-A3B is deprecated", "Qwen3.6-35B-A3B ist veraltet"), tr("Basalt v0.12.0 removed Qwen3.6-35B-A3B from prebuilt releases. Use Qwen4-35B-A3B, or build from source with -DBASALT_MODELS=qwen35moe.", "Basalt v0.12.0 hat Qwen3.6-35B-A3B aus den vorgefertigten Releases entfernt. Nutze Qwen4-35B-A3B oder baue aus dem Quellcode mit -DBASALT_MODELS=qwen35moe."))
		}
		for _, fn := range modelFitNotes(m, form) {
			add("warn", fmt.Sprintf(tr("%s: %s adjusted", "%s: %s angepasst"), m.Alias, fn.Setting), fn.Detail)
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
				add("err", fmt.Sprintf(tr("GPU plan (%s)", "GPU-Plan (%s)"), m.Alias), planErr)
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
					parts = append(parts, fmt.Sprintf(tr("VRAM: %d/%d experts (%.1f%%), host RAM: %d experts", "VRAM: %d/%d Experten (%.1f%%), Host-RAM: %d Experten"),
						summary.VRAMExperts, summary.TotalExperts, summary.VRAMShare*100.0, summary.HostExperts))
				}
				if summary.CardTotalMiB > 0 {
					parts = append(parts, fmt.Sprintf(tr("GPU use: %.1f / %.1f GiB", "GPU-Belegung: %.1f / %.1f GiB"),
						float64(summary.CardUsedMiB)/1024.0, float64(summary.CardTotalMiB)/1024.0))
				}
				if summary.HostTotalGiB > 0 {
					parts = append(parts, fmt.Sprintf(tr("Host RAM needed: %.1f GiB", "Host-RAM-Bedarf: %.1f GiB"), summary.HostTotalGiB))
				}
				if len(summary.LargestContext) > 0 {
					var ctxParts []string
					for _, k := range []string{"fp16", "int8", "fp8", "nvfp4"} {
						if lc, ok := summary.LargestContext[k]; ok && lc.Starts > 0 {
							ctxParts = append(ctxParts, fmt.Sprintf("%s: %s", k, formatCtxShort(lc.Starts)))
						}
					}
					if len(ctxParts) > 0 {
						parts = append(parts, tr("Max context (", "Max-Kontext (")+strings.Join(ctxParts, ", ")+")")
					}
				}
				if summary.Why != "" {
					parts = append(parts, summary.Why)
				}
				add(lvl, fmt.Sprintf(tr("GPU memory plan (%s · %s)", "GPU-Speicherplan (%s · %s)"), m.Alias, strings.ToUpper(summary.Verdict)), strings.Join(parts, " | "))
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
				add("warn", tr("RAM budget tight", "RAM-Budget knapp"), fmt.Sprintf(tr("Estimated ~%.1f GiB RAM needed for %s incl. conversation cache and reserve (system: %.1f GiB, free now: %.1f GiB).", "Geschätzt ~%.1f GiB RAM-Bedarf für %s inkl. Conv-Cache & Reserve (System: %.1f GiB, aktuell frei: %.1f GiB)."), ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			} else {
				add("ok", tr("RAM budget plausible", "RAM-Budget plausibel"), fmt.Sprintf(tr("Estimated ~%.1f GiB RAM needed for %s with %.1f GiB system RAM (free: %.1f GiB).", "Geschätzt ~%.1f GiB RAM-Bedarf für %s bei %.1f GiB System-RAM (frei: %.1f GiB)."), ramNeededGB, maxModelName, hw.RAMTotalGB, hw.RAMFreeGB))
			}
		}
	}

	return report
}
