package marketdefault

import "github.com/owl-agent/owl/pkg/sdk"

const (
	// ProviderID identifies the built-in open-source marketplace provider.
	ProviderID = "market-default"

	// ProviderName is the human-readable display name of the default marketplace.
	ProviderName = "Owl Built-in Catalog"

	// BuiltinSourceID is the immutable source ID for the curated starter catalog bundled with Owl.
	BuiltinSourceID = "builtin-oss"

	// BuiltinSourceName is the display name for the bundled starter catalog.
	BuiltinSourceName = "Owl 官方精选源"
)

// BuiltinCatalog returns a fresh deep copy of Owl's curated built-in catalog:
// - Remote network-only (SSE / Streamable HTTP) popular MCP presets (strictly NO stdio CLI MCPs)
// - Practical office/document SKILL.md workflows (PPT, Word, Excel, PDF)
func BuiltinCatalog() []sdk.MarketItem {
	base := buildCuratedCatalog()
	items := make([]sdk.MarketItem, len(base))
	for i := range base {
		items[i] = cloneMarketItem(base[i])
	}
	return items
}

func buildCuratedCatalog() []sdk.MarketItem {
	items := make([]sdk.MarketItem, 0, len(curatedMarketSkills)+len(curatedNetworkMCPs))
	items = append(items, curatedMarketSkills...)
	items = append(items, curatedNetworkMCPs...)
	return items
}

// curatedMarketSkills provides practical installable office & productivity workflows
// complementing the built-in Global Skills (ppt-creator, word-editor, excel-analyst, pdf-toolkit).
var curatedMarketSkills = []sdk.MarketItem{
	{
		ID:          "builtin:skill:meeting-minutes",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "meeting-minutes",
		DisplayName: "会议纪要与行动项整理",
		Description: "将零散会议记录或转写文本提炼为结构化会议纪要、核心决议与带责任人/截止日期的待办追踪表。",
		Author:      "Owl Built-in",
		Version:     "1.0.0",
		Tags:        []string{"office", "meeting", "notes", "productivity"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "meeting-minutes",
			Content: `---
name: meeting-minutes
description: 将会议记录或录音转写内容整理为结构化会议纪要、决策清单与责任人行动项表格。
version: 1.0.0
tags:
  - office
  - meeting
  - productivity
---

# 会议纪要与行动项整理指南

1. 提取会议元信息：主题、时间、参会人、缺席人。
2. 用 3~5 条要点归纳「核心共识与决议」，不保留无结论的寒暄与重复争论。
3. 以 Markdown 表格输出「行动项（Action Items）」：编号 | 任务内容 | 负责人 | 截止日期 | 依赖项。
4. 单独列出「待后续确认事项（Open Questions）」便于下次会议跟进。
`,
		},
	},
	{
		ID:          "builtin:skill:data-chart-report",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "data-chart-report",
		DisplayName: "数据可视化图表报告",
		Description: "根据业务数据自动选择合适的图表类型，生成高质量数据洞察报告与可视化脚本（matplotlib / ECharts / HTML）。",
		Author:      "Owl Built-in",
		Version:     "1.0.0",
		Tags:        []string{"office", "data", "chart", "report"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "data-chart-report",
			Content: `---
name: data-chart-report
description: 分析数据分布并生成规范的可视化图表（趋势、对比、构成、相关性）与管理层洞察结论。
version: 1.0.0
tags:
  - office
  - data
  - chart
---

# 数据可视化图表报告指南

1. 按分析目标选型：趋势用折线图、分类对比用横向条形图、占比构成用堆叠条形图、相关性用散点图。
2. 每个图表必须附带「一句话核心发现」、明确单位与数据时间口径，并确保中文字体正常显示无乱码。
3. 导出高分辨率图表（300 DPI PNG 或交互式单文件 HTML 报告）并汇总关键异常点与业务建议。
`,
		},
	},
	{
		ID:          "builtin:skill:email-drafting",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "email-drafting",
		DisplayName: "商务邮件与通知润色",
		Description: "根据沟通对象与场景起草清晰、得体的中英文商务邮件、项目同步通告与客户回复。",
		Author:      "Owl Built-in",
		Version:     "1.0.0",
		Tags:        []string{"office", "email", "writing", "communication"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "email-drafting",
			Content: `---
name: email-drafting
description: 起草和润色结构清晰、语气得体的中英文商务邮件、进度通报与跨团队协作通知。
version: 1.0.0
tags:
  - office
  - email
  - writing
---

# 商务邮件编写与润色规范

1. 标题一目了然：包含「主题 + 动作需求/截止时间」（例如：【需确认】Q4 预算方案反馈（请于周五前回复））。
2. 结论先行：首段 2 句话说明来意与期望对方采取的动作，背景细节放在条目列表或附件说明中。
3. 针对中/英文受众匹配恰当的礼貌程度与篇幅，避免冗长客套与歧义表达。
`,
		},
	},
	{
		ID:          "builtin:skill:markdown-slides",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "markdown-slides",
		DisplayName: "Markdown 演示稿与大纲",
		Description: "快速将技术方案或长文章转化为 Marp / Slidev 兼容的 Markdown 幻灯片与结构化演讲备注。",
		Author:      "Owl Built-in",
		Version:     "1.0.0",
		Tags:        []string{"office", "ppt", "markdown", "slides"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "markdown-slides",
			Content: `---
name: markdown-slides
description: 将文章或方案转换为 Marp / Slidev 兼容的 Markdown 演示文稿，附每页演讲备注与排版指令。
version: 1.0.0
tags:
  - office
  - ppt
  - slides
---

# Markdown 演示稿制作规范

1. 使用标准 --- 分页符划分幻灯片，每页聚焦单一主题，控制在 5 行核心要点以内。
2. 适时使用 Mermaid 流程图、对比表格与精简代码片段替代纯文字描述。
3. 在每页末尾以 HTML 注释形式提供演讲者提示词，方便演讲与导出 PDF / PPTX。
`,
		},
	},
}

