# Owl 项目交接文档（HANDOFF.md）

> **更新时间**：2026-12-20  
> **适用对象**：接手本项目的下一对话 / 研发会话  
> **项目仓库**：`/Users/wangqi/CodeProject/AIProject/Owl`（GitHub：`https://github.com/ijwstl/Owl.git`，分支 `main`，本地最新提交 `e827ae5`，领先 `origin/main` 2 个提交）  
> **工作区状态**：Phase 5A（`afd0177`）与 Phase 5B（`e827ae5`）已完成并提交至本地 `main`；`HANDOFF.md` 与 `.agents/` 保持本地未跟踪，**严禁提交 Git**  
> **开源协议**：Apache License 2.0  
> **支持平台**：macOS（主开发/验收环境，支持 `.app`/`.dmg` 安装包）、Windows（amd64 桌面 + NSIS `Setup.exe`/便携 `.zip` + 无头）、Linux（amd64 无头）

---

## 1. 当前所处阶段总览

项目严格按照 [PRD.md](PRD.md) 与 [DESIGN.md](DESIGN.md) 推进，完整迭代记录见 [PROGRESS.md](PROGRESS.md)：

| 阶段 | 状态 | 核心内容摘要 |
| :--- | :---: | :--- |
| **Phase 1：纯 Go 内核与桌面闭环** | ✅ 已完成 | Wails v3 桌面外壳、纯 Go SQLite（Append-only `session_events` + FTS5/BM25）、Multi-root Workspace、多会话并发、持久化挂起审批（默认/智能/全部允许）、子智能体（`research`/`worker`）、长耗时 Shell 后台化与回调、分级记忆工作台、shadcn/ui + AI Elements 前端与 i18n |
| **Phase 2：混合检索、MCP 与纯 `SKILL.md` 生态** | ✅ 已完成 | OpenAI / Anthropic / Gemini / Ollama 四协议适配器、Embedding 自动升级 BM25+向量 RRF 混合检索、作用域化（全局/项目）纯 `SKILL.md` 运行时、纯 Go MCP Client（`stdio` / Streamable HTTP / SSE）、可插拔开源市场、Gin `RouterGroup` 路由与动态系统提示词 |
| **Phase 2.5 – 2.6：桌面端深度打磨与全平台适配** | ✅ 已完成 | 定时任务引擎、用量统计面板、按模型上下文/思考强度/多模态探测、会话搜索与 Fork、堆叠审批弹窗与消息中心、长任务转后台 10s 倒计时、64KB 工具输出截断防线、多标签内置终端、Windows 全量纯 Go 适配 |
| **Phase 3（M3.1 – M3.4.1）：插件体系、三端 IM 通道、技能导入与「随时问」** | ✅ 已完成 | `005_plugins.sql` + `PluginScope` LIFO 回收、双向 stdio JSON-RPC 2.0 外部插件运行时、动态三层 UI 插槽与沙箱 `AgentSDK`、VS Code 风格主题工作室、`/rewind`、`/compact`、飞书/Telegram/QQ 三大纯 Go 内置通道、ZIP/GitHub 技能导入、`make-skill` 与 `skill_save`、「随时问」零入库侧边浮窗、[docs/PLUGIN_DEVELOPMENT.md](docs/PLUGIN_DEVELOPMENT.md) |
| **Phase 3（M3.4.2）：定时任务独立审批、Amber-Obsidian 视觉体系、打包流水线与双语文档** | ✅ 已完成 | `006_schedule_approval_policy.sql` 定时任务独立审批策略（默认 `allow_all` 与交互会话解耦）；Owl 专属 **Amber-Obsidian** 亮/暗双模语义配色（统一标签/批准/上下文/缓存色）；随时问加高+八向边缘缩放+默认左侧停靠；修复 WKWebView 折叠卡片悬浮抖动与 Skill ZIP/MD 拖入；修复 macOS 关闭主窗口后点 Dock 弹出托盘浮窗 Bug（`abe4cd1`）；macOS `.app`/`.dmg` 与 Windows NSIS/便携 `.zip` 打包流水线（`7bccbc3`）；重写中英文 README 并绘制 Excalidraw 后端架构图（`2017bde`） |
| **Phase 5A：可插拔 Agent Runtime（纯 ACP）** | ✅ 已完成 | 抽离 `sdk.AgentRuntime`（`OwlNativeRuntime` + 纯 Go `ACPAgentRuntime`），内置 Claude Code / Codex / Gemini CLI / DeepSeek Harness (`dsh --profile acp`) 预设，支持 Multi-root `additionalDirectories` 协商/只读守卫、审批桥接与设置页探活（`afd0177`） |
| **Phase 5B：统一用户身份层 + 局域网多 Owl 群聊（Host 模式）** | ✅ 已完成 | 补齐 `users` 表与 `UserSession`/`IdentityTokenVerifier`（User vs Peer 分离）；Host-Spoke WebSocket RoomHub、依附 Project（1 群:1 本地项目）独立持久化 `lan_group` 会话（解散保留历史）、Zero RCE 边界、视角投影、`@` 门控、`max_auto_hops` 熔断、三档策略与群聊/草稿确认 UI（`e827ae5`） |
| **Phase 5C & Phase 4：注册中心/中继与企业认证白标** | 🎯 **下一会话优先落地** | `cmd/owl-registry` 在线通讯录按人/部门拉群、`cmd/owl-relay` 按需独立中继；`AuthProvider`（OIDC/LDAP）、企业动态 `CredentialResolver`、`brand.config.json` 锁定样板与更多外置 IM 通道插件 |

