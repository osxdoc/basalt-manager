package main

import (
	"context"
	"encoding/json"
	"fmt"
	"math"
	"net/http"
	"os/exec"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"sync"
	"syscall"
	"time"
	"unsafe"
)

const createNoWindow = 0x08000000

type memoryStatusEx struct {
	dwLength                uint32
	dwMemoryLoad            uint32
	ullTotalPhys            uint64
	ullAvailPhys            uint64
	ullTotalPageFile        uint64
	ullAvailPageFile        uint64
	ullTotalVirtual         uint64
	ullAvailVirtual         uint64
	ullAvailExtendedVirtual uint64
}

var (
	kernel32                         = syscall.NewLazyDLL("kernel32.dll")
	globalMemoryStatusEx             = kernel32.NewProc("GlobalMemoryStatusEx")
	getLogicalProcessorInformationEx = kernel32.NewProc("GetLogicalProcessorInformationEx")
	cpuInfoOnce                      sync.Once
	cachedCPUCores                   int
	cachedCPULogical                 int
)

// getCPUCounts returns physical cores and logical processors on Windows via
// GetLogicalProcessorInformationEx(RelationProcessorCore=0), cached once.
func getCPUCounts() (physical, logical int) {
	cpuInfoOnce.Do(func() {
		cachedCPULogical = runtime.NumCPU()
		cachedCPUCores = cachedCPULogical
		const relationProcessorCore = 0
		var need uint32
		r, _, _ := getLogicalProcessorInformationEx.Call(relationProcessorCore, 0, uintptr(unsafe.Pointer(&need)))
		if r == 0 && need > 0 && need < 1<<20 {
			buf := make([]byte, need)
			r, _, _ = getLogicalProcessorInformationEx.Call(relationProcessorCore, uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&need)))
			if r != 0 {
				cores := 0
				for off := uint32(0); off+8 <= need; {
					size := *(*uint32)(unsafe.Pointer(&buf[off+4]))
					if size < 8 || off+size > need {
						break
					}
					cores++
					off += size
				}
				if cores > 0 {
					cachedCPUCores = cores
				}
			}
		}
	})
	return cachedCPUCores, cachedCPULogical
}

func getSystemRAMGB() (freeGB float64, totalGB float64) {
	var st memoryStatusEx
	st.dwLength = uint32(unsafe.Sizeof(st))
	r, _, _ := globalMemoryStatusEx.Call(uintptr(unsafe.Pointer(&st)))
	if r == 0 {
		return 0, 0
	}
	const gib = 1024.0 * 1024.0 * 1024.0
	free := math.Round((float64(st.ullAvailPhys)/gib)*10) / 10
	total := math.Round((float64(st.ullTotalPhys)/gib)*10) / 10
	return free, total
}

func queryAllGPUs() []GPUInfo {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	cmd := exec.CommandContext(ctx,
		"nvidia-smi",
		"--query-gpu=name,memory.free,memory.total,temperature.gpu,power.draw,utilization.gpu",
		"--format=csv,noheader,nounits",
	)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	out, err := cmd.Output()
	if err != nil {
		return nil
	}
	rawLines := strings.Split(strings.TrimSpace(string(out)), "\n")
	parseNum := func(s string) int {
		f, err := strconv.ParseFloat(strings.TrimSpace(s), 64)
		if err != nil {
			return 0
		}
		return int(math.Round(f))
	}

	var gpus []GPUInfo
	for _, line := range rawLines {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 4 {
			continue
		}
		freeMiB := parseNum(parts[1])
		totalMiB := parseNum(parts[2])
		usedMiB := totalMiB - freeMiB
		if usedMiB < 0 {
			usedMiB = 0
		}
		power := ""
		if len(parts) >= 5 {
			p := strings.TrimSpace(parts[4])
			if _, err := strconv.ParseFloat(p, 64); err == nil {
				power = p
			}
		}
		util := 0
		if len(parts) >= 6 {
			util = parseNum(parts[5])
		}
		gpus = append(gpus, GPUInfo{
			Name:      strings.TrimSpace(parts[0]),
			FreeMiB:   freeMiB,
			TotalMiB:  totalMiB,
			UsedMiB:   usedMiB,
			TempC:     parseNum(parts[3]),
			PowerW:    power,
			UtilPct:   util,
			HasNvidia: totalMiB > 0,
		})
	}
	return gpus
}

func formatBasaltReclaimMiB(gpuIndexByUUID map[string]int, computeAppsCSV string) string {
	sums := map[int]int{}
	for _, line := range strings.Split(strings.TrimSpace(computeAppsCSV), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 3 {
			continue
		}
		uuid := strings.TrimSpace(parts[0])
		procName := strings.ToLower(strings.TrimSpace(parts[1]))
		if !strings.Contains(procName, "basalt") || strings.Contains(procName, "manager") {
			continue
		}
		idx, ok := gpuIndexByUUID[uuid]
		if !ok {
			continue
		}
		memStr := strings.TrimSpace(parts[2])
		memFloat, err := strconv.ParseFloat(memStr, 64)
		if err != nil {
			continue
		}
		mib := int(math.Round(memFloat))
		if mib > 0 {
			sums[idx] += mib
		}
	}
	if len(sums) == 0 {
		return ""
	}
	indices := make([]int, 0, len(sums))
	for idx := range sums {
		indices = append(indices, idx)
	}
	sort.Ints(indices)
	out := make([]string, 0, len(indices))
	for _, idx := range indices {
		out = append(out, fmt.Sprintf("%d:%d", idx, sums[idx]))
	}
	return strings.Join(out, ",")
}

