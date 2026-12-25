package hosts

import (
	"context"
	"crypto/rand"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

// LocalRemoteServer exposes this Owl instance over the LAN behind mandatory Bearer authentication.
// It is disabled by default and only listens when explicitly enabled by the user or CLI flag.
type LocalRemoteServer struct {
	db             *storage.DB
	secrets        sdk.SecretStore
	logger         *slog.Logger
	handlerFactory func() http.Handler
	listenHost     string

	mu            sync.Mutex
	cfg           LocalServerConfig
	token         string
	running       bool
	boundPort     int
	lastErr       string
	listener      net.Listener
	httpServer    *http.Server
	cachedHandler http.Handler

	// revokeCh is closed whenever the access token is rotated or the server stops,
	// immediately terminating any open remote SSE streams using the revoked token.
	revokeMu sync.RWMutex
	revokeCh chan struct{}
}

func newLocalRemoteServer(db *storage.DB, secrets sdk.SecretStore, logger *slog.Logger, handlerFactory func() http.Handler, listenHost string) *LocalRemoteServer {
	if strings.TrimSpace(listenHost) == "" {
		listenHost = "0.0.0.0"
	}
	hostname, _ := os.Hostname()
	hostname = strings.TrimSpace(hostname)
	if hostname == "" {
		hostname = "Owl-Host"
	}
	return &LocalRemoteServer{
		db:             db,
		secrets:        secrets,
		logger:         logger,
		handlerFactory: handlerFactory,
		listenHost:     listenHost,
		cfg: LocalServerConfig{
			Enabled:     false,
			Port:        DefaultRemotePort,
			DisplayName: hostname,
		},
		revokeCh: make(chan struct{}),
	}
}

// Start loads persisted config from SQLite (with optional CLI overrides) and starts listening if enabled.
func (s *LocalRemoteServer) Start(ctx context.Context, cliEnable bool, cliPort int) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.db != nil {
		var saved LocalServerConfig
		if ok, err := s.db.GetSetting(ctx, LocalServerConfigKey, &saved); err == nil && ok {
			if saved.Port > 0 && saved.Port <= 65535 {
				s.cfg.Port = saved.Port
			}
			if strings.TrimSpace(saved.DisplayName) != "" {
				s.cfg.DisplayName = strings.TrimSpace(saved.DisplayName)
			}
			s.cfg.Enabled = saved.Enabled
		}
	}
	if cliPort > 0 && cliPort <= 65535 {
		s.cfg.Port = cliPort
	}
	if cliEnable {
		s.cfg.Enabled = true
	}

	if !s.cfg.Enabled {
		return nil
	}
	return s.startLocked()
}