// curatedNetworkMCPs contains ONLY remote SSE / Streamable HTTP MCP services (zero stdio CLI commands).
var curatedNetworkMCPs = []sdk.MarketItem{
	{
		ID:          "builtin:mcp:context7",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "context7",
		DisplayName: "Context7 开源文档检索",
		Description: "实时拉取最新开源库与框架官方文档和版本精准的代码示例，避免模型幻觉。",
		Author:      "Upstash / Context7",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "http", "docs", "programming", "search"},
		Homepage:    "https://context7.com",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "context7",
			Description:   "实时检索最新开源框架与 SDK 文档及代码示例。",
			Transport:     "http",
			URL:           "https://mcp.context7.com/mcp",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:exa-search",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "exa-search",
		DisplayName: "Exa AI 语义搜索",
		Description: "专为 AI Agent 打造的语义搜索引擎，支持深度网页研究、代码搜索与原文抓取。",
		Author:      "Exa AI",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "http", "search", "web", "research"},
		Homepage:    "https://exa.ai",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "exa-search",
			Description:   "面向 AI 的语义网页搜索与深度研究服务。",
			Transport:     "http",
			URL:           "https://mcp.exa.ai/mcp",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:tavily",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "tavily",
		DisplayName: "Tavily 实时联网搜索",
		Description: "面向大模型优化的高精度实时联网搜索与网页内容抽取 MCP 服务（安装后替换 API Key 即可使用）。",
		Author:      "Tavily",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "http", "search", "web", "realtime"},
		Homepage:    "https://tavily.com",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "tavily",
			Description:   "实时联网搜索与网页内容提取（需替换 URL 中的 YOUR_TAVILY_API_KEY）。",
			Transport:     "http",
			URL:           "https://mcp.tavily.com/mcp/?tavilyApiKey=YOUR_TAVILY_API_KEY",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:amap-maps",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "amap-maps",
		DisplayName: "高德地图 MCP (AMap)",
		Description: "高德开放平台官方 SSE 服务，支持地理编码、周边 POI 检索、天气查询与驾车/步行/公交路径规划。",
		Author:      "高德开放平台",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "map", "location", "weather", "amap"},
		Homepage:    "https://lbs.amap.com/api/mcp-server/summary",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "amap-maps",
			Description:   "高德地图地理编码、POI 搜索、天气与路径规划（需替换 URL 中的 YOUR_AMAP_API_KEY）。",
			Transport:     "sse",
			URL:           "https://mcp.amap.com/sse?key=YOUR_AMAP_API_KEY",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:playwright-sse",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "playwright-sse",
		DisplayName: "Playwright 远程浏览器 (SSE)",
		Description: "通过远程或容器部署的 Playwright MCP SSE 端点执行网页导航、无障碍快照读取与表单自动化。",
		Author:      "Microsoft Playwright",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "browser", "playwright", "automation"},
		Homepage:    "https://github.com/microsoft/playwright-mcp",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "playwright-sse",
			Description:   "连接远程 Playwright SSE 服务端点进行无头浏览器操作（请按需修改服务地址）。",
			Transport:     "sse",
			URL:           "http://127.0.0.1:8931/sse",
			RiskLevel:     sdk.RiskL2Session,
			AllowedInChat: false,
		},
	},
	{
		ID:          "builtin:mcp:deepwiki",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "deepwiki",
		DisplayName: "DeepWiki 开源仓库问答",
		Description: "免费免 Key 的远程 SSE 服务，直接读取任意 GitHub 开源仓库的架构文档并进行源码级问答。",
		Author:      "Devin / DeepWiki",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "github", "wiki", "docs"},
		Homepage:    "https://deepwiki.com",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "deepwiki",
			Description:   "查询任意 GitHub 开源仓库的架构文档与代码解析。",
			Transport:     "sse",
			URL:           "https://mcp.deepwiki.com/sse",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:jina-reader",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "jina-reader",
		DisplayName: "Jina Reader 网页阅读器",
		Description: "将任意网页、PDF 文档与搜索结果转换为干净高密度的 Markdown 文本供大模型消费。",
		Author:      "Jina AI",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "reader", "markdown", "search"},
		Homepage:    "https://jina.ai/reader",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "jina-reader",
			Description:   "远程网页阅读与搜索结果转 Markdown 服务。",
			Transport:     "sse",
			URL:           "https://mcp.jina.ai/sse",
			Headers: map[string]string{
				"Authorization": "Bearer YOUR_JINA_API_KEY",
			},
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:firecrawl",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "firecrawl",
		DisplayName: "Firecrawl 网页抓取与结构化",
		Description: "云端托管的网页抓取、整站爬取与 JSON 结构化数据抽取远程 SSE MCP 服务。",
		Author:      "Firecrawl",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "scrape", "crawl", "web"},
		Homepage:    "https://firecrawl.dev",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "firecrawl",
			Description:   "云端网页抓取与结构化提取（需替换 URL 中的 YOUR_FIRECRAWL_API_KEY）。",
			Transport:     "sse",
			URL:           "https://mcp.firecrawl.dev/YOUR_FIRECRAWL_API_KEY/sse",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
	{
		ID:          "builtin:mcp:modelscope-mcp",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "modelscope-mcp",
		DisplayName: "魔搭社区 ModelScope MCP",
		Description: "魔搭社区官方远程 SSE 服务，提供模型、数据集、创空间搜索与社区托管工具接入。",
		Author:      "ModelScope 魔搭社区",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "sse", "modelscope", "search", "models"},
		Homepage:    "https://www.modelscope.cn/mcp",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "modelscope-mcp",
			Description:   "魔搭社区官方远程 MCP 服务。",
			Transport:     "sse",
			URL:           "https://www.modelscope.ai/mcp-server",
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
		},
	},
}