---

## 2. 本机工具链、构建基准与标准验证命令

> **注意**：在本机 macOS 非交互 Shell 中，`PATH` 可能不含 Homebrew / fnm，建议显式使用以下路径：
> * **Go**：`/opt/homebrew/bin/go`（Go 1.26）
> * **Node / npm**：`/opt/homebrew/bin/fnm exec --using=default npm`（Node 26）
> * **沙箱提示**：在 Agent 沙箱内，Go 模块缓存（`/Users/wangqi/DevTools/go-mod/pkg/mod`）、`git commit`（`.git/index.lock`）及 macOS `iconutil`/`hdiutil` 可能需要绕过沙箱运行。

### 常用验证、编译与打包命令（与 [Makefile](Makefile) 一致）

```bash
# 1. 前端 TypeScript 校验 + Vite 打包（输出到 frontend/dist 供 Go embed）
/opt/homebrew/bin/fnm exec --using=default npm --prefix frontend run build

# 2. UI 红线检查（严禁 purple/indigo/violet、原生 <select>、原生日期时间输入框）
! grep -rnE 'purple|indigo|violet|<select[ >]|type="(date|datetime-local|time)"' frontend/src/

# 3. 三平台静态检查（核心包必须 100% CGO_ENABLED=0；macOS 桌面构建带 private_mac_apis）
/opt/homebrew/bin/go vet -tags "nomsgpack private_mac_apis" ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 /opt/homebrew/bin/go vet ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 /opt/homebrew/bin/go vet -tags headless ./cmd/owl ./core/... ./pkg/... ./builtin/...

# 4. 全量纯 Go 单元测试（当前基准：29 个含测包全绿）
CGO_ENABLED=0 /opt/homebrew/bin/go test -count=1 ./core/... ./pkg/... ./builtin/...

# 5. 并发竞态检测（核心并发与通道包零竞态）
/opt/homebrew/bin/go test -count=1 -race \
  ./core/agent/... ./core/approval/... ./core/jobs/... ./core/session/... \
  ./core/subagent/... ./core/channel/... ./core/schedule/... \
  ./core/terminal/... ./core/plugin/... ./core/market/... \
  ./core/mcp/... ./core/skill/... ./core/kernel/...

# 6. 原生安装包打包（日常调试直接 go build/run，发版再打包）
make package-macos      # 产出 dist/Owl.app 与 dist/Owl-<ver>-macos-<arch>.dmg（~12 MB）
make package-windows    # 产出 dist/Owl-<ver>-windows-amd64-portable.zip（装 makensis 后同时产 Setup.exe）
make package-all        # 同时构建 macOS + Windows 安装包
```

