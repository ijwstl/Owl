package kernel

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/hosts"
	"github.com/owl-agent/owl/core/lanroom"
	"github.com/owl-agent/owl/core/memory"
	"github.com/owl-agent/owl/core/schedule"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// PluginCSPHeader enforces a strict sandboxed Content-Security-Policy on all /plugins/{id}/* assets.
	PluginCSPHeader = "default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'"

	maxJSONBodyBytes     = 4 * 1024 * 1024 // 4MB cap for API JSON payloads
	sseBufferSize        = 128
	sseKeepaliveInterval = 15 * time.Second
)

// NewHTTPMiddleware constructs a standard net/http middleware suitable for Wails v3
// AssetOptions.Middleware or standalone HTTP servers:
//   - /plugins/{plugin_id}/*: serves sandboxed plugin static assets with strict CSP and traversal protection.
//   - /api/v1/events: streams real-time SessionEventBus events over Server-Sent Events (SSE).
//   - /api/v1/...: dispatches modular Gin RouterGroup JSON REST endpoints backed by all Kernel service facades.
//   - All other paths pass through to next (e.g. embedded frontend/dist SPA assets).
func NewHTTPMiddleware(k *Kernel) func(http.Handler) http.Handler {
	svc := k.Services()
	apiEngine := buildAPIEngine(k, svc)

	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			rawPath := r.URL.Path
			if strings.HasPrefix(rawPath, "/plugins/") {
				servePluginAsset(k, w, r)
				return
			}
			if hostID, subPath, ok := parseHostProxyPath(rawPath); ok {
				serveHostProxy(k, w, r, hostID, subPath)
				return
			}
			if rawPath == "/api/v1/events" {
				serveSSE(k, w, r)
				return
			}
			if strings.HasPrefix(rawPath, "/api/v1/") {
				apiEngine.ServeHTTP(w, r)
				return
			}
			if next != nil {
				next.ServeHTTP(w, r)
				return
			}
			http.NotFound(w, r)
		})
	}
}

// buildAPIEngine constructs the modular Gin router grouped by domain under /api/v1.
func buildAPIEngine(k *Kernel, svc *Services) *gin.Engine {
	gin.SetMode(gin.ReleaseMode)
	engine := gin.New()
	engine.Use(gin.Recovery())
	engine.RedirectTrailingSlash = false
	engine.RedirectFixedPath = false
	engine.HandleMethodNotAllowed = true

	v1 := engine.Group("/api/v1")
	registerAppRoutes(v1, svc)
	registerWorkspaceRoutes(v1, svc)
	registerSessionRoutes(v1, svc)
	registerQuickAskRoutes(v1, k)
	registerApprovalAndJobRoutes(v1, svc)
	registerMemoryAndRetrievalRoutes(v1, svc)
	registerModelRoutes(v1, svc)
	registerDiagnosticsAndPluginRoutes(v1, svc)
	registerExtensionRoutes(v1, svc)
	registerScheduleRoutes(v1, svc)
	registerAnalyticsRoutes(v1, svc)
	registerTerminalRoutes(v1, svc)
	registerPluginRoutes(v1, svc)
	registerChannelRoutes(v1, svc)
	registerRuntimeRoutes(v1, svc)
	registerLANRoomRoutes(v1, svc)
	registerHostRoutes(v1, svc)

	engine.NoMethod(func(c *gin.Context) {
		c.JSON(http.StatusMethodNotAllowed, gin.H{"error": "method not allowed"})
	})
	engine.NoRoute(func(c *gin.Context) {
		c.JSON(http.StatusNotFound, gin.H{"error": "api endpoint not found"})
	})

	return engine
}

// ---------------------------------------------------------------------------
// 1. Sandboxed Plugin Static Assets (/plugins/{plugin_id}/*)
// ---------------------------------------------------------------------------