func cloneMarketItem(in sdk.MarketItem) sdk.MarketItem {
	out := in
	if len(in.Tags) > 0 {
		out.Tags = make([]string, len(in.Tags))
		copy(out.Tags, in.Tags)
	}
	if in.SkillTemplate != nil {
		st := *in.SkillTemplate
		if len(in.SkillTemplate.Scripts) > 0 {
			st.Scripts = make(map[string]string, len(in.SkillTemplate.Scripts))
			for k, v := range in.SkillTemplate.Scripts {
				st.Scripts[k] = v
			}
		}
		if len(in.SkillTemplate.References) > 0 {
			st.References = make(map[string]string, len(in.SkillTemplate.References))
			for k, v := range in.SkillTemplate.References {
				st.References[k] = v
			}
		}
		out.SkillTemplate = &st
	}
	if in.MCPTemplate != nil {
		mt := *in.MCPTemplate
		if len(in.MCPTemplate.Args) > 0 {
			mt.Args = make([]string, len(in.MCPTemplate.Args))
			copy(mt.Args, in.MCPTemplate.Args)
		}
		if len(in.MCPTemplate.Env) > 0 {
			mt.Env = make(map[string]string, len(in.MCPTemplate.Env))
			for k, v := range in.MCPTemplate.Env {
				mt.Env[k] = v
			}
		}
		if len(in.MCPTemplate.Headers) > 0 {
			mt.Headers = make(map[string]string, len(in.MCPTemplate.Headers))
			for k, v := range in.MCPTemplate.Headers {
				mt.Headers[k] = v
			}
		}
		out.MCPTemplate = &mt
	}
	return out
}