func queryBasaltReclaimMiB() string {
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()

	gpuCmd := exec.CommandContext(ctx, "nvidia-smi", "--query-gpu=index,uuid", "--format=csv,noheader")
	gpuCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	gpuOut, err := gpuCmd.Output()
	if err != nil {
		return ""
	}
	idxByUUID := map[string]int{}
	for _, line := range strings.Split(strings.TrimSpace(string(gpuOut)), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) < 2 {
			continue
		}
		idx, iErr := strconv.Atoi(strings.TrimSpace(parts[0]))
		uuid := strings.TrimSpace(parts[1])
		if iErr == nil && uuid != "" {
			idxByUUID[uuid] = idx
		}
	}
	if len(idxByUUID) == 0 {
		return ""
	}

	appCmd := exec.CommandContext(ctx, "nvidia-smi", "--query-compute-apps=gpu_uuid,process_name,used_memory", "--format=csv,noheader,nounits")
	appCmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	appOut, err := appCmd.Output()
	if err != nil {
		return ""
	}
	return formatBasaltReclaimMiB(idxByUUID, string(appOut))
}

func collectHardwareInfo() HardwareInfo {
	gpus := queryAllGPUs()
	primary := GPUInfo{Name: tr("No NVIDIA GPU detected", "Keine NVIDIA GPU erkannt")}
	if len(gpus) > 0 {
		primary = gpus[0]
	}
	freeRAM, totalRAM := getSystemRAMGB()
	usedRAM := math.Round((totalRAM-freeRAM)*10) / 10
	if usedRAM < 0 {
		usedRAM = 0
	}
	physCores, logCores := getCPUCounts()
	return HardwareInfo{
		GPU:        primary,
		GPUs:       gpus,
		RAMFreeGB:  freeRAM,
		RAMTotalGB: totalRAM,
		RAMUsedGB:  usedRAM,
		CPUCores:   physCores,
		CPULogical: logCores,
	}
}

var telemetryHTTPClient = &http.Client{
	Timeout: 900 * time.Millisecond,
}

func pollBasaltServerTelemetry(port int, webPort int, apiKey string, procRunning bool) ServerTelemetry {
	tel := ServerTelemetry{
		Running:     procRunning,
		Port:        port,
		WebPort:     webPort,
		APIKey:      apiKey,
		HealthState: "offline",
	}
	if port <= 0 {
		port = 8080
		tel.Port = port
	}

	base := fmt.Sprintf("http://127.0.0.1:%d", port)
	req, err := http.NewRequest("GET", base+"/health", nil)
	if err != nil {
		return tel
	}
	resp, err := telemetryHTTPClient.Do(req)
	if err != nil {
		if procRunning {
			tel.HealthState = "starting"
		}
		return tel
	}
	defer resp.Body.Close()

	var health struct {
		Status       string   `json:"status"`
		Model        string   `json:"model"`
		LoadedModels []string `json:"loaded_models"`
		Loaded       bool     `json:"loaded"`
		Loading      bool     `json:"loading"`
		MaxContext   int      `json:"max_context"`
		Percent      *float64 `json:"percent"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&health); err != nil {
		if procRunning {
			tel.HealthState = "starting"
		}
		return tel
	}

	// Server responded on localhost even if started externally
	tel.Running = true
	tel.ActiveModel = health.Model
	tel.LoadedModels = health.LoadedModels
	tel.MaxContext = health.MaxContext
	if health.Percent != nil {
		tel.LoadPercent = *health.Percent
	}
	// Note: In Basalt v0.7.3+, --health-loading 503 returns HTTP 503 with loaded=false,
	// loading=true and percent/progress while loading. Check health.Loading before 503!
	if health.Loading {
		tel.HealthState = "loading"
	} else if resp.StatusCode == 503 || health.Status == "starting" {
		tel.HealthState = "starting"
	} else if health.Loaded {
		tel.HealthState = "ready"
	} else {
		tel.HealthState = "ready"
	}

	// Query /status (lives on webPort when --web-port split is active) for live tok/s & busy phase
	statusPort := port
	if webPort > 0 {
		statusPort = webPort
	}
	statusBase := fmt.Sprintf("http://127.0.0.1:%d", statusPort)
	sReq, err := http.NewRequest("GET", statusBase+"/status", nil)
	if err == nil {
		if apiKey != "" {
			sReq.Header.Set("Authorization", "Bearer "+apiKey)
		}
		if sResp, err := telemetryHTTPClient.Do(sReq); err == nil {
			defer sResp.Body.Close()
			if sResp.StatusCode == 200 {
				var st struct {
					Busy       bool    `json:"busy"`
					Phase      string  `json:"phase"`
					Prompt     int     `json:"prompt_tokens"`
					TokensPerS float64 `json:"tokens_per_s"`
				}
				if json.NewDecoder(sResp.Body).Decode(&st) == nil {
					if st.Busy {
						tel.HealthState = "busy"
						tel.Phase = st.Phase
						tel.PromptTokens = st.Prompt
						tel.TokensPerS = st.TokensPerS
					}
				}
			}
		}
	}

	return tel
}