// ApplyConfig updates local LAN server configuration, persists non-sensitive fields to SQLite,
// and starts/stops/restarts the listener seamlessly without restarting Owl.
func (s *LocalRemoteServer) ApplyConfig(ctx context.Context, in LocalServerConfig) (LocalServerStatus, error) {
	if in.Port < 0 || in.Port > 65535 {
		return LocalServerStatus{}, fmt.Errorf("invalid remote server port: %d", in.Port)
	}
	if in.Port == 0 && s.listenHost != "127.0.0.1" {
		in.Port = DefaultRemotePort
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	prevCfg := s.cfg
	name := strings.TrimSpace(in.DisplayName)
	if name == "" {
		name = s.cfg.DisplayName
	}
	if name == "" {
		if h, err := os.Hostname(); err == nil && strings.TrimSpace(h) != "" {
			name = strings.TrimSpace(h)
		} else {
			name = "Owl-Host"
		}
	}
	nextCfg := LocalServerConfig{
		Enabled:     in.Enabled,
		Port:        in.Port,
		DisplayName: name,
	}
	if nextCfg.Port == 0 && s.listenHost != "127.0.0.1" {
		nextCfg.Port = DefaultRemotePort
	}

	s.cfg = nextCfg
	s.lastErr = ""

	if s.db != nil {
		if err := s.db.SetSetting(ctx, LocalServerConfigKey, nextCfg); err != nil {
			s.cfg = prevCfg
			return s.statusLocked(), fmt.Errorf("persist remote host server config: %w", err)
		}
	}

	if !nextCfg.Enabled {
		s.stopLocked()
		return s.statusLocked(), nil
	}

	needRestart := !s.running || prevCfg.Port != nextCfg.Port
	if needRestart {
		s.stopLocked()
		if err := s.startLocked(); err != nil {
			s.lastErr = err.Error()
			return s.statusLocked(), err
		}
	}

	return s.statusLocked(), nil
}

// RotateToken generates a new cryptographically random 32-byte hex Bearer token,
// persists it in OS Keychain, and immediately revokes all active remote connections.
func (s *LocalRemoteServer) RotateToken(ctx context.Context) (LocalServerStatus, error) {
	newTok, err := generateSecureToken(32)
	if err != nil {
		return LocalServerStatus{}, err
	}

	s.mu.Lock()
	defer s.mu.Unlock()

	if s.secrets != nil {
		if err := s.secrets.Set(LocalTokenSecretKey, newTok); err != nil {
			return s.statusLocked(), fmt.Errorf("store rotated remote host token: %w", err)
		}
	}
	s.token = newTok
	s.cycleRevokeChannel()

	if s.logger != nil {
		s.logger.Info("rotated local LAN remote control access token")
	}
	return s.statusLocked(), nil
}

// Status returns the current local LAN control server status (including pairing URI for local UI).
func (s *LocalRemoteServer) Status() LocalServerStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.statusLocked()
}

// Close shuts down the LAN HTTP listener cleanly.
func (s *LocalRemoteServer) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.stopLocked()
	return nil
}

func (s *LocalRemoteServer) ensureTokenLocked() (string, error) {
	if s.token != "" {
		return s.token, nil
	}
	if s.secrets != nil {
		existing, err := s.secrets.Get(LocalTokenSecretKey)
		if err == nil && strings.TrimSpace(existing) != "" {
			s.token = strings.TrimSpace(existing)
			return s.token, nil
		}
		if err != nil && !errors.Is(err, sdk.ErrSecretNotFound) {
			return "", fmt.Errorf("read local remote token from keychain: %w", err)
		}
	}
	tok, err := generateSecureToken(32)
	if err != nil {
		return "", err
	}
	if s.secrets != nil {
		if err := s.secrets.Set(LocalTokenSecretKey, tok); err != nil {
			return "", fmt.Errorf("persist local remote token in keychain: %w", err)
		}
	}
	s.token = tok
	return tok, nil
}

func (s *LocalRemoteServer) startLocked() error {
	if s.running {
		return nil
	}
	if _, err := s.ensureTokenLocked(); err != nil {
		s.lastErr = err.Error()
		return err
	}
	if s.cachedHandler == nil && s.handlerFactory != nil {
		s.cachedHandler = s.handlerFactory()
	}
	if s.cachedHandler == nil {
		err := errors.New("remote server handler is not configured")
		s.lastErr = err.Error()
		return err
	}

	addr := fmt.Sprintf("%s:%d", s.listenHost, s.cfg.Port)
	ln, err := net.Listen("tcp", addr)
	if err != nil {
		s.lastErr = fmt.Sprintf("listen %s failed: %v", addr, err)
		return fmt.Errorf("remote server listen %s: %w", addr, err)
	}

	actualPort := s.cfg.Port
	if tcpAddr, ok := ln.Addr().(*net.TCPAddr); ok && tcpAddr.Port > 0 {
		actualPort = tcpAddr.Port
	}

	srv := &http.Server{
		Handler:           s.authMiddleware(s.cachedHandler),
		ReadHeaderTimeout: 10 * time.Second,
	}

	s.listener = ln
	s.httpServer = srv
	s.boundPort = actualPort
	s.running = true
	s.lastErr = ""

	go func(server *http.Server, listener net.Listener) {
		if serveErr := server.Serve(listener); serveErr != nil && !errors.Is(serveErr, http.ErrServerClosed) {
			s.mu.Lock()
			if s.httpServer == server {
				s.running = false
				s.lastErr = serveErr.Error()
			}
			s.mu.Unlock()
			if s.logger != nil {
				s.logger.Warn("local LAN remote server exited with error", slog.String("error", serveErr.Error()))
			}
		}
	}(srv, ln)

	if s.logger != nil {
		s.logger.Info("local LAN remote control server started",
			slog.String("listen", ln.Addr().String()),
			slog.Int("port", actualPort),
		)
	}
	return nil
}

