package hosts

import (
	"bufio"
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httputil"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coder/websocket"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	probeTimeout        = 5 * time.Second
	sseMaxLineBytes     = 4 * 1024 * 1024
	reconnectInitial    = 2 * time.Second
	reconnectMax        = 15 * time.Second
	refusedRetryBackoff = 30 * time.Second
)

// ManagerDeps injects pure-Go dependencies for the multi-host fleet manager.
type ManagerDeps struct {
	AppCtx          context.Context
	DB              *storage.DB
	Secrets         sdk.SecretStore
	Logger          *slog.Logger
	AppVersion      string
	HandlerFactory  func() http.Handler
	OnStatusChanged func(view RemoteHostView)
	OnRemoteEvent   func(ev RemoteEventRelay)
	ListenHost      string // optional override (e.g. "127.0.0.1" in unit tests); defaults to "0.0.0.0"
}

type hostLiveState struct {
	status    HostContactStatus
	latencyMs int64
	lastError string
}

type hostWorker struct {
	cancel context.CancelFunc
	wakeCh chan struct{}
}

// Manager coordinates both:
//  1. The local LAN remote-control server (when this machine allows incoming LAN control), and
//  2. All paired remote Owl hosts (SQLite metadata + OS Keychain tokens + health/SSE monitors + HTTP reverse proxy).
type Manager struct {
	ctx             context.Context
	cancel          context.CancelFunc
	db              *storage.DB
	secrets         sdk.SecretStore
	logger          *slog.Logger
	onStatusChanged func(RemoteHostView)
	onRemoteEvent   func(RemoteEventRelay)

	localServer *LocalRemoteServer

	probeClient  *http.Client
	streamClient *http.Client
	proxyTransp  *http.Transport

	stateMu sync.RWMutex
	states  map[string]hostLiveState

	workerMu sync.Mutex
	workers  map[string]*hostWorker
	wg       sync.WaitGroup
}

// NewManager creates a LAN multi-host manager. Call Start(...) once kernel wiring completes.
func NewManager(deps ManagerDeps) *Manager {
	baseCtx := deps.AppCtx
	if baseCtx == nil {
		baseCtx = context.Background()
	}
	ctx, cancel := context.WithCancel(baseCtx)

	dialer := &net.Dialer{
		Timeout:   8 * time.Second,
		KeepAlive: 30 * time.Second,
	}
	proxyTransp := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          64,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
		ResponseHeaderTimeout: 0, // Allow SSE & streaming LLM/QuickAsk endpoints to run indefinitely.
	}
	streamTransp := &http.Transport{
		Proxy:                 http.ProxyFromEnvironment,
		DialContext:           dialer.DialContext,
		ForceAttemptHTTP2:     false,
		MaxIdleConns:          32,
		IdleConnTimeout:       90 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ResponseHeaderTimeout: 10 * time.Second,
	}

	return &Manager{
		ctx:             ctx,
		cancel:          cancel,
		db:              deps.DB,
		secrets:         deps.Secrets,
		logger:          deps.Logger,
		onStatusChanged: deps.OnStatusChanged,
		onRemoteEvent:   deps.OnRemoteEvent,
		localServer:     newLocalRemoteServer(deps.DB, deps.Secrets, deps.Logger, deps.HandlerFactory, deps.ListenHost),
		probeClient: &http.Client{
			Timeout: probeTimeout,
			Transport: &http.Transport{
				Proxy:       http.ProxyFromEnvironment,
				DialContext: dialer.DialContext,
			},
		},
		streamClient: &http.Client{
			Timeout:   0,
			Transport: streamTransp,
		},
		proxyTransp: proxyTransp,
		states:      make(map[string]hostLiveState),
		workers:     make(map[string]*hostWorker),
	}
}

// Start boots the local LAN server (if enabled via persisted settings or CLI flags)
// and launches background health + SSE relay workers for all enabled paired remote hosts.
func (m *Manager) Start(ctx context.Context, cliEnable bool, cliPort int) {
	if m == nil {
		return
	}
	if err := m.localServer.Start(ctx, cliEnable, cliPort); err != nil && m.logger != nil {
		m.logger.Warn("failed to auto-start local LAN remote server", slog.String("error", err.Error()))
	}

	records, err := m.listRecords(ctx)
	if err != nil {
		if m.logger != nil {
			m.logger.Warn("failed to list paired remote hosts on startup", slog.String("error", err.Error()))
		}
		return
	}
	for _, rec := range records {
		if rec.Enabled {
			m.setLiveState(rec.ID, hostLiveState{status: StatusConnecting})
			m.ensureWorker(rec.ID)
		} else {
			m.setLiveState(rec.ID, hostLiveState{status: StatusUnverifiable})
		}
	}
}

