package kernel

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/core/market"
	"github.com/owl-agent/owl/core/mcp"
	"github.com/owl-agent/owl/core/retrieval"
	"github.com/owl-agent/owl/core/skill"
	"github.com/owl-agent/owl/pkg/sdk"
)

// ErrAlreadyInstalled indicates a marketplace item is already installed in the target scope at the same version.
var ErrAlreadyInstalled = errors.New("market: item is already installed")

// ---------------------------------------------------------------------------
// Session Active Capabilities (Skills + MCP + Tools active in a Session/Workspace)
// ---------------------------------------------------------------------------

// SessionCapabilities aggregates all extensions and tools currently active for a session.
type SessionCapabilities struct {
	SessionID   string              `json:"session_id"`
	Mode        sdk.SessionMode     `json:"mode"`
	WorkspaceID string              `json:"workspace_id,omitempty"`
	Skills      []skill.SkillRecord `json:"skills"`
	MCPServers  []mcp.ServerView    `json:"mcp_servers"`
	Tools       []sdk.ToolMetadata  `json:"tools"`
}

// GetCapabilities inspects all active Global + Project Skills, MCP servers, and Tools for sessionID.
func (s *SessionService) GetCapabilities(ctx context.Context, sessionID string) (*SessionCapabilities, error) {
	ctx = defaultCtx(ctx)
	sess, err := s.k.Sessions.GetSession(ctx, sessionID)
	if err != nil {
		return nil, err
	}

	var ws *sdk.Workspace
	wsScopeID := ""
	if sess.Mode == sdk.SessionModeTask && strings.TrimSpace(sess.WorkspaceID) != "" {
		wsScopeID = strings.TrimSpace(sess.WorkspaceID)
		if loaded, wsErr := s.k.Workspaces.Get(ctx, wsScopeID); wsErr == nil {
			ws = loaded
		}
	}

	activeSkills := []skill.SkillRecord{}
	if s.k.Skills != nil {
		if list, skErr := s.k.Skills.ActiveSkillsForSession(ctx, sess.Mode, ws); skErr == nil && list != nil {
			activeSkills = list
		}
	}

	activeMCP := []mcp.ServerView{}
	if s.k.MCP != nil {
		if list := s.k.MCP.ActiveServersForSession(ctx, sess.Mode, ws); list != nil {
			activeMCP = list
		}
	}

	activeTools := []sdk.ToolMetadata{}
	if s.k.Tools != nil {
		if list := s.k.Tools.ListDescriptorsForSession(sess.Mode, wsScopeID); list != nil {
			activeTools = list
		}
	}

	return &SessionCapabilities{
		SessionID:   sess.ID,
		Mode:        sess.Mode,
		WorkspaceID: wsScopeID,
		Skills:      activeSkills,
		MCPServers:  activeMCP,
		Tools:       activeTools,
	}, nil
}

// ---------------------------------------------------------------------------
// 10. SkillService (Scoped Global + Workspace pure SKILL.md Runtime)
// ---------------------------------------------------------------------------

type SkillService struct {
	k *Kernel
}

func NewSkillService(k *Kernel) *SkillService {
	return &SkillService{k: k}
}

func (s *SkillService) List(ctx context.Context, scope, workspaceID string) ([]skill.SkillRecord, error) {
	if s.k.Skills == nil {
		return []skill.SkillRecord{}, nil
	}
	list, err := s.k.Skills.ListSkills(defaultCtx(ctx), scope, workspaceID)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []skill.SkillRecord{}, nil
	}
	return list, nil
}

func (s *SkillService) Get(ctx context.Context, key, scope, workspaceID string) (*skill.SkillRecord, error) {
	if s.k.Skills == nil {
		return nil, errors.New("skills manager is not initialized")
	}
	return s.k.Skills.GetSkill(defaultCtx(ctx), key, scope, workspaceID)
}

func (s *SkillService) Save(ctx context.Context, in skill.SaveSkillInput) (*skill.SkillRecord, error) {
	if s.k.Skills == nil {
		return nil, errors.New("skills manager is not initialized")
	}
	return s.k.Skills.SaveSkill(defaultCtx(ctx), in)
}

