//go:build !headless

package main

import (
	"bufio"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestDesktopStreamBridge_StreamingFlusherAndAuth(t *testing.T) {
	sseHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get(streamTokenQuery) != "" {
			t.Errorf("expected stream_token query param to be stripped")
		}
		if r.Header.Get(streamTokenHeader) != "" {
			t.Errorf("expected X-Owl-Stream-Token header to be stripped")
		}
		flusher, ok := w.(http.Flusher)
		if !ok {
			http.Error(w, "no flusher", http.StatusInternalServerError)
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		_, _ = fmt.Fprint(w, "data: hello\n\n")
		flusher.Flush()
	})

	bridge, err := startDesktopStreamBridge(sseHandler)
	if err != nil {
		t.Fatalf("startDesktopStreamBridge: %v", err)
	}
	defer func() { _ = bridge.Close() }()

	client := &http.Client{Timeout: 5 * time.Second}

	// 1. Missing token must be rejected with 403.
	resp, err := client.Get(bridge.baseURL + "/api/v1/events")
	if err != nil {
		t.Fatalf("GET without token: %v", err)
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden {
		t.Fatalf("expected 403 without token, got %d", resp.StatusCode)
	}

	// 2. OPTIONS preflight from wails.localhost must succeed with CORS + PNA headers.
	optReq, _ := http.NewRequest(http.MethodOptions, bridge.baseURL+"/api/v1/quick-ask/stream", nil)
	optReq.Header.Set("Origin", "http://wails.localhost")
	optResp, err := client.Do(optReq)
	if err != nil {
		t.Fatalf("OPTIONS preflight: %v", err)
	}
	_ = optResp.Body.Close()
	if optResp.StatusCode != http.StatusNoContent {
		t.Fatalf("expected 204 preflight, got %d", optResp.StatusCode)
	}
	if got := optResp.Header.Get("Access-Control-Allow-Origin"); got != "http://wails.localhost" {
		t.Fatalf("expected ACAO http://wails.localhost, got %q", got)
	}
	if got := optResp.Header.Get("Access-Control-Allow-Private-Network"); got != "true" {
		t.Fatalf("expected Access-Control-Allow-Private-Network=true, got %q", got)
	}

	// 3. Valid query token streams SSE via real http.Flusher.
	sseReq, _ := http.NewRequest(http.MethodGet, bridge.baseURL+"/api/v1/events?stream_token="+bridge.token, nil)
	sseReq.Header.Set("Origin", "http://wails.localhost")
	sseResp, err := client.Do(sseReq)
	if err != nil {
		t.Fatalf("GET SSE with token: %v", err)
	}
	defer func() { _ = sseResp.Body.Close() }()
	if sseResp.StatusCode != http.StatusOK {
		t.Fatalf("expected 200 SSE, got %d", sseResp.StatusCode)
	}
	line, err := bufio.NewReader(sseResp.Body).ReadString('\n')
	if err != nil {
		t.Fatalf("read SSE line: %v", err)
	}
	if strings.TrimSpace(line) != "data: hello" {
		t.Fatalf("unexpected SSE line: %q", line)
	}
}

func TestWrapAssetMiddlewareWithStreamEnv(t *testing.T) {
	bridge := &desktopStreamBridge{
		baseURL: "http://127.0.0.1:54321",
		token:   "secret-token-123",
	}
	staticHTML := `<!doctype html><html><head><title>Owl</title></head><body>ok</body></html>`
	baseMW := func(next http.Handler) http.Handler { return next }
	wrapped := wrapAssetMiddlewareWithStreamEnv(bridge, baseMW)(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/" {
			w.Header().Set("Content-Type", "text/html; charset=utf-8")
			_, _ = io.WriteString(w, staticHTML)
			return
		}
		w.Header().Set("Content-Type", "application/javascript")
		_, _ = io.WriteString(w, "console.log(1);")
	}))

	rec := httptest.NewRecorder()
	wrapped.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	body := rec.Body.String()
	if !strings.Contains(body, `window.__OWL_STREAM_BASE__="http://127.0.0.1:54321"`) {
		t.Fatalf("expected injected stream base in HTML, got: %s", body)
	}
	if !strings.Contains(body, `window.__OWL_STREAM_TOKEN__="secret-token-123"`) {
		t.Fatalf("expected injected stream token in HTML, got: %s", body)
	}

	// Non-HTML asset must pass through unmodified.
	recJS := httptest.NewRecorder()
	wrapped.ServeHTTP(recJS, httptest.NewRequest(http.MethodGet, "/assets/app.js", nil))
	if recJS.Body.String() != "console.log(1);" {
		t.Fatalf("unexpected JS body: %s", recJS.Body.String())
	}
}