* **本地 Web 调试模式**：`make dev-web`（监听 `http://127.0.0.1:18420`）。
* **近期关键提交基线**：
  * `2017bde`：定时任务独立审批策略（`006`）、Amber-Obsidian 色彩体系、随时问八向缩放、Skill 拖放修复、后端架构 Excalidraw 图与中英文 README
  * `abe4cd1`：修复 macOS 关闭主窗口后点击 Dock 图标误弹出隐藏菜单栏托盘浮窗的问题
  * `7bccbc3`：新增 macOS `.app`/`.dmg` 与 Windows NSIS / 便携 `.zip` 安装包构建流水线

---

## 3. 代码目录地图

### 3.1 文档与架构图

* `PRD.md`（v0.5，含 §3.10 纯 ACP 与 §3.11 局域网群聊+统一用户身份）
* `DESIGN.md`（v1.2，含 §11 Phase 5A 纯 ACP 详细设计与 §12 Phase 5B/5C 局域网群聊/注册中心/统一用户表详细设计）
* `docs/PHASE5_IMPLEMENTATION_GUIDE.md`：**Phase 5 分步编码落地指南（下一会话核心执行手册）**
* `PROGRESS.md`、`Makefile`、`README.md`、`README.zh-CN.md`
* `docs/PLUGIN_DEVELOPMENT.md`：面向第三方/企业开发者的完整插件开发文档
* `docs/architecture/owl-backend-agent-architecture.{excalidraw,png}`：后端 Agent 完整架构图（已嵌入双语 README）

### 3.2 打包流水线（`packaging/`）

* `packaging/macos/Info.plist.tmpl`、`packaging/macos/package_dmg.sh`：生成合规 `Owl.app`（`sips` 缩放 1024px `iconset` → `AppIcon.icns`、`LSMinimumSystemVersion`）与拖拽式 `.dmg`
* `packaging/windows/make_ico.py`、`packaging/windows/installer.nsi`、`packaging/windows/package_win.sh`：生成多尺寸 `owl.ico`、NSIS `Setup.exe` 与便携 `.zip`

### 3.3 Go 后端与桌面外壳

* `cmd/owl/`
  * `main.go`：入口（含 `appVersion` 版本变量与 `ensureDarwinAppPATH()`，确保双击 `.app` 启动时也能找到 Homebrew/Node/CLI）
  * `run_wails.go`：Wails v3 桌面窗体、独立 `38px` macOS 标题栏、原生文件/目录/保存对话框、原生拖放（`EnableFileDrop` + `/wails/runtime.js`）、透明圆角系统托盘浮窗（`TrayPopoverView`）、`ApplicationShouldHandleReopen` 钩子防止 Dock 重开误显 `trayWin`
  * `devtools_darwin.go` / `devtools_other.go`、`run_headless.go` / `web.go`
* `pkg/sdk/`（零内部依赖对外稳定契约）
  * `interfaces.go`：含 `AuthProvider`、`CredentialResolver`、`ModelProvider`、`ChannelAdapter` 及 7 个渐进式可选通道接口（Phase 5A 将新增 `runtime.go`，5B 将扩展 `UserSession` 与 `IdentityTokenVerifier`）
  * `types.go`、`market.go`、`errors.go`
