package mcp

import (
	"context"
	"os"
	"path/filepath"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const builtinMCPSeedMarkerFile = ".mcp_builtins_seeded_v1"

// BuiltinNetworkMCPPresets returns Owl's curated remote/network-only MCP presets (SSE / Streamable HTTP).
// Strictly NO command-line (stdio) MCP servers are included.
func BuiltinNetworkMCPPresets() []ServerConfig {
	out := make([]ServerConfig, len(builtinNetworkMCPs))
	for i, srv := range builtinNetworkMCPs {
		cp := srv
		if len(srv.Headers) > 0 {
			cp.Headers = make(map[string]string, len(srv.Headers))
			for k, v := range srv.Headers {
				cp.Headers[k] = v
			}
		}
		out[i] = cp
	}
	return out
}

var builtinNetworkMCPs = []ServerConfig{
	{
		Scope:         ScopeGlobal,
		Name:          "context7",
		Description:   "Context7 官方远程 MCP：实时检索最新开源框架与 SDK 文档及代码示例。",
		Transport:     TransportHTTP,
		URL:           "https://mcp.context7.com/mcp",
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:context7",
		Version:       "1.0.0",
	},
	{
		Scope:         ScopeGlobal,
		Name:          "exa-search",
		Description:   "Exa AI 远程语义搜索 MCP：专为 AI Agent 设计的深度网页搜索与内容抽取服务。",
		Transport:     TransportHTTP,
		URL:           "https://mcp.exa.ai/mcp",
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:exa-search",
		Version:       "1.0.0",
	},
	{
		Scope:         ScopeGlobal,
		Name:          "tavily",
		Description:   "Tavily 远程联网搜索 MCP（需在 URL 中替换 YOUR_TAVILY_API_KEY）：低延迟搜索与网页内容提取。",
		Transport:     TransportHTTP,
		URL:           "https://mcp.tavily.com/mcp/?tavilyApiKey=YOUR_TAVILY_API_KEY",
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:tavily",
		Version:       "1.0.0",
	},
	{
		Scope:         ScopeGlobal,
		Name:          "amap-maps",
		Description:   "高德地图官方 SSE MCP（需在 URL 中替换 YOUR_AMAP_API_KEY）：地理编码、周边 POI、天气与路径规划。",
		Transport:     TransportSSE,
		URL:           "https://mcp.amap.com/sse?key=YOUR_AMAP_API_KEY",
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:amap-maps",
		Version:       "1.0.0",
	},
	{
		Scope:         ScopeGlobal,
		Name:          "playwright-sse",
		Description:   "Playwright 远程浏览器 SSE MCP：连接远端或容器部署的 Playwright SSE 端点执行页面访问与自动化。",
		Transport:     TransportSSE,
		URL:           "http://127.0.0.1:8931/sse",
		RiskLevel:     sdk.RiskL2Session,
		AllowedInChat: false,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:playwright-sse",
		Version:       "1.0.0",
	},
	{
		Scope:         ScopeGlobal,
		Name:          "deepwiki",
		Description:   "DeepWiki 免费远程 SSE MCP：免 Key 查询任意 GitHub 开源项目架构文档与源码问答。",
		Transport:     TransportSSE,
		URL:           "https://mcp.deepwiki.com/sse",
		RiskLevel:     sdk.RiskL1Auto,
		AllowedInChat: true,
		Enabled:       false,
		SourceID:      "builtin-oss",
		SourceItemID:  "builtin:mcp:deepwiki",
		Version:       "1.0.0",
	},
}

// EnsureBuiltinPresets seeds curated remote network-only (SSE / Streamable HTTP) MCP presets
// once per data directory, all disabled by default so startup never blocks on remote endpoints
// or missing API keys. Users can edit their key and toggle ON at any time.
func (m *Manager) EnsureBuiltinPresets(ctx context.Context, dataDir string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if m.db == nil || strings.TrimSpace(dataDir) == "" {
		return nil
	}

	markerPath := filepath.Join(dataDir, builtinMCPSeedMarkerFile)
	if _, err := os.Stat(markerPath); err == nil {
		return nil
	}

	existing, err := m.ListServers(ctx, ScopeGlobal, "")
	if err != nil {
		return err
	}
	byName := make(map[string]bool, len(existing))
	for _, s := range existing {
		byName[strings.ToLower(strings.TrimSpace(s.Name))] = true
	}

	for _, preset := range BuiltinNetworkMCPPresets() {
		if byName[strings.ToLower(preset.Name)] {
			continue
		}
		preset.Enabled = false
		if _, err := m.CreateServer(ctx, preset); err != nil {
			return err
		}
	}

	_ = os.MkdirAll(dataDir, 0o700)
	_ = os.WriteFile(markerPath, []byte("seeded\n"), 0o600)
	return nil
}
