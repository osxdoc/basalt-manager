package main

import (
	"fmt"
	"net"
	"regexp"
	"strings"
)

// StartFailure explains in plain words why the server did not start or stopped.
type StartFailure struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Action string `json:"action"` // "port", "smaller" or ""
	Port   int    `json:"port,omitempty"`
}

const serverTailLines = 80

var reErrorPrefix = regexp.MustCompile(`(?i)^(\[[^\]]*\]\s*)?(error:?\s*)?`)

func portFree(port int) bool {
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		l, err := net.Listen("tcp", fmt.Sprintf("%s:%d", host, port))
		if err != nil {
			return false
		}
		_ = l.Close()
	}
	return true
}

// freePortFrom returns the first free port at or after the given one.
func freePortFrom(port int) int {
	for p := port; p < port+50 && p <= 65535; p++ {
		if portFree(p) {
			return p
		}
	}
	return port
}

func portBusyFailure(port int) StartFailure {
	return StartFailure{
		Title:  fmt.Sprintf("Port %d is already in use.", port),
		Detail: "Another program is using it, for example a second Basalt server.",
		Action: "port",
		Port:   freePortFrom(port + 1),
	}
}

// explainFailure turns the last server lines into one sentence and a remedy.
func explainFailure(lines []string, exitCode, port int) StartFailure {
	low := strings.ToLower(strings.Join(lines, "\n"))
	has := func(words ...string) bool {
		for _, w := range words {
			if strings.Contains(low, w) {
				return true
			}
		}
		return false
	}
	if has("address already in use", "10048", "only one usage of each socket") {
		return portBusyFailure(port)
	}
	if has("out of memory", "mib available", "does not fit", "not enough vram", "mib short") {
		return StartFailure{
			Title:  "The model does not fit your hardware like this.",
			Detail: "With less context or fewer parallel conversations it needs less memory.",
			Action: "smaller",
		}
	}
	last := ""
	for _, l := range lines {
		ll := strings.ToLower(l)
		if strings.Contains(ll, "error") || strings.Contains(ll, "did not load") || strings.Contains(ll, "refused") {
			last = l
		}
	}
	if last == "" {
		return StartFailure{
			Title:  "Basalt stopped unexpectedly.",
			Detail: fmt.Sprintf("There was no error message (exit code %d). The log shows the last steps.", exitCode),
		}
	}
	msg := strings.TrimSpace(reErrorPrefix.ReplaceAllString(last, ""))
	if r := []rune(msg); len(r) > 280 {
		msg = string(r[:280]) + " …"
	}
	return StartFailure{Title: "Basalt could not continue.", Detail: msg}
}

// rememberServerLine keeps the tail of the running server's output.
func (a *App) rememberServerLine(line string) {
	a.fitMu.Lock()
	a.serverTail = append(a.serverTail, line)
	if len(a.serverTail) > serverTailLines {
		a.serverTail = a.serverTail[len(a.serverTail)-serverTailLines:]
	}
	a.fitMu.Unlock()
}

// reportServerExit tells the interface about an exit the user did not ask for.
// wasCurrent is false when the user (or an automatic restart) stopped it.
func (a *App) reportServerExit(wasCurrent bool, exitCode, port int) {
	a.fitMu.Lock()
	tail := append([]string(nil), a.serverTail...)
	pending := a.fitRestartPending
	a.fitMu.Unlock()
	if !wasCurrent || pending {
		return
	}
	a.emitEvent("server:failed", explainFailure(tail, exitCode, port))
}