* `core/`（100% 严格 `CGO_ENABLED=0` 纯 Go，兼容 macOS / Linux / Windows）
  * `core/storage/`：纯 Go SQLite（`modernc.org/sqlite` WAL 单写池）、系统密钥链、本地审计与 **6 个有序迁移（`001`–`006`）**
  * `core/config/`：5 阶段加载管线、`atomic.Pointer` 热更新、按模型配置、通道配置、主题与脱敏/加密导入导出
  * `core/agent/`：OpenAI / Anthropic / Gemini / Ollama 四协议流式与多模态适配器、厂商思考强度适配与多模态主动探测
  * `core/session/`：Append-only 事件流、置顶、全文检索、`ForkSession` / `RewindToBeforeEvent`、`/compact`、`autotitle.go`、多会话并发 `Scheduler`/`Runner`（支持按次覆写审批策略）、`EventBus`
  * `core/schedule/`：纯 Go 定时任务引擎，支持独立于交互会话的每任务 `approval_policy`（默认 `allow_all` / `smart_deny` / `ask`）
  * `core/channel/`：统一多通道网关（私聊/群 `@` 门控、去重、路由缓存、400ms 节流流式、定向审批与原地回刷、斜杠指令）
  * `core/skill/`、`core/mcp/`、`core/plugin/`（含双向 `stdio` JSON-RPC 2.0 `jsonrpc.go` 与跨平台进程组 `proc_unix.go`/`proc_windows.go`）、`core/workspace/`、`core/terminal/`、`core/market/`、`core/jobs/`、`core/memory/`、`core/retrieval/`、`core/approval/`、`core/subagent/`、`core/hook/`、`core/tools/`、`core/logging/`
  * `core/kernel/`：微内核装配、Service 门面、Gin `RouterGroup` REST/SSE 路由、`file_preview.go`、`attachments.go`、`quick_ask.go`
* `builtin/`：`channel-desktop`、`channel-feishu`、`channel-telegram`、`channel-qq`、`market-default`

### 3.4 React / TypeScript 前端（`frontend/src/`）

* 入口与状态：[App.tsx](frontend/src/App.tsx)、[main.tsx](frontend/src/main.tsx)、[useOwlStore.ts](frontend/src/store/useOwlStore.ts)、[client.ts](frontend/src/api/client.ts)（含 `SSE_NAMED_EVENTS` 白名单）、[owl.ts](frontend/src/types/owl.ts)
* 国际化：[zh-CN.ts](frontend/src/i18n/locales/zh-CN.ts)、[en-US.ts](frontend/src/i18n/locales/en-US.ts)（当前 **1174 条键** 100% 对称，0 缺失）
* 视觉与主题：[index.css](frontend/src/index.css)、[tailwind.config.js](frontend/tailwind.config.js)、[themeEngine.ts](frontend/src/utils/themeEngine.ts)、[badge.tsx](frontend/src/components/ui/badge.tsx)（Amber-Obsidian 语义色彩体系）
* 关键组件与视图：`QuickAskPanel.tsx`（八向缩放+默认左侧停靠）、`ApprovalCard.tsx`、`StatusBar.tsx`、`ApprovalModePopover.tsx`、`ChatWorkspace.tsx`、`SkillsAndToolsView.tsx`、`SchedulesView.tsx`、`PluginsView.tsx`、`AnalyticsView.tsx`、`SettingsView.tsx`

---

## 4. 必须严格遵守的红线、架构约定与防回归坑点

1. **纯 Go 约束**：`core/...`、`pkg/...`、`builtin/...` 必须 100% 通过 `CGO_ENABLED=0`（含 Windows / Linux 交叉 `go vet`）；macOS 桌面端编译务必带 `-tags "nomsgpack private_mac_apis"`。
2. **视觉与组件铁律**：
   * 采用 Owl **Amber-Obsidian** 亮/暗语义配色体系，**严禁**出现任何 `purple` / `indigo` / `violet`；批准/成功/高缓存命中/低风险统一使用暖玉绿系、警示/中等占用用琥珀金系、拒绝/高危用朱砂红系。
   * 代码块、终端、工具 I/O、自定义 CSS 编辑器与 Diff 视图保持深炭黑背景（`#14161a`）。
   * **严禁**使用原生 `<select>` 与原生 `type="date|datetime-local|time"`，统一使用 `shadcn/ui` 的 `SimpleSelect` 与 `DatePicker` / `DateTimePicker`。
   * `index.css` 核心颜色变量使用空格分隔 RGB 三元组以支持 Tailwind 透明度修饰符。