// Close shuts down the local LAN control server and all remote SSE relay workers cleanly.
func (m *Manager) Close() error {
	if m == nil {
		return nil
	}
	if m.cancel != nil {
		m.cancel()
	}
	m.workerMu.Lock()
	for id, w := range m.workers {
		w.cancel()
		delete(m.workers, id)
	}
	m.workerMu.Unlock()

	err := m.localServer.Close()
	m.wg.Wait()
	m.proxyTransp.CloseIdleConnections()
	return err
}

// LocalServerStatus returns the current status of the local machine's LAN control server.
func (m *Manager) LocalServerStatus() LocalServerStatus {
	return m.localServer.Status()
}

// UpdateLocalServer updates and applies the local LAN control server configuration.
func (m *Manager) UpdateLocalServer(ctx context.Context, cfg LocalServerConfig) (LocalServerStatus, error) {
	return m.localServer.ApplyConfig(ctx, cfg)
}

// RotateLocalToken generates a new Bearer token for this machine and invalidates old clients.
func (m *Manager) RotateLocalToken(ctx context.Context) (LocalServerStatus, error) {
	return m.localServer.RotateToken(ctx)
}

// List returns all paired remote hosts with live contact status, latency, and last error.
func (m *Manager) List(ctx context.Context) ([]RemoteHostView, error) {
	records, err := m.listRecords(ctx)
	if err != nil {
		return nil, err
	}
	views := make([]RemoteHostView, 0, len(records))
	for _, rec := range records {
		views = append(views, m.buildView(rec))
	}
	return views, nil
}

// Get returns a single paired remote host view by ID.
func (m *Manager) Get(ctx context.Context, id string) (*RemoteHostView, error) {
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	v := m.buildView(*rec)
	return &v, nil
}

// Create pairs a new remote Owl machine (via `owl-host://` URI or manual URL + token).
// Unless SkipProbe is true, connectivity and Bearer authentication are verified before saving.
func (m *Manager) Create(ctx context.Context, in CreateRemoteHostInput) (*RemoteHostView, error) {
	name := strings.TrimSpace(in.Name)
	baseURL := strings.TrimSpace(in.BaseURL)
	token := strings.TrimSpace(in.Token)

	if strings.TrimSpace(in.PairingURI) != "" {
		parsed, err := ParsePairingURI(in.PairingURI)
		if err != nil {
			return nil, err
		}
		if baseURL == "" {
			baseURL = parsed.URL
		}
		if token == "" {
			token = parsed.Token
		}
		if name == "" {
			name = parsed.Name
		}
	}

	normURL, err := NormalizeBaseURL(baseURL)
	if err != nil {
		return nil, err
	}
	if token == "" {
		return nil, errors.New("hosts: access token is required")
	}

	// Reject duplicate base_url cleanly.
	existing, err := m.listRecords(ctx)
	if err != nil {
		return nil, err
	}
	for _, item := range existing {
		if strings.EqualFold(item.BaseURL, normURL) {
			return nil, fmt.Errorf("remote host with address %s is already paired (%s)", normURL, item.Name)
		}
	}

	var (
		platform   string
		hostname   string
		appVersion string
		status     = StatusConnecting
		latencyMs  int64
		lastSeenAt int64
	)

	if !in.SkipProbe {
		res := m.probeEndpoint(ctx, normURL, token)
		if res.status == StatusRefused {
			return nil, fmt.Errorf("%w: %s", ErrHostUnauthorized, res.lastErr)
		}
		if res.status != StatusLive {
			return nil, fmt.Errorf("%w: %s", ErrHostUnreachable, res.lastErr)
		}
		platform = res.platform
		hostname = res.hostname
		appVersion = res.appVersion
		status = StatusLive
		latencyMs = res.latencyMs
		lastSeenAt = time.Now().UnixMilli()
		if name == "" {
			if res.hostname != "" {
				name = res.hostname
			} else if res.appName != "" {
				name = res.appName
			}
		}
	}

	if name == "" {
		if u, uErr := url.Parse(normURL); uErr == nil && u.Hostname() != "" {
			name = u.Hostname()
		} else {
			name = "Remote Owl"
		}
	}

	id := "host_" + storage.NewID()
	now := time.Now().UnixMilli()
	sortOrder := len(existing)

	if m.secrets != nil {
		if err := m.secrets.Set(PeerTokenSecretKey(id), token); err != nil {
			return nil, fmt.Errorf("store remote host token in keychain: %w", err)
		}
	}

	_, err = m.db.Writer().ExecContext(ctx, `
		INSERT INTO remote_hosts(id, name, base_url, platform, hostname, app_version, enabled, sort_order, last_seen_at, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, 1, ?, ?, ?, ?)
	`, id, name, normURL, platform, hostname, appVersion, sortOrder, lastSeenAt, now, now)
	if err != nil {
		if m.secrets != nil {
			_ = m.secrets.Delete(PeerTokenSecretKey(id))
		}
		return nil, fmt.Errorf("insert remote host: %w", err)
	}

	m.setLiveState(id, hostLiveState{
		status:    status,
		latencyMs: latencyMs,
	})

	rec := RemoteHostRecord{
		ID:         id,
		Name:       name,
		BaseURL:    normURL,
		Platform:   platform,
		Hostname:   hostname,
		AppVersion: appVersion,
		Enabled:    true,
		SortOrder:  sortOrder,
		LastSeenAt: lastSeenAt,
		CreatedAt:  now,
		UpdatedAt:  now,
	}
	view := m.buildView(rec)
	m.emitStatusChanged(view)
	m.ensureWorker(id)
	return &view, nil
}

