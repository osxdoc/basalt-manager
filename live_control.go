package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"
)

func (a *App) serverBaseAndKey() (string, string) {
	a.procMu.Lock()
	port := a.serverPort
	apiKey := a.serverAPIKey
	a.procMu.Unlock()
	if apiKey == "" {
		a.mu.RLock()
		if a.state.SavedForm != nil {
			apiKey = strings.TrimSpace(a.state.SavedForm.APIKey)
		}
		a.mu.RUnlock()
	}
	if port <= 0 {
		port = 8080
	}
	return fmt.Sprintf("http://127.0.0.1:%d", port), apiKey
}

// serverWebBaseAndKey returns the web listener base URL (--web-port if active, else --port)
// for routes that live on the web listener in Basalt v0.8.0 (dashboard, /status, /api/*,
// /v1/load, /v1/unload, /v1/vram, /v1/trace, /v1/cache/clear, /sleep, /wake).
func (a *App) serverWebBaseAndKey() (string, string) {
	a.procMu.Lock()
	port := a.serverPort
	webPort := a.serverWebPort
	apiKey := a.serverAPIKey
	a.procMu.Unlock()
	if apiKey == "" || webPort == 0 {
		a.mu.RLock()
		if a.state.SavedForm != nil {
			if apiKey == "" {
				apiKey = strings.TrimSpace(a.state.SavedForm.APIKey)
			}
			if webPort == 0 {
				if wp, ok := parseOptInt(a.state.SavedForm.WebPort); ok && wp > 0 && wp <= 65535 && wp != port {
					webPort = wp
				}
			}
		}
		a.mu.RUnlock()
	}
	targetPort := port
	if webPort > 0 {
		targetPort = webPort
	}
	if targetPort <= 0 {
		targetPort = 8080
	}
	return fmt.Sprintf("http://127.0.0.1:%d", targetPort), apiKey
}

func postJSONToBase(base, apiKey, path string, payload interface{}, timeout time.Duration) (int, map[string]interface{}, string, error) {
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return 0, nil, "", err
	}
	client := &http.Client{Timeout: timeout}
	req, err := http.NewRequest("POST", base+path, bytes.NewReader(bodyBytes))
	if err != nil {
		return 0, nil, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, "", err
	}
	defer resp.Body.Close()

	raw, _ := io.ReadAll(resp.Body)
	rawStr := strings.TrimSpace(string(raw))
	var parsed map[string]interface{}
	_ = json.Unmarshal(raw, &parsed)
	return resp.StatusCode, parsed, rawStr, nil
}

func (a *App) postControlJSON(path string, payload interface{}, timeout time.Duration) (int, map[string]interface{}, string, error) {
	base, apiKey := a.serverBaseAndKey()
	return postJSONToBase(base, apiKey, path, payload, timeout)
}

func (a *App) postWebControlJSON(path string, payload interface{}, timeout time.Duration) (int, map[string]interface{}, string, error) {
	base, apiKey := a.serverWebBaseAndKey()
	return postJSONToBase(base, apiKey, path, payload, timeout)
}

func extractAPIError(parsed map[string]interface{}, raw string, status int) error {
	if parsed != nil {
		if errObj, ok := parsed["error"].(map[string]interface{}); ok {
			if msg, ok := errObj["message"].(string); ok && msg != "" {
				return fmt.Errorf("HTTP %d: %s", status, msg)
			}
		}
		if reason, ok := parsed["reason"].(string); ok && reason != "" {
			return fmt.Errorf("HTTP %d: %s", status, reason)
		}
	}
	if raw != "" {
		return fmt.Errorf("HTTP %d: %s", status, raw)
	}
	return fmt.Errorf("HTTP %d", status)
}