3. **内置生态与临时能力产品约束**：
   * 内置 MCP 预置与内置市场 MCP **只允许远程网络服务（`sse` / `http`）**，严禁内置命令行 `stdio` MCP。
   * 内置办公 Skill 默认关闭，`make-skill` 默认开启，由 `.builtins_seeded.json` 管理，严禁复活已删技能。
   * **「随时问」零入库红线**：严禁写入 SQLite、`localStorage` 或 `EventBus`，严禁开启工具调用。
4. **文案与多语言铁律**：
   * 新增任何可见文本必须同步更新 `zh-CN.ts` 与 `en-US.ts` 并保持 100% 键对称；严禁向用户界面暴露 `L0-L3`、`P0-P4` 等内部工程术语。
5. **WKWebView、Git 与交互防回归**：
   * `.gitignore` 包含 `data/`，**切勿**在 `frontend/src/data/` 下创建源码文件。
   * 展开态思考/工具折叠卡片避免 `transform` 悬浮位移动画（WKWebView 会导致标题飘动裁剪）；对话框保持 `.owl-chat-column { contain: paint; clip-path: inset(0); }` 与 IME 组合输入保护。
   * 新增后端 SSE 事件类型时，**必须同步加入 `frontend/src/api/client.ts` 的 `SSE_NAMED_EVENTS` 白名单**。
   * `createSession` 按 `id` 去重防重；回撤会话事件流时务必重置 `sessionRunner.lastLLMSeenSeq = 0` 并更新 `sessions.head_event_id`。
6. **数据库与安全铁律**：
   * `session_events` 载荷列名为 **`payload_json`**，且 `event_type` 带有 SQLite `CHECK` 约束；禁止修改旧迁移（`001`–`008`），新迁移必须从 **`009_*.sql`** 递增。
   * 所有密钥与 Token（模型、通道、房间 `join_token`、企业登录 Token）仅允许落盘 OS Keychain（`SecretStore`），绝不写入配置文件或 API 明文响应。
   * `ResolveAttachmentFile` 与文件预览仅允许访问 `<DataDir>/attachments` 与已绑定工作区根目录。
   * `HANDOFF.md` 与本机 `.agents/` 技能目录**严禁提交至 Git 仓库**。

---

## 5. 下一会话接手建议步骤

1. 阅读本交接文档与 **[docs/PHASE5_IMPLEMENTATION_GUIDE.md](docs/PHASE5_IMPLEMENTATION_GUIDE.md)**（如需查协议细节，对照 [PRD.md §3.9–3.11](PRD.md) 与 [DESIGN.md §11–12](DESIGN.md)）。
2. 先运行一轮基线测试确认环境无误：
   ```bash
   CGO_ENABLED=0 /opt/homebrew/bin/go test -count=1 ./core/... ./pkg/... ./builtin/...
   ```
3. 与用户确认是否先提交本轮尚未 commit 的三份设计文档（`PRD.md`、`DESIGN.md`、`docs/PHASE5_IMPLEMENTATION_GUIDE.md`），随后严格按落地指南顺序推进：
   * **第一步：Phase 5A（可插拔 `AgentRuntime` + 纯 ACP 驱动）** — 先重构 `OwlNativeRuntime` 保零回归，再实现 `ACPAgentRuntime`（含 `additionalDirectories` 多根协商、只读守卫、审批桥接、4 大预设与 Mock ACP 端到端测试）；
   * **第二步：Phase 5B（统一 `users` 用户身份表 + 局域网多 Owl 群聊 Host 模式）** — User vs Peer 分离、Host-Spoke WebSocket、绑定 Project 独立会话、视角投影、`@` 门控、`max_auto_hops` 熔断与三档策略；
   * **第三步：Phase 5C（可选 `owl-registry` 注册中心与按需 `owl-relay` 中继）**。
