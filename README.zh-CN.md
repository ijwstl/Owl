<div align="center">

<img src="frontend/public/owl-icon.png" alt="Owl Logo" width="84" height="84" />

# Owl

**基于纯 Go 微内核构建的本地优先 AI Agent 桌面工作台 —— 集局域网多设备统一控制、可插拔纯 ACP 引擎、局域网多 Owl 协作群聊、多通道 IM 网关、渐进式 Skill 生态、MCP、无人值守定时任务与隔离插件运行时于一体。**

[English](README.md) · [简体中文](README.zh-CN.md)

[![License](https://img.shields.io/badge/License-Apache_2.0-c2410c.svg)](LICENSE)
[![Go](https://img.shields.io/badge/Go-1.26-1d4ed8.svg)](https://go.dev/)
[![Pure Go](https://img.shields.io/badge/Core-CGO__ENABLED%3D0-166534.svg)](#后端架构总览)
[![Wails v3](https://img.shields.io/badge/Desktop-Wails_v3-334155.svg)](https://v3.wails.io/)

</div>

---

## 核心特性与产品亮点

### 1. 100% 纯 Go 本地优先微内核
* **单二进制、零 CGO 核心**：核心模块（`core/...`、`pkg/...`、`builtin/...`）严格保持 `CGO_ENABLED=0`，一套代码支持 **macOS / Windows / Linux**（Wails v3 原生桌面端与纯 Go 无头 Web 模式）。
* **内置 SQLite + 混合检索**：基于 `modernc.org/sqlite`（WAL 单写池 + Append-only 事件溯源 + FTS5/BM25）；配置 Embedding 模型后自动升级为 **BM25 + 向量 RRF 融合检索**。
* **系统钥匙串凭据隔离**：模型 API Key 与 IM 通道密钥严格落盘 OS Keychain（`SecretStore`），绝不写入明文配置文件或 API 响应。

### 2. 多协议 AI 引擎与事件溯源工作台
* **四大原生协议 + 20+ 厂商预置**：原生支持 OpenAI Compatible、Anthropic、Google Gemini、Ollama；支持按模型配置任意整数上下文窗口、思考强度调节，以及截图粘贴/文件拖放多模态视觉理解。
* **完整会话操控能力**：支持**纯对话**与**多目录绑定项目任务**双模式（可平滑升级）、按会话与设备隔离的未发送输入框草稿、内置零配置免费联网搜索工具（AnySearch `web_search`）、会话置顶、呼吸状态灯、标题+正文全局检索（`Cmd/Ctrl+Shift+F`）、会话内搜索（`Cmd/Ctrl+F`）、会话分支 Fork、事务级 `/rewind` 撤回与 `/compact` 上下文压缩。
* **「随时问」临时侧边浮窗**：在对话区右键选中内容或任意位置呼出临时追问浮窗，支持 8 向自由拖拽缩放与左右停靠，采用独立于主会话/ACP 引擎的专属模型角色（`随时问模型 > 轻量辅助模型 > 主推理模型`），只读附带主对话上下文、纯文本零工具流式回答、严格零 SQLite 写入，关闭或切换主会话即刻销毁。
* **桌面端深度打磨**：左侧项目长按拖动排序、沉浸式 Native/ACP 会话引擎图标与品牌自适应切换器底色；右侧 VS Code 风格 4 分区可折叠拖拽「项目」面板（项目设置 / 文件目录 / Git & SVN 变更与提交 / 提交历史与 SVG Git Graph）、统一外框代码/Diff/图片/SVG/视频 `206 Range` 预览（支持 `Cmd/Ctrl+F` 页内搜索）、多标签内置 `@xterm/xterm` 真终端、macOS 菜单栏实时浮窗，以及专属 **Owl 琥珀-曜石（Amber-Obsidian）** 亮/暗双色视觉体系与主题工作室。

### 3. 四阶段工具权限门控与无人值守定时任务
* **精细化交互审批流**：按会话支持**默认确认 / 智能模式（自动放行常规文件编辑与只读安全 Shell）/ 全部允许**三种策略；审批单持久化入库、重启不丢，支持桌面端弹窗与 IM 消息卡片双向同步审批。
* **长耗时命令后台化与子智能体编排**：长耗时 Shell 超过阈值后提供 10 秒倒计时交互（立即转后台 / 延长等待 / 阻塞等待），完成后通过异步回调唤醒会话；支持 `research`（只读）与 `worker`（工作区执行）子智能体实时追踪。
* **独立权限定时任务引擎**：内置纯 Go Cron / 固定间隔 / 单次定时调度引擎（支持界面创建与 Agent 自主创建），支持**完全独立于会话的任务级权限策略**：
  * `allow_all`（默认 · 无人值守全自动）：夜间自动执行不卡审批，仍保留全局禁用 Shell 与受保护记忆红线；
  * `smart_deny`（安全自动 · 高危直接拒绝不阻塞）：自动放行常规工具与只读命令，遇到高危操作直接拒绝并反馈模型收尾，绝不死等审批；
  * `ask`（需人工审批）：按需挂起等待桌面端或飞书/Telegram 手机端确认。

### 4. 5 层动态提示词管线与分级记忆系统
* **每轮热装配（`P0–P4`）**：无需重启实时加载内核安全边界与运行态上下文（`P0`）、全局 `AGENTS.md`（`P1`）、项目 `AGENTS.md`/`CLAUDE.md` 与 `.owl/rules/*.md`（`P2`）、按 Token 预算裁剪的核心记忆 `MEMORY.md`（`P3`）与渐进式 Skill 摘要目录（`P4`），并在右侧面板实时透明检视每一层来源与 Token 占比。
* **受保护记忆工作台**：涵盖每日笔记、待审收件箱（`memory_propose`）与长期核心记忆，严禁工具直接覆写 `AGENTS.md`/`MEMORY.md`（`ErrProtectedMemoryFile`），并支持会话级隐身模式。

### 5. 纯 `SKILL.md` 生态、MCP 与零依赖内置 IM 通道
* **作用域化技能与便捷导入**：严格隔离全局与项目级 `SKILL.md`，支持原生拖放上传 `.zip`/`.md`、GitHub URL 代理拉取（完整保留 `scripts/` 与 `references/`），内置默认启用的 `make-skill` 技能与 `skill_save` 工具。
* **纯 Go MCP 客户端与可插拔市场**：原生支持 `stdio` / Streamable HTTP / SSE 传输协议、标准 MCP JSON 批量导入及可插拔市场目录与版本溯源。
* **零新增依赖三大内置 IM 通道**：纯 Go 实现**飞书**（`pbbp2` WebSocket + CardKit 流式与交互审批卡片）、**Telegram**（自动注册\命令、长轮询、折叠思考块、InlineKeyboard 审批）与 **QQ 开放平台** WebSocket 网关，统一支持私聊/群 `@` 门控、斜杠命令与桌面侧边栏实时同步。

<p align="center">
  <img src="docs/screenshots/tg-chat.jpg" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
</p>


### 6. 统一插件架构
* 支持 `builtin`（内置）、`frontend`（纯前端/主题）与 `subprocess`（外部子进程）三种运行时，外部插件通过**纯 Go 双向 stdio JSON-RPC 2.0** 通信（单行上限 4 MB，独立进程组崩溃隔离）。
* 内置 **11 项最小权限模型**（含 `tools:register`、`hooks:register`、`market:provide`、`channels:register`、`ui:slots`、`ui:themes`）与严格 **LIFO `PluginScope`** 逆序回收机制，禁用、卸载或异常崩溃均零残留。

### 7. 可插拔 Agent 运行引擎（纯 ACP 标准协议）
* **执行引擎抽象（`sdk.AgentRuntime`）**：将 Owl 内置 ReAct 循环（`OwlNativeRuntime`）与外部 Coding Agent 统一抽象（配合 `sdk.CachedCapabilitiesProvider` 透传实时能力），共享会话调度、持久化事件流、审批状态机、定时任务、IM 通道与局域网群聊。
* **纯 ACP 协议（JSON-RPC 2.0 over stdio）**：内置 **Claude Code**（`claude-agent-acp`）、**Codex**（`codex-acp`）、**Gemini CLI**（`gemini --acp`）、**DeepSeek Harness**（`dsh --profile acp`）四大开箱预设，支持自定义任意 ACP 命令与设置页一键探活（自动发现能力、可用模型与原生斜杠指令）。

<p align="center">
  <img src="docs/screenshots/Agent-Runtime.png" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
</p>

* **完整协议能力与容错**：支持 ACP 模型动态切换（标准 `configOptions` 扁平/分组选项 + `session/set_config_option` 并兼容 `session/set_model`）、真实图片 `ContentBlock` 传递、流式 `tool_call_update` 参数/输出补全、ACP 原生 `/` 指令分组补全与透传、Owl `SKILL.md` 正文展开、按 `mcpCapabilities` 过滤与同步建连失败自动降级、多目录协商、观测态工具卡片及只读工作区写保护拦截。

### 8. 局域网多 Owl 联机群聊与统一用户身份
* **统一用户身份层（`users` 表）**：严格区分真实用户（`user_id`、`user_name`、`display_name`、`department`）与本机项目节点（`peer_id`、`@handle`、`project_name`），默认使用电脑登录名作为 `@handle` 并在入群握手期拦截重名冲突（`409 Conflict` 自动回滚），平滑支持未来接入企业 SSO / LDAP 与 `sdk.IdentityTokenVerifier` 令牌防冒名校验。
* **零部署 Host-Spoke 房间**：任一同事本机 Owl 内置纯 Go WebSocket RoomHub（`github.com/coder/websocket`），`join_token` 仅存系统钥匙串，提供权威单调 `seq` 定序、`client_msg_id` 幂等去重与 `last_seq` 断线补拉；每端固定绑定 **1 个本地项目** 对应独立持久化的 `lan_group` 会话，房间解散后切为只读归档、完整保留历史记录。
* **零远程执行（Zero RCE）与三档协同策略**：房间帧严格白名单反序列化，绝不暴露远程工具执行；内置视角投影、显式 `@handle` 门控、向人类汇报与 `@他人` 自动拆条防误唤醒、本机 ReAct/工具过程合并折叠（仅本机可见）、`max_auto_hops` 环路熔断、三档协同策略（`ask` / `smart_deny` / `allow_all`），以及群聊内随时切换运行引擎与模型并实时同步花名册。

### 9. 局域网多设备统一控制（一屏跨机操控）
* **单界面统管多台局域网电脑**：在左侧侧边栏按设备分组一屏展示「本机」与全部已配对局域网设备（macOS / Windows / Linux 无头服务），点击任意远端项目或会话即可无缝切换工作台上下文，统一操控远端机器上的项目文件、Git/SVN、内置终端、审批流及远端接入的 **Codex / Claude Code / Gemini CLI / DeepSeek Harness** 等 ACP 引擎。
* **零明文落盘与一键配对**：被控端局域网服务默认关闭，开启后（界面开关或 `--remote-enable --remote-port 18422`）自动生成仅存系统钥匙串的 Bearer 令牌与 `owl-host://` 一键配对串，支持随时重置令牌吊销旧连接；远端建项目内置跨平台远端目录浏览器（兼容 Unix 路径与 Windows 盘符）。
* **严格执行主机边界**：本地内核统一反向代理远端 REST/SSE 并通过单条 SSE 聚合跨机实时状态与审批提醒；远端失联（`unverifiable`）或鉴权失效（`refused`）时保留上次快照清晰提示，绝不静默回退到本机执行，并禁止嵌套多层代理环路。

---

## 后端架构总览

<p align="center">
  <img src="docs/architecture/owl-backend-agent-architecture.png" alt="Owl Pure-Go Backend Agent Architecture" width="100%" />
</p>

> 可编辑 Excalidraw 源文件：[docs/architecture/owl-backend-agent-architecture.excalidraw](docs/architecture/owl-backend-agent-architecture.excalidraw)

后端微内核由五大协同层组成：
1. **多入口汇聚（`core/kernel`、`core/hosts`、`core/channel`、`core/schedule`、`core/subagent`）**：桌面 HTTP/SSE、局域网多主机反向代理与跨机 SSE 转发、IM 机器人、定时任务与子智能体统一汇聚为 `session.SendMessageInput`（透传运行期 `ApprovalPolicyOverride` 与 `UnattendedDenyOnAsk`）。
2. **事件溯源 ReAct 核心循环（`core/session`、`core/agent`、`core/jobs`）**：单会话 FIFO 串行、跨会话并行且无空闲常驻协程，经 `BeforeLLMCall` / `AfterLLMCall` Hook 驱动四大模型协议流式输出并通过 `EventBus` 实时广播。
3. **5 层动态提示词加载管线（`core/memory`、`core/skill`、`core/retrieval`）**：每轮热读取 `P0–P4` 并记录溯源与 Token 估算，兼顾渐进式 Skill 按需披露与记忆写入红线保护。
4. **工具注册与 4 阶段权限门控（`core/tools`、`core/approval`）**：经过模式与作用域预检后，依次执行 `tool.EvaluateRisk()` → 全局 `shell_exec` 硬开关 → 可选企业策略扩展 → `风险等级 × 生效策略` 判定（区分交互会话与定时任务独立权限）。
5. **统一插件总线（`core/plugin`）**：`plugin.json` 校验与防 Zip-Slip 安装、双向 stdio JSON-RPC 2.0 通信、11 项权限门控的 `host.*` 回调以及基于 `PluginScope` 的 LIFO 逆序资源回收。

---

## 快速开始与开发指南

### 环境要求

* **Go** `1.26+`
* **Node.js** `20+` 及 `npm`

### 1. 安装前端依赖

```bash
npm --prefix frontend install
```

### 2. 本地运行

```bash
# 方式一：构建并启动 Wails v3 原生桌面端（macOS / Linux）
make build-desktop && ./bin/owl

# 方式二：以纯 Go 无头 / 本地浏览器模式启动（http://127.0.0.1:18420）
make dev-web

# 方式三：Linux 无头服务器开启局域网被控服务（启动后自动输出 owl-host:// 配对链接）
./bin/owl-linux-amd64 --web 127.0.0.1:18420 --remote-enable --remote-port 18422
```

### 3. 跨平台编译

```bash
# macOS / Linux 原生桌面端（macOS 自动附带 private_mac_apis 以启用真 DevTools 与透明托盘浮窗）
make build-desktop

# 当前平台纯 Go 无头 / Web 精简产物
make build-headless

# 交叉编译 Linux amd64 纯 Go 无头产物
CGO_ENABLED=0 GOOS=linux GOARCH=amd64 go build -tags "headless nomsgpack" -ldflags="-s -w" -o bin/owl-linux-amd64 ./cmd/owl

# 交叉编译 Windows amd64 桌面端（WebView2）与无头产物
make build-windows-desktop
make build-windows-headless
```

### 4. 打包正式安装程序（macOS `.dmg` 与 Windows `Setup.exe`）

日常开发调试直接运行 `make build-desktop && ./bin/owl` 或 `make dev-web` 即可；需要分发正式安装包时，一键输出至 `dist/`：

```bash
# macOS：生成 dist/Owl.app 与拖拽安装版 dist/Owl-<version>-macos-<arch>.dmg（纯系统原生工具，零第三方依赖）
make package-macos VERSION=0.1.0

# 可选：使用 Apple Developer ID 证书正式签名（默认 ad-hoc 签名）
APPLE_SIGN_IDENTITY="Developer ID Application: Your Name (TEAMID)" make package-macos VERSION=0.1.0

# Windows：生成双语安装向导 dist/Owl-<version>-windows-amd64-setup.exe（含 WebView2 检测、开始菜单/桌面快捷方式与卸载器）+ 便携版 .zip
# 在 macOS 上交叉生成 Setup.exe 仅需安装一次：brew install makensis
make package-windows VERSION=0.1.0
```

### 5. 测试与质量校验

```bash
# 前端 TypeScript 类型校验 + Vite 打包（产物内嵌到 Go embed）
make frontend

# 纯 Go 核心包静态分析
make vet

# 全量纯 Go 单元测试（严格 CGO_ENABLED=0）
make test

# 核心并发包竞态检测（-race）
make test-race
```

---

## 目录结构

```text
Owl/
├── cmd/owl/                # 桌面端（Wails v3）与无头/Web（--web / --remote-enable）启动入口
├── pkg/sdk/                # 零内部依赖的对外稳定扩展契约与 DTO
├── core/
│   ├── kernel/             # 微内核装配、Service 门面、Gin REST/SSE 路由与随时问接口
│   ├── hosts/              # 局域网多设备受控服务、Keychain 令牌/配对、反代、SSE 聚合与远端目录浏览
│   ├── runtime/            # 可插拔 AgentRuntime 注册表、OwlNativeRuntime 与纯 Go ACP 驱动
│   ├── lanroom/            # Host-Spoke WebSocket RoomHub、Peer 客户端、邀请码发现与群聊协调器
│   ├── session/            # Append-only 事件存储、多会话 Scheduler、Runtime Runner 与 /compact
│   ├── agent/              # OpenAI / Anthropic / Gemini / Ollama 流式与多模态适配器
│   ├── approval/           # 四阶段风险评估、持久化审批引擎与安全只读 Shell 识别
│   ├── memory/             # 5 层动态 PromptComposer（P0-P4）、待审收件箱与 MEMORY.md 管理
│   ├── retrieval/          # SQLite FTS5/BM25 + 纯 Go 向量 RRF 混合检索
│   ├── tools/              # 作用域化工具注册表、工作区文件工具、shell_exec 与内置 AnySearch web_search
│   ├── skill/              # 作用域化 SKILL.md 运行时、ZIP/GitHub 导入与内置 make-skill
│   ├── mcp/                # 纯 Go MCP 客户端（stdio / Streamable HTTP / SSE）与 JSON 导入
│   ├── channel/            # 统一多通道网关、黑白名单/@门控、流式节流与命令路由
│   ├── schedule/           # Cron / 固定间隔 / 单次定时调度引擎（支持独立权限策略）
│   ├── subagent/           # Research / Worker 子智能体编排与审批冒泡
│   ├── plugin/             # 插件管理器、LIFO PluginScope 与双向 stdio JSON-RPC 2.0 运行时
│   ├── jobs/               # 后台长耗时任务管理与异步回调唤醒
│   ├── terminal/           # 跨平台内置多标签 PTY 终端
│   ├── vcs/                # 纯 Go Git & SVN 版本控制集成（变更/暂存/提交/历史/Diff）
│   └── storage/            # 纯 Go SQLite WAL 引擎（001-010 迁移）与 OS Keychain 封装
├── builtin/                # 内置飞书、Telegram、QQ、局域网群聊、桌面渠道适配器与默认市场
├── frontend/               # React + TypeScript + Tailwind CSS + shadcn/ui 桌面前端
└── docs/                   # 架构图与插件开发文档
```

---

## 相关文档

* 产品需求文档：[PRD.md](PRD.md)
* 详细架构设计：[DESIGN.md](DESIGN.md)
* 研发迭代记录：[PROGRESS.md](PROGRESS.md)
* Phase 5 落地指南：[docs/PHASE5_IMPLEMENTATION_GUIDE.md](docs/PHASE5_IMPLEMENTATION_GUIDE.md)
* 第三方插件开发指南：[docs/PLUGIN_DEVELOPMENT.md](docs/PLUGIN_DEVELOPMENT.md)

---

## 开源协议

本项目基于 [Apache License 2.0](LICENSE) 开源。
