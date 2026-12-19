package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strconv"
	"strings"
	"time"
)

// startWebUIProxy launches a localhost-only reverse proxy for the embedded Live Dashboard
// and Request Monitor iframes. It injects the saved API key into sessionStorage ("basalt.key")
// on HTML responses and forwards requests cleanly to Basalt without triggering proxy/origin guards,
// while staying 100% independent of serve/web/ across Basalt In-Place Updates.
func (a *App) startWebUIProxy() {
	a.proxyMu.Lock()
	if a.proxyServer != nil {
		a.proxyMu.Unlock()
		return
	}
	a.proxyMu.Unlock()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		a.emitLog(fmt.Sprintf(tr("[proxy] Could not start the local web UI proxy: %v", "[proxy] Konnte lokalen WebUI-Proxy nicht starten: %v"), err), "warn")
		return
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return
	}

	srv := &http.Server{
		Handler:           a.newWebUIProxyHandler(),
		ReadHeaderTimeout: 15 * time.Second,
	}

	a.proxyMu.Lock()
	a.proxyPort = tcpAddr.Port
	a.proxyServer = srv
	a.proxyMu.Unlock()

	go func() {
		_ = srv.Serve(ln)
	}()
}

func (a *App) stopWebUIProxy() {
	a.proxyMu.Lock()
	srv := a.proxyServer
	a.proxyServer = nil
	a.proxyPort = 0
	a.proxyMu.Unlock()
	if srv != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer cancel()
		_ = srv.Shutdown(ctx)
	}
}

func (a *App) GetWebUIProxyPort() int {
	a.proxyMu.Lock()
	defer a.proxyMu.Unlock()
	return a.proxyPort
}

// SaveAPIKey persists the API key immediately into manager_state.json and updates the active key
// used by Live Control, Telemetry, and the embedded WebUI proxy.
func (a *App) SaveAPIKey(key string) error {
	clean := strings.TrimSpace(key)
	a.procMu.Lock()
	a.serverAPIKey = clean
	a.procMu.Unlock()

	a.mu.Lock()
	if a.state.SavedForm == nil {
		a.state.SavedForm = &ServerConfigForm{
			Preset:     "balanced",
			MaxContext: 131072,
			KV:         "auto",
			Slots:      2,
			Vision:     "dynamic",
			PLE:        "auto",
			Drafter:    "auto",
			Port:       8080,
		}
	}
	a.state.SavedForm.APIKey = clean
	a.mu.Unlock()

	a.saveState()
	return nil
}

func buildAPIKeyInjectScript(apiKey string) []byte {
	keyJSON, err := json.Marshal(apiKey)
	if err != nil {
		keyJSON = []byte(`""`)
	}
	// Prevent premature </script> termination regardless of key content
	safeJSON := strings.ReplaceAll(string(keyJSON), "</", `<\/`)
	snippet := fmt.Sprintf(
		`<script>(function(){try{var k=%s;if(k){sessionStorage.setItem("basalt.key",k);}else{sessionStorage.removeItem("basalt.key");}}catch(_){}})();</script>`,
		safeJSON,
	)
	return []byte(snippet)
}

func injectScriptIntoHTML(body []byte, script []byte) []byte {
	lower := bytes.ToLower(body)
	if idx := bytes.Index(lower, []byte("<head>")); idx >= 0 {
		pos := idx + len("<head>")
		out := make([]byte, 0, len(body)+len(script))
		out = append(out, body[:pos]...)
		out = append(out, script...)
		out = append(out, body[pos:]...)
		return out
	}
	if idx := bytes.Index(lower, []byte("<head ")); idx >= 0 {
		if end := bytes.IndexByte(lower[idx:], '>'); end >= 0 {
			pos := idx + end + 1
			out := make([]byte, 0, len(body)+len(script))
			out = append(out, body[:pos]...)
			out = append(out, script...)
			out = append(out, body[pos:]...)
			return out
		}
	}
	out := make([]byte, 0, len(script)+len(body))
	out = append(out, script...)
	out = append(out, body...)
	return out
}