func (s *LocalRemoteServer) stopLocked() {
	s.cycleRevokeChannel()
	if s.httpServer != nil {
		srv := s.httpServer
		s.httpServer = nil
		s.listener = nil
		s.running = false
		s.boundPort = 0
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		_ = srv.Shutdown(ctx)
		cancel()
		return
	}
	if s.listener != nil {
		_ = s.listener.Close()
		s.listener = nil
	}
	s.running = false
	s.boundPort = 0
}

func (s *LocalRemoteServer) cycleRevokeChannel() {
	s.revokeMu.Lock()
	if s.revokeCh != nil {
		close(s.revokeCh)
	}
	s.revokeCh = make(chan struct{})
	s.revokeMu.Unlock()
}

func (s *LocalRemoteServer) currentRevokeCh() <-chan struct{} {
	s.revokeMu.RLock()
	ch := s.revokeCh
	s.revokeMu.RUnlock()
	return ch
}

func (s *LocalRemoteServer) currentToken() string {
	s.mu.Lock()
	tok := s.token
	s.mu.Unlock()
	return tok
}

func (s *LocalRemoteServer) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		// Only expose /api/v1/* over the LAN control listener (never serve SPA or plugin static files).
		if !strings.HasPrefix(r.URL.Path, "/api/v1/") {
			writeLocalJSONError(w, http.StatusNotFound, "not found")
			return
		}

		expected := s.currentToken()
		if expected == "" {
			writeLocalJSONError(w, http.StatusUnauthorized, "remote control access token not initialized")
			return
		}

		authHeader := strings.TrimSpace(r.Header.Get("Authorization"))
		const prefix = "Bearer "
		if len(authHeader) <= len(prefix) || !strings.EqualFold(authHeader[:len(prefix)], prefix) {
			w.Header().Set("WWW-Authenticate", `Bearer realm="owl-remote-host"`)
			writeLocalJSONError(w, http.StatusUnauthorized, "missing bearer token")
			return
		}
		provided := strings.TrimSpace(authHeader[len(prefix):])
		if subtle.ConstantTimeCompare([]byte(provided), []byte(expected)) != 1 {
			w.Header().Set("WWW-Authenticate", `Bearer realm="owl-remote-host"`)
			writeLocalJSONError(w, http.StatusUnauthorized, "invalid bearer token")
			return
		}

		// Attach remote request marker and tie request cancellation to token revocation channel.
		revokeCh := s.currentRevokeCh()
		reqCtx, cancel := context.WithCancel(WithRemoteRequest(r.Context()))
		defer cancel()

		stopWatch := make(chan struct{})
		go func() {
			select {
			case <-revokeCh:
				cancel()
			case <-stopWatch:
			case <-reqCtx.Done():
			}
		}()
		defer close(stopWatch)

		next.ServeHTTP(w, r.WithContext(reqCtx))
	})
}