func servePluginAsset(k *Kernel, w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Security-Policy", PluginCSPHeader)
	w.Header().Set("X-Content-Type-Options", "nosniff")

	if r.Method != http.MethodGet && r.Method != http.MethodHead {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}

	// Reject any raw path traversal indicators before normalization (handles .., %2e%2e, \, NUL).
	if hasRawTraversal(r.URL.Path) || hasRawTraversal(r.URL.RawPath) || hasRawTraversal(stripQuery(r.RequestURI)) {
		writeJSONError(w, http.StatusForbidden, "invalid plugin asset path")
		return
	}

	trimmed := strings.TrimPrefix(r.URL.Path, "/plugins/")
	if trimmed == "" {
		writeJSONError(w, http.StatusNotFound, "plugin asset not found")
		return
	}

	var pluginID, relPath string
	if idx := strings.IndexByte(trimmed, '/'); idx >= 0 {
		pluginID = trimmed[:idx]
		relPath = trimmed[idx+1:]
	} else {
		pluginID = trimmed
		relPath = "index.html"
	}

	if !isSafePluginID(pluginID) {
		writeJSONError(w, http.StatusForbidden, "invalid plugin id")
		return
	}

	if k != nil && k.Plugins != nil {
		if rec, err := k.Plugins.Get(pluginID); err == nil && !rec.Enabled {
			writeJSONError(w, http.StatusForbidden, "plugin is disabled")
			return
		}
	}

	if relPath == "" || strings.HasSuffix(relPath, "/") {
		relPath += "index.html"
	}

	// Validate each cleaned path segment defensively.
	cleanedRel := path.Clean("/" + relPath)
	cleanedRel = strings.TrimPrefix(cleanedRel, "/")
	if cleanedRel == "" || cleanedRel == "." || strings.HasPrefix(cleanedRel, "..") {
		writeJSONError(w, http.StatusForbidden, "invalid plugin asset path")
		return
	}
	for _, seg := range strings.Split(cleanedRel, "/") {
		if seg == ".." || strings.ContainsAny(seg, "\\\x00") {
			writeJSONError(w, http.StatusForbidden, "invalid plugin asset path")
			return
		}
	}

	if k == nil || strings.TrimSpace(k.PluginsDir) == "" {
		writeJSONError(w, http.StatusNotFound, "plugins directory unavailable")
		return
	}

	pluginRoot := filepath.Join(k.PluginsDir, pluginID)
	rootInfo, err := os.Stat(pluginRoot)
	if err != nil || !rootInfo.IsDir() {
		writeJSONError(w, http.StatusNotFound, "plugin not found")
		return
	}

	resolvedRoot, err := filepath.EvalSymlinks(pluginRoot)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "plugin not found")
		return
	}
	resolvedRoot, err = filepath.Abs(resolvedRoot)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "resolve plugin root failed")
		return
	}

	candidate := filepath.Join(resolvedRoot, filepath.FromSlash(cleanedRel))
	if !isWithinRoot(resolvedRoot, candidate) {
		writeJSONError(w, http.StatusForbidden, "path escapes plugin root")
		return
	}

	info, err := os.Stat(candidate)
	if errors.Is(err, os.ErrNotExist) {
		writeJSONError(w, http.StatusNotFound, "plugin asset not found")
		return
	}
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "stat plugin asset failed")
		return
	}
	if info.IsDir() {
		candidate = filepath.Join(candidate, "index.html")
		info, err = os.Stat(candidate)
		if err != nil || info.IsDir() {
			writeJSONError(w, http.StatusNotFound, "plugin asset not found")
			return
		}
	}

	resolvedTarget, err := filepath.EvalSymlinks(candidate)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "plugin asset not found")
		return
	}
	resolvedTarget, err = filepath.Abs(resolvedTarget)
	if err != nil || !isWithinRoot(resolvedRoot, resolvedTarget) {
		writeJSONError(w, http.StatusForbidden, "symlink escapes plugin root")
		return
	}

	f, err := os.Open(resolvedTarget)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, http.StatusNotFound, "plugin asset not found")
			return
		}
		writeJSONError(w, http.StatusInternalServerError, "open plugin asset failed")
		return
	}
	defer func() { _ = f.Close() }()

	http.ServeContent(w, r, info.Name(), info.ModTime(), f)
}

func stripQuery(uri string) string {
	if idx := strings.IndexByte(uri, '?'); idx >= 0 {
		return uri[:idx]
	}
	return uri
}

func hasRawTraversal(p string) bool {
	if p == "" {
		return false
	}
	lower := strings.ToLower(p)
	if strings.ContainsAny(p, "\\\x00") {
		return true
	}
	if strings.Contains(lower, "%2e") || strings.Contains(lower, "%5c") || strings.Contains(lower, "%00") {
		return true
	}
	for _, seg := range strings.Split(p, "/") {
		if seg == ".." {
			return true
		}
	}
	return false
}

func isSafePluginID(id string) bool {
	if id == "" || id == "." || id == ".." {
		return false
	}
	for _, r := range id {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9')
		if !isAlphaNum && r != '-' && r != '_' && r != '.' {
			return false
		}
	}
	return true
}