func (s *SkillService) SetEnabled(ctx context.Context, key, scope, workspaceID string, enabled bool) error {
	if s.k.Skills == nil {
		return errors.New("skills manager is not initialized")
	}
	return s.k.Skills.SetEnabled(defaultCtx(ctx), key, scope, workspaceID, enabled)
}

func (s *SkillService) Delete(ctx context.Context, key, scope, workspaceID string) error {
	if s.k.Skills == nil {
		return errors.New("skills manager is not initialized")
	}
	return s.k.Skills.DeleteSkill(defaultCtx(ctx), key, scope, workspaceID)
}

func (s *SkillService) ImportZip(ctx context.Context, in skill.ImportZipInput) (*skill.ImportSkillResult, error) {
	if s.k.Skills == nil {
		return nil, errors.New("skills manager is not initialized")
	}
	return s.k.Skills.ImportFromZip(defaultCtx(ctx), in)
}

func (s *SkillService) ImportGitHub(ctx context.Context, in skill.ImportGitHubInput) (*skill.ImportSkillResult, error) {
	if s.k.Skills == nil {
		return nil, errors.New("skills manager is not initialized")
	}
	if strings.TrimSpace(in.ProxyURL) == "" && s.k.Config != nil {
		if eff := s.k.Config.Current(); eff != nil {
			in.ProxyURL = strings.TrimSpace(eff.Models.ProxyURL)
		}
	}
	return s.k.Skills.ImportFromGitHub(defaultCtx(ctx), in)
}

// ---------------------------------------------------------------------------
// 11. MCPService (Scoped Global + Workspace MCP Client + Env Probe)
// ---------------------------------------------------------------------------

type MCPService struct {
	k *Kernel
}

func NewMCPService(k *Kernel) *MCPService {
	return &MCPService{k: k}
}

func (s *MCPService) ProbeEnvironment(ctx context.Context) []mcp.RuntimeBinaryStatus {
	return mcp.ProbeEnvironment(defaultCtx(ctx))
}

func (s *MCPService) ListServers(ctx context.Context, scope, workspaceID string) ([]mcp.ServerView, error) {
	if s.k.MCP == nil {
		return []mcp.ServerView{}, nil
	}
	list, err := s.k.MCP.ListServers(defaultCtx(ctx), scope, workspaceID)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []mcp.ServerView{}, nil
	}
	return list, nil
}

func (s *MCPService) CreateServer(ctx context.Context, cfg mcp.ServerConfig) (*mcp.ServerView, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	ctx = defaultCtx(ctx)
	view, err := s.k.MCP.CreateServer(ctx, cfg)
	if err != nil {
		return nil, err
	}
	if view.Enabled {
		if connected, connErr := s.k.MCP.ConnectServer(ctx, view.ID); connErr == nil && connected != nil {
			return connected, nil
		} else if connected != nil {
			// Still return persisted server view with its LastError populated rather than failing creation.
			return connected, nil
		}
	}
	return view, nil
}

func (s *MCPService) UpdateServer(ctx context.Context, cfg mcp.ServerConfig) (*mcp.ServerView, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.UpdateServer(defaultCtx(ctx), cfg)
}