// Update modifies a paired remote host's name, base_url, token, or enabled flag.
func (m *Manager) Update(ctx context.Context, id string, in UpdateRemoteHostInput) (*RemoteHostView, error) {
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return nil, err
	}

	endpointChanged := false
	if in.Name != nil {
		trimmed := strings.TrimSpace(*in.Name)
		if trimmed == "" {
			return nil, errors.New("hosts: name must not be empty")
		}
		rec.Name = trimmed
	}
	if in.BaseURL != nil {
		norm, normErr := NormalizeBaseURL(*in.BaseURL)
		if normErr != nil {
			return nil, normErr
		}
		if norm != rec.BaseURL {
			rec.BaseURL = norm
			endpointChanged = true
		}
	}
	if in.Token != nil {
		tok := strings.TrimSpace(*in.Token)
		if tok != "" {
			if m.secrets != nil {
				if err := m.secrets.Set(PeerTokenSecretKey(rec.ID), tok); err != nil {
					return nil, fmt.Errorf("update remote host token: %w", err)
				}
			}
			endpointChanged = true
		}
	}
	if in.Enabled != nil {
		rec.Enabled = *in.Enabled
	}

	rec.UpdatedAt = time.Now().UnixMilli()
	enabledInt := 0
	if rec.Enabled {
		enabledInt = 1
	}

	_, err = m.db.Writer().ExecContext(ctx, `
		UPDATE remote_hosts
		SET name = ?, base_url = ?, enabled = ?, updated_at = ?
		WHERE id = ?
	`, rec.Name, rec.BaseURL, enabledInt, rec.UpdatedAt, rec.ID)
	if err != nil {
		return nil, fmt.Errorf("update remote host: %w", err)
	}

	if !rec.Enabled {
		m.stopWorker(rec.ID)
		m.setLiveState(rec.ID, hostLiveState{status: StatusUnverifiable})
		view := m.buildView(*rec)
		m.emitStatusChanged(view)
		return &view, nil
	}

	if endpointChanged {
		m.stopWorker(rec.ID)
	}
	m.ensureWorker(rec.ID)
	m.wakeWorker(rec.ID)

	if endpointChanged {
		return m.Probe(ctx, rec.ID)
	}
	view := m.buildView(*rec)
	m.emitStatusChanged(view)
	return &view, nil
}

// Delete removes a paired remote host, stops its worker, and deletes its token from OS Keychain.
func (m *Manager) Delete(ctx context.Context, id string) error {
	id = strings.TrimSpace(id)
	if id == "" {
		return ErrHostNotFound
	}
	m.stopWorker(id)

	res, err := m.db.Writer().ExecContext(ctx, `DELETE FROM remote_hosts WHERE id = ?`, id)
	if err != nil {
		return fmt.Errorf("delete remote host: %w", err)
	}
	if affected, _ := res.RowsAffected(); affected == 0 {
		return ErrHostNotFound
	}

	if m.secrets != nil {
		if err := m.secrets.Delete(PeerTokenSecretKey(id)); err != nil && !errors.Is(err, sdk.ErrSecretNotFound) && m.logger != nil {
			m.logger.Warn("failed to delete remote host token from keychain", slog.String("host_id", id), slog.String("error", err.Error()))
		}
	}

	m.stateMu.Lock()
	delete(m.states, id)
	m.stateMu.Unlock()
	return nil
}

