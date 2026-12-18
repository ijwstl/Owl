package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ConflictSkip      = "skip"
	ConflictOverwrite = "overwrite"
)

// ImportInput carries a raw standard MCP JSON payload to parse and persist into Global or Project scope.
type ImportInput struct {
	RawJSON          string `json:"raw_json"`
	Scope            string `json:"scope"`                   // "global" | "workspace"
	WorkspaceID      string `json:"workspace_id,omitempty"`
	ConflictStrategy string `json:"conflict_strategy"`       // "skip" | "overwrite"
	AutoConnect      *bool  `json:"auto_connect,omitempty"`  // default true
}

// ImportResult summarizes the outcome of a batch MCP JSON import.
type ImportResult struct {
	Created []ServerView `json:"created"`
	Updated []ServerView `json:"updated"`
	Skipped []string     `json:"skipped"`
	Total   int          `json:"total"`
}

type rawImportServerEntry struct {
	Name          string            `json:"name,omitempty"`
	Description   string            `json:"description,omitempty"`
	Transport     string            `json:"transport,omitempty"`
	Type          string            `json:"type,omitempty"`
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	URL           string            `json:"url,omitempty"`
	ServerURL     string            `json:"serverUrl,omitempty"`
	BaseURL       string            `json:"baseUrl,omitempty"`
	Endpoint      string            `json:"endpoint,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RiskLevel     string            `json:"risk_level,omitempty"`
	RiskLevelAlt  string            `json:"riskLevel,omitempty"`
	AllowedInChat *bool             `json:"allowed_in_chat,omitempty"`
	AllowedAlt    *bool             `json:"allowedInChat,omitempty"`
	Enabled       *bool             `json:"enabled,omitempty"`
	Disabled      *bool             `json:"disabled,omitempty"`
}

// ParseStandardMCPJSON parses standard MCP configuration JSON into validated ServerConfig entries.
// Supported shapes:
//  1. { "mcpServers": { "<name>": { ... } } }  (Claude Desktop / Cursor / Owl standard)
//  2. { "servers": { "<name>": { ... } } }     (VS Code .vscode/mcp.json standard)
//  3. { "<name>": { "command": ... }, ... }    (Direct server map)
//  4. { "name": "...", "command": ... }        (Single server object)
//  5. [ { "name": "...", ... }, ... ]          (Array of server objects)
func ParseStandardMCPJSON(raw []byte, scope, workspaceID string) ([]ServerConfig, error) {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return nil, errors.New("mcp: import json is empty")
	}

	normScope := strings.ToLower(strings.TrimSpace(scope))
	if normScope == "" {
		normScope = ScopeGlobal
	}
	if normScope != ScopeGlobal && normScope != ScopeWorkspace {
		return nil, fmt.Errorf("mcp: invalid scope %q (must be global or workspace)", scope)
	}
	wsID := strings.TrimSpace(workspaceID)
	if normScope == ScopeWorkspace && wsID == "" {
		return nil, errors.New("mcp: workspace_id is required when importing into project scope")
	}

	var entries []rawImportServerEntry

	switch trimmed[0] {
	case '[':
		if err := json.Unmarshal(trimmed, &entries); err != nil {
			return nil, fmt.Errorf("mcp: invalid json array: %w", err)
		}
	case '{':
		var top map[string]json.RawMessage
		if err := json.Unmarshal(trimmed, &top); err != nil {
			return nil, fmt.Errorf("mcp: invalid json object: %w", err)
		}
		if len(top) == 0 {
			return nil, errors.New("mcp: json object contains no servers")
		}

		// Case 1 & 2: standard wrapper keys ("mcpServers" or "servers").
		var mapBlock json.RawMessage
		if rawServers, ok := top["mcpServers"]; ok {
			mapBlock = rawServers
		} else if rawServers, ok := top["servers"]; ok {
			mapBlock = rawServers
		}

		if len(mapBlock) > 0 {
			parsedMap, err := decodeServerMap(mapBlock)
			if err != nil {
				return nil, err
			}
			entries = parsedMap
		} else if looksLikeSingleServer(top) {
			// Case 4: single server object.
			var single rawImportServerEntry
			if err := json.Unmarshal(trimmed, &single); err != nil {
				return nil, fmt.Errorf("mcp: invalid server object: %w", err)
			}
			entries = []rawImportServerEntry{single}
		} else {
			// Case 3: direct map of name -> server config.
			parsedMap, err := decodeServerMap(trimmed)
			if err != nil {
				return nil, err
			}
			entries = parsedMap
		}
	default:
		return nil, errors.New("mcp: json must be an object or array")
	}

	if len(entries) == 0 {
		return nil, errors.New("mcp: no mcp servers found in json")
	}

	out := make([]ServerConfig, 0, len(entries))
	seenNames := make(map[string]struct{}, len(entries))
	for i, entry := range entries {
		cfg, err := convertImportEntry(entry, normScope, wsID)
		if err != nil {
			label := strings.TrimSpace(entry.Name)
			if label == "" {
				label = fmt.Sprintf("#%d", i+1)
			}
			return nil, fmt.Errorf("mcp: server %q: %w", label, err)
		}
		lowerName := strings.ToLower(cfg.Name)
		if _, dup := seenNames[lowerName]; dup {
			return nil, fmt.Errorf("mcp: duplicate server name %q in json", cfg.Name)
		}
		seenNames[lowerName] = struct{}{}
		out = append(out, cfg)
	}
	return out, nil
}

func looksLikeSingleServer(top map[string]json.RawMessage) bool {
	for _, key := range []string{"command", "url", "serverUrl", "baseUrl", "endpoint"} {
		raw, ok := top[key]
		if !ok {
			continue
		}
		var s string
		if json.Unmarshal(raw, &s) == nil && strings.TrimSpace(s) != "" {
			return true
		}
	}
	return false
}

func decodeServerMap(raw json.RawMessage) ([]rawImportServerEntry, error) {
	var byName map[string]rawImportServerEntry
	if err := json.Unmarshal(raw, &byName); err != nil {
		return nil, fmt.Errorf("mcp: invalid mcpServers map: %w", err)
	}
	names := make([]string, 0, len(byName))
	for k := range byName {
		names = append(names, k)
	}
	sort.Strings(names)

	out := make([]rawImportServerEntry, 0, len(names))
	for _, name := range names {
		entry := byName[name]
		if strings.TrimSpace(entry.Name) == "" {
			entry.Name = name
		}
		out = append(out, entry)
	}
	return out, nil
}

func convertImportEntry(entry rawImportServerEntry, scope, workspaceID string) (ServerConfig, error) {
	name := strings.TrimSpace(entry.Name)
	if name == "" {
		return ServerConfig{}, errors.New("server name is required")
	}

	rawURL := firstNonEmptyStr(entry.URL, entry.ServerURL, entry.BaseURL, entry.Endpoint)
	command := strings.TrimSpace(entry.Command)

	transport := normalizeImportTransport(firstNonEmptyStr(entry.Transport, entry.Type), command, rawURL)
	if transport == "" {
		return ServerConfig{}, errors.New("could not determine transport (provide command for stdio or url for http/sse)")
	}

	enabled := true
	if entry.Disabled != nil {
		enabled = !*entry.Disabled
	}
	if entry.Enabled != nil {
		enabled = *entry.Enabled
	}

	allowedInChat := false
	if scope == ScopeGlobal {
		if entry.AllowedInChat != nil {
			allowedInChat = *entry.AllowedInChat
		} else if entry.AllowedAlt != nil {
			allowedInChat = *entry.AllowedAlt
		}
	}

	riskStr := firstNonEmptyStr(entry.RiskLevel, entry.RiskLevelAlt)
	risk := normalizeRiskLevel(sdk.RiskLevel(riskStr))

	cfg := ServerConfig{
		Scope:         scope,
		WorkspaceID:   workspaceID,
		Name:          name,
		Description:   strings.TrimSpace(entry.Description),
		Transport:     transport,
		Command:       command,
		Args:          cloneStringSlice(entry.Args),
		Env:           cloneStringMap(entry.Env),
		URL:           rawURL,
		Headers:       cloneStringMap(entry.Headers),
		RiskLevel:     risk,
		AllowedInChat: allowedInChat,
		Enabled:       enabled,
	}

	return normalizeAndValidateConfig(cfg)
}

func normalizeImportTransport(rawType, command, rawURL string) string {
	switch strings.ToLower(strings.TrimSpace(rawType)) {
	case "stdio":
		return TransportStdio
	case "http", "streamable-http", "streamablehttp", "streamable_http":
		return TransportHTTP
	case "sse":
		return TransportSSE
	case "":
		if rawURL != "" {
			if strings.HasSuffix(strings.ToLower(rawURL), "/sse") {
				return TransportSSE
			}
			return TransportHTTP
		}
		if command != "" {
			return TransportStdio
		}
		return ""
	default:
		return strings.ToLower(strings.TrimSpace(rawType))
	}
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if t := strings.TrimSpace(v); t != "" {
			return t
		}
	}
	return ""
}

// ImportServers parses a standard MCP JSON payload and creates or updates servers in the requested scope.
func (m *Manager) ImportServers(ctx context.Context, in ImportInput) (*ImportResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil {
		return nil, errors.New("mcp: database is not initialized")
	}

	configs, err := ParseStandardMCPJSON([]byte(in.RawJSON), in.Scope, in.WorkspaceID)
	if err != nil {
		return nil, err
	}

	strategy := strings.ToLower(strings.TrimSpace(in.ConflictStrategy))
	if strategy == "" {
		strategy = ConflictSkip
	}
	if strategy != ConflictSkip && strategy != ConflictOverwrite {
		return nil, fmt.Errorf("mcp: invalid conflict_strategy %q (must be skip or overwrite)", in.ConflictStrategy)
	}

	autoConnect := true
	if in.AutoConnect != nil {
		autoConnect = *in.AutoConnect
	}

	normScope := configs[0].Scope
	wsID := configs[0].WorkspaceID

	existing, err := m.queryDBServers(ctx, normScope, wsID)
	if err != nil {
		return nil, err
	}
	existingByName := make(map[string]ServerConfig, len(existing))
	for _, ex := range existing {
		existingByName[strings.ToLower(strings.TrimSpace(ex.Name))] = ex
	}

	res := &ImportResult{
		Created: make([]ServerView, 0),
		Updated: make([]ServerView, 0),
		Skipped: make([]string, 0),
		Total:   len(configs),
	}

	connectIDs := make([]string, 0, len(configs))

	for _, cfg := range configs {
		key := strings.ToLower(strings.TrimSpace(cfg.Name))
		if ex, exists := existingByName[key]; exists {
			if strategy == ConflictSkip {
				res.Skipped = append(res.Skipped, cfg.Name)
				continue
			}
			cfg.ID = ex.ID
			view, uerr := m.UpdateServer(ctx, cfg)
			if uerr != nil {
				return nil, fmt.Errorf("mcp: update imported server %q: %w", cfg.Name, uerr)
			}
			res.Updated = append(res.Updated, *view)
			if autoConnect && view.Enabled && view.Status != StatusConnected {
				connectIDs = append(connectIDs, view.ID)
			}
			continue
		}

		view, cerr := m.CreateServer(ctx, cfg)
		if cerr != nil {
			return nil, fmt.Errorf("mcp: create imported server %q: %w", cfg.Name, cerr)
		}
		res.Created = append(res.Created, *view)
		existingByName[key] = view.ServerConfig
		if autoConnect && view.Enabled {
			connectIDs = append(connectIDs, view.ID)
		}
	}

	// Trigger non-blocking background connections for imported servers so slow npx/uvx pulls
	// never stall the HTTP import response.
	if autoConnect && len(connectIDs) > 0 {
		for _, id := range connectIDs {
			serverID := id
			m.mu.Lock()
			if m.closed {
				m.mu.Unlock()
				break
			}
			m.wg.Add(1)
			m.mu.Unlock()

			go func() {
				defer m.wg.Done()
				connCtx, cancel := context.WithTimeout(m.baseCtx, defaultConnectTimeout)
				defer cancel()
				_, _ = m.ConnectServer(connCtx, serverID)
			}()
		}
	}

	return res, nil
}
