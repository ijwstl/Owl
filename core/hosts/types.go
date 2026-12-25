package hosts

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// DefaultRemotePort is the default LAN HTTP control port when local remote access is enabled.
	DefaultRemotePort = 18422

	// PairingSchemePrefix identifies one-click LAN host pairing links.
	PairingSchemePrefix = "owl-host://"

	// LocalServerConfigKey stores non-sensitive local remote server settings in SQLite app_settings.
	LocalServerConfigKey = "remote_host_server_config"

	// LocalTokenSecretKey stores the local host's Bearer access token exclusively in OS Keychain.
	LocalTokenSecretKey = "remote_host:local_access_token"

	// ProxyHopHeader marks requests forwarded by an Owl Hub to prevent recursive proxy loops.
	ProxyHopHeader = "X-Owl-Proxy-Hop"
)

// HostContactStatus mirrors the strict execution-host contact model:
//   - live: last probe/stream succeeded and auth is valid
//   - connecting: initial probe or reconnect in progress
//   - unverifiable: lost contact (network error/timeout/5xx/down); remote sessions may still be running
//   - refused: remote host explicitly rejected credentials (401/403, e.g. token rotated)
type HostContactStatus string

const (
	StatusLive         HostContactStatus = "live"
	StatusConnecting   HostContactStatus = "connecting"
	StatusUnverifiable HostContactStatus = "unverifiable"
	StatusRefused      HostContactStatus = "refused"
)

var (
	// ErrHostNotFound indicates the requested host ID does not exist.
	ErrHostNotFound = fmt.Errorf("%w: remote host", sdk.ErrNotFound)

	// ErrHostDisabled indicates the paired host is currently disabled and must not be proxied.
	ErrHostDisabled = errors.New("remote host is disabled")

	// ErrHostUnauthorized indicates the remote host rejected the configured Bearer token.
	ErrHostUnauthorized = errors.New("remote host authentication rejected")

	// ErrHostUnreachable indicates the remote host could not be contacted over the network.
	ErrHostUnreachable = errors.New("remote host unreachable")

	// ErrNestedProxyForbidden prevents recursive multi-hop proxying or remote tampering with host configs.
	ErrNestedProxyForbidden = errors.New("remote requests cannot access host management or nested proxy routes")
)

type remoteRequestCtxKey struct{}

// WithRemoteRequest marks ctx as originating from an authenticated LAN controller.
func WithRemoteRequest(ctx context.Context) context.Context {
	return context.WithValue(ctx, remoteRequestCtxKey{}, true)
}

// IsRemoteRequest reports whether ctx arrived via the LAN remote control server.
func IsRemoteRequest(ctx context.Context) bool {
	if ctx == nil {
		return false
	}
	v, _ := ctx.Value(remoteRequestCtxKey{}).(bool)
	return v
}

// PeerTokenSecretKey returns the OS Keychain key for a paired remote host's Bearer token.
func PeerTokenSecretKey(hostID string) string {
	return "remote_host:peer:" + strings.TrimSpace(hostID) + ":token"
}

// LocalServerConfig holds persisted non-sensitive settings for the local LAN control server.
type LocalServerConfig struct {
	Enabled     bool   `json:"enabled"`
	Port        int    `json:"port"`
	DisplayName string `json:"display_name"`
}

// LocalServerStatus describes the live state of this machine's LAN control server.
type LocalServerStatus struct {
	Enabled      bool     `json:"enabled"`
	Running      bool     `json:"running"`
	Port         int      `json:"port"`
	DisplayName  string   `json:"display_name"`
	Hostname     string   `json:"hostname"`
	Platform     string   `json:"platform"`
	LANURLs      []string `json:"lan_urls"`
	PrimaryURL   string   `json:"primary_url,omitempty"`
	PairingURI   string   `json:"pairing_uri,omitempty"`
	TokenPreview string   `json:"token_preview,omitempty"`
	Error        string   `json:"error,omitempty"`
}

// Sanitized returns a copy safe to expose to remote callers (strips pairing URI and token preview).
func (s LocalServerStatus) Sanitized() LocalServerStatus {
	out := s
	out.PairingURI = ""
	out.TokenPreview = ""
	return out
}

// PairingPayload is encoded inside `owl-host://<base64url(json)>`.
type PairingPayload struct {
	Version int    `json:"v"`
	Name    string `json:"name,omitempty"`
	URL     string `json:"url"`
	Token   string `json:"token"`
}

// EncodePairingURI builds a shareable `owl-host://...` pairing string.
func EncodePairingURI(p PairingPayload) (string, error) {
	if p.Version <= 0 {
		p.Version = 1
	}
	normURL, err := NormalizeBaseURL(p.URL)
	if err != nil {
		return "", err
	}
	p.URL = normURL
	p.Name = strings.TrimSpace(p.Name)
	p.Token = strings.TrimSpace(p.Token)
	if p.Token == "" {
		return "", errors.New("hosts: pairing token must not be empty")
	}
	raw, err := json.Marshal(p)
	if err != nil {
		return "", err
	}
	return PairingSchemePrefix + base64.RawURLEncoding.EncodeToString(raw), nil
}