func stripForwardingHeaders(h http.Header) {
	for k := range h {
		low := strings.ToLower(k)
		if low == "forwarded" || low == "via" || low == "x-real-ip" ||
			low == "x-client-ip" || low == "client-ip" || low == "true-client-ip" ||
			low == "x-cluster-client-ip" || low == "x-host" || low == "proxy-connection" ||
			strings.HasPrefix(low, "x-forwarded-") {
			h.Del(k)
		}
	}
}

func (a *App) newWebUIProxyHandler() http.Handler {
	rp := &httputil.ReverseProxy{
		FlushInterval: -1, // Immediate flush for SSE streams (/api/state, /api/logs, chat)
		Rewrite: func(pr *httputil.ProxyRequest) {
			base, apiKey := a.serverWebBaseAndKey()
			target, err := url.Parse(base)
			if err != nil {
				target, _ = url.Parse("http://127.0.0.1:8080")
			}
			pr.SetURL(target)
			pr.Out.Host = target.Host

			// Keep requests looking like direct local loopback requests for serve/security.py
			stripForwardingHeaders(pr.Out.Header)
			if pr.Out.Header.Get("Origin") != "" {
				pr.Out.Header.Set("Origin", target.Scheme+"://"+target.Host)
			}
			if pr.Out.Header.Get("Referer") != "" {
				if refURL, err := url.Parse(pr.Out.Header.Get("Referer")); err == nil {
					refURL.Scheme = target.Scheme
					refURL.Host = target.Host
					pr.Out.Header.Set("Referer", refURL.String())
				} else {
					pr.Out.Header.Del("Referer")
				}
			}

			// Ask for uncompressed HTML so script injection works cleanly
			path := pr.In.URL.Path
			if path == "" || path == "/" || path == "/api-monitor" || path == "/api-monitor/" || strings.HasSuffix(strings.ToLower(path), ".html") {
				pr.Out.Header.Del("Accept-Encoding")
			}

			// Add Bearer header automatically if the embedded page hasn't attached one yet
			if apiKey != "" && pr.Out.Header.Get("Authorization") == "" && pr.Out.Header.Get("x-api-key") == "" {
				pr.Out.Header.Set("Authorization", "Bearer "+apiKey)
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			// Basalt v0.9.0+ sends CSP frame-ancestors restricted to localhost/127.0.0.1, which blocks
			// embedding inside Wails WebView2 (http://wails.localhost). Strip framing headers here.
			resp.Header.Del("Content-Security-Policy")
			resp.Header.Del("X-Frame-Options")

			ct := strings.ToLower(resp.Header.Get("Content-Type"))
			if !strings.Contains(ct, "text/html") {
				return nil
			}
			// Never buffer SSE streams
			if strings.Contains(ct, "text/event-stream") {
				return nil
			}
			origBody, err := io.ReadAll(resp.Body)
			_ = resp.Body.Close()
			if err != nil {
				return err
			}

			_, apiKey := a.serverBaseAndKey()
			modified := injectScriptIntoHTML(origBody, buildAPIKeyInjectScript(apiKey))
			resp.Body = io.NopCloser(bytes.NewReader(modified))
			resp.ContentLength = int64(len(modified))
			resp.Header.Set("Content-Length", strconv.Itoa(len(modified)))
			resp.Header.Del("Content-Encoding")
			resp.Header.Set("Cache-Control", "no-store")
			return nil
		},
		ErrorHandler: func(w http.ResponseWriter, r *http.Request, err error) {
			w.Header().Set("Content-Type", "text/plain; charset=utf-8")
			w.WriteHeader(http.StatusBadGateway)
			_, _ = w.Write([]byte(tr("Cannot reach the Basalt server: ", "Basalt Server nicht erreichbar: ") + err.Error()))
		},
	}
	return rp
}
