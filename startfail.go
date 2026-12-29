package main

import (
	"fmt"
	"net"
	"regexp"
	"strconv"
	"strings"
)

// StartFailure explains in plain words why the server did not start or stopped.
type StartFailure struct {
	Title  string `json:"title"`
	Detail string `json:"detail"`
	Action string `json:"action"` // "port", "smaller" or ""
	Port   int    `json:"port,omitempty"`
	// ShortMiB: graphics memory that was missing, when the engine says so
	ShortMiB int `json:"shortMib,omitempty"`
}

const serverTailLines = 80

// reCardShort reads "--max-context 262144 needs 3193 MiB, 3033 MiB available".
var reCardShort = regexp.MustCompile(`(?i)--(?:max-context|kv-pool) .*needs (\d+) MiB(?: of KV)?, (\d+) MiB available`)

var reErrorPrefix = regexp.MustCompile(`(?i)^(\[[^\]]*\]\s*|basalt doctor:\s*)?(error:?\s*)?`)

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
		Title:  fmt.Sprintf(tr("Port %d is already in use.", "Port %d ist schon belegt."), port),
		Detail: tr("Another program is using it, for example a second Basalt server.", "Ein anderes Programm benutzt ihn, zum Beispiel ein zweiter Basalt-Server."),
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
	if has("commit charge used up", "make the page file larger") {
		return StartFailure{
			Title:  tr("The Windows page file is too small.", "Die Auslagerungsdatei von Windows ist zu klein."),
			Detail: tr("Windows could not reserve more memory. Make the page file larger or let Windows manage its size.", "Windows konnte keinen weiteren Speicher reservieren. Vergrößere die Auslagerungsdatei oder lass Windows die Größe verwalten."),
		}
	}
	if has("qwen35moe") && has("not built", "unsupported", "unknown") {
		return StartFailure{
			Title:  tr("Qwen3.6-35B-A3B is not in this Basalt build.", "Qwen3.6-35B-A3B ist in diesem Basalt-Build nicht enthalten."),
			Detail: tr("Basalt v0.12.0 removed Qwen3.6-35B-A3B from prebuilt archives. Use Qwen4-35B-A3B, or build from source with -DBASALT_MODELS=qwen35moe.", "Basalt v0.12.0 hat Qwen3.6-35B-A3B aus den vorgefertigten Releases entfernt. Nutze Qwen4-35B-A3B oder baue aus dem Quellcode mit -DBASALT_MODELS=qwen35moe."),
		}
	}
	if m := reCardShort.FindStringSubmatch(strings.Join(lines, "\n")); m != nil {
		need, _ := strconv.Atoi(m[1])
		free, _ := strconv.Atoi(m[2])
		if need > free {
			return StartFailure{
				Title:    fmt.Sprintf(tr("The graphics card is %d MiB short.", "Auf der Grafikkarte fehlen %d MiB."), need-free),
				Detail:   tr("Other programs use graphics memory too. End some of them, or start with less context.", "Auch andere Programme belegen Grafikspeicher. Beende einige davon oder starte mit weniger Kontext."),
				Action:   "smaller",
				ShortMiB: need - free,
			}
		}
	}
	if has("out of memory", "mib available", "does not fit", "not enough vram", "mib short") {
		return StartFailure{
			Title:  tr("The model does not fit your hardware like this.", "Das Modell passt so nicht auf deine Hardware."),
			Detail: tr("With less context or fewer parallel conversations it needs less memory.", "Mit weniger Kontext oder weniger gleichzeitigen Gesprächen braucht es weniger Speicher."),
			Action: "smaller",
		}
	}
	last := ""
	for _, l := range lines {
		ll := strings.ToLower(l)
		if strings.Contains(ll, "a problem above stops") { // the doctor's last line; the reason stands before it
			continue
		}
		if strings.Contains(ll, "error") || strings.Contains(ll, "did not load") || strings.Contains(ll, "refused") {
			last = l
		}
	}
	if last == "" {
		return StartFailure{
			Title:  tr("Basalt stopped unexpectedly.", "Basalt wurde unerwartet beendet."),
			Detail: fmt.Sprintf(tr("There was no error message (exit code %d). The log shows the last steps.", "Es gab keine Fehlermeldung (Exit-Code %d). Das Protokoll zeigt die letzten Schritte."), exitCode),
		}
	}
	msg := strings.TrimSpace(reErrorPrefix.ReplaceAllString(last, ""))
	if r := []rune(msg); len(r) > 280 {
		msg = string(r[:280]) + " …"
	}
	return StartFailure{Title: tr("Basalt could not continue.", "Basalt konnte nicht weiterlaufen."), Detail: msg}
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
