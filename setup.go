package main

import (
	"context"
	"errors"
	"os/exec"
	"syscall"
	"time"
)

// SetupIssue is something this PC still lacks before Basalt can run.
type SetupIssue struct {
	ID     string `json:"id"`
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Action string `json:"action"` // "python" (the manager can fix it) or ""
	Link   string `json:"link"`
}

// exitDLLNotFound is what Windows reports when a program lacks a runtime DLL.
const exitDLLNotFound = 0xC0000135

// CheckSetup asks `basalt doctor` what is missing. Only lasting gaps count: a
// busy port or little free memory is a matter for the start itself.
func (a *App) CheckSetup() []SetupIssue {
	exe := a.basaltExe()
	if !fileExists(exe) {
		return nil
	}
	if doc, ok := a.runBasaltDoctor(exe, "", ""); ok {
		return setupIssues(doc, findUVExe() != "")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "--version")
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: createNoWindow}
	var exit *exec.ExitError
	if errors.As(cmd.Run(), &exit) && uint32(exit.ExitCode()) == exitDLLNotFound {
		return []SetupIssue{{
			ID:     "vcredist",
			Title:  tr("Visual C++ runtime", "Visual-C++-Laufzeit"),
			Detail: tr("Windows needs it to run Basalt. Install the x64 version, then check again.", "Windows braucht sie, um Basalt auszuführen. Installiere die x64-Version und prüfe dann erneut."),
			Link:   "https://learn.microsoft.com/en-us/cpp/windows/latest-supported-vc-redist",
		}}
	}
	return nil
}

func setupIssues(doc *basaltDoctorOutput, hasUV bool) []SetupIssue {
	var out []SetupIssue
	for _, c := range doc.Checks {
		if c.Status != "fail" {
			continue
		}
		switch c.ID {
		case "driver":
			out = append(out, SetupIssue{ID: c.ID, Title: tr("NVIDIA driver", "NVIDIA-Treiber"), Detail: c.Message, Link: "https://www.nvidia.com/drivers/"})
		case "gpu":
			out = append(out, SetupIssue{ID: c.ID, Title: tr("Graphics card", "Grafikkarte"), Detail: c.Message})
		case "cublas":
			out = append(out, SetupIssue{
				ID:     c.ID,
				Title:  "NVIDIA cuBLAS (CUDA 13)",
				Detail: tr("Download the newest libcublas zip for CUDA 13 and copy cublas64_13.dll and cublasLt64_13.dll from its bin\\x64 folder into Basalt's bin folder. Or install the CUDA 13 toolkit and reopen the manager.", "Lade das neueste libcublas-Zip für CUDA 13 und kopiere cublas64_13.dll und cublasLt64_13.dll aus dessen Ordner bin\\x64 in den Ordner bin von Basalt. Oder installiere das CUDA-13-Toolkit und öffne den Manager neu."),
				Link:   "https://developer.download.nvidia.com/compute/cuda/redist/libcublas/windows-x86_64/",
			})
		case "python":
			is := SetupIssue{ID: c.ID, Title: tr("Python packages", "Python-Pakete"), Action: "python",
				Detail: tr("Basalt's server needs its own Python environment. The manager can set it up in the Basalt folder.", "Der Server von Basalt braucht eine eigene Python-Umgebung. Der Manager kann sie im Basalt-Ordner einrichten.")}
			if !hasUV {
				is.Action, is.Link = "", "https://docs.astral.sh/uv/getting-started/installation/"
				is.Detail = tr("Basalt's server needs its own Python environment, which the tool uv sets up. Install uv first, in a terminal: winget install astral-sh.uv", "Der Server von Basalt braucht eine eigene Python-Umgebung, die das Werkzeug uv einrichtet. Installiere zuerst uv, im Terminal: winget install astral-sh.uv")
			}
			out = append(out, is)
		}
	}
	return out
}
