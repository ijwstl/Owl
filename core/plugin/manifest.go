package plugin

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	RuntimeBuiltin    = "builtin"
	RuntimeFrontend   = "frontend"
	RuntimeSubprocess = "subprocess"

	StatusStopped  = "stopped"
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusError    = "error"

	// Standardized least-privilege plugin permissions.
	PermStorageKV     = "storage:kv"
	PermUIToast       = "ui:toast"
	PermUIModal       = "ui:modal"
	PermUISlots       = "ui:slots"
	PermSessionRead   = "session:read"
	PermSessionSend   = "session:send"
	PermToolsRegister    = "tools:register"
	PermHooksRegister    = "hooks:register"
	PermThemeRegister       = "ui:themes"
	PermFileEditorsRegister = "ui:file_editors"
	PermWorkspaceFileRead   = "workspace:file_read"
	PermWorkspaceFileWrite  = "workspace:file_write"
	PermMarketProvide       = "market:provide"
	PermChannelsRegister    = "channels:register"
)

var validPermissions = map[string]bool{
	PermStorageKV:           true,
	PermUIToast:             true,
	PermUIModal:             true,
	PermUISlots:             true,
	PermSessionRead:         true,
	PermSessionSend:         true,
	PermToolsRegister:       true,
	PermHooksRegister:       true,
	PermThemeRegister:       true,
	PermFileEditorsRegister: true,
	PermWorkspaceFileRead:   true,
	PermWorkspaceFileWrite:  true,
	PermMarketProvide:       true,
	PermChannelsRegister:    true,
}

var validSlotIDs = map[string]bool{
	"sidebar.apps":                true,
	"conversation.header.actions": true,
	"conversation.input.dock":     true,
	"chat.messageCard":            true,
	"details.tabs":                true,
	"statusbar.items":             true,
	"settings.pages":              true,
	"modal.view":                  true,
}

// EntrySpec describes how to launch an external subprocess plugin over stdio JSON-RPC 2.0.
type EntrySpec struct {
	Command string            `json:"command"`
	Args    []string          `json:"args,omitempty"`
	Env     map[string]string `json:"env,omitempty"`
}

// ToolDecl declares a callable Agent tool exported by a subprocess plugin.
type ToolDecl struct {
	Name          string          `json:"name"`
	Description   string          `json:"description"`
	Parameters    json.RawMessage `json:"parameters,omitempty"`
	AllowedInChat bool            `json:"allowed_in_chat,omitempty"`
	RiskLevel     sdk.RiskLevel   `json:"risk_level,omitempty"`
}

// HookDecl declares a lifecycle hook exported by a subprocess plugin.
type HookDecl struct {
	Name     string   `json:"name"`
	Priority int      `json:"priority,omitempty"`
	Events   []string `json:"events"` // "before_llm_call" | "after_llm_call" | "before_tool_call" | "after_tool_call"
}

// DeclarativeSlotSpec describes an L2 host-rendered declarative control or card.
type DeclarativeSlotSpec struct {
	Kind        string            `json:"kind"` // "button" | "badge" | "card" | "status"
	Label       string            `json:"label"`
	Description string            `json:"description,omitempty"`
	Icon        string            `json:"icon,omitempty"`
	Tone        string            `json:"tone,omitempty"` // "neutral" | "accent" | "success" | "warn" | "danger"
	Command     string            `json:"command,omitempty"`
	Meta        map[string]string `json:"meta,omitempty"`
}

// IframeSlotSpec describes an L3 sandboxed iframe micro-app view served under /plugins/{id}/{entry}.
type IframeSlotSpec struct {
	Title     string `json:"title"`
	Icon      string `json:"icon,omitempty"`
	Entry     string `json:"entry,omitempty"` // relative path inside plugin dir, e.g. "index.html"
	URL       string `json:"url,omitempty"`   // resolved "/plugins/{id}/{entry}"
	KeepAlive bool   `json:"keep_alive,omitempty"`
	Height    int    `json:"height,omitempty"`
}