func (s *MCPService) DeleteServer(ctx context.Context, id string) error {
	if s.k.MCP == nil {
		return errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.DeleteServer(defaultCtx(ctx), id)
}

func (s *MCPService) SetEnabled(ctx context.Context, id string, enabled bool) (*mcp.ServerView, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.SetServerEnabled(defaultCtx(ctx), id, enabled)
}

func (s *MCPService) Connect(ctx context.Context, id string) (*mcp.ServerView, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.ConnectServer(defaultCtx(ctx), id)
}

func (s *MCPService) Disconnect(id string) error {
	if s.k.MCP == nil {
		return errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.DisconnectServer(id)
}

func (s *MCPService) TestServer(ctx context.Context, cfg mcp.ServerConfig) (*mcp.ServerView, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.TestServer(defaultCtx(ctx), cfg)
}

func (s *MCPService) ImportServers(ctx context.Context, in mcp.ImportInput) (*mcp.ImportResult, error) {
	if s.k.MCP == nil {
		return nil, errors.New("mcp manager is not initialized")
	}
	return s.k.MCP.ImportServers(defaultCtx(ctx), in)
}

// ---------------------------------------------------------------------------
// 12. ToolService (Unified Tool Catalog & Scoped Enable/Disable)
// ---------------------------------------------------------------------------

type ToolService struct {
	k *Kernel
}

func NewToolService(k *Kernel) *ToolService {
	return &ToolService{k: k}
}

func (s *ToolService) List(scope, workspaceID string) []sdk.ToolMetadata {
	if s.k.Tools == nil {
		return []sdk.ToolMetadata{}
	}
	list := s.k.Tools.ListDescriptors(scope, workspaceID)
	if list == nil {
		return []sdk.ToolMetadata{}
	}
	return list
}

func (s *ToolService) SetEnabled(ctx context.Context, toolName, scope, workspaceID string, enabled bool) error {
	if s.k.Tools == nil {
		return errors.New("tools registry is not initialized")
	}
	return s.k.Tools.SetToolEnabled(defaultCtx(ctx), toolName, scope, workspaceID, enabled)
}

// ---------------------------------------------------------------------------
// 13. MarketService (Pluggable Marketplace Discovery + One-Click Scoped Install)
// ---------------------------------------------------------------------------

// MarketInstallInput installs or updates a MarketItem into either Global or Project (Workspace) scope.
type MarketInstallInput struct {
	ItemID      string `json:"item_id"`
	Scope       string `json:"scope"` // "global" | "workspace"
	WorkspaceID string `json:"workspace_id,omitempty"`
	ForceUpdate bool   `json:"force_update,omitempty"`
}

// MarketInstallResult describes the installed Skill or MCP server ready for immediate use.
type MarketInstallResult struct {
	Kind      string             `json:"kind"` // "skill" | "mcp"
	Updated   bool               `json:"updated,omitempty"`
	Skill     *skill.SkillRecord `json:"skill,omitempty"`
	MCPServer *mcp.ServerView    `json:"mcp_server,omitempty"`
}

type MarketService struct {
	k *Kernel
}

func NewMarketService(k *Kernel) *MarketService {
	return &MarketService{k: k}
}

func (s *MarketService) ListSources(ctx context.Context) ([]sdk.MarketSource, error) {
	if s.k.Market == nil {
		return []sdk.MarketSource{}, nil
	}
	list, err := s.k.Market.ListSources(defaultCtx(ctx))
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []sdk.MarketSource{}, nil
	}
	return list, nil
}

func (s *MarketService) AddSource(ctx context.Context, src sdk.MarketSource) (*sdk.MarketSource, error) {
	if s.k.Market == nil {
		return nil, errors.New("marketplace provider is not initialized")
	}
	return s.k.Market.AddSource(defaultCtx(ctx), src)
}

func (s *MarketService) RemoveSource(ctx context.Context, id string) error {
	if s.k.Market == nil {
		return errors.New("marketplace provider is not initialized")
	}
	return s.k.Market.RemoveSource(defaultCtx(ctx), id)
}

func (s *MarketService) Search(ctx context.Context, q sdk.MarketQuery) ([]sdk.MarketItem, error) {
	if s.k.Market == nil {
		return []sdk.MarketItem{}, nil
	}
	list, err := s.k.Market.Search(defaultCtx(ctx), q)
	if err != nil {
		return nil, err
	}
	if list == nil {
		return []sdk.MarketItem{}, nil
	}
	return list, nil
}

func (s *MarketService) SearchPage(ctx context.Context, q sdk.MarketQuery) (*sdk.MarketSearchResult, error) {
	ctx = defaultCtx(ctx)
	if s.k.Market == nil {
		page := q.Page
		if page <= 0 {
			page = 1
		}
		pageSize := q.PageSize
		if pageSize <= 0 {
			pageSize = market.DefaultPageSize
		}
		return &sdk.MarketSearchResult{
			Items:    []sdk.MarketItem{},
			Total:    0,
			Page:     page,
			PageSize: pageSize,
			HasMore:  false,
		}, nil
	}
	if paginated, ok := s.k.Market.(sdk.PaginatedMarketProvider); ok {
		res, err := paginated.SearchPage(ctx, q)
		if err != nil {
			return nil, err
		}
		if res == nil {
			return market.SliceMarketItems(nil, q.Page, q.PageSize), nil
		}
		if res.Items == nil {
			res.Items = []sdk.MarketItem{}
		}
		return res, nil
	}
	list, err := s.k.Market.Search(ctx, q)
	if err != nil {
		return nil, err
	}
	return market.SliceMarketItems(list, q.Page, q.PageSize), nil
}

// Install resolves itemID from the active MarketProvider and installs it directly into either
// Global scope or the specified Project workspace, taking effect immediately on the next turn.
func (s *MarketService) Install(ctx context.Context, in MarketInstallInput) (*MarketInstallResult, error) {
	ctx = defaultCtx(ctx)
	if s.k.Market == nil {
		return nil, errors.New("marketplace provider is not initialized")
	}
	itemID := strings.TrimSpace(in.ItemID)
	if itemID == "" {
		return nil, errors.New("market: item_id must not be empty")
	}
	scope := strings.TrimSpace(in.Scope)
	if scope == "" {
		scope = "global"
	}
	if scope != "global" && scope != "workspace" {
		return nil, fmt.Errorf("market: invalid scope %q", scope)
	}
	wsID := strings.TrimSpace(in.WorkspaceID)
	if scope == "workspace" && wsID == "" {
		return nil, errors.New("market: workspace_id is required when scope is workspace")
	}

	item, err := s.k.Market.GetItem(ctx, itemID)
	if err != nil {
		return nil, err
	}

	now := time.Now().UnixMilli()
	sourceID := strings.TrimSpace(item.SourceID)
	if sourceID == "" {
		sourceID = "builtin-default"
	}
	version := strings.TrimSpace(item.Version)
	if version == "" {
		version = "1.0.0"
	}

	switch item.Kind {
	case "skill":
		if item.SkillTemplate == nil {
			return nil, fmt.Errorf("market: skill item %q missing skill_template", item.ID)
		}
		targetSlug := skill.SanitizeSlug(item.SkillTemplate.Slug)
		updated := false
		if existingList, lerr := s.k.Skills.ListSkills(ctx, scope, wsID); lerr == nil {
			for _, ex := range existingList {
				matched := (ex.SourceItemID != "" && ex.SourceItemID == item.ID) ||
					(targetSlug != "" && ex.Key == targetSlug)
				if !matched {
					continue
				}
				if !in.ForceUpdate && strings.TrimSpace(ex.Version) == version {
					return nil, fmt.Errorf("%w: skill %q (v%s)", ErrAlreadyInstalled, item.Name, version)
				}
				updated = true
				break
			}
		}
		rec, err := s.k.Skills.SaveSkill(ctx, skill.SaveSkillInput{
			Key:          item.SkillTemplate.Slug,
			Scope:        scope,
			WorkspaceID:  wsID,
			Name:         item.Name,
			Description:  item.Description,
			Tags:         item.Tags,
			Content:      item.SkillTemplate.Content,
			Scripts:      item.SkillTemplate.Scripts,
			References:   item.SkillTemplate.References,
			SourceID:     sourceID,
			SourceItemID: item.ID,
			Version:      version,
			InstalledAt:  now,
		})
		if err != nil {
			return nil, err
		}
		return &MarketInstallResult{
			Kind:    "skill",
			Updated: updated,
			Skill:   rec,
		}, nil

	case "mcp":
		if item.MCPTemplate == nil {
			return nil, fmt.Errorf("market: mcp item %q missing mcp_template", item.ID)
		}
		tpl := item.MCPTemplate
		var existingServer *mcp.ServerView
		if existingList, lerr := s.k.MCP.ListServers(ctx, scope, wsID); lerr == nil {
			for i := range existingList {
				ex := existingList[i]
				if ex.SourceKind != mcp.SourceKindDB {
					continue
				}
				matched := (ex.SourceItemID != "" && ex.SourceItemID == item.ID) ||
					strings.EqualFold(strings.TrimSpace(ex.Name), strings.TrimSpace(tpl.Name))
				if matched {
					if !in.ForceUpdate && strings.TrimSpace(ex.Version) == version {
						return nil, fmt.Errorf("%w: mcp %q (v%s)", ErrAlreadyInstalled, tpl.Name, version)
					}
					existingServer = &ex
					break
				}
			}
		}

		args := append([]string(nil), tpl.Args...)
		// For workspace-scoped filesystem MCP templates that end in a placeholder path ".",
		// substitute the workspace's first mounted root path automatically for zero-friction setup.
		if scope == "workspace" && wsID != "" && s.k.Workspaces != nil {
			if ws, wsErr := s.k.Workspaces.Get(ctx, wsID); wsErr == nil && ws != nil && len(ws.Paths) > 0 {
				for i, a := range args {
					if a == "." || a == "${WORKSPACE_ROOT}" {
						args[i] = ws.Paths[0].Path
					}
				}
			}
		}
		risk := tpl.RiskLevel
		if risk == "" {
			risk = sdk.RiskL2Session
		}
		cfg := mcp.ServerConfig{
			Scope:         scope,
			WorkspaceID:   wsID,
			Name:          tpl.Name,
			Description:   firstNonEmpty(tpl.Description, item.Description),
			Transport:     tpl.Transport,
			Command:       tpl.Command,
			Args:          args,
			Env:           tpl.Env,
			URL:           tpl.URL,
			Headers:       tpl.Headers,
			RiskLevel:     risk,
			AllowedInChat: tpl.AllowedInChat,
			Enabled:       true,
			SourceID:      sourceID,
			SourceItemID:  item.ID,
			Version:       version,
			InstalledAt:   now,
		}
		var (
			view    *mcp.ServerView
			updated bool
		)
		if existingServer != nil {
			cfg.ID = existingServer.ID
			view, err = s.k.MCP.UpdateServer(ctx, cfg)
			updated = true
		} else {
			view, err = s.k.MCP.CreateServer(ctx, cfg)
		}
		if err != nil {
			return nil, err
		}
		// Connect asynchronously/best-effort so slow npx/uvx cold pulls do not fail the install response.
		if connected, _ := s.k.MCP.ConnectServer(ctx, view.ID); connected != nil {
			view = connected
		}
		return &MarketInstallResult{
			Kind:      "mcp",
			Updated:   updated,
			MCPServer: view,
		}, nil

	default:
		return nil, fmt.Errorf("market: unsupported item kind %q", item.Kind)
	}
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return strings.TrimSpace(v)
		}
	}
	return ""
}

