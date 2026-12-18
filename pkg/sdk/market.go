package sdk

import "context"

// ToolMetadata describes provenance, scope, and risk hints for a registered sdk.Tool.
type ToolMetadata struct {
	Name          string    `json:"name"`
	Description   string    `json:"description"`
	Category      string    `json:"category"` // "builtin" | "mcp" | "skill" | "subagent" | "plugin"
	SourceID      string    `json:"source_id"`
	SourceName    string    `json:"source_name"`
	Scope         string    `json:"scope"` // "global" | "workspace"
	WorkspaceID   string    `json:"workspace_id,omitempty"`
	AllowedInChat bool      `json:"allowed_in_chat"`
	DefaultRisk   RiskLevel `json:"default_risk"`
	Enabled       bool      `json:"enabled"`
}

// MarketSource describes a configured catalog feed or plugin provider
// (built-in open-source catalog, market plugin, Git raw URL, or HTTP JSON).
type MarketSource struct {
	ID        string `json:"id"`
	Name      string `json:"name"`
	Kind      string `json:"kind"` // "builtin" | "plugin" | "http_json" | "git_raw"
	URL       string `json:"url"`
	PluginID  string `json:"plugin_id,omitempty"`
	Enabled   bool   `json:"enabled"`
	Builtin   bool   `json:"builtin,omitempty"`
	CreatedAt int64  `json:"created_at,omitempty"`
	UpdatedAt int64  `json:"updated_at,omitempty"`
}

// MarketMCPTemplate describes an installable MCP server blueprint inside a MarketItem.
type MarketMCPTemplate struct {
	Name          string            `json:"name"`
	Description   string            `json:"description,omitempty"`
	Transport     string            `json:"transport"` // "stdio" | "http" | "sse"
	Command       string            `json:"command,omitempty"`
	Args          []string          `json:"args,omitempty"`
	Env           map[string]string `json:"env,omitempty"`
	URL           string            `json:"url,omitempty"`
	Headers       map[string]string `json:"headers,omitempty"`
	RiskLevel     RiskLevel         `json:"risk_level,omitempty"`
	AllowedInChat bool              `json:"allowed_in_chat,omitempty"`
	RequiresBin   string            `json:"requires_bin,omitempty"` // e.g. "npx" | "uvx" | "node" | "python3"
}

// MarketSkillTemplate describes an installable pure SKILL.md blueprint inside a MarketItem.
type MarketSkillTemplate struct {
	Slug       string            `json:"slug"`
	Content    string            `json:"content"`              // Complete SKILL.md content (YAML frontmatter + markdown body)
	Scripts    map[string]string `json:"scripts,omitempty"`    // Optional scripts/<filename> -> content
	References map[string]string `json:"references,omitempty"` // Optional references/<filename> -> content
}

// MarketItem represents a single installable Skill or MCP server listed in a MarketProvider.
type MarketItem struct {
	ID            string               `json:"id"`
	SourceID      string               `json:"source_id"`
	SourceName    string               `json:"source_name,omitempty"`
	Kind          string               `json:"kind"` // "skill" | "mcp"
	Name          string               `json:"name"`
	DisplayName   string               `json:"display_name"`
	Description   string               `json:"description"`
	Author        string               `json:"author,omitempty"`
	Version       string               `json:"version,omitempty"`
	Tags          []string             `json:"tags,omitempty"`
	Homepage      string               `json:"homepage,omitempty"`
	SkillTemplate *MarketSkillTemplate `json:"skill_template,omitempty"`
	MCPTemplate   *MarketMCPTemplate   `json:"mcp_template,omitempty"`
}

// MarketQuery filters and paginates items searched across configured marketplace sources/plugins.
type MarketQuery struct {
	Query    string `json:"query,omitempty"`
	Kind     string `json:"kind,omitempty"`      // "" | "skill" | "mcp"
	SourceID string `json:"source_id,omitempty"` // filter by source or plugin market ID
	Tag      string `json:"tag,omitempty"`
	Page     int    `json:"page,omitempty"`      // 1-based page number (0 defaults to 1)
	PageSize int    `json:"page_size,omitempty"` // items per page (0 defaults to 12 in paginated search)
}

// MarketSearchResult wraps a paginated slice of MarketItems together with total count metadata.
type MarketSearchResult struct {
	Items    []MarketItem `json:"items"`
	Total    int          `json:"total"`
	Page     int          `json:"page"`
	PageSize int          `json:"page_size"`
	HasMore  bool         `json:"has_more"`
}

// MarketCatalogProvider is the minimal pluggable marketplace contract for external Go providers
// and runtime market plugins (which only need to implement search and item detail lookup).
type MarketCatalogProvider interface {
	ID() string
	Name() string
	SearchPage(ctx context.Context, q MarketQuery) (*MarketSearchResult, error)
	GetItem(ctx context.Context, itemID string) (*MarketItem, error)
}

// PaginatedMarketProvider is an optional extension of MarketProvider supporting native pagination.
type PaginatedMarketProvider interface {
	MarketProvider
	SearchPage(ctx context.Context, q MarketQuery) (*MarketSearchResult, error)
}

// MarketProvider abstracts Skill/MCP/Plugin marketplace discovery so Owl ships with an
// open-source default market while enterprises and plugins can plug in additional registries.
type MarketProvider interface {
	ID() string
	Name() string
	ListSources(ctx context.Context) ([]MarketSource, error)
	AddSource(ctx context.Context, src MarketSource) (*MarketSource, error)
	RemoveSource(ctx context.Context, id string) error
	Search(ctx context.Context, q MarketQuery) ([]MarketItem, error)
	GetItem(ctx context.Context, itemID string) (*MarketItem, error)
}