// SlotDecl declares a UI slot contribution in plugin.json or via dynamic host.ui.registerSlot RPC.
type SlotDecl struct {
	ID          string               `json:"id"`
	Slot        string               `json:"slot"`
	Tier        string               `json:"tier"` // "declarative" | "iframe"
	Key         string               `json:"key,omitempty"`
	Order       int                  `json:"order,omitempty"`
	Title       string               `json:"title,omitempty"`
	Declarative *DeclarativeSlotSpec `json:"declarative,omitempty"`
	Iframe      *IframeSlotSpec      `json:"iframe,omitempty"`
}

// UIDecl bundles UI slot declarations for a plugin.
type UIDecl struct {
	Slots []SlotDecl `json:"slots,omitempty"`
}

// ThemeDecl declares a VS Code-style color/CSS theme contributed by a plugin.
type ThemeDecl struct {
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Base        string            `json:"base"` // "dark" | "light"
	Description string            `json:"description,omitempty"`
	Preview     []string          `json:"preview,omitempty"`
	Tokens      map[string]string `json:"tokens,omitempty"`
	CSSEntry    string            `json:"css_entry,omitempty"`
}

// ActiveTheme is a resolved theme contributed by an enabled plugin, ready for frontend injection.
type ActiveTheme struct {
	FullID      string            `json:"full_id"`
	PluginID    string            `json:"plugin_id"`
	PluginName  string            `json:"plugin_name"`
	ID          string            `json:"id"`
	Name        string            `json:"name"`
	Base        string            `json:"base"`
	Description string            `json:"description,omitempty"`
	Preview     []string          `json:"preview,omitempty"`
	Tokens      map[string]string `json:"tokens,omitempty"`
	CSS         string            `json:"css,omitempty"`
}

// MarketDecl declares a pluggable Skill/MCP marketplace provider exposed by a subprocess plugin
// over JSON-RPC 2.0 (`market.search` and `market.get_item`).
type MarketDecl struct {
	ID          string   `json:"id,omitempty"`
	Name        string   `json:"name,omitempty"`
	Description string   `json:"description,omitempty"`
	Kinds       []string `json:"kinds,omitempty"` // optional subset of ["skill", "mcp"]
}

// ChannelDecl declares a messaging channel adapter exposed by a subprocess plugin
// over JSON-RPC 2.0 (`channel.start`, `channel.stop`, `channel.send`, `channel.send_approval`,
// `channel.resolve_approval`, `channel.stream`, `channel.typing`, `channel.verify_operator`,
// `channel.test` + host callbacks `host.channel.emit` and `host.channel.state`).
type ChannelDecl struct {
	ChannelKey     string         `json:"channel_key"`
	Name           string         `json:"name,omitempty"`
	Description    string         `json:"description,omitempty"`
	Capabilities   []string       `json:"capabilities,omitempty"`    // e.g. ["streaming", "approval_card", "media", "typing"]
	SecretFields   []string       `json:"secret_fields,omitempty"`   // keys persisted in host SecretStore
	DefaultOptions map[string]any `json:"default_options,omitempty"` // default non-secret channel options
	ConfigSchema   map[string]any `json:"config_schema,omitempty"`   // optional JSON Schema for dynamic UI rendering
}

// FileEditorDecl declares a custom file viewer/editor contributed by a plugin for specific file extensions
// (including compound extensions such as ".excalidraw.json", ".excalidraw.svg", and ".excalidraw.png").
type FileEditorDecl struct {
	ID         string   `json:"id"`
	Title      string   `json:"title"`
	Extensions []string `json:"extensions"`
	Entry      string   `json:"entry,omitempty"`      // relative html entry for sandboxed iframe plugins
	URL        string   `json:"url,omitempty"`        // resolved "/plugins/{id}/{entry}"
	NativeKey  string   `json:"native_key,omitempty"` // built-in native renderer key (RuntimeBuiltin only)
	CanEdit    bool     `json:"can_edit,omitempty"`
	Priority   int      `json:"priority,omitempty"`
	Icon       string   `json:"icon,omitempty"`
}

// ActiveFileEditor is a resolved file editor registration exposed to the frontend FilePreviewModal.
type ActiveFileEditor struct {
	ID         string   `json:"id"`
	PluginID   string   `json:"plugin_id"`
	PluginName string   `json:"plugin_name"`
	Title      string   `json:"title"`
	Extensions []string `json:"extensions"`
	URL        string   `json:"url,omitempty"`
	NativeKey  string   `json:"native_key,omitempty"`
	CanEdit    bool     `json:"can_edit"`
	Priority   int      `json:"priority,omitempty"`
	Icon       string   `json:"icon,omitempty"`
}

