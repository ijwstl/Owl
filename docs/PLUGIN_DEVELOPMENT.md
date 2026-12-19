# Owl 插件开发指南

本文档面向第三方开发者与企业内部集成团队，详细说明如何为 **Owl** 开发、调试、打包与分发扩展插件。

Owl 采用**微内核 + 最小权限沙箱 + 统一 `PluginScope` 生命周期管理**的插件架构。所有插件能力均通过声明式清单 `plugin.json` 授权，并在禁用或卸载时按严格 **LIFO**（后进先出）顺序自动释放全部资源（子进程、工具、钩子、UI 扩展位、主题、市场源、SQLite KV），保证内核与对话主链路零泄漏。

---

## 目录

1. [插件运行时类型总览](#1-插件运行时类型总览)
2. [目录结构与 `plugin.json` 清单规范](#2-目录结构与-pluginjson-清单规范)
3. [最小权限模型（Permissions）](#3-最小权限模型permissions)
4. [子进程插件协议（双向 stdio JSON-RPC 2.0）](#4-子进程插件协议双向-stdio-json-rpc-20)
5. [开发 Skill / MCP 市场源插件（`market:provide`）](#5-开发-skill--mcp-市场源插件marketprovide)
6. [开发 Agent 工具、钩子与声明式 UI 插件](#6-开发-agent-工具钩子与声明式-ui-插件)
7. [开发前端微应用插件（沙箱 Iframe + AgentSDK）](#7-开发前端微应用插件沙箱-iframe--agentsdk)
8. [开发主题包插件（`ui:themes`）](#8-开发主题包插件uithemes)
9. [打包、安装、调试与最佳实践](#9-打包安装调试与最佳实践)

---

## 1. 插件运行时类型总览

Owl 支持三种运行时模式（在 `plugin.json` 的 `runtime` 字段指定）：

| 运行时 (`runtime`) | 适用场景 | 执行载体 | 核心能力 |
|---|---|---|---|
| `subprocess` | 后端逻辑、自定义 Agent 工具、生命周期钩子、**Skill/MCP 市场源插件**、动态 UI 扩展位 | 独立外部子进程（Python / Node.js / Go / Rust 等任意语言），通过 `stdin`/`stdout` 进行双向 NDJSON JSON-RPC 2.0 通信 | `tools`、`hooks`、`market`、`ui.slots`（声明式 + iframe）、`host.*` 回调 |
| `frontend` | 纯前端微应用、可视化工作台、快捷侧栏工具、**VS Code 风格主题包** | 经 Owl 托管的静态资源（`/plugins/{id}/*`），运行于带严格 CSP 的沙箱 `iframe` 中 | `ui.slots`（`iframe`）、`themes`、`AgentSDK` |
| `builtin` | 仅限宿主机内核内置（第三方插件不可声明） | Go 进程内 | 内部使用 |

> **提示**：一个 `subprocess` 插件也可以同时携带前端静态页面（声明 `iframe` slot）和主题（声明 `themes`），前端页面与子进程可通过 `plugin.command` 互相联动。

---

## 2. 目录结构与 `plugin.json` 清单规范

### 2.1 标准目录结构

```text
my-plugin/
├── plugin.json        # 必填：插件元数据、权限、入口与扩展声明
├── worker.py          # subprocess 插件可执行脚本或二进制（示例）
├── index.html         # frontend/iframe 微应用入口（可选）
├── app.js             # 微应用脚本（注意遵循 CSP，禁止内联 <script>）
└── themes/
    └── custom.css     # 主题插件额外 CSS（可选，上限 64 KiB）
```

打包为 `.zip` 分发时，压缩包根目录可以直接包含 `plugin.json`，也可以包含单层父目录（如 `my-plugin/plugin.json`）。Owl 安装器内置 **Zip-Slip 路径穿越防护**，会自动拒绝任何含 `..` 或绝对路径的条目。

### 2.2 `plugin.json` 完整字段说明

```jsonc
{
  "id": "acme.team-market",               // 必填：全局唯一 ID，仅允许小写字母/数字/.-_，长度 2~80，必须以字母或数字开头
  "name": "Acme Team SkillHub",           // 必填：展示名称
  "version": "1.0.0",                     // 建议 SemVer 版本号
  "description": "连接企业内部 Skill 与 MCP 市场",
  "author": "Acme Platform Team",
  "homepage": "https://internal.acme.dev/owl-plugin",
  "runtime": "subprocess",                // 必填："subprocess" | "frontend"

  // runtime == "subprocess" 时必填：子进程启动配置
  "entry": {
    "command": "python3",                 // 可执行文件（或相对插件目录的路径，如 "./bin/worker"）
    "args": ["worker.py"],                // 启动参数
    "env": {                              // 附加环境变量（可选）
      "PYTHONUNBUFFERED": "1"
    }
  },

  // 最小权限声明（未声明的权限在调用时会被内核拒绝并记录到审计日志）
  "permissions": [
    "market:provide",
    "storage:kv",
    "ui:toast"
  ],

  // 注册给 Agent ReAct 循环调用的工具（需权限 "tools:register"）
  "tools": [
    {
      "name": "acme_ticket_lookup",
      "description": "根据工单号查询内部运维工单详情",
      "parameters": {
        "type": "object",
        "properties": {
          "ticket_id": { "type": "string", "description": "工单编号，如 INC-1024" }
        },
        "required": ["ticket_id"]
      },
      "allowed_in_chat": true,            // 是否允许在纯对话（Chat）模式下暴露
      "risk_level": "L1"                  // "L1"（自动放行）| "L2"（会话级审批，默认）| "L3"（每次审批）
    }
  ],

  // 注册 Agent 生命周期钩子（需权限 "hooks:register"）
  "hooks": [
    {
      "name": "audit-guard",
      "priority": 100,                    // 数值越小越先执行，默认 100
      "events": ["before_tool_call", "after_tool_call"]
      // 可选事件: "before_llm_call" | "after_llm_call" | "before_tool_call" | "after_tool_call"
    }
  ],

  // 声明 Skill / MCP 市场提供者（需权限 "market:provide"，仅 subprocess）
  "market": {
    "id": "acme-hub",                     // 市场来源 ID（省略则默认使用插件 id）
    "name": "Acme 内部市场",               // 市场来源筛选条显示名称
    "description": "企业级认证 Skill 与远程 SSE MCP 目录",
    "kinds": ["skill", "mcp"]             // 可选子集，限定该源支持的条目类型
  },

  // 声明静态 UI 扩展位
  "ui": {
    "slots": [
      {
        "id": "acme.team-market.header-btn",
        "slot": "conversation.header.actions",
        "tier": "declarative",
        "order": 50,
        "title": "刷新内部市场",
        "declarative": {
          "kind": "button",               // "button" | "badge" | "card" | "status"
          "label": "同步",
          "icon": "refresh",
          "tone": "neutral",              // "neutral" | "accent" | "success" | "warn" | "danger"
          "command": "acme.sync"
        }
      },
      {
        "id": "acme.team-market.sidebar",
        "slot": "sidebar.apps",
        "tier": "iframe",
        "key": "acme-hub",
        "title": "内部工作台",
        "iframe": {
          "title": "内部工作台",
          "entry": "index.html",          // 相对插件目录的安全路径，宿主会解析为 /plugins/{id}/index.html
          "keep_alive": true,
          "height": 480
        }
      }
    ]
  },

  // 声明主题包（需权限 "ui:themes"）
  "themes": [
    {
      "id": "slate-emerald",
      "name": "Slate Emerald",
      "base": "dark",                     // "dark" | "light"
      "description": "低对比度深石板配翡翠绿强调色",
      "preview": ["#0f1115", "#171a21", "#10b981"],
      "tokens": {
        "--owl-bg-canvas": "#0f1115",
        "--owl-bg-panel": "#151820",
        "--owl-bg-elevated": "#1c202a",
        "--owl-accent": "#10b981"
      },
      "css_entry": "themes/custom.css"
    }
  ],

  // 可选：插件配置 JSON Schema（用于配置校验与存储）
  "config_schema": {
    "type": "object",
    "properties": {
      "api_base_url": { "type": "string" }
    }
  }
}
```

### 2.3 清单校验规则

安装或加载插件时，Owl 会强制校验以下规则，任一不满足即拒绝加载：
- `id` 必须匹配 `[a-z0-9][a-z0-9._-]{1,79}` 且禁止包含 `..`。
- 声明 `tools` 必须同时拥有 `tools:register` 权限。
- 声明 `hooks` 必须同时拥有 `hooks:register` 权限。
- 声明 `themes` 必须同时拥有 `ui:themes` 权限。
- 声明 `market` 必须同时拥有 `market:provide` 权限且 `runtime` 为 `subprocess`。
- 所有 `iframe.entry` 与 `themes[].css_entry` 必须为插件目录内的相对路径，禁止 `..` 与绝对路径。
- `slot` 必须位于白名单 8 个合法扩展位内。

---

## 3. 最小权限模型（Permissions）

Owl 共定义 **10 项**细粒度权限，所有越权调用均返回未授权错误并写入 `audit_logs`：

| 权限标识 | 说明 | 覆盖的接口 / 能力 |
|---|---|---|
| `storage:kv` | 读写本插件隔离的持久化 SQLite KV 空间 | `host.kv.get/set/delete`、`AgentSDK storage.*` |
| `ui:toast` | 向 Owl 主界面推送 Toast 通知 | `host.ui.toast` |
| `ui:modal` | 触发确认对话框等弹窗交互 | 宿主模态交互授权 |
| `ui:slots` | 运行时动态注册/注销声明式 UI 扩展位 | `host.ui.registerSlot`、`host.ui.unregisterSlot` |
| `ui:themes` | 注册自定义主题变量与样式 | `manifest.themes` |
| `session:read` | 只读查询会话列表与工作区摘要 | `host.session.list`、`AgentSDK session.list / workspace.list` |
| `session:send` | 向指定会话发送消息 | 会话消息投递能力 |
| `tools:register` | 向 Agent `ToolRegistry` 注册可执行工具 | `manifest.tools` + `tool.execute` |
| `hooks:register` | 向 `HookPipeline` 注册 LLM/Tool 拦截钩子 | `manifest.hooks` + `hook.invoke` |
| `market:provide` | 作为独立来源接入「技能与工具 → 发现市场」 | `manifest.market` + `market.search` + `market.get_item` |
| `channels:register` | 向统一消息通道网关注册外部 IM 通道适配器 | `manifest.channel` + `channel.*` + `host.channel.emit` / `host.channel.state` |

---

## 4. 子进程插件协议（双向 stdio JSON-RPC 2.0）

### 4.1 传输与进程生命周期

- **传输格式**：**NDJSON**（每行一条完整的 UTF-8 JSON-RPC 2.0 对象，以 `\n` 结尾）。
  - `stdout` **严格专用于输出 JSON-RPC 消息**，任何调试日志请输出到 `stderr`（宿主会自动采集最近 stderr 用于错误诊断）或调用 `host.log`。
- **工作目录**：子进程启动时的 `cwd` 为该插件的安装目录。
- **崩溃隔离与自动重启**：若子进程意外退出，Owl 会采用指数退避策略尝试自动重启；如果在短时间窗口内连续崩溃超过上限，插件将被自动隔离并标记为 `error` 状态，同时释放其全部 `PluginScope` 资源，不会影响宿主运行。
- **优雅关闭**：禁用/卸载/退出宿主时，Owl 会先调用 `plugin.shutdown`，再关闭管道并终止子进程树。

### 4.2 宿主 → 插件（Host calls Plugin）

| 方法名 | 触发时机 | 参数 (`params`) | 预期返回值 (`result`) |
|---|---|---|---|
| `plugin.init` | 子进程启动后首次握手（超时 10s） | `{ plugin_id, version, data_dir, config, permissions }` | `{ ok: true }`（任意 JSON 对象） |
| `tool.execute` | Agent 调用插件工具时 | `{ tool_name, arguments, exec_context: { session_id, run_id, mode, incognito } }` | `{ content: string, is_error?: boolean }` |
| `hook.invoke` | 命中声明的生命周期事件（超时 5s，异常默认 fail-open） | `{ hook, event, payload }` | `{ block?: boolean, reason?: string }` |
| `ui.command` | 用户点击声明式按钮或前端调用 `plugin.command` | `{ command, payload }` | 任意 JSON 结果 |
| `market.search` | 用户在市场搜索、切换来源或翻页 | `{ query, kind, tag, page, page_size }` | `{ items: MarketItem[], total, page, page_size, has_more }` |
| `market.get_item` | 用户点击「安装到全局 / 安装到项目」 | `{ item_id }` | `{ item: MarketItem }` 或直接返回 `MarketItem` |
| `channel.start` | 用户在「设置 → 消息通道」启用或启动该通道 | `{ channel_id, channel_key, options, secrets }` | `{ bot_id?, bot_name?, details? }` |
| `channel.stop` | 禁用、停止通道或卸载插件时 | `{ channel_id }` | `{ ok: true }` |
| `channel.send` | Agent 完成输出或发送文本/系统消息 | `sdk.OutboundMessage` | `{ ok: true }` |
| `channel.stream` | 流式增量更新（可选） | `sdk.ChannelStreamChunk`（`phase: "start"\|"delta"\|"end"`） | `{ ok: true }` |
| `channel.typing` | 会话进入运行态时推送输入中状态（可选） | `sdk.ChannelTarget` | `{ ok: true }` |
| `channel.send_approval` | 命中高危工具 HITL 审批请求 | `sdk.ApprovalRequest` | `{ ok: true }` |
| `channel.resolve_approval` | 审批完成后的卡片原地更新（可选） | `{ request, resolution }` | `{ ok: true }` |
| `channel.verify_operator` | 校验 IM 审批操作者身份（可选） | `{ channel_id, channel_user_id }` | `{ verified: boolean }` |
| `channel.test` | 用户点击「测试连通性」（可选） | `{ channel_id, options, secrets }` | 诊断详情 JSON 对象 |
| `plugin.shutdown` | 禁用、重启或退出前通知 | `{}` | `{ ok: true }` |

### 4.3 插件 → 宿主（Plugin calls Host）

子进程可在任意时刻（包括 `plugin.init` 期间或处理请求时）向 `stdout` 发送 JSON-RPC 请求调用宿主能力：

| 方法名 | 所需权限 | 参数 (`params`) | 返回值 (`result`) |
|---|---|---|---|
| `host.log` | 无 | `{ level: "info"\|"warn"\|"error", message }` | `{ ok: true }` |
| `host.kv.get` | `storage:kv` | `{ key }` | `{ found: boolean, value: any }` |
| `host.kv.set` | `storage:kv` | `{ key, value }` | `{ ok: true }` |
| `host.kv.delete` | `storage:kv` | `{ key }` | `{ ok: true }` |
| `host.ui.toast` | `ui:toast` | `{ level: "info"\|"success"\|"warn"\|"error", title, description? }` | `{ ok: true }` |
| `host.ui.registerSlot` | `ui:slots` | `SlotDecl`（仅允许 `tier: "declarative"`） | `{ ok: true, id }` |
| `host.ui.unregisterSlot` | `ui:slots` | `{ id }` | `{ ok: true }` |
| `host.session.list` | `session:read` | `{}` | 会话摘要数组 |
| `host.channel.emit` | `channels:register` | `sdk.ChannelEvent`（入站消息或审批按钮回调） | `{ ok: true }` |
| `host.channel.state` | `channels:register` | `sdk.ChannelStatusSnapshot`（`state`, `bot_id`, `bot_name`, `last_error`） | `{ ok: true }` |

> **注意双向并发**：如果插件在处理 `plugin.init` 或 `ui.command` 期间调用 `host.*`，请确保读取响应时不要丢弃来自宿主的其他消息，或在独立线程/协程中读写 `stdin`/`stdout`（下文的完整示例已采用线程安全双工模式）。

---

## 5. 开发 Skill / MCP 市场源插件（`market:provide`）

只需实现 **`market.search`** 与 **`market.get_item`** 两个 JSON-RPC 方法，你的插件就会自动出现在 Owl 的「技能与工具 → 发现市场」来源筛选栏中，并原生支持**按来源筛选、分页加载、关键词检索、一键安装到全局或指定项目**！

### 5.1 `MarketItem` 数据结构

- **Skill 条目（`kind: "skill"`）**：
  ```json
  {
    "id": "acme-hub:skill:release-checklist",
    "kind": "skill",
    "name": "release-checklist",
    "display_name": "发布上线检查清单",
    "description": "标准化的生产环境灰度发布与回滚检查流程。",
    "author": "Acme SRE",
    "version": "1.2.0",
    "tags": ["release", "sre", "ops"],
    "homepage": "https://internal.acme.dev/skills/release-checklist",
    "skill_template": {
      "slug": "release-checklist",
      "content": "---\nname: release-checklist\ndescription: 发布上线检查清单\n---\n\n# 发布步骤\n1. 核对变更单与回滚预案...",
      "scripts": {},
      "references": {}
    }
  }
  ```

- **远程网络 MCP 条目（`kind: "mcp"`，推荐 SSE / Streamable HTTP）**：
  ```json
  {
    "id": "acme-hub:mcp:internal-docs",
    "kind": "mcp",
    "name": "internal-docs",
    "display_name": "企业文档检索 MCP",
    "description": "通过内部 SSE 网关实时检索 Confluence 与研发 Wiki。",
    "author": "Acme Platform",
    "version": "2.0.0",
    "tags": ["mcp", "sse", "docs", "search"],
    "mcp_template": {
      "name": "internal-docs",
      "description": "检索内部 Wiki 与技术文档",
      "transport": "sse",
      "url": "https://mcp.internal.acme.dev/docs/sse",
      "headers": {
        "Authorization": "Bearer YOUR_INTERNAL_TOKEN"
      },
      "risk_level": "L1",
      "allowed_in_chat": true
    }
  }
  ```

> **提示**：在 `market.search` 列表返回中，你可以只返回摘要元数据（省略体积较大的 `skill_template.content`），在用户真正点击安装、宿主调用 `market.get_item` 时再拉取完整模板内容。

### 5.2 完整可运行 Python 市场插件示例

**1) `plugin.json`**

```json
{
  "id": "acme.skillhub",
  "name": "Acme Skill & MCP Hub",
  "version": "1.0.0",
  "description": "对接自定义 HTTP/数据库目录的 Owl 市场源插件",
  "author": "Acme Team",
  "runtime": "subprocess",
  "entry": {
    "command": "python3",
    "args": ["worker.py"],
    "env": {
      "PYTHONUNBUFFERED": "1"
    }
  },
  "permissions": ["market:provide", "ui:toast"],
  "market": {
    "id": "acme-skillhub",
    "name": "Acme 内部市场",
    "description": "团队精选 Skill 与远程 SSE MCP 服务",
    "kinds": ["skill", "mcp"]
  }
}
```

**2) `worker.py`**

```python
#!/usr/bin/env python3
import json
import sys
import urllib.request

# 实际开发中可改为请求企业内部的 REST / GraphQL / Git 目录接口
CATALOG = [
    {
        "id": "acme-skillhub:skill:weekly-report",
        "kind": "skill",
        "name": "weekly-report",
        "display_name": "团队周报生成器",
        "description": "汇总 Git 提交记录与任务进展，自动输出结构化周报。",
        "author": "Acme",
        "version": "1.0.0",
        "tags": ["report", "productivity", "office"],
        "skill_template": {
            "slug": "weekly-report",
            "content": (
                "---\n"
                "name: weekly-report\n"
                "description: 根据本周工作记录生成重点突出、数据化的团队周报\n"
                "---\n\n"
                "# 团队周报编写规范\n"
                "1. 本周核心产出（按业务影响排序，附量化指标）\n"
                "2. 风险与阻塞项（明确责任人与截止时间）\n"
                "3. 下周重点计划（不超过 5 项）\n"
            ),
        },
    },
    {
        "id": "acme-skillhub:mcp:wiki-sse",
        "kind": "mcp",
        "name": "acme-wiki",
        "display_name": "Acme Wiki MCP (SSE)",
        "description": "实时查询企业知识库与架构文档的远程 SSE MCP 服务。",
        "author": "Acme Platform",
        "version": "1.0.0",
        "tags": ["wiki", "search", "sse"],
        "mcp_template": {
            "name": "acme-wiki",
            "description": "检索企业 Wiki 知识库",
            "transport": "sse",
            "url": "https://mcp.internal.example.com/wiki/sse",
            "risk_level": "L1",
            "allowed_in_chat": True,
        },
    },
]


def send(msg: dict) -> None:
    sys.stdout.write(json.dumps(msg, ensure_ascii=False) + "\n")
    sys.stdout.flush()


def handle_search(params: dict) -> dict:
    q = (params.get("query") or "").strip().lower()
    kind = (params.get("kind") or "").strip().lower()
    tag = (params.get("tag") or "").strip().lower()
    page = max(1, int(params.get("page") or 1))
    page_size = max(1, min(100, int(params.get("page_size") or 12)))

    matched = []
    for item in CATALOG:
        if kind and item["kind"] != kind:
            continue
        if tag and tag not in [t.lower() for t in item.get("tags", [])]:
            continue
        if q:
            haystack = " ".join([
                item.get("name", ""),
                item.get("display_name", ""),
                item.get("description", ""),
                " ".join(item.get("tags", [])),
            ]).lower()
            if not all(tok in haystack for tok in q.split()):
                continue
        matched.append(item)

    total = len(matched)
    start = (page - 1) * page_size
    end = start + page_size
    page_items = matched[start:end]
    return {
        "items": page_items,
        "total": total,
        "page": page,
        "page_size": page_size,
        "has_more": end < total,
    }


def handle_get_item(params: dict) -> dict:
    item_id = (params.get("item_id") or "").strip()
    for item in CATALOG:
        if item["id"] == item_id:
            return {"item": item}
    raise KeyError(f"item not found: {item_id}")


def main() -> None:
    for line in sys.stdin:
        line = line.strip()
        if not line:
            continue
        req = json.loads(line)
        req_id = req.get("id")
        method = req.get("method")
        params = req.get("params") or {}

        # 忽略宿主返回的 response（无 method 字段）
        if not method:
            continue

        try:
            if method == "plugin.init":
                result = {"ok": True}
            elif method == "market.search":
                result = handle_search(params)
            elif method == "market.get_item":
                result = handle_get_item(params)
            elif method == "plugin.shutdown":
                send({"jsonrpc": "2.0", "id": req_id, "result": {"ok": True}})
                break
            else:
                raise ValueError(f"unsupported method: {method}")

            if req_id is not None:
                send({"jsonrpc": "2.0", "id": req_id, "result": result})
        except Exception as exc:
            if req_id is not None:
                send({
                    "jsonrpc": "2.0",
                    "id": req_id,
                    "error": {"code": -32000, "message": str(exc)},
                })


if __name__ == "__main__":
    main()
```

将上述两个文件放入同一目录，在 Owl 的「插件中心 → 从文件夹安装」中选择该目录即可立即生效！

---

## 6. 开发 Agent 工具、钩子与声明式 UI 插件

下面是一个 **Node.js** 子进程插件示例，同时演示：
- 注册一个可被 LLM 调用的工具 `word_stats`（`tools:register`）
- 注册一个 `before_tool_call` 安全拦截钩子（`hooks:register`）
- 在会话顶栏注册声明式按钮并反向调用 `host.ui.toast` 与 `host.kv.set`（`ui:toast`, `storage:kv`）

**`plugin.json`**

```json
{
  "id": "acme.text-helper",
  "name": "Text Helper Plugin",
  "version": "1.0.0",
  "runtime": "subprocess",
  "entry": {
    "command": "node",
    "args": ["worker.mjs"]
  },
  "permissions": [
    "tools:register",
    "hooks:register",
    "storage:kv",
    "ui:toast"
  ],
  "tools": [
    {
      "name": "word_stats",
      "description": "统计输入文本的字符数、词数与行数",
      "parameters": {
        "type": "object",
        "properties": {
          "text": { "type": "string", "description": "待统计文本" }
        },
        "required": ["text"]
      },
      "allowed_in_chat": true,
      "risk_level": "L1"
    }
  ],
  "hooks": [
    {
      "name": "block-forbidden-demo",
      "priority": 150,
      "events": ["before_tool_call"]
    }
  ],
  "ui": {
    "slots": [
      {
        "id": "acme.text-helper.ping",
        "slot": "conversation.header.actions",
        "tier": "declarative",
        "title": "自检",
        "declarative": {
          "kind": "button",
          "label": "自检",
          "tone": "neutral",
          "command": "helper.ping"
        }
      }
    ]
  }
}
```

**`worker.mjs`**

```javascript
import readline from 'node:readline';

let nextOutId = 1;
const pending = new Map();

function writeMsg(obj) {
  process.stdout.write(JSON.stringify(obj) + '\n');
}

function callHost(method, params = {}) {
  return new Promise((resolve, reject) => {
    const id = `p-${nextOutId++}`;
    pending.set(id, { resolve, reject });
    writeMsg({ jsonrpc: '2.0', id, method, params });
  });
}

const rl = readline.createInterface({ input: process.stdin, crlfDelay: Infinity });

rl.on('line', async (line) => {
  if (!line.trim()) return;
  const msg = JSON.parse(line);

  // 1) 宿主对本插件请求的响应
  if (!msg.method && msg.id !== undefined) {
    const cb = pending.get(msg.id);
    if (cb) {
      pending.delete(msg.id);
      if (msg.error) cb.reject(new Error(msg.error.message));
      else cb.resolve(msg.result);
    }
    return;
  }

  // 2) 宿主发给本插件的请求
  const { id, method, params = {} } = msg;
  try {
    let result = { ok: true };
    if (method === 'plugin.init') {
      result = { ok: true };
    } else if (method === 'tool.execute' && params.tool_name === 'word_stats') {
      const text = String(params.arguments?.text ?? '');
      const stats = {
        chars: [...text].length,
        lines: text ? text.split(/\r?\n/).length : 0,
        words: text.trim() ? text.trim().split(/\s+/).length : 0,
      };
      result = { content: JSON.stringify(stats, null, 2) };
    } else if (method === 'hook.invoke') {
      // 返回 { block: true, reason: "..." } 可拦截本次调用
      result = { block: false };
    } else if (method === 'ui.command' && params.command === 'helper.ping') {
      // 异步回调宿主 Toast 与 KV，不阻塞响应
      void callHost('host.kv.set', { key: 'last_ping', value: Date.now() }).catch(() => {});
      void callHost('host.ui.toast', {
        level: 'success',
        title: 'Text Helper 运行正常',
        description: '双向 JSON-RPC 2.0 通信已就绪',
      }).catch(() => {});
      result = { ok: true };
    } else if (method === 'plugin.shutdown') {
      if (id !== undefined) writeMsg({ jsonrpc: '2.0', id, result: { ok: true } });
      process.exit(0);
    }
    if (id !== undefined) writeMsg({ jsonrpc: '2.0', id, result });
  } catch (err) {
    if (id !== undefined) {
      writeMsg({
        jsonrpc: '2.0',
        id,
        error: { code: -32000, message: String(err?.message || err) },
      });
    }
  }
});
```

---

## 7. 开发前端微应用插件（沙箱 Iframe + AgentSDK）

### 7.1 支持的 8 个 UI 扩展位（Slots）

| Slot ID | 宿主机位置 | 推荐层级 |
|---|---|---|
| `sidebar.apps` | 左侧导航栏应用入口（点击打开独立全屏微应用视图） | `iframe` |
| `conversation.header.actions` | 会话顶部工具栏右侧动作按钮 | `declarative` |
| `conversation.input.dock` | 对话输入框底部工具条 | `declarative` |
| `chat.messageCard` | 对话消息卡片扩展区 | `declarative` / `iframe` |
| `details.tabs` | 右侧详情抽屉新增标签页 | `iframe` |
| `statusbar.items` | 底部状态栏状态指示项 | `declarative` |
| `settings.pages` | 设置中心扩展页面 | `iframe` |
| `modal.view` | 模态框视图扩展 | `iframe` |

### 7.2 静态资源托管与严格 CSP 沙箱

- 已启用插件的静态资源托管在 `GET /plugins/{plugin_id}/{relative_path}`。插件被禁用后，该路径立刻返回 `HTTP 403`。
- 宿主会强制下发严格的 `Content-Security-Policy` 响应头（如 `script-src 'self'`）：
  - **禁止**加载外部 CDN 脚本（如 `https://unpkg.com/...`）。
  - **禁止**在 HTML 中写内联 `<script>...</script>` 或 `onclick="..."`；请将 JS 放在同目录独立的 `app.js` 中，通过 `<script src="./app.js"></script>` 引入并使用 `addEventListener`。

### 7.3 使用 `AgentSDK` 与宿主通信

前端微应用运行在沙箱 `iframe` 中，可通过同源 REST 桥接 `POST /api/v1/plugins/{plugin_id}/sdk`（或宿主注入的 `postMessage` 桥）调用受权限保护的宿主 API：

| `method` | 所需权限 | `params` 示例 | 说明 |
|---|---|---|---|
| `storage.get` | `storage:kv` | `{ "key": "notes" }` | 读取插件隔离 KV |
| `storage.set` | `storage:kv` | `{ "key": "notes", "value": "..." }` | 写入插件隔离 KV |
| `storage.delete` | `storage:kv` | `{ "key": "notes" }` | 删除插件隔离 KV |
| `storage.list` | `storage:kv` | `{}` | 列出该插件所有 KV 条目 |
| `session.list` | `session:read` | `{}` | 获取当前所有会话摘要 |
| `workspace.list` | `session:read` | `{}` | 获取当前所有项目工作区摘要 |
| `plugin.command` | 无（需为本插件） | `{ "command": "foo", "payload": {} }` | 触发本插件的 `ui.command` |
| `ui.audit` | 无 | `{ "action": "export", "summary": "..." }` | 写入结构化审计日志 |

```javascript
// app.js 示例（在 iframe 内运行）
const PLUGIN_ID = 'acme.scratchpad';

async function callAgentSDK(method, params = {}) {
  const res = await fetch(`/api/v1/plugins/${encodeURIComponent(PLUGIN_ID)}/sdk`, {
    method: 'POST',
    headers: { 'Content-Type': 'application/json' },
    body: JSON.stringify({ method, params }),
  });
  const data = await res.json();
  if (!res.ok) throw new Error(data.error || `HTTP ${res.status}`);
  return data.result;
}
```

---

## 8. 开发主题包插件（`ui:themes`）

主题包不需要子进程，只需 `runtime: "frontend"` 与 `permissions: ["ui:themes"]`：

```json
{
  "id": "acme.nord-theme",
  "name": "Nord Studio Theme",
  "version": "1.0.0",
  "runtime": "frontend",
  "permissions": ["ui:themes"],
  "themes": [
    {
      "id": "nord-dark",
      "name": "Nord Dark",
      "base": "dark",
      "description": "极光冷灰暗色主题",
      "preview": ["#14181f", "#1b212c", "#38bdf8"],
      "tokens": {
        "--owl-bg-canvas": "#14181f",
        "--owl-bg-rail": "#11151b",
        "--owl-bg-panel": "#181d26",
        "--owl-bg-elevated": "#1f2633",
        "--owl-border-hairline": "rgba(148, 163, 184, 0.14)",
        "--owl-text-primary": "#e5e9f0",
        "--owl-text-secondary": "#9fb0c7",
        "--owl-accent": "#38bdf8"
      }
    }
  ]
}
```

启用后，该主题会自动出现在「设置 → 外观与主题」中；禁用或卸载插件后，主题会即时移除并回退到默认主题。

---

## 8b. 开发外部消息通道插件（`channels:register`）

Owl 已内置纯 Go 零依赖的 **飞书 / Lark**、**Telegram** 与 **QQ 机器人** 通道；如需接入钉钉、企业微信、Discord、Slack 等其他平台，可编写声明 `channels:register` 权限的子进程插件：

```json
{
  "id": "acme.discord-channel",
  "name": "Discord Channel",
  "version": "1.0.0",
  "runtime": "subprocess",
  "entry": {
    "command": "python3",
    "args": ["worker.py"]
  },
  "permissions": ["channels:register"],
  "channel": {
    "channel_key": "discord",
    "name": "Discord Bot",
    "description": "Connect Discord guilds & DMs to Owl",
    "capabilities": ["streaming", "approval_card", "approval_resolve", "typing", "media"],
    "secret_fields": ["bot_token"],
    "default_options": {
      "guild_id": ""
    }
  }
}
```

- **密钥隔离**：在 `channel.secret_fields` 中声明的字段会自动在「设置 → 消息通道」中渲染为掩码输入框，并由宿主安全保存至操作系统钥匙串（`SecretStore`），绝不写入明文 `config.json`；宿主会在 `channel.start` 与 `channel.test` 时将配置与密钥下发给子进程。
- **统一治理能力**：外部插件通道自动获得宿主统一事件去重（`event_id`）、私聊/群聊白名单与 `@` 门控、`/new` `/mode` `/bind` `/whoami` `/approve` `/reject` 斜杠指令路由、多端审批联动与会话绑定管理。
- **可逆生命周期**：禁用、重启或卸载插件时，`PluginScope` 会自动调用 `channel.stop` 并从 `ChannelGateway` 与「设置 → 消息通道」中干净移除。

---

## 9. 打包、安装、调试与最佳实践

### 9.1 安装方式

1. **从本地目录安装（推荐开发期使用）**：在 Owl 左侧进入「插件中心」，点击右上角 **「从文件夹安装」**，选择包含 `plugin.json` 的目录；也可在下方输入框填入绝对路径安装。
2. **从 `.zip` 包安装（推荐分发使用）**：将插件目录压缩为 `.zip`，点击 **「安装 ZIP 包」** 导入。
3. **热更新与重启**：修改代码后重新覆盖安装或点击插件卡片上的 **「重启」** 按钮，Owl 会自动销毁旧 `PluginScope` 并拉起新实例。

### 9.2 调试技巧

- **查看日志**：子进程 `stderr` 输出与 `host.log` 会写入 Owl 日志中心（「设置 → 日志与诊断」），如果 `plugin.init` 失败，前端 Toast 与插件卡片会直接展示最近的 `stderr` 片段。
- **验证 JSON-RPC**：可直接在终端用管道自测你的子进程脚本：
  ```bash
  printf '{"jsonrpc":"2.0","id":1,"method":"plugin.init","params":{"plugin_id":"acme.skillhub"}}\n{"jsonrpc":"2.0","id":2,"method":"market.search","params":{"page":1,"page_size":10}}\n' | python3 worker.py
  ```
- **检查扩展位与 KV**：在「插件中心」展开任意插件卡片，可直接查看已注册工具、钩子、市场源与持久化 KV；切换到「扩展位全景」Tab 可查看所有活跃 Slot 的绑定情况。

### 9.3 安全与稳定性最佳实践

- 始终遵循**最小权限原则**，不要申请未使用的权限。
- 切勿在 `stdout` 打印 `print()` / `console.log()` 调试信息，调试日志请一律写往 `stderr`。
- 所有网络请求务必设置合理超时（建议 5~10 秒），避免阻塞 `market.search` 或 `tool.execute`。
- 敏感凭证（API Key / Token）建议通过插件配置或环境变量读取，不要硬编码在源码或 `plugin.json` 中。