// Probe immediately checks connectivity and authentication for a paired host, updating metadata & live state.
func (m *Manager) Probe(ctx context.Context, id string) (*RemoteHostView, error) {
	rec, err := m.getRecord(ctx, id)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		m.setLiveState(rec.ID, hostLiveState{status: StatusUnverifiable, lastError: "host is disabled"})
		v := m.buildView(*rec)
		return &v, nil
	}

	tok, tokErr := m.loadPeerToken(rec.ID)
	if tokErr != nil || tok == "" {
		m.setLiveState(rec.ID, hostLiveState{
			status:    StatusRefused,
			lastError: "missing access token in keychain",
		})
		v := m.buildView(*rec)
		m.emitStatusChanged(v)
		return &v, nil
	}

	res := m.probeEndpoint(ctx, rec.BaseURL, tok)
	m.applyProbeResult(ctx, rec, res)
	m.ensureWorker(rec.ID)
	m.wakeWorker(rec.ID)

	v := m.buildView(*rec)
	m.emitStatusChanged(v)
	return &v, nil
}

// ProxyHTTP transparently forwards `/api/v1/hosts/{hostID}/api/v1{subPath}` to the paired remote host.
// Enforces strict host boundaries: unknown/disabled/unreachable hosts NEVER fall back to local execution.
func (m *Manager) ProxyHTTP(w http.ResponseWriter, r *http.Request, hostID string, subPath string) {
	if IsRemoteRequest(r.Context()) || strings.TrimSpace(r.Header.Get(ProxyHopHeader)) != "" {
		writeLocalJSONError(w, http.StatusForbidden, ErrNestedProxyForbidden.Error())
		return
	}

	hostID = strings.TrimSpace(hostID)
	rec, err := m.getRecord(r.Context(), hostID)
	if err != nil {
		if errors.Is(err, sdk.ErrNotFound) {
			writeLocalJSONError(w, http.StatusNotFound, "remote host not found")
			return
		}
		writeLocalJSONError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if !rec.Enabled {
		writeLocalJSONError(w, http.StatusServiceUnavailable, ErrHostDisabled.Error())
		return
	}

	// Normalize subPath and reject recursive /hosts/* forwarding.
	cleanSub := "/" + strings.TrimLeft(subPath, "/")
	if cleanSub == "/hosts" || strings.HasPrefix(cleanSub, "/hosts/") {
		writeLocalJSONError(w, http.StatusForbidden, ErrNestedProxyForbidden.Error())
		return
	}

	token, err := m.loadPeerToken(rec.ID)
	if err != nil || token == "" {
		m.markHostState(rec, StatusRefused, "missing access token")
		writeLocalJSONError(w, http.StatusUnauthorized, ErrHostUnauthorized.Error())
		return
	}

	targetBase, err := url.Parse(rec.BaseURL)
	if err != nil {
		writeLocalJSONError(w, http.StatusBadGateway, "invalid remote host base_url")
		return
	}

	targetPath := strings.TrimRight(targetBase.Path, "/") + "/api/v1" + cleanSub

	proxy := &httputil.ReverseProxy{
		Transport:     m.proxyTransp,
		FlushInterval: -1, // Immediate flush for SSE and chunked responses.
		Director: func(req *http.Request) {
			req.URL.Scheme = targetBase.Scheme
			req.URL.Host = targetBase.Host
			req.URL.Path = targetPath
			req.URL.RawPath = ""
			req.Host = targetBase.Host
			req.Header.Set("Authorization", "Bearer "+token)
			req.Header.Set(ProxyHopHeader, "1")
			// Prevent upstream compression buffering on SSE streams.
			if cleanSub == "/events" {
				req.Header.Del("Accept-Encoding")
			}
		},
		ModifyResponse: func(resp *http.Response) error {
			if resp.StatusCode == http.StatusUnauthorized {
				m.markHostState(rec, StatusRefused, "authentication rejected by remote host")
			}
			return nil
		},
		ErrorHandler: func(rw http.ResponseWriter, req *http.Request, proxyErr error) {
			if errors.Is(proxyErr, context.Canceled) || req.Context().Err() != nil {
				return
			}
			m.markHostState(rec, StatusUnverifiable, proxyErr.Error())
			rw.Header().Set("Content-Type", "application/json; charset=utf-8")
			rw.WriteHeader(http.StatusBadGateway)
			_ = json.NewEncoder(rw).Encode(map[string]any{
				"error":       fmt.Sprintf("remote host %q unreachable: %v", rec.Name, proxyErr),
				"host_id":     rec.ID,
				"host_status": StatusUnverifiable,
			})
		},
	}

	proxy.ServeHTTP(w, r)
}

// DoHostJSON executes a single-hop Bearer-authenticated JSON HTTP call against a paired remote Owl host.
func (m *Manager) DoHostJSON(ctx context.Context, hostID, method, subPath string, reqBody any, respOut any) error {
	if ctx == nil {
		ctx = context.Background()
	}
	rec, err := m.getRecord(ctx, hostID)
	if err != nil {
		return err
	}
	if !rec.Enabled {
		return fmt.Errorf("%w: host %s is disabled", ErrHostUnreachable, rec.Name)
	}
	token, err := m.loadPeerToken(rec.ID)
	if err != nil || token == "" {
		m.markHostState(rec, StatusRefused, "missing access token")
		return ErrHostUnauthorized
	}

	cleanSub := strings.TrimSpace(subPath)
	if !strings.HasPrefix(cleanSub, "/") {
		cleanSub = "/" + cleanSub
	}
	if !strings.HasPrefix(cleanSub, "/api/v1/") {
		cleanSub = "/api/v1" + cleanSub
	}
	targetURL := strings.TrimRight(rec.BaseURL, "/") + cleanSub

	var bodyReader io.Reader
	if reqBody != nil {
		raw, mErr := json.Marshal(reqBody)
		if mErr != nil {
			return mErr
		}
		bodyReader = bytes.NewReader(raw)
	}

	reqCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, method, targetURL, bodyReader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(ProxyHopHeader, "1")
	if reqBody != nil {
		req.Header.Set("Content-Type", "application/json")
	}

	client := &http.Client{Transport: m.proxyTransp}
	resp, err := client.Do(req)
	if err != nil {
		m.markHostState(rec, StatusUnverifiable, err.Error())
		return fmt.Errorf("%w: %v", ErrHostUnreachable, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		m.markHostState(rec, StatusRefused, fmt.Sprintf("HTTP %d from remote host", resp.StatusCode))
		return ErrHostUnauthorized
	}
	rawResp, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var errPayload struct {
			Error string `json:"error"`
		}
		if json.Unmarshal(rawResp, &errPayload) == nil && strings.TrimSpace(errPayload.Error) != "" {
			return fmt.Errorf("remote host %s (%d): %s", rec.Name, resp.StatusCode, errPayload.Error)
		}
		return fmt.Errorf("remote host %s returned HTTP %d", rec.Name, resp.StatusCode)
	}
	if respOut != nil && len(bytes.TrimSpace(rawResp)) > 0 {
		if err := json.Unmarshal(rawResp, respOut); err != nil {
			return fmt.Errorf("decode remote host %s response: %w", rec.Name, err)
		}
	}
	return nil
}

// DialHostWS opens a single-hop Bearer-authenticated WebSocket connection to a paired remote Owl host
// (used for Phase 6 WS tunnel fallback when the controller host's firewall blocks inbound LAN dials).
func (m *Manager) DialHostWS(ctx context.Context, hostID, subPath string) (*websocket.Conn, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	rec, err := m.getRecord(ctx, hostID)
	if err != nil {
		return nil, err
	}
	if !rec.Enabled {
		return nil, fmt.Errorf("%w: host %s is disabled", ErrHostUnreachable, rec.Name)
	}
	token, err := m.loadPeerToken(rec.ID)
	if err != nil || token == "" {
		m.markHostState(rec, StatusRefused, "missing access token")
		return nil, ErrHostUnauthorized
	}

	u, err := url.Parse(rec.BaseURL)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(u.Scheme) {
	case "https":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	cleanSub := strings.TrimSpace(subPath)
	if !strings.HasPrefix(cleanSub, "/") {
		cleanSub = "/" + cleanSub
	}
	if !strings.HasPrefix(cleanSub, "/api/v1/") {
		cleanSub = "/api/v1" + cleanSub
	}
	u.Path = cleanSub

	headers := http.Header{}
	headers.Set("Authorization", "Bearer "+token)
	headers.Set(ProxyHopHeader, "1")

	dialCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(dialCtx, u.String(), &websocket.DialOptions{
		HTTPHeader: headers,
	})
	if err != nil {
		return nil, fmt.Errorf("dial remote host %s ws tunnel: %w", rec.Name, err)
	}
	return conn, nil
}

// ---------------------------------------------------------------------------
// Internal Probe, SSE Relay Worker & Persistence Helpers
// ---------------------------------------------------------------------------

type probeResult struct {
	status     HostContactStatus
	latencyMs  int64
	platform   string
	hostname   string
	appVersion string
	appName    string
	lastErr    string
}

func (m *Manager) probeEndpoint(ctx context.Context, baseURL, token string) probeResult {
	start := time.Now()
	reqCtx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()

	req, err := http.NewRequestWithContext(reqCtx, http.MethodGet, strings.TrimRight(baseURL, "/")+"/api/v1/app/info", nil)
	if err != nil {
		return probeResult{status: StatusUnverifiable, lastErr: err.Error()}
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set(ProxyHopHeader, "1")

	resp, err := m.probeClient.Do(req)
	if err != nil {
		return probeResult{status: StatusUnverifiable, lastErr: err.Error()}
	}
	defer func() { _ = resp.Body.Close() }()

	latency := time.Since(start).Milliseconds()
	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		return probeResult{
			status:    StatusRefused,
			latencyMs: latency,
			lastErr:   fmt.Sprintf("HTTP %d: access token rejected", resp.StatusCode),
		}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return probeResult{
			status:    StatusUnverifiable,
			latencyMs: latency,
			lastErr:   fmt.Sprintf("unexpected HTTP status %d", resp.StatusCode),
		}
	}

	var info struct {
		AppName    string `json:"app_name"`
		AppVersion string `json:"app_version"`
		OS         string `json:"os"`
		Arch       string `json:"arch"`
		Hostname   string `json:"hostname"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 512*1024)).Decode(&info); err != nil {
		return probeResult{
			status:    StatusUnverifiable,
			latencyMs: latency,
			lastErr:   "invalid response from remote Owl host",
		}
	}

	platform := strings.TrimSpace(info.OS)
	if platform != "" && strings.TrimSpace(info.Arch) != "" {
		platform = platform + "/" + strings.TrimSpace(info.Arch)
	}
	return probeResult{
		status:     StatusLive,
		latencyMs:  latency,
		platform:   platform,
		hostname:   strings.TrimSpace(info.Hostname),
		appVersion: strings.TrimSpace(info.AppVersion),
		appName:    strings.TrimSpace(info.AppName),
	}
}

func (m *Manager) applyProbeResult(ctx context.Context, rec *RemoteHostRecord, res probeResult) {
	m.setLiveState(rec.ID, hostLiveState{
		status:    res.status,
		latencyMs: res.latencyMs,
		lastError: res.lastErr,
	})
	if res.status != StatusLive || m.db == nil {
		return
	}
	now := time.Now().UnixMilli()
	if res.platform != "" {
		rec.Platform = res.platform
	}
	if res.hostname != "" {
		rec.Hostname = res.hostname
	}
	if res.appVersion != "" {
		rec.AppVersion = res.appVersion
	}
	rec.LastSeenAt = now
	rec.UpdatedAt = now
	_, _ = m.db.Writer().ExecContext(ctx, `
		UPDATE remote_hosts
		SET platform = ?, hostname = ?, app_version = ?, last_seen_at = ?, updated_at = ?
		WHERE id = ?
	`, rec.Platform, rec.Hostname, rec.AppVersion, rec.LastSeenAt, rec.UpdatedAt, rec.ID)
}

func (m *Manager) ensureWorker(hostID string) {
	m.workerMu.Lock()
	if _, exists := m.workers[hostID]; exists {
		m.workerMu.Unlock()
		return
	}
	wCtx, wCancel := context.WithCancel(m.ctx)
	w := &hostWorker{
		cancel: wCancel,
		wakeCh: make(chan struct{}, 1),
	}
	m.workers[hostID] = w
	m.wg.Add(1)
	m.workerMu.Unlock()

	go func() {
		defer m.wg.Done()
		m.runHostWorker(wCtx, hostID, w.wakeCh)
	}()
}

func (m *Manager) stopWorker(hostID string) {
	m.workerMu.Lock()
	w, ok := m.workers[hostID]
	if ok {
		delete(m.workers, hostID)
	}
	m.workerMu.Unlock()
	if ok && w != nil {
		w.cancel()
	}
}

func (m *Manager) wakeWorker(hostID string) {
	m.workerMu.Lock()
	w := m.workers[hostID]
	m.workerMu.Unlock()
	if w != nil {
		select {
		case w.wakeCh <- struct{}{}:
		default:
		}
	}
}

func (m *Manager) runHostWorker(ctx context.Context, hostID string, wakeCh <-chan struct{}) {
	backoff := reconnectInitial

	for {
		if ctx.Err() != nil {
			return
		}
		rec, err := m.getRecord(ctx, hostID)
		if err != nil || !rec.Enabled {
			return
		}

		tok, tokErr := m.loadPeerToken(hostID)
		if tokErr != nil || tok == "" {
			prev := m.getLiveState(hostID)
			m.setLiveState(hostID, hostLiveState{
				status:    StatusRefused,
				lastError: "missing access token",
			})
			if prev.status != StatusRefused {
				m.emitStatusChanged(m.buildView(*rec))
			}
			if !waitOrWake(ctx, wakeCh, refusedRetryBackoff) {
				return
			}
			continue
		}

		prev := m.getLiveState(hostID)
		res := m.probeEndpoint(ctx, rec.BaseURL, tok)
		m.applyProbeResult(ctx, rec, res)
		if prev.status != res.status || prev.lastError != res.lastErr {
			m.emitStatusChanged(m.buildView(*rec))
		}

		if res.status == StatusRefused {
			backoff = reconnectInitial
			if !waitOrWake(ctx, wakeCh, refusedRetryBackoff) {
				return
			}
			continue
		}
		if res.status != StatusLive {
			if !waitOrWake(ctx, wakeCh, backoff) {
				return
			}
			backoff *= 2
			if backoff > reconnectMax {
				backoff = reconnectMax
			}
			continue
		}

		// Host is live: reset backoff and subscribe to its SSE event stream.
		backoff = reconnectInitial
		streamErr := m.consumeRemoteSSE(ctx, rec, tok)
		if ctx.Err() != nil {
			return
		}
		if streamErr != nil && m.logger != nil {
			m.logger.Debug("remote host SSE stream disconnected",
				slog.String("host_id", hostID),
				slog.String("error", streamErr.Error()),
			)
		}

		// Immediately re-probe once so revoked token becomes `refused` and crashed peer becomes `unverifiable`.
		if !waitOrWake(ctx, wakeCh, 500*time.Millisecond) {
			return
		}
	}
}

func (m *Manager) consumeRemoteSSE(ctx context.Context, rec *RemoteHostRecord, token string) error {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(rec.BaseURL, "/")+"/api/v1/events", nil)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set(ProxyHopHeader, "1")

	resp, err := m.streamClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode == http.StatusUnauthorized || resp.StatusCode == http.StatusForbidden {
		m.setLiveState(rec.ID, hostLiveState{
			status:    StatusRefused,
			lastError: fmt.Sprintf("SSE HTTP %d: access token rejected", resp.StatusCode),
		})
		m.emitStatusChanged(m.buildView(*rec))
		return ErrHostUnauthorized
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("remote SSE returned HTTP %d", resp.StatusCode)
	}

	scanner := bufio.NewScanner(resp.Body)
	scanner.Buffer(make([]byte, 64*1024), sseMaxLineBytes)

	var (
		eventType string
		dataLines []string
		lastTouch = time.Now()
	)

	dispatchFrame := func() {
		if len(dataLines) == 0 {
			eventType = ""
			return
		}
		rawData := strings.Join(dataLines, "\n")
		dataLines = dataLines[:0]
		evType := strings.TrimSpace(eventType)
		eventType = ""
		if evType == "" {
			evType = "message"
		}
		// Never relay nested host.* events to avoid loops.
		if strings.HasPrefix(evType, "host.") {
			return
		}
		if !json.Valid([]byte(rawData)) {
			return
		}
		var meta struct {
			SessionID string `json:"session_id"`
		}
		_ = json.Unmarshal([]byte(rawData), &meta)

		if m.onRemoteEvent != nil {
			m.onRemoteEvent(RemoteEventRelay{
				HostID:    rec.ID,
				EventType: evType,
				SessionID: strings.TrimSpace(meta.SessionID),
				Data:      json.RawMessage(rawData),
			})
		}
	}

	for scanner.Scan() {
		line := strings.TrimSuffix(scanner.Text(), "\r")
		if time.Since(lastTouch) >= 30*time.Second {
			lastTouch = time.Now()
			m.touchLastSeen(ctx, rec.ID)
		}
		if line == "" {
			dispatchFrame()
			continue
		}
		if strings.HasPrefix(line, ":") {
			// SSE keepalive comment
			continue
		}
		if strings.HasPrefix(line, "event:") {
			eventType = strings.TrimSpace(strings.TrimPrefix(line, "event:"))
			continue
		}
		if strings.HasPrefix(line, "data:") {
			payload := strings.TrimPrefix(line, "data:")
			if strings.HasPrefix(payload, " ") {
				payload = payload[1:]
			}
			dataLines = append(dataLines, payload)
		}
	}
	if err := scanner.Err(); err != nil {
		return err
	}
	return io.EOF
}

func (m *Manager) touchLastSeen(ctx context.Context, hostID string) {
	if m.db == nil {
		return
	}
	now := time.Now().UnixMilli()
	_, _ = m.db.Writer().ExecContext(ctx, `UPDATE remote_hosts SET last_seen_at = ? WHERE id = ?`, now, hostID)
}

func (m *Manager) markHostState(rec *RemoteHostRecord, status HostContactStatus, lastErr string) {
	if rec == nil || m.ctx.Err() != nil {
		return
	}
	prev := m.getLiveState(rec.ID)
	m.setLiveState(rec.ID, hostLiveState{
		status:    status,
		latencyMs: prev.latencyMs,
		lastError: lastErr,
	})
	if prev.status == status && prev.lastError == lastErr {
		return
	}
	m.emitStatusChanged(m.buildView(*rec))
}

func (m *Manager) setLiveState(hostID string, st hostLiveState) {
	m.stateMu.Lock()
	m.states[hostID] = st
	m.stateMu.Unlock()
}

func (m *Manager) getLiveState(hostID string) hostLiveState {
	m.stateMu.RLock()
	st, ok := m.states[hostID]
	m.stateMu.RUnlock()
	if !ok {
		return hostLiveState{status: StatusUnverifiable}
	}
	return st
}

func (m *Manager) emitStatusChanged(view RemoteHostView) {
	if m.onStatusChanged != nil {
		m.onStatusChanged(view)
	}
}

func (m *Manager) buildView(rec RemoteHostRecord) RemoteHostView {
	st := m.getLiveState(rec.ID)
	if !rec.Enabled {
		st.status = StatusUnverifiable
	}
	hasTok := false
	if tok, err := m.loadPeerToken(rec.ID); err == nil && tok != "" {
		hasTok = true
	}
	return RemoteHostView{
		RemoteHostRecord: rec,
		Status:           st.status,
		LatencyMs:        st.latencyMs,
		LastError:        st.lastError,
		HasToken:         hasTok,
	}
}

func (m *Manager) loadPeerToken(hostID string) (string, error) {
	if m.secrets == nil {
		return "", sdk.ErrSecretNotFound
	}
	tok, err := m.secrets.Get(PeerTokenSecretKey(hostID))
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(tok), nil
}

func (m *Manager) listRecords(ctx context.Context) ([]RemoteHostRecord, error) {
	if m.db == nil {
		return []RemoteHostRecord{}, nil
	}
	rows, err := m.db.Reader().QueryContext(ctx, `
		SELECT id, name, base_url, platform, hostname, app_version, enabled, sort_order, last_seen_at, created_at, updated_at
		FROM remote_hosts
		ORDER BY sort_order ASC, created_at ASC
	`)
	if err != nil {
		return nil, fmt.Errorf("list remote hosts: %w", err)
	}
	defer func() { _ = rows.Close() }()

	out := make([]RemoteHostRecord, 0)
	for rows.Next() {
		var (
			rec        RemoteHostRecord
			enabledInt int
		)
		if err := rows.Scan(
			&rec.ID, &rec.Name, &rec.BaseURL, &rec.Platform, &rec.Hostname,
			&rec.AppVersion, &enabledInt, &rec.SortOrder, &rec.LastSeenAt,
			&rec.CreatedAt, &rec.UpdatedAt,
		); err != nil {
			return nil, fmt.Errorf("scan remote host: %w", err)
		}
		rec.Enabled = enabledInt != 0
		out = append(out, rec)
	}
	return out, rows.Err()
}

func (m *Manager) getRecord(ctx context.Context, id string) (*RemoteHostRecord, error) {
	if m.db == nil {
		return nil, ErrHostNotFound
	}
	id = strings.TrimSpace(id)
	if id == "" {
		return nil, ErrHostNotFound
	}
	var (
		rec        RemoteHostRecord
		enabledInt int
	)
	err := m.db.Reader().QueryRowContext(ctx, `
		SELECT id, name, base_url, platform, hostname, app_version, enabled, sort_order, last_seen_at, created_at, updated_at
		FROM remote_hosts
		WHERE id = ?
	`, id).Scan(
		&rec.ID, &rec.Name, &rec.BaseURL, &rec.Platform, &rec.Hostname,
		&rec.AppVersion, &enabledInt, &rec.SortOrder, &rec.LastSeenAt,
		&rec.CreatedAt, &rec.UpdatedAt,
	)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, ErrHostNotFound
	}
	if err != nil {
		return nil, fmt.Errorf("get remote host %s: %w", id, err)
	}
	rec.Enabled = enabledInt != 0
	return &rec, nil
}

func waitOrWake(ctx context.Context, wakeCh <-chan struct{}, d time.Duration) bool {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-wakeCh:
		return true
	case <-timer.C:
		return true
	}
}