func isWithinRoot(root, target string) bool {
	rel, err := filepath.Rel(root, target)
	if err != nil {
		return false
	}
	if rel == "." {
		return true
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// ---------------------------------------------------------------------------
// 2. Real-Time SSE Event Stream (/api/v1/events)
// ---------------------------------------------------------------------------

func serveSSE(k *Kernel, w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeJSONError(w, http.StatusMethodNotAllowed, "method not allowed")
		return
	}
	if k == nil || k.Bus == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "event bus unavailable")
		return
	}

	flusher, ok := w.(http.Flusher)
	if !ok {
		writeJSONError(w, http.StatusInternalServerError, "streaming unsupported")
		return
	}

	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.Header().Set("Connection", "keep-alive")
	w.Header().Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	isRemote := hosts.IsRemoteRequest(r.Context())
	sessionFilter := strings.TrimSpace(r.URL.Query().Get("session_id"))
	eventsCh := make(chan session.BusEvent, sseBufferSize)
	unsub := k.Bus.Subscribe(sessionFilter, func(evt session.BusEvent) {
		// Never forward local fleet host.* events out over the LAN remote-control server.
		if isRemote && strings.HasPrefix(evt.Type, "host.") {
			return
		}
		select {
		case eventsCh <- evt:
		default:
			// Drop frame rather than blocking EventBus publishers if client stalls.
		}
	})
	defer func() { _ = unsub() }()

	_, _ = io.WriteString(w, ": connected\n\n")
	flusher.Flush()

	keepalive := time.NewTicker(sseKeepaliveInterval)
	defer keepalive.Stop()

	reqDone := r.Context().Done()
	kernelDone := k.Context().Done()

	for {
		select {
		case <-reqDone:
			return
		case <-kernelDone:
			return
		case <-keepalive.C:
			if _, err := io.WriteString(w, ": keepalive\n\n"); err != nil {
				return
			}
			flusher.Flush()
		case evt := <-eventsCh:
			data, err := json.Marshal(evt)
			if err != nil {
				continue
			}
			eventName := strings.TrimSpace(evt.Type)
			if eventName == "" {
				eventName = "message"
			}
			if _, err := fmt.Fprintf(w, "event: %s\ndata: %s\n\n", eventName, data); err != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// ---------------------------------------------------------------------------
// 3. Shared Gin JSON / Error / Query Helpers
// ---------------------------------------------------------------------------

func bindJSON(c *gin.Context, dst any, allowEmpty bool) error {
	if c.Request.Body == nil {
		if allowEmpty {
			return nil
		}
		return errors.New("request body is required")
	}
	limited := io.LimitReader(c.Request.Body, maxJSONBodyBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return fmt.Errorf("read request body: %w", err)
	}
	if len(raw) > maxJSONBodyBytes {
		return errors.New("request body exceeds maximum allowed size")
	}
	if len(strings.TrimSpace(string(raw))) == 0 {
		if allowEmpty {
			return nil
		}
		return errors.New("request body must not be empty")
	}
	if err := json.Unmarshal(raw, dst); err != nil {
		return fmt.Errorf("invalid json payload: %w", err)
	}
	return nil
}

func respondServiceError(c *gin.Context, err error) {
	if err == nil {
		return
	}
	c.JSON(httpStatusForError(err), gin.H{"error": err.Error()})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{"error": msg})
}

func httpStatusForError(err error) int {
	switch {
	case errors.Is(err, sdk.ErrConfigLocked),
		errors.Is(err, sdk.ErrUnauthorizedOperator),
		errors.Is(err, sdk.ErrProtectedMemoryFile),
		errors.Is(err, ErrPreviewOutsideWorkspace),
		errors.Is(err, hosts.ErrNestedProxyForbidden):
		return http.StatusForbidden
	case errors.Is(err, hosts.ErrHostUnauthorized):
		return http.StatusUnauthorized
	case errors.Is(err, hosts.ErrHostDisabled):
		return http.StatusServiceUnavailable
	case errors.Is(err, hosts.ErrHostUnreachable):
		return http.StatusBadGateway
	case errors.Is(err, lanroom.ErrHandleConflict):
		return http.StatusConflict
	case errors.Is(err, sdk.ErrNotFound),
		errors.Is(err, sdk.ErrSecretNotFound):
		return http.StatusNotFound
	case errors.Is(err, sdk.ErrApprovalAlreadyResolved),
		errors.Is(err, session.ErrSessionBusy),
		errors.Is(err, memory.ErrCandidateAlreadyResolved),
		errors.Is(err, memory.ErrMemoryBudgetExceeded),
		errors.Is(err, schedule.ErrTaskAlreadyRunning),
		errors.Is(err, ErrAlreadyInstalled):
		return http.StatusConflict
	case isClientValidationError(err):
		return http.StatusBadRequest
	default:
		return http.StatusInternalServerError
	}
}

func isClientValidationError(err error) bool {
	msg := strings.ToLower(err.Error())
	validationHints := []string{
		"must not be empty",
		"is required",
		"invalid ",
		"unsupported ",
		"cannot bind",
		"not a directory",
		"parse config bundle",
		"passphrase",
		"has no mounted directories",
		"does not exist",
	}
	for _, hint := range validationHints {
		if strings.Contains(msg, hint) {
			return true
		}
	}
	return false
}

func parseIntQuery(v string) int {
	n, err := strconv.Atoi(strings.TrimSpace(v))
	if err != nil {
		return 0
	}
	return n
}

func parseBoolQuery(v string) bool {
	b, err := strconv.ParseBool(strings.TrimSpace(v))
	if err != nil {
		return false
	}
	return b
}