// ---------------------------------------------------------------------------
// 14. RetrievalService (Live Hybrid BM25 + Vector RRF Status & Backfill)
// ---------------------------------------------------------------------------

// RetrievalReindexResult summarizes a manual or triggered vector backfill pass.
type RetrievalReindexResult struct {
	EmbeddedCount int                      `json:"embedded_count"`
	Stats         retrieval.RetrievalStats `json:"stats"`
}

type RetrievalService struct {
	k *Kernel
}

func NewRetrievalService(k *Kernel) *RetrievalService {
	return &RetrievalService{k: k}
}

func (s *RetrievalService) Stats(ctx context.Context) (retrieval.RetrievalStats, error) {
	if s.k.Retriever == nil {
		return retrieval.RetrievalStats{Mode: "bm25"}, nil
	}
	return s.k.Retriever.Stats(defaultCtx(ctx))
}

func (s *RetrievalService) Reindex(ctx context.Context) (*RetrievalReindexResult, error) {
	ctx = defaultCtx(ctx)
	if s.k.Retriever == nil {
		return nil, errors.New("retriever is not initialized")
	}
	s.k.syncHybridEmbedder(s.k.Config.Current(), false)
	n, err := s.k.Retriever.BackfillEmbeddings(ctx, 16)
	if err != nil {
		return nil, err
	}
	stats, _ := s.k.Retriever.Stats(ctx)
	return &RetrievalReindexResult{
		EmbeddedCount: n,
		Stats:         stats,
	}, nil
}