// Manifest is the canonical plugin.json schema.
type Manifest struct {
	ID           string           `json:"id"`
	Name         string           `json:"name"`
	Version      string           `json:"version"`
	Description  string           `json:"description,omitempty"`
	Author       string           `json:"author,omitempty"`
	Homepage     string           `json:"homepage,omitempty"`
	Runtime      string           `json:"runtime"` // "frontend" | "subprocess" | "builtin"
	Entry        *EntrySpec       `json:"entry,omitempty"`
	Permissions  []string         `json:"permissions,omitempty"`
	Tools        []ToolDecl       `json:"tools,omitempty"`
	Hooks        []HookDecl       `json:"hooks,omitempty"`
	UI           *UIDecl          `json:"ui,omitempty"`
	Themes       []ThemeDecl      `json:"themes,omitempty"`
	FileEditors  []FileEditorDecl `json:"file_editors,omitempty"`
	Market       *MarketDecl      `json:"market,omitempty"`
	Channel      *ChannelDecl     `json:"channel,omitempty"`
	ConfigSchema map[string]any   `json:"config_schema,omitempty"`
}

// ActiveSlot is a normalized UI slot registration pushed to the React frontend SlotRegistry.
type ActiveSlot struct {
	ID          string               `json:"id"`
	PluginID    string               `json:"plugin_id"`
	Slot        string               `json:"slot"`
	Tier        string               `json:"tier"`
	Key         string               `json:"key,omitempty"`
	Order       int                  `json:"order,omitempty"`
	Title       string               `json:"title,omitempty"`
	Declarative *DeclarativeSlotSpec `json:"declarative,omitempty"`
	Iframe      *IframeSlotSpec      `json:"iframe,omitempty"`
}

// PluginRecord represents the full inspectable state of a plugin returned by REST APIs.
type PluginRecord struct {
	ID              string         `json:"id"`
	Name            string         `json:"name"`
	Version         string         `json:"version"`
	Description     string         `json:"description,omitempty"`
	Author          string         `json:"author,omitempty"`
	RuntimeKind     string         `json:"runtime_kind"`
	InstallPath     string         `json:"install_path,omitempty"`
	Permissions     []string       `json:"permissions"`
	Config          map[string]any `json:"config,omitempty"`
	Enabled         bool           `json:"enabled"`
	Builtin         bool           `json:"builtin,omitempty"`
	Status          string         `json:"status"`
	LastError       string         `json:"last_error,omitempty"`
	PID             int            `json:"pid,omitempty"`
	RestartCount    int            `json:"restart_count,omitempty"`
	RegisteredTools       []string     `json:"registered_tools"`
	RegisteredHooks       []string     `json:"registered_hooks"`
	RegisteredThemes      []string     `json:"registered_themes"`
	RegisteredFileEditors []string     `json:"registered_file_editors"`
	RegisteredMarket      string       `json:"registered_market,omitempty"`
	RegisteredChannel string       `json:"registered_channel,omitempty"`
	ActiveSlots       []ActiveSlot `json:"active_slots"`
	InstalledAt     int64          `json:"installed_at"`
	UpdatedAt       int64          `json:"updated_at"`
}