func (a *App) LiveLoadModel(alias string) (string, error) {
	payload := map[string]interface{}{}
	if strings.TrimSpace(alias) != "" {
		payload["model"] = strings.TrimSpace(alias)
	}
	code, parsed, raw, err := a.postWebControlJSON("/v1/load", payload, 120*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	msg := fmt.Sprintf(tr("Model loaded/switched (%s)", "Modell geladen/gewechselt (%s)"), alias)
	if st, ok := parsed["status"].(string); ok && st != "" {
		msg = fmt.Sprintf("/v1/load: %s (%s)", st, alias)
	}
	a.emitLog("[live] "+msg, "ok")
	return msg, nil
}

func (a *App) LiveUnloadModel(alias string) (string, error) {
	payload := map[string]interface{}{}
	if strings.TrimSpace(alias) != "" {
		payload["model"] = strings.TrimSpace(alias)
	}
	code, parsed, raw, err := a.postWebControlJSON("/v1/unload", payload, 20*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	msg := tr("Model unloaded (VRAM released)", "Modell entladen (VRAM freigegeben)")
	if st, ok := parsed["status"].(string); ok && st != "" {
		msg = fmt.Sprintf("/v1/unload: %s", st)
	}
	a.emitLog("[live] "+msg, "warn")
	return msg, nil
}

// LiveSetVRAM calls POST /v1/vram. reserveMiB < 0 restores the startup reserve (JSON null).
func (a *App) LiveSetVRAM(reserveMiB int) (string, error) {
	var val interface{}
	if reserveMiB >= 0 {
		val = reserveMiB
	}
	payload := map[string]interface{}{"reserve_mib": val}
	code, parsed, raw, err := a.postWebControlJSON("/v1/vram", payload, 15*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	var msg string
	if code == 202 {
		msg = fmt.Sprintf(tr("VRAM reserve (%v MiB) queued. It applies after the running request.", "VRAM-Reserve (%v MiB) eingereiht — wird nach laufendem Request angewendet."), val)
	} else if reserveMiB < 0 {
		msg = tr("VRAM reserve reset to its start value.", "VRAM-Reserve auf Startwert zurückgesetzt.")
	} else {
		msg = fmt.Sprintf(tr("VRAM reserve set to %d MiB while running.", "VRAM-Reserve live auf %d MiB gesetzt."), reserveMiB)
	}
	a.emitLog("[live] "+msg, "accent")
	return msg, nil
}

func (a *App) LiveDumpTrace() (string, error) {
	code, parsed, raw, err := a.postWebControlJSON("/v1/trace", map[string]interface{}{}, 15*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	path := ""
	if p, ok := parsed["path"].(string); ok {
		path = p
	}
	msg := tr("Flight recorder trace created", "Flight-Recorder Trace erstellt")
	if path != "" {
		msg = fmt.Sprintf(tr("Trace saved: %s (open it in ui.perfetto.dev)", "Trace gespeichert: %s (öffnen in ui.perfetto.dev)"), path)
	}
	a.emitLog("[live] "+msg, "ok")
	return msg, nil
}

// LiveClearCache calls POST /v1/cache/clear (Basalt v0.8.0) to empty RAM & disk conversation caches live.
func (a *App) LiveClearCache() (string, error) {
	code, parsed, raw, err := a.postWebControlJSON("/v1/cache/clear", map[string]interface{}{}, 20*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	ramConvs := jsonToInt(parsed["conversations"], 0)
	ramMiB := jsonToInt(parsed["ram_mib"], 0)
	diskConvs := jsonToInt(parsed["disk_conversations"], 0)
	diskMiB := jsonToInt(parsed["disk_mib"], 0)
	msg := fmt.Sprintf(tr("Conversation cache cleared: RAM %d chats (%d MiB), disk %d chats (%d MiB).", "Conversation-Cache geleert: RAM %d Chats (%d MiB), Disk %d Chats (%d MiB)."), ramConvs, ramMiB, diskConvs, diskMiB)
	a.emitLog("[live] "+msg, "ok")
	return msg, nil
}

func (a *App) findLatestRunningRequestID() (string, error) {
	base, apiKey := a.serverWebBaseAndKey()
	client := &http.Client{Timeout: 3 * time.Second}
	req, err := http.NewRequest("GET", base+"/api/monitor", nil)
	if err != nil {
		return "", err
	}
	if apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+apiKey)
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", fmt.Errorf("/api/monitor HTTP %d", resp.StatusCode)
	}
	var mon struct {
		Requests []struct {
			ID     string `json:"id"`
			Status string `json:"status"`
		} `json:"requests"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&mon); err != nil {
		return "", err
	}
	for _, r := range mon.Requests {
		st := strings.ToLower(r.Status)
		if r.ID != "" && (st == "running" || st == "streaming" || st == "thinking" || st == "queued" || st == "prompt") {
			return r.ID, nil
		}
	}
	return "", errors.New(tr("Found no running request whose thinking could be ended.", "Kein laufender Request zum Abbrechen des Thinkings gefunden."))
}

func (a *App) LiveAnswerNow(requestID string) (string, error) {
	rid := strings.TrimSpace(requestID)
	if rid == "" {
		found, err := a.findLatestRunningRequestID()
		if err != nil {
			return "", err
		}
		rid = found
	}
	code, parsed, raw, err := a.postControlJSON("/v1/answer_now", map[string]interface{}{"request_id": rid}, 8*time.Second)
	if err != nil {
		return "", err
	}
	if code >= 400 {
		return "", extractAPIError(parsed, raw, code)
	}
	msg := fmt.Sprintf(tr("Answer now sent for %s (thinking ends).", "Answer-Now ausgelöst für %s (Thinking wird beendet)."), rid)
	a.emitLog("[live] "+msg, "accent")
	return msg, nil
}