// ParsePairingURI decodes an `owl-host://...` pairing link into PairingPayload.
func ParsePairingURI(raw string) (*PairingPayload, error) {
	trimmed := strings.TrimSpace(raw)
	if !strings.HasPrefix(trimmed, PairingSchemePrefix) {
		return nil, fmt.Errorf("hosts: pairing link must start with %q", PairingSchemePrefix)
	}
	encoded := strings.TrimSpace(strings.TrimPrefix(trimmed, PairingSchemePrefix))
	if encoded == "" {
		return nil, errors.New("hosts: pairing link payload is empty")
	}
	data, err := base64.RawURLEncoding.DecodeString(encoded)
	if err != nil {
		// Accept padded base64url as fallback.
		data, err = base64.URLEncoding.DecodeString(encoded)
		if err != nil {
			return nil, fmt.Errorf("hosts: invalid pairing link encoding: %w", err)
		}
	}
	var payload PairingPayload
	if err := json.Unmarshal(data, &payload); err != nil {
		return nil, fmt.Errorf("hosts: invalid pairing payload: %w", err)
	}
	normURL, err := NormalizeBaseURL(payload.URL)
	if err != nil {
		return nil, err
	}
	payload.URL = normURL
	payload.Name = strings.TrimSpace(payload.Name)
	payload.Token = strings.TrimSpace(payload.Token)
	if payload.Token == "" {
		return nil, errors.New("hosts: pairing link is missing access token")
	}
	if payload.Version <= 0 {
		payload.Version = 1
	}
	return &payload, nil
}

// NormalizeBaseURL validates and normalizes an http(s)://host[:port] remote Owl URL.
func NormalizeBaseURL(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", errors.New("hosts: base_url must not be empty")
	}
	if !strings.Contains(trimmed, "://") {
		trimmed = "http://" + trimmed
	}
	parsed, err := url.Parse(trimmed)
	if err != nil {
		return "", fmt.Errorf("hosts: invalid base_url %q: %w", raw, err)
	}
	scheme := strings.ToLower(parsed.Scheme)
	if scheme != "http" && scheme != "https" {
		return "", fmt.Errorf("hosts: unsupported base_url scheme %q (expected http or https)", parsed.Scheme)
	}
	if strings.TrimSpace(parsed.Host) == "" {
		return "", fmt.Errorf("hosts: invalid base_url %q (missing host)", raw)
	}
	parsed.Scheme = scheme
	parsed.Fragment = ""
	parsed.RawQuery = ""
	parsed.Path = strings.TrimRight(parsed.Path, "/")
	return strings.TrimRight(parsed.String(), "/"), nil
}

// MaskToken produces a safe redacted preview (e.g. "ab12****ef89") for UI display.
func MaskToken(token string) string {
	token = strings.TrimSpace(token)
	if token == "" {
		return ""
	}
	if len(token) <= 8 {
		return "****"
	}
	return token[:4] + "****" + token[len(token)-4:]
}

// RemoteHostRecord mirrors a row in SQLite `remote_hosts` (strictly non-sensitive).
type RemoteHostRecord struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	BaseURL    string `json:"base_url"`
	Platform   string `json:"platform"`
	Hostname   string `json:"hostname"`
	AppVersion string `json:"app_version"`
	Enabled    bool   `json:"enabled"`
	SortOrder  int    `json:"sort_order"`
	LastSeenAt int64  `json:"last_seen_at"`
	CreatedAt  int64  `json:"created_at"`
	UpdatedAt  int64  `json:"updated_at"`
}

// RemoteHostView enriches RemoteHostRecord with live contact status and latency.
type RemoteHostView struct {
	RemoteHostRecord
	Status    HostContactStatus `json:"status"`
	LatencyMs int64             `json:"latency_ms,omitempty"`
	LastError string            `json:"last_error,omitempty"`
	HasToken  bool              `json:"has_token"`
}

// CreateRemoteHostInput pairs a new remote Owl machine via pairing URI or manual fields.
type CreateRemoteHostInput struct {
	PairingURI string `json:"pairing_uri,omitempty"`
	Name       string `json:"name,omitempty"`
	BaseURL    string `json:"base_url,omitempty"`
	Token      string `json:"token,omitempty"`
	SkipProbe  bool   `json:"skip_probe,omitempty"`
}

// UpdateRemoteHostInput modifies an existing paired remote host.
type UpdateRemoteHostInput struct {
	Name    *string `json:"name,omitempty"`
	BaseURL *string `json:"base_url,omitempty"`
	Token   *string `json:"token,omitempty"`
	Enabled *bool   `json:"enabled,omitempty"`
}

// RemoteEventRelay wraps a real-time SSE event relayed from a remote Owl host.
type RemoteEventRelay struct {
	HostID    string          `json:"host_id"`
	EventType string          `json:"event_type"`
	SessionID string          `json:"session_id,omitempty"`
	Data      json.RawMessage `json:"data"`
}

// DirBrowseEntry represents a single child directory returned by BrowseDirectories.
type DirBrowseEntry struct {
	Name     string `json:"name"`
	Path     string `json:"path"`
	IsHidden bool   `json:"is_hidden,omitempty"`
}

// DirBrowseResult describes a browsable directory listing on the target host OS.
type DirBrowseResult struct {
	CurrentPath string           `json:"current_path"`
	ParentPath  string           `json:"parent_path,omitempty"`
	HomePath    string           `json:"home_path,omitempty"`
	Platform    string           `json:"platform"`
	Roots       []string         `json:"roots,omitempty"`
	Entries     []DirBrowseEntry `json:"entries"`
}