func (s *LocalRemoteServer) statusLocked() LocalServerStatus {
	hostname, _ := os.Hostname()
	port := s.cfg.Port
	if s.running && s.boundPort > 0 {
		port = s.boundPort
	}
	if port == 0 {
		port = DefaultRemotePort
	}

	var urls []string
	if s.listenHost == "127.0.0.1" {
		urls = []string{fmt.Sprintf("http://127.0.0.1:%d", port)}
	} else {
		ips := DiscoverLANIPs()
		urls = make([]string, 0, len(ips))
		for _, ip := range ips {
			urls = append(urls, fmt.Sprintf("http://%s:%d", ip, port))
		}
	}

	primaryURL := ""
	if len(urls) > 0 {
		primaryURL = urls[0]
	}

	tok := s.token
	if tok == "" && s.cfg.Enabled {
		tok, _ = s.ensureTokenLocked()
	}

	pairingURI := ""
	if s.cfg.Enabled && tok != "" && primaryURL != "" {
		if uri, err := EncodePairingURI(PairingPayload{
			Version: 1,
			Name:    s.cfg.DisplayName,
			URL:     primaryURL,
			Token:   tok,
		}); err == nil {
			pairingURI = uri
		}
	}

	return LocalServerStatus{
		Enabled:      s.cfg.Enabled,
		Running:      s.running,
		Port:         port,
		DisplayName:  s.cfg.DisplayName,
		Hostname:     hostname,
		Platform:     runtime.GOOS + "/" + runtime.GOARCH,
		LANURLs:      urls,
		PrimaryURL:   primaryURL,
		PairingURI:   pairingURI,
		TokenPreview: MaskToken(tok),
		Error:        s.lastErr,
	}
}

// DiscoverLANIPs lists local non-loopback IPv4 addresses sorted by LAN preference
// (192.168.x.x -> 10.x.x.x -> 172.16-31.x.x -> Tailscale 100.64.x.x -> other).
func DiscoverLANIPs() []string {
	ifaces, err := net.Interfaces()
	if err != nil {
		return []string{"127.0.0.1"}
	}

	type candidate struct {
		ip   string
		rank int
	}
	seen := make(map[string]struct{})
	var list []candidate

	for _, iface := range ifaces {
		if iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		addrs, addrErr := iface.Addrs()
		if addrErr != nil {
			continue
		}
		for _, a := range addrs {
			var ip net.IP
			switch v := a.(type) {
			case *net.IPNet:
				ip = v.IP
			case *net.IPAddr:
				ip = v.IP
			}
			if ip == nil {
				continue
			}
			v4 := ip.To4()
			if v4 == nil || v4.IsLoopback() || v4.IsLinkLocalUnicast() || v4.IsLinkLocalMulticast() || v4.IsUnspecified() {
				continue
			}
			ipStr := v4.String()
			if _, dup := seen[ipStr]; dup {
				continue
			}
			seen[ipStr] = struct{}{}
			list = append(list, candidate{
				ip:   ipStr,
				rank: rankLANIPv4(v4),
			})
		}
	}

	if len(list) == 0 {
		return []string{"127.0.0.1"}
	}
	sort.Slice(list, func(i, j int) bool {
		if list[i].rank != list[j].rank {
			return list[i].rank < list[j].rank
		}
		return list[i].ip < list[j].ip
	})

	out := make([]string, 0, len(list))
	for _, c := range list {
		out = append(out, c.ip)
	}
	return out
}

func rankLANIPv4(ip net.IP) int {
	switch {
	case ip[0] == 192 && ip[1] == 168:
		return 1
	case ip[0] == 10:
		return 2
	case ip[0] == 172 && ip[1] >= 16 && ip[1] <= 31:
		return 3
	case ip[0] == 100 && ip[1] >= 64 && ip[1] <= 127: // Tailscale / CGNAT
		return 4
	default:
		return 5
	}
}

func generateSecureToken(numBytes int) (string, error) {
	buf := make([]byte, numBytes)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("generate secure token: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

func writeLocalJSONError(w http.ResponseWriter, status int, msg string) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(map[string]string{"error": msg})
}
