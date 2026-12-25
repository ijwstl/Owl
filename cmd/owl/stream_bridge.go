//go:build !headless

package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"strings"
	"time"
)

const (
	streamTokenHeader = "X-Owl-Stream-Token"
	streamTokenQuery  = "stream_token"
)

// desktopStreamBridge runs an ephemeral loopback-only net/http server (127.0.0.1:0)
// so desktop WebViews whose asset-server ResponseWriter buffers responses and lacks
// http.Flusher (notably Wails v3 on Windows WebView2) still get real-time SSE and
// chunked streaming responses without port conflicts or firewall prompts.
type desktopStreamBridge struct {
	baseURL  string
	token    string
	listener net.Listener
	server   *http.Server
}

func startDesktopStreamBridge(handler http.Handler) (*desktopStreamBridge, error) {
	if handler == nil {
		return nil, fmt.Errorf("stream bridge: handler is nil")
	}

	tokenBytes := make([]byte, 32)
	if _, err := rand.Read(tokenBytes); err != nil {
		return nil, fmt.Errorf("stream bridge: generate token: %w", err)
	}
	token := hex.EncodeToString(tokenBytes)

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return nil, fmt.Errorf("stream bridge: listen loopback: %w", err)
	}

	wrapped := newStreamBridgeHandler(token, handler)
	srv := &http.Server{
		Handler:           wrapped,
		ReadHeaderTimeout: 10 * time.Second,
		// WriteTimeout must remain 0 so long-lived SSE connections stay open indefinitely.
	}

	go func() {
		_ = srv.Serve(ln)
	}()

	return &desktopStreamBridge{
		baseURL:  "http://" + ln.Addr().String(),
		token:    token,
		listener: ln,
		server:   srv,
	}, nil
}

func (b *desktopStreamBridge) Close() error {
	if b == nil || b.server == nil {
		return nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	return b.server.Shutdown(ctx)
}

func isAllowedDesktopOrigin(origin string) bool {
	o := strings.ToLower(strings.TrimSpace(origin))
	if o == "" {
		return false
	}
	if o == "http://wails.localhost" ||
		o == "https://wails.localhost" ||
		o == "wails://wails.localhost" ||
		strings.HasPrefix(o, "http://wails.localhost:") ||
		strings.HasPrefix(o, "https://wails.localhost:") ||
		strings.HasPrefix(o, "http://localhost:") ||
		strings.HasPrefix(o, "http://127.0.0.1:") ||
		o == "http://localhost" ||
		o == "http://127.0.0.1" {
		return true
	}
	// Support subdomain form e.g. http://<app>.wails.localhost or wails://...
	if strings.HasPrefix(o, "wails://") {
		return true
	}
	for _, scheme := range []string{"http://", "https://"} {
		if strings.HasPrefix(o, scheme) {
			hostPort := strings.TrimPrefix(o, scheme)
			host := hostPort
			if idx := strings.IndexByte(hostPort, ':'); idx >= 0 {
				host = hostPort[:idx]
			}
			if strings.HasSuffix(host, ".wails.localhost") {
				return true
			}
		}
	}
	return false
}

func newStreamBridgeHandler(token string, next http.Handler) http.Handler {
	tokenBytes := []byte(token)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := strings.TrimSpace(r.Header.Get("Origin"))
		if isAllowedDesktopOrigin(origin) {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Vary", "Origin")
			w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
			w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Accept, Authorization, "+streamTokenHeader)
			w.Header().Set("Access-Control-Allow-Private-Network", "true")
			w.Header().Set("Access-Control-Max-Age", "600")
		}

		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}

		provided := strings.TrimSpace(r.Header.Get(streamTokenHeader))
		fromQuery := false
		if provided == "" {
			provided = strings.TrimSpace(r.URL.Query().Get(streamTokenQuery))
			fromQuery = provided != ""
		}
		if len(provided) == 0 || subtle.ConstantTimeCompare([]byte(provided), tokenBytes) != 1 {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(http.StatusForbidden)
			_, _ = w.Write([]byte(`{"error":"forbidden: invalid desktop stream token"}`))
			return
		}

		// Strip internal bridge token before forwarding so downstream routes / remote host proxies never see it.
		r2 := r.Clone(r.Context())
		r2.Header.Del(streamTokenHeader)
		if fromQuery {
			q := r2.URL.Query()
			q.Del(streamTokenQuery)
			r2.URL.RawQuery = q.Encode()
		}

		next.ServeHTTP(w, r2)
	})
}

// wrapAssetMiddlewareWithStreamEnv wraps a Wails AssetOptions.Middleware so that when a local
// streaming bridge is active, HTML entry documents (/ and /index.html) receive synchronous
// window.__OWL_STREAM_BASE__ and window.__OWL_STREAM_TOKEN__ globals before any module scripts run.
func wrapAssetMiddlewareWithStreamEnv(
	bridge *desktopStreamBridge,
	base func(http.Handler) http.Handler,
) func(http.Handler) http.Handler {
	if bridge == nil {
		return base
	}
	baseJSON, _ := json.Marshal(bridge.baseURL)
	tokenJSON, _ := json.Marshal(bridge.token)
	snippet := []byte(fmt.Sprintf(
		`<script>window.__OWL_STREAM_BASE__=%s;window.__OWL_STREAM_TOKEN__=%s;</script>`,
		string(baseJSON), string(tokenJSON),
	))

	return func(next http.Handler) http.Handler {
		inner := base(next)
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != http.MethodGet || (r.URL.Path != "/" && r.URL.Path != "/index.html") {
				inner.ServeHTTP(w, r)
				return
			}
			rec := &htmlCaptureWriter{header: make(http.Header)}
			inner.ServeHTTP(rec, r)

			status := rec.status
			if status == 0 {
				status = http.StatusOK
			}
			body := rec.buf.Bytes()
			ct := strings.ToLower(rec.header.Get("Content-Type"))
			if status == http.StatusOK && (strings.Contains(ct, "text/html") || bytes.Contains(body, []byte("</head>"))) {
				if idx := bytes.Index(body, []byte("</head>")); idx >= 0 {
					var merged bytes.Buffer
					merged.Grow(len(body) + len(snippet))
					merged.Write(body[:idx])
					merged.Write(snippet)
					merged.Write(body[idx:])
					body = merged.Bytes()
				}
			}

			dst := w.Header()
			for k, vals := range rec.header {
				if strings.EqualFold(k, "Content-Length") {
					continue
				}
				dst[k] = append([]string(nil), vals...)
			}
			dst.Set("Content-Length", fmt.Sprintf("%d", len(body)))
			w.WriteHeader(status)
			_, _ = w.Write(body)
		})
	}
}

type htmlCaptureWriter struct {
	header http.Header
	buf    bytes.Buffer
	status int
}

func (c *htmlCaptureWriter) Header() http.Header {
	return c.header
}

func (c *htmlCaptureWriter) WriteHeader(code int) {
	if c.status == 0 {
		c.status = code
	}
}

func (c *htmlCaptureWriter) Write(p []byte) (int, error) {
	if c.status == 0 {
		c.status = http.StatusOK
	}
	return c.buf.Write(p)
}