// IsValidPluginID enforces safe filesystem/URL slugs for plugin IDs.
func IsValidPluginID(id string) bool {
	if len(id) < 2 || len(id) > 80 {
		return false
	}
	if id == "." || id == ".." || strings.Contains(id, "..") {
		return false
	}
	for i, r := range id {
		isAlphaNum := (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9')
		isAllowed := isAlphaNum || r == '-' || r == '_' || r == '.'
		if !isAllowed {
			return false
		}
		if i == 0 && !isAlphaNum {
			return false
		}
	}
	return true
}

// NormalizeFileExtension validates and normalizes a file extension (supporting compound suffixes
// like ".excalidraw.json") to lowercase with a single leading dot.
func NormalizeFileExtension(raw string) (string, bool) {
	ext := strings.ToLower(strings.TrimSpace(raw))
	if ext == "" {
		return "", false
	}
	if !strings.HasPrefix(ext, ".") {
		ext = "." + ext
	}
	if len(ext) < 2 || len(ext) > 48 || strings.Contains(ext, "..") || strings.ContainsAny(ext, "/\\ \t\r\n\x00") {
		return "", false
	}
	for _, r := range ext[1:] {
		if !((r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '.' || r == '-' || r == '_') {
			return "", false
		}
	}
	return ext, true
}

// MatchesFileExtensions reports whether filePath's basename ends with any normalized extension.
func MatchesFileExtensions(filePath string, extensions []string) bool {
	base := strings.ToLower(strings.TrimSpace(filepath.Base(strings.ReplaceAll(filePath, "\\", "/"))))
	if base == "" || base == "." || base == "/" {
		return false
	}
	for _, raw := range extensions {
		ext, ok := NormalizeFileExtension(raw)
		if !ok {
			continue
		}
		if strings.HasSuffix(base, ext) && len(base) > len(ext) {
			return true
		}
	}
	return false
}

// HasPermission returns true when perm is explicitly declared in the plugin manifest.
func (m *Manifest) HasPermission(perm string) bool {
	if m == nil {
		return false
	}
	for _, p := range m.Permissions {
		if strings.TrimSpace(p) == perm {
			return true
		}
	}
	return false
}

// Validate checks manifest structure, safe IDs, runtime fields, permissions, and UI slot bounds.
func (m *Manifest) Validate() error {
	if m == nil {
		return errors.New("plugin: manifest must not be nil")
	}
	m.ID = strings.TrimSpace(m.ID)
	if !IsValidPluginID(m.ID) {
		return fmt.Errorf("plugin: invalid plugin id %q (must start with a-z0-9 and contain only a-z0-9._-)", m.ID)
	}
	m.Name = strings.TrimSpace(m.Name)
	if m.Name == "" {
		m.Name = m.ID
	}
	m.Version = strings.TrimSpace(m.Version)
	if m.Version == "" {
		m.Version = "0.1.0"
	}
	m.Runtime = strings.TrimSpace(m.Runtime)
	if m.Runtime == "" {
		if m.Entry != nil && strings.TrimSpace(m.Entry.Command) != "" {
			m.Runtime = RuntimeSubprocess
		} else {
			m.Runtime = RuntimeFrontend
		}
	}
	switch m.Runtime {
	case RuntimeBuiltin, RuntimeFrontend, RuntimeSubprocess:
	default:
		return fmt.Errorf("plugin %q: unsupported runtime %q", m.ID, m.Runtime)
	}
	if m.Runtime == RuntimeSubprocess {
		if m.Entry == nil || strings.TrimSpace(m.Entry.Command) == "" {
			return fmt.Errorf("plugin %q: subprocess runtime requires entry.command", m.ID)
		}
	}

	seenPerm := make(map[string]struct{}, len(m.Permissions))
	cleanPerms := make([]string, 0, len(m.Permissions))
	for _, p := range m.Permissions {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		if !validPermissions[p] {
			return fmt.Errorf("plugin %q: unknown permission %q", m.ID, p)
		}
		if _, dup := seenPerm[p]; !dup {
			seenPerm[p] = struct{}{}
			cleanPerms = append(cleanPerms, p)
		}
	}
	m.Permissions = cleanPerms

	if len(m.Tools) > 0 && !m.HasPermission(PermToolsRegister) {
		return fmt.Errorf("plugin %q: declares tools without %q permission", m.ID, PermToolsRegister)
	}
	for i := range m.Tools {
		m.Tools[i].Name = strings.TrimSpace(m.Tools[i].Name)
		if m.Tools[i].Name == "" {
			return fmt.Errorf("plugin %q: tool[%d] must have a non-empty name", m.ID, i)
		}
		switch m.Tools[i].RiskLevel {
		case "", sdk.RiskL1Auto, sdk.RiskL2Session, sdk.RiskL3Always:
		default:
			return fmt.Errorf("plugin %q: tool %q has invalid risk_level %q", m.ID, m.Tools[i].Name, m.Tools[i].RiskLevel)
		}
		if m.Tools[i].RiskLevel == "" {
			// Safe default: third-party plugin tools default to L2 approval unless explicitly declared L1.
			m.Tools[i].RiskLevel = sdk.RiskL2Session
		}
	}

	if len(m.Hooks) > 0 && !m.HasPermission(PermHooksRegister) {
		return fmt.Errorf("plugin %q: declares hooks without %q permission", m.ID, PermHooksRegister)
	}

	if m.UI != nil {
		for i := range m.UI.Slots {
			sl := &m.UI.Slots[i]
			sl.Slot = strings.TrimSpace(sl.Slot)
			if !validSlotIDs[sl.Slot] {
				return fmt.Errorf("plugin %q: unknown UI slot %q", m.ID, sl.Slot)
			}
			sl.Tier = strings.TrimSpace(sl.Tier)
			if sl.Tier != "declarative" && sl.Tier != "iframe" {
				return fmt.Errorf("plugin %q: UI slot %q must have tier 'declarative' or 'iframe'", m.ID, sl.Slot)
			}
			if sl.ID == "" {
				sl.ID = fmt.Sprintf("%s.%s.%d", m.ID, sl.Slot, i)
			}
			if sl.Tier == "iframe" {
				if sl.Iframe == nil {
					return fmt.Errorf("plugin %q: iframe slot %q missing iframe spec", m.ID, sl.ID)
				}
				entry := strings.TrimSpace(sl.Iframe.Entry)
				if entry == "" {
					entry = "index.html"
				}
				if strings.HasPrefix(entry, "/") || strings.Contains(entry, "..") || strings.Contains(entry, "\\") {
					return fmt.Errorf("plugin %q: unsafe iframe entry path %q", m.ID, entry)
				}
				sl.Iframe.Entry = entry
				sl.Iframe.URL = fmt.Sprintf("/plugins/%s/%s", m.ID, strings.TrimPrefix(entry, "./"))
			} else if sl.Tier == "declarative" && sl.Declarative == nil {
				return fmt.Errorf("plugin %q: declarative slot %q missing declarative spec", m.ID, sl.ID)
			}
		}
	}

	if len(m.Themes) > 0 && !m.HasPermission(PermThemeRegister) {
		return fmt.Errorf("plugin %q: declares themes without %q permission", m.ID, PermThemeRegister)
	}
	for i := range m.Themes {
		th := &m.Themes[i]
		th.ID = strings.TrimSpace(th.ID)
		if !IsValidPluginID(th.ID) {
			return fmt.Errorf("plugin %q: invalid theme id %q", m.ID, th.ID)
		}
		th.Name = strings.TrimSpace(th.Name)
		if th.Name == "" {
			th.Name = th.ID
		}
		th.Base = strings.ToLower(strings.TrimSpace(th.Base))
		if th.Base == "" {
			th.Base = "dark"
		}
		if th.Base != "dark" && th.Base != "light" {
			return fmt.Errorf("plugin %q: theme %q base must be 'dark' or 'light'", m.ID, th.ID)
		}
		if cssEntry := strings.TrimSpace(th.CSSEntry); cssEntry != "" {
			if strings.HasPrefix(cssEntry, "/") || strings.Contains(cssEntry, "..") || strings.Contains(cssEntry, "\\") {
				return fmt.Errorf("plugin %q: unsafe theme css_entry %q", m.ID, cssEntry)
			}
			th.CSSEntry = cssEntry
		}
	}

	if len(m.FileEditors) > 0 && !m.HasPermission(PermFileEditorsRegister) {
		return fmt.Errorf("plugin %q: declares file_editors without %q permission", m.ID, PermFileEditorsRegister)
	}
	for i := range m.FileEditors {
		fe := &m.FileEditors[i]
		fe.ID = strings.TrimSpace(fe.ID)
		if fe.ID == "" {
			fe.ID = fmt.Sprintf("%s.editor.%d", m.ID, i)
		}
		if !IsValidPluginID(fe.ID) {
			return fmt.Errorf("plugin %q: invalid file_editor id %q", m.ID, fe.ID)
		}
		fe.Title = strings.TrimSpace(fe.Title)
		if fe.Title == "" {
			fe.Title = m.Name
		}
		seenExt := make(map[string]struct{}, len(fe.Extensions))
		cleanExts := make([]string, 0, len(fe.Extensions))
		for _, rawExt := range fe.Extensions {
			ext, ok := NormalizeFileExtension(rawExt)
			if !ok {
				return fmt.Errorf("plugin %q: file_editor %q has invalid extension %q", m.ID, fe.ID, rawExt)
			}
			if _, dup := seenExt[ext]; !dup {
				seenExt[ext] = struct{}{}
				cleanExts = append(cleanExts, ext)
			}
		}
		if len(cleanExts) == 0 {
			return fmt.Errorf("plugin %q: file_editor %q must declare at least one file extension", m.ID, fe.ID)
		}
		fe.Extensions = cleanExts

		fe.NativeKey = strings.TrimSpace(fe.NativeKey)
		if fe.NativeKey != "" {
			if m.Runtime != RuntimeBuiltin {
				return fmt.Errorf("plugin %q: file_editor %q native_key is restricted to builtin plugins", m.ID, fe.ID)
			}
			fe.Entry = ""
			fe.URL = ""
		} else {
			entry := strings.TrimSpace(fe.Entry)
			if entry == "" {
				entry = "index.html"
			}
			if strings.HasPrefix(entry, "/") || strings.Contains(entry, "..") || strings.Contains(entry, "\\") {
				return fmt.Errorf("plugin %q: unsafe file_editor entry path %q", m.ID, entry)
			}
			fe.Entry = entry
			fe.URL = fmt.Sprintf("/plugins/%s/%s", m.ID, strings.TrimPrefix(entry, "./"))
		}
	}

	if m.Market != nil {
		if !m.HasPermission(PermMarketProvide) {
			return fmt.Errorf("plugin %q: declares market without %q permission", m.ID, PermMarketProvide)
		}
		if m.Runtime != RuntimeSubprocess && m.Runtime != RuntimeBuiltin {
			return fmt.Errorf("plugin %q: market provider requires subprocess or builtin runtime", m.ID)
		}
		m.Market.ID = strings.TrimSpace(m.Market.ID)
		if m.Market.ID == "" {
			m.Market.ID = m.ID
		}
		if !IsValidPluginID(m.Market.ID) {
			return fmt.Errorf("plugin %q: invalid market id %q", m.ID, m.Market.ID)
		}
		m.Market.Name = strings.TrimSpace(m.Market.Name)
		if m.Market.Name == "" {
			m.Market.Name = m.Name
		}
		cleanKinds := make([]string, 0, len(m.Market.Kinds))
		for _, k := range m.Market.Kinds {
			k = strings.ToLower(strings.TrimSpace(k))
			if k == "skill" || k == "mcp" {
				cleanKinds = append(cleanKinds, k)
			}
		}
		m.Market.Kinds = cleanKinds
	}

	if m.Channel != nil {
		if !m.HasPermission(PermChannelsRegister) {
			return fmt.Errorf("plugin %q: declares channel without %q permission", m.ID, PermChannelsRegister)
		}
		if m.Runtime != RuntimeSubprocess && m.Runtime != RuntimeBuiltin {
			return fmt.Errorf("plugin %q: channel provider requires subprocess or builtin runtime", m.ID)
		}
		m.Channel.ChannelKey = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(m.Channel.ChannelKey, "channel:")))
		if m.Channel.ChannelKey == "" {
			m.Channel.ChannelKey = m.ID
		}
		if m.Channel.ChannelKey == "desktop" || !IsValidPluginID(m.Channel.ChannelKey) {
			return fmt.Errorf("plugin %q: invalid channel_key %q", m.ID, m.Channel.ChannelKey)
		}
		m.Channel.Name = strings.TrimSpace(m.Channel.Name)
		if m.Channel.Name == "" {
			m.Channel.Name = m.Name
		}
	}

	return nil
}

// LoadManifestFile parses and validates plugin.json from a directory or explicit file path.
func LoadManifestFile(dirOrFile string) (*Manifest, error) {
	p := dirOrFile
	if info, err := os.Stat(p); err == nil && info.IsDir() {
		p = filepath.Join(p, "plugin.json")
	}
	raw, err := os.ReadFile(p)
	if err != nil {
		return nil, fmt.Errorf("plugin: read manifest %s: %w", p, err)
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return nil, fmt.Errorf("plugin: parse manifest %s: %w", p, err)
	}
	if err := m.Validate(); err != nil {
		return nil, err
	}
	return &m, nil
}
