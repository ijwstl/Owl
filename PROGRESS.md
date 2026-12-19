# Owl 开发进度跟踪文档（PROGRESS.md）

> **项目**：Owl（开源企业级桌面 Agent 底座，Apache 2.0）  
> **参考文档**：[PRD.md](file:///Users/wangqi/CodeProject/AIProject/Owl/PRD.md)（v0.4） | [DESIGN.md](file:///Users/wangqi/CodeProject/AIProject/Owl/DESIGN.md)（v1.1）

---

## Phase 1：纯 Go 内核与桌面闭环（✅ 全部完成）

| 里程碑 | 状态 | 验收测试命令 | 备注 |
| :--- | :---: | :--- | :--- |
| **M1.1 底座脚手架、存储、配置与日志** | ✅ 已完成 | `CGO_ENABLED=0 go test -v ./core/storage/... ./core/config/... ./core/logging/...` | 8/8 测试通过，零第三方 C 依赖 |
| **M1.2 模型、钩子、分层提示词、记忆与工具** | ✅ 已完成 | `CGO_ENABLED=0 go test -v ./core/... ./pkg/... && CGO_ENABLED=0 go vet ./...` | 9 个包共 43/43 测试全绿，`go vet` 零告警 |
| **M1.3 事件流、并发调度、审批、子智能体与长任务回调** | ✅ 已完成 | `CGO_ENABLED=0 go test -count=1 ./core/... ./pkg/...` | 14 个核心包全绿，`-race` 零数据竞争 |
| **M1.4 Wails v3 桌面外壳与前端工作台** | ✅ 已完成 | `npm --prefix frontend run build && go build -ldflags="-s -w" ./cmd/owl` | Wails v3 原生二进制 **17MB**（< 20MB 红线），纯 Go 无头版 **13MB**（Linux amd64 **14MB**），前端 `tsc -b` 零错误 |
| **M1.5 端到端闭环验收** | ✅ 已完成 | `CGO_ENABLED=0 go test -count=1 ./core/... ./pkg/... ./builtin/...` | `TestKernelEndToEndM15` + 16 个 Go 包全绿，覆盖热更新、重启恢复、并发/子智能体/长任务回调、记忆收件箱、导出与 CSP 校验 |
| **M1.6 UI 精修、i18n、原生选目录、`/models` 自动拉取与上下文遥测** | ✅ 已完成 | `npm --prefix frontend run build && CGO_ENABLED=0 go test -count=1 ./core/... ./pkg/... ./builtin/... && go build -ldflags="-s -w" -o bin/owl ./cmd/owl` | 引入 `shadcn/ui` + 素雅 Zinc 配色（零紫渐变/零 `L1/L2/P0` 工程黑话）、Antigravity/Codex 布局与 3 档字号、中英 `i18n`、Finder 原生选目录、`/models` 自动发现、上下文占用/缓存命中/tok/s 实时监控；桌面端体积仍为 **17 MB** |

---

## 详细里程碑记录

### M1.1 底座脚手架、存储、配置与日志（✅ 2026-12-12 完成）

* **完成内容**：
  * 仓库基础：[go.mod](file:///Users/wangqi/CodeProject/AIProject/Owl/go.mod)、[LICENSE](file:///Users/wangqi/CodeProject/AIProject/Owl/LICENSE)（Apache 2.0）、[.gitignore](file:///Users/wangqi/CodeProject/AIProject/Owl/.gitignore)、[brand.config.json](file:///Users/wangqi/CodeProject/AIProject/Owl/brand.config.json)、[brand_embed.go](file:///Users/wangqi/CodeProject/AIProject/Owl/brand_embed.go)、[custom/README.md](file:///Users/wangqi/CodeProject/AIProject/Owl/custom/README.md)。
  * `pkg/sdk`：完整领域类型、错误定义与扩展接口（零内部依赖）。
  * `core/storage`：纯 Go SQLite（`modernc.org/sqlite` WAL 模式 + 单写入池 + 13 张表 DDL 迁移 + FTS5 触发器）、零依赖 RFC 9562 UUIDv7、品牌隔离系统密钥链（`zalando/go-keyring` + 单测内存替身 + 掩码）、本地 SQLite `LocalAuditSink`。
  * `core/config`：5 阶段加载管线（`BrandEmbedded → Env → LocalFile → NoopRemoteConfigLoader → LockPolicyEnforcer`）、`atomic.Pointer` 无锁实时热更新与订阅通知、配置脱敏/口令加密（Argon2id + AES-256-GCM）导出导入与 Diff 预览。
  * `core/logging`：纯 Go `log/slog` 20MB 滚动轮转与 gzip 归档、强脱敏 `RedactingHandler`、热切换 `LevelVar`、日志查看器检索与 `owl-diagnostics.zip` 诊断包导出。

---

### M1.2 模型、钩子、分层提示词、记忆与工具（✅ 2026-12-12 完成）

* **完成内容**：
  * `core/hook`（[pipeline.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/hook/pipeline.go)、[audit_hook.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/hook/audit_hook.go)）：按优先级排序的线程安全钩子管线、可逆 `DisposeFunc`、阻塞短路与脱敏 `AuditLifecycleHook`。
  * `core/agent`（[credentials.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/credentials.go)、[openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go)）：密钥链凭证解析器、OpenAI 兼容 SSE 流式客户端（支持 `reasoning_content`、多段 `tool_calls` 聚合、HTTP/SOCKS5 代理热切换、429/5xx 指数退避重试、总超时与首包 TTFT 看门狗、`ListModels`、`Embed`）。
  * `core/workspace`（[scope.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/workspace/scope.go)、[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/workspace/manager.go)）：Multi-root 工作区 CRUD、项目记忆开关与存储模式、防悬空软链接逃逸规范化、`AGENTS.md`/`MEMORY.md` 写保护判定。
  * `core/tools`（[registry.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/registry.go)、[diff.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/diff.go)、[fs_tools.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/fs_tools.go)、[shell_tool.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/shell_tool.go)）：纯 Go LCS Unified Diff 生成器、Chat/Task 工具过滤注册表、6 个内置文件工具与进程组隔离 `shell_exec`。
  * `core/retrieval`（[tokenizer.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/tokenizer.go)、[retriever.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/retriever.go)）：纯 Go CJK Bigram 分词与防注入 FTS5 查询、默认 BM25 + 内存向量缓存 RRF 混合检索、L2 每日笔记半衰期衰减。
  * `core/memory`（[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/memory/manager.go)、[prompt_composer.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/memory/prompt_composer.go)、[tools.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/memory/tools.go)）：文件原生分级记忆（全局/项目双模式隔离、四级实时开关 + 无痕模式、Staging Inbox 去重/冲突检测/硬 Token 预算、超期归档）、5 层热读提示词组装器 `PromptComposer` 与 `memory_search`/`memory_propose` 工具。

---

### M1.3 事件流、并发调度、审批、子智能体与长任务回调（✅ 2026-12-12 完成）

* **完成内容**：
  * `core/approval`（[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/approval/manager.go)）：L1/L2/L3 判定、会话 L2 授权持久化、原子条件更新防重、非桌面 IM 操作人身份强校验、子智能体审批冒泡与取消。
  * `core/jobs`（[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/jobs/manager.go)、[tools.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/jobs/tools.go)）：长耗时 `shell_exec` 自动后台化与完成回调、通用异步任务管理、重启孤儿进程检测、`job_status`/`job_kill` 内置工具。
  * `core/session`（[bus.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/bus.go)、[store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[export.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/export.go)、[scheduler.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/scheduler.go)、[runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)）：进程内 `EventBus`、Append-only `session_events`、标准 JSONL/Markdown 导出、多会话并行 `Scheduler`、ReAct 主循环、多工具批处理与无阻塞重启可恢复审批续跑、回调唤醒与子树级联取消。
  * `core/subagent`（[orchestrator.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/subagent/orchestrator.go)、[tool.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/subagent/tool.go)）：`research`/`worker` 角色模板、上下文隔离 Child Session、深度/并发限流、同步与异步回调执行、`spawn_subagent` 工具。
  * `core/channel`（[bindings.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/channel/bindings.go)、[commands.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/channel/commands.go)、[gateway.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/channel/gateway.go)）：渠道绑定、全渠道斜杠指令路由（`/new`、`/sessions`、`/switch`、`/bind`、`/export`、`/cancel`、`/status`、`/help`）、Desktop ↔ IM 双向实时同步与跨端审批身份校验。

---

### M1.4 & M1.5 桌面外壳、前端工作台与端到端闭环验收（✅ 2026-12-12 完成）

* **完成内容**：
  * `builtin/channel-desktop`（[adapter.go](file:///Users/wangqi/CodeProject/AIProject/Owl/builtin/channel-desktop/adapter.go)）：内置 `channel:desktop` 渠道适配器（仅依赖 `pkg/sdk`）。
  * `core/kernel`（[kernel.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/kernel.go)、[services.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services.go)、[api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)、[kernel_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/kernel_test.go)）：串联全量 14 个核心模块的纯 Go 微内核、9 个 Service 门面、`/api/v1/*` JSON REST + `/api/v1/events` SSE 实时流 + `/plugins/{id}/*` 严格 CSP 与防目录穿越静态中间件。
  * `cmd/owl`（[main.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/main.go)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[run_headless.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_headless.go)、[web.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/web.go)）+ [frontend_embed.go](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend_embed.go) + [Makefile](file:///Users/wangqi/CodeProject/AIProject/Owl/Makefile)：Wails v3.1.0 原生桌面应用（注册全部 9 个 Services、系统托盘与关窗隐藏后台常驻、嵌入式 React SPA、支持 `--web` 本地 Web 模式与 `-tags headless` 零 CGO 编译）。
  * `frontend/`（React + TypeScript + Vite + Tailwind CSS + Zustand）：
    * 三层 `SlotRegistry`（L1 原生 React / L2 声明式控件与卡片 / L3 Keep-Alive 沙箱 `<iframe>` + `window.AgentSDK` postMessage 桥接）；
    * 60fps `requestAnimationFrame` 流式合帧渲染、三栏工作台、Multi-root 工作区树、Diff/Shell 富审批卡片、斜杠指令补全、右侧可折叠面板（后台终端日志流 / System Prompt 白盒检查器 / 工作区设置）、记忆工作台（四级开关 + Markdown 编辑器 + Token 预算条 + Staging Inbox 收件箱）、设置与诊断中心（脱敏密钥模型配置 + 企业锁图标 + 实时热更新参数 + 脱敏/加密配置导入导出 + 结构化日志/审计查看器与一键诊断 zip）。
* **最终验证结果**：
  * `CGO_ENABLED=0 go test -count=1 ./core/... ./pkg/... ./builtin/...`：**16 个 Go 包全部 PASS**（含 `TestKernelEndToEndM15` 全流程端到端测试：实时热更新、Chat `/bind` 升级、并发会话与 `research` 子智能体、长耗时 Shell 自动后台化与完成回调唤醒、L2/L3 审批后**重启内核**恢复续跑、Staging Inbox 记忆采纳与无痕隔离、JSONL/Markdown/脱敏配置包/诊断 zip 导出、HTTP 403 锁定与插件严格 CSP 校验）。
  * `CGO_ENABLED=0 go vet ./core/... ./pkg/... ./builtin/...`：**零告警**。
  * `npm --prefix frontend run build`：`tsc -b` 零错误，`vite build` 918ms（JS 101KB gzip / CSS 7.2KB gzip）。
  * 二进制体积验证（均满足 **< 20MB** 红线）：
    * macOS Wails v3 原生桌面版（含嵌入前端）：**17 MB**
    * macOS 纯 Go 无头/Web 版（`CGO_ENABLED=0`）：**13 MB**
    * Linux amd64 纯 Go 无头/Web 版（交叉编译 `CGO_ENABLED=0`）：**14 MB**

---

### M1.6 UI 精修、多语言、原生目录选择器与上下文遥测（✅ 2026-12-13 完成）

* **后端增强**：
  * **默认上下文窗口与 UI 偏好热更新**（[core/config/types.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/config/types.go)）：新增 `default_max_context_tokens`（默认 `128000`）、`ui_language`（`zh-CN` / `en-US`）、`ui_font_scale`（`standard` / `large` / `xlarge`）。
  * **Prompt Cache 命中率与实时输出速度遥测**（[pkg/sdk/types.go](file:///Users/wangqi/CodeProject/AIProject/Owl/pkg/sdk/types.go)、[core/agent/openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go)、[core/session/stats.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/stats.go)、[core/session/runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)）：自动解析 OpenAI / DeepSeek / Anthropic 兼容 `cached_tokens` 字段，实时测算首包延迟（TTFT）与生成速率（`tok/s`），新增 `GET /api/v1/sessions/{id}/stats` 聚合上下文占用率、缓存命中率与吞吐指标。
  * **配置 API Key 自动拉取 `/models`**（[core/agent/openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go)、[core/kernel/services.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services.go)、[core/kernel/api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)）：新增 `POST /api/v1/models/fetch`（支持保存前即时探测）与 `GET /api/v1/models/providers/{id}/models`。
  * **原生系统目录选择器**（[cmd/owl/run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[cmd/owl/web.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/web.go)、[core/kernel/api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)）：桌面端直连 Wails v3 `app.Dialog.OpenFile().CanChooseDirectories(true).PromptForMultipleSelection()` 调起 macOS 访达 / Linux GTK 目录选择窗口，`--web` 模式同步提供 `osascript`/`zenity` 兜底，通过 `POST /api/v1/system/pick-directories` 暴露给前端。
* **前端重构**：
  * 引入 **`shadcn/ui`**（Radix Dialog / DropdownMenu / Switch / Tabs / Button / Input / Badge）全面精简弹窗、开关与表单代码（[frontend/src/components/ui/](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/button.tsx)）。
  * **素雅中性 Zinc / Obsidian 配色**：清零全部紫色/靛蓝渐变，保留黑底白字高对比主按钮与克制蓝色发送圆按钮（[frontend/src/index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)、[frontend/tailwind.config.js](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/tailwind.config.js)）。
  * **Antigravity / Codex 舒展比例与项目树侧边栏**：根字号升级为 `15px` 并支持实时三档缩放（标准 `15px` / 偏大 `16.5px` / 超大 `18px`）；保留左侧应用窄栏 + 底部状态栏，侧边栏重构为「`+ 新建对话` + `项目 → 缩进会话列表（右侧精简时间戳 16m/6d）` + `纯对话`」；居中 `820px` 阅读列 + 底部悬浮圆角输入框（[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[StatusBar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/StatusBar.tsx)）。
  * **全量 `i18n` 多语言 + 零工程黑话**：接入 `i18next` + `react-i18next`（[zh-CN.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/i18n/locales/zh-CN.ts)、[en-US.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/i18n/locales/en-US.ts)），全界面清除 `L0/L1/L2/L3`、`P0–P4` 字样，支持侧栏一键中英实时热切换。
* **验证结果**：
  * 静态审计：前端 `indigo|violet|purple` 命中 **0 条**；UI 可见文案 `L0-L3 / P0-P4` 命中 **0 条**。
  * 新增后端测试 `TestKernelTelemetryPickerAndModelsFetch`（[core/kernel/kernel_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/kernel_test.go)）与全部 16 个 Go 包 `CGO_ENABLED=0 go test` **全绿通过**。
  * `npm --prefix frontend run build`（`tsc -b && vite build`）**零错误**，1.10s 构建完成。
  * 二进制体积：Wails v3 桌面版 [bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) **17 MB**，无头版 [bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) **13 MB**。

---

### M1.7 验收反馈两轮精修（✅ 2026-12-13 完成）

* **第一轮修复**：
  * 会话内嵌提供商/模型分组切换弹层（[ModelSwitcherPopover.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ModelSwitcherPopover.tsx)），全量替换所有原生 `<select>` 为 `shadcn/ui` [SimpleSelect](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/select.tsx)，修复 `POST /api/v1/workspaces` 对象数组路径反序列化报错。
* **第二轮修复（7 项）**：
  1. **消息文本精确框选**：滚动容器与外围栏位统一 `select-none`，仅消息正文、代码块、思考内容与工具结果 `<pre>` 开启 `select-text cursor-text` 与柔和蓝色选区高亮（[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[MarkdownRenderer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/MarkdownRenderer.tsx)、[index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)）。
  2. **大模型自动生成会话标题**：首轮回复完成后异步优先调用 Light 模型（失败自动回退当前模型）生成简短标题，通过 `session.updated` SSE 实时刷新侧边栏与顶栏（[autotitle.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/autotitle.go)、[autotitle_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/autotitle_test.go)）。
  3. **会话级三种执行模式（默认 / 智能模式 / 全部允许）**：SQLite v2 迁移持久化 `sessions.approval_policy`（[002_session_approval_policy.sql](file:///Users/wangqi/CodeProject/AIProject/Owl/core/storage/migrations/002_session_approval_policy.sql)），后端审批引擎完整支持并保留企业锁、受保护记忆文件与强制审计（[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/approval/manager.go)、[policy_modes_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/approval/policy_modes_test.go)），前端输入框右下角新增模式切换弹层（[ApprovalModePopover.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ApprovalModePopover.tsx)）。
  4. **修复项目记忆配置更新报错**：`PATCH /api/v1/workspaces/{id}/memory` 支持部分字段合并并默认回填 `app_data`（[api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)、[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)）。
  5. **消除侧边栏项目/会话列表 Hover 抽动**：固定行高 `h-9` / `h-8` 并改为纯 `opacity` 过渡，彻底消除高度抖动（[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)）。
  6. **macOS 一体化无割裂窗口头**：启用 Wails v3 `MacTitleBarHiddenInset` + 亮/暗主题原生窗口背景同步（`POST /api/v1/system/theme`）+ 顶部红绿灯避让与 `--wails-draggable` 拖拽区（[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)）。
  7. **双层圆角对话框与 `+` 附件选择**：顶部上下文条展示绑定项目与已附加文件/目录标签，`+` 按钮专用于调起原生文件/文件夹选择器（`POST /api/v1/system/pick-files`），`/` 快捷指令仅在输入 `/` 时弹出（[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)）。
* **验证**：`npm --prefix frontend run build`（0 错误）、`CGO_ENABLED=0 go vet`（0 警告）、全部 16 个 Go 包 `go test -count=1` 全绿；[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) **17 MB**，[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) **13 MB**。

---

### M1.8 验收第三轮精修：统一独立标题栏、shadcn AI Elements、可拖拽栏宽与子智能体审批阻塞修复（✅ 2026-12-13 完成）

1. **macOS 独立一体化顶部标题栏**：取消内容内嵌避让，改为顶部独立 `38px` 主题色标题栏（居中显示 `Owl`，底色随亮/暗模式同步，配合 Wails v3 `InvisibleTitleBarHeight: 38` 实现全宽度原生流畅拖拽，红绿灯不再与侧边栏竖线重叠）（[App.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/App.tsx)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)）。
2. **引入 shadcn AI Elements 范式组件**（基于 `@radix-ui/react-collapsible`）：新增 [collapsible.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/collapsible.tsx)、[reasoning.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/reasoning.tsx)（流式思考自动展开、完成后自动折叠）、[tool.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/tool.tsx)（工具调用与结果合二为一）、[subagent-trace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/subagent-trace.tsx)（可展开/实时流式追踪子智能体完整推理与工具链路）与 [turn-events.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/turn-events.ts)，并添加对话区回到底部悬浮按钮。
3. **对话两侧边栏可拖拽调宽**：新增 [ResizeHandle.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ResizeHandle.tsx)，支持会话侧栏（`210px–440px`）与右侧后台任务/提示词栏（`290px–640px`）平滑拖动并持久化到 `localStorage`。
4. **侧边栏布局与语言入口收敛**：将主题切换与「设置」移至左侧窄栏底部且「设置」置于最底端，移除设置页外的语言切换快捷按钮（[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)）。
5. **消除单次问答重复消耗提示**：按 `run_id` 聚合多轮工具调用的输出统计，仅在单轮问答最终回复底部展示 1 条汇总消耗提示（[turn-events.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/turn-events.ts)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)）。
6. **移除标题旁「绑定项目」按钮**：去掉顶栏多余绑定按钮并去重输入框顶部路径重复展示（[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)）。
7. **修复子智能体审批阻塞导致主智能体提前继续**：`Orchestrator.spawnSync` 在子会话挂起 `waiting_approval` 时改为复用 `waitForChildTerminal` 等待用户审批并完成子智能体执行后再返回主智能体，同时子会话自动继承父会话执行模式（[orchestrator.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/subagent/orchestrator.go)、[subagent_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/subagent/subagent_test.go)）。
8. **子智能体完整执行流程可视化**：主对话中的子智能体卡片支持一键展开查看子会话的实时流式思考、工具入参/输出、审批状态与结果（[subagent-trace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/subagent-trace.tsx)、[useOwlStore.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/store/useOwlStore.ts)）。
* **验证**：`npm --prefix frontend run build`（1.04s 零错误）、`CGO_ENABLED=0 go vet`（零警告）、全部 16 个 Go 包 `go test -count=1` 全绿（含更新后的同步子智能体审批等待与恢复端到端测试）；[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) **17 MB**，[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) **13 MB**。

---

## Phase 2：混合检索、作用域化 MCP / 纯 `SKILL.md` 生态、开源市场与多协议模型（✅ 2026-12-13 完成）

### M2.1 纯 Go 自动升级混合检索（BM25 → BM25 + 向量 RRF）与多协议模型适配器

* **多协议原生模型适配**（[anthropic.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/anthropic.go)、[gemini.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/gemini.go)、[ollama.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/ollama.go)、[factory.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/factory.go)）：
  * 完整实现 **OpenAI 兼容**、**Anthropic Claude**（`x-api-key` + SSE `text`/`thinking`/`tool_use` + `cache_read_input_tokens`）、**Google Gemini**（`streamGenerateContent?alt=sse` + `functionCall` + `batchEmbedContents`）与 **Ollama 本地模型**（`/api/chat` NDJSON + `/api/embed` + 密钥可选），全协议支持保存前自动拉取模型列表（`FetchModelsForProtocol`）。
* **BM25 自动升级 RRF 混合检索**（[embedder.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/embedder.go)、[retriever.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/retriever.go)、[kernel.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/kernel.go)）：
  * 未配置 Embedding 模型时默认使用 SQLite FTS5（BM25）；配置 Embedding 角色后实时挂载 `EmbedFunc`，自动为新写入切片向量化并后台批量回填历史切片（`BackfillEmbeddings`），检索透明升级为 `BM25 + 纯 Go 内存常驻向量 Cosine + RRF + 时间衰减`（失败时优雅回退 BM25），新增 `GET /api/v1/retrieval/stats` 与 `POST /api/v1/retrieval/reindex`。

### M2.2 作用域化（全局 / 项目）纯 `SKILL.md` 运行时

* **纯 `SKILL.md` 解析与双作用域管理**（[parser.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/parser.go)、[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/manager.go)、[tool.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/tool.go)）：
  * 区分 **全局技能**（`<DataDir>/skills/<slug>/SKILL.md`）与 **项目技能**（`<DataDir>/workspaces/<id>/skills/`、`<ws>/.owl/skills/`，并兼容自动发现 `.agents/skills/` 与 `.claude/skills/`），同名项目技能优先覆盖全局技能，开关状态持久化于 `skill_states`（[003_phase2_extensions.sql](file:///Users/wangqi/CodeProject/AIProject/Owl/core/storage/migrations/003_phase2_extensions.sql)）。
  * 提示词组装（`PromptComposer` P4）仅渐进式注入已启用技能摘要，模型按需调用内置 `skill_read` 加载完整指令正文与 `scripts/`/`references/` 路径，脚本统一交由 Agent `shell_exec` 在常规审批策略下执行。

### M2.3 作用域化（全局 / 项目）MCP Client 与内置可插拔开源市场

* **纯 Go MCP Client**（[protocol.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/protocol.go)、[transport_stdio.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/transport_stdio.go)、[transport_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/transport_http.go)、[env_probe.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/env_probe.go)、[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/manager.go)）：
  * 原生支持 `stdio`（本地子进程）、`Streamable HTTP`（JSON/SSE + `Mcp-Session-Id`）与传统 `SSE`，内置 `node/npm/npx/python3/uv/uvx/git/docker` 本地环境探测。
  * 严格隔离 **全局 MCP** 与 **项目 MCP**（支持 SQLite `mcp_servers` 持久化与 `<ws>/.owl/mcp.json` 自动发现），通过升级后的 [tools/registry.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/registry.go)（`RegisterWithMeta` + `SchemasForSession`）确保项目 MCP 工具绝不泄漏至其他项目或纯对话，并完整接入审批流与 `AuditSink` 审计。
* **可插拔市场接口与默认开源市场**（[pkg/sdk/market.go](file:///Users/wangqi/CodeProject/AIProject/Owl/pkg/sdk/market.go)、[builtin/market-default/catalog.go](file:///Users/wangqi/CodeProject/AIProject/Owl/builtin/market-default/catalog.go)、[builtin/market-default/market.go](file:///Users/wangqi/CodeProject/AIProject/Owl/builtin/market-default/market.go)）：
  * 定义标准 `sdk.MarketProvider` 接口供企业替换私有认证市场；内置默认开源市场预置 5 个精选 `SKILL.md` 与 5 个常用 MCP 模板，支持多源自定义 HTTP JSON / Git Raw 索引，支持一键安装至 **全局** 或 **指定项目** 并立即生效。

### M2.4 前端一体化「技能与工具」中心与右侧「已激活能力」面板

* **左侧一级导航新增「技能与工具」**（与「记忆中心」同级，[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)、[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）：
  * 顶栏提供「全局配置 / 项目配置」作用域切换与本地运行时（`node`/`npx`/`uvx`/`python3`/`git`）就绪检测条，内部整合 **技能（在线 `SKILL.md` 编辑器）**、**MCP 服务（配置/测试/重连/展开工具）**、**工具清单（分类检索与开关）** 与 **发现与市场（多源管理与一键安装）** 四个子视图。
* **右侧详情面板新增「已激活能力」Tab**（[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)、`GET /api/v1/sessions/{id}/capabilities`）：
  * 实时呈现当前会话/项目下生效的全局与项目级技能、MCP 连接状态与工具数、可用工具列表，并在「提示词构成」中同步展示已注入的技能目录。
* **模型设置升级**（[ModelsSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/ModelsSettingsTab.tsx)）：解锁 Anthropic / Gemini / Ollama / OpenAI 兼容四协议自动拉取模型，新增混合检索实时索引进度与一键「重建向量索引」。

### Phase 2 整体验证结果

* 前端：`npm --prefix frontend run build`（`tsc -b && vite build`）**0 错误**（1.16s）；静态检查零紫色样式、零原生 `<select>`。
* 纯 Go 静态检查与全量测试：`CGO_ENABLED=0 go vet` **0 警告**；全部 **19 个 Go 包** `go test -count=1` 全绿（含 [protocols_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/protocols_test.go)、[hybrid_auto_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/hybrid_auto_test.go)、[skill_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/skill_test.go)、[mcp_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/mcp_test.go)、[market_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/builtin/market-default/market_test.go) 与端到端 [phase2_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/phase2_test.go)）。
* 单二进制体积（全部 `< 20 MB` 红线）：
  * macOS Wails v3 桌面版 [bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl)：**18 MB**
  * macOS 纯 Go 无头/Web 版 [bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless)：**14 MB**
  * Linux amd64 纯 Go 交叉编译版 [bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64)：**15 MB**

---

## Phase 2 验收迭代（Gin 路由重构、动态模式提示词与 10 项桌面端打磨）

* **后端重构为 Gin 模块化 `RouterGroup`**（[api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)、[routes_app.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_app.go)、[routes_workspaces.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_workspaces.go)、[routes_sessions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_sessions.go)、[routes_approvals_jobs.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_approvals_jobs.go)、[routes_memory.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_memory.go)、[routes_models.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_models.go)、[routes_diagnostics.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_diagnostics.go)、[routes_extensions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_extensions.go)）：
  * 将全部 `/api/v1/*` 接口迁移至 `github.com/gin-gonic/gin` 并按业务域拆分为独立 `RouterGroup` 文件，保留插件静态资源路径穿越防护与 SSE `/api/v1/events` 零回归；新增 `POST /api/v1/workspaces/:id/open-folder`（[services.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services.go) `WorkspaceService.OpenFolder`）。
* **动态系统提示词注入运行模式、目录边界与可用工具清单**（[prompt_composer.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/memory/prompt_composer.go)、[scheduler.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/scheduler.go)、[runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)）：
  * 每轮动态拼接当前会话模式（纯对话显式声明无工作区、无本地文件/Shell 工具且严禁派生 `worker` 子智能体；项目任务列出全部挂载目录读写权限）、执行审批模式与实时生效工具清单，同步反映在「提示词构成」面板中；新增 [memory_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/memory/memory_test.go) `TestPromptComposerDynamicModeAndTools`。
* **全新 Owl 软件图标落地**（[assets/owl-icon.png](file:///Users/wangqi/CodeProject/AIProject/Owl/assets/owl-icon.png)、[assets/owl-tray.png](file:///Users/wangqi/CodeProject/AIProject/Owl/assets/owl-tray.png)、[frontend/public/owl-icon.png](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/public/owl-icon.png)、[brand_embed.go](file:///Users/wangqi/CodeProject/AIProject/Owl/brand_embed.go)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)、[index.html](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/index.html)）：
  * 精裁无白边透明圆角 Squircle 图标，已统一嵌入 macOS/Linux Wails 应用图标、系统托盘图标、网页 Favicon 与左侧导航栏 Brand 图标。
* **空会话去重、侧边栏统一与项目右键菜单**（[useOwlStore.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/store/useOwlStore.ts)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)、[context-menu.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/context-menu.tsx)）：
  * 重复点击「新建对话」或项目 `+` 时若已存在未发言的空白会话则直接复用聚焦（含并发防重），避免刷出多余空会话；侧边栏「纯对话」精简为「对话」并去除多余前置图标与「项目」对齐；项目文件夹支持右键菜单（打开文件夹 / 新建项目任务 / 打开项目设置 / 删除项目）。
* **浅色模式深色代码与工具块、WebKit 划选修复、Tab 阴影层次与中文输入法回车防误发**（[MarkdownRenderer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/MarkdownRenderer.tsx)、[tool.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/tool.tsx)、[ApprovalCard.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ApprovalCard.tsx)、[DiffViewer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DiffViewer.tsx)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)、[index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)）：
  * Markdown 代码块、工具入参/输出、审批命令/Diff 与后台任务结果均统一采用深炭黑 `#14161a` 视觉容器，在浅色模式下层次分明；
  * 修复 WKWebView 划选文字溢出左右空白的根因（移除滚动祖先 `select-none`、为阅读列建立 `contain: paint; clip-path: inset(0)` 裁切边界、段落 `w-fit max-w-full` 与清爽蓝色 `::selection`）；
  * 为「技能与工具」顶部主 Tab、作用域切换与市场筛选 Tab 补充凹槽底色与选中浮起阴影；
  * 全面接入 macOS WKWebView IME 组合态保护（`onCompositionStart`/`onCompositionEnd` + `isComposing` + `keyCode === 229` + 120ms 防抖），彻底解决中文输入法选词按回车误发消息。
* **构建与测试验证**：19 个 Go 包 `CGO_ENABLED=0 go test -count=1` 全绿、`go vet` 0 警告、前端 `tsc -b && vite build` 0 错误；[Makefile](file:///Users/wangqi/CodeProject/AIProject/Owl/Makefile) 启用 `-tags nomsgpack` 后，[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) **23 MB**、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) **15 MB**、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64) **16 MB**。

---

## Phase 2.5 前置需求迭代（原生图标规范、定时任务引擎、用量统计与工作台体验增强）

* **macOS HIG 图标规范 + 纯黑白菜单栏模板图标与实时数据下拉菜单**（[assets/owl-icon.png](file:///Users/wangqi/CodeProject/AIProject/Owl/assets/owl-icon.png)、[assets/owl-tray.png](file:///Users/wangqi/CodeProject/AIProject/Owl/assets/owl-tray.png)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)）：
  * 依据 Apple macOS HIG 规范（824/1024 ≈ 80.47% 圆角方格占比 + 柔和 Dock 投影）重新生成 512×512 桌面图标，与原生 `.icns` 图标视觉大小完全对齐；
  * 菜单栏改为无文字标签的 44×44 @2x 纯黑白模板图标（`tray.SetTemplateIcon`，深/浅菜单栏自动反色），点击/右击即时刷新并展示 **今日/累计 Token 消耗**、**总会话 / 运行中 / 待审批数**、**已启用定时任务数** 以及快捷入口（打开 Owl / 新建对话 / 定时任务 / 用量统计 / 退出）。
* **纯 Go 定时任务引擎 + Agent 自主编排工具 + 一级导航页**（[004_schedules_pin_provenance.sql](file:///Users/wangqi/CodeProject/AIProject/Owl/core/storage/migrations/004_schedules_pin_provenance.sql)、[cron.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/schedule/cron.go)、[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/schedule/manager.go)、[tools.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/schedule/tools.go)、[services_schedules.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services_schedules.go)、[routes_schedules.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_schedules.go)、[SchedulesView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SchedulesView.tsx)）：
  * 纯 Go 支持 5 段标准 `cron`、固定间隔 `interval` 与单次定时 `once`，内置防重入执行保护、重启自动补算与运行历史记录；
  * 内置 4 个 Agent 工具（`schedule_create` / `schedule_list` / `schedule_update` / `schedule_delete`），支持用户手动配置或对话中让 Agent 自动创建管理；左侧 [AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx) 新增与「记忆中心」同级的「定时任务」入口。
* **内置模型与 Token 用量统计面板**（[services_analytics.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services_analytics.go)、[routes_analytics.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_analytics.go)、[AnalyticsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/AnalyticsView.tsx)）：
  * 基于 `session_events` 实时聚合今日 / 近 7 天 / 近 30 天 / 全部维度的总 Token、输入/输出拆分、缓存命中率、平均输出速率（tok/s）与首包延迟（TTFT），呈现每日堆叠趋势柱图、按模型排行表及按项目/纯对话分布。
* **记忆中心 Tab 由低到高重排**（[MemoryWorkbench.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/MemoryWorkbench.tsx)）：
  * 调整为严格从瞬态/低层级到持久/高层级：**每日笔记 → 待审收件箱 → 长期记忆 → 全局指令**，同步升级凹槽与选中浮起阴影样式。
* **市场已安装防重复锁定 + Skill/MCP 来源与版本溯源**（[parser.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/parser.go)、[skill/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/manager.go)、[mcp/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/manager.go)、[services_phase2.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services_phase2.go)、[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）：
  * 持久化记录每项 Skill（`skill_provenance` 表）与 MCP 服务（`mcp_servers` 溯源列）的 `source_id`、`source_item_id`、`version` 与 `installed_at`；
  * 同版本重复安装时后端返回 `HTTP 409`，市场页直接禁用安装按钮显示「已安装」，有新版本时切换为「更新至 vX」支持原地升级；已安装列表卡片清晰展示来源与版本徽章。
* **会话状态呼吸灯、置顶固定与全文内容检索**（[store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[routes_sessions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_sessions.go)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)、[index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)）：
  * 会话标题前增加呼吸光晕状态灯：运行中为绿色、待审批为黄色（联动实时待审批队列）、异常报错为红色；
  * 支持会话置顶固定（`PATCH /api/v1/sessions/:id/pin`，悬浮置顶按钮 + 右键菜单 + 数据库持久排序置顶）；
  * 搜索栏上移至「+ 新建对话」上方并支持跨标题与消息正文（`user_message` / `assistant_message`）的实时全文检索（`GET /api/v1/sessions/search?q=...`）及命中正文摘要展示。
* **构建与测试验证**：新增 [schedule_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/schedule/schedule_test.go) 与端到端 [pre_phase3_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/pre_phase3_test.go)，全部 **20 个 Go 包** `CGO_ENABLED=0 go test -count=1` 全绿、`go vet` 0 警告、前端 `tsc -b && vite build` 0 错误；三端二进制已重新编译（[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) **23 MB**、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) **15 MB**、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64) **16 MB**）。

---

## Phase 2.6 桌面端深度打磨与全平台工程化迭代（按模型配置、Windows 适配、文件内联预览与后台任务交互）

* **按模型粒度的上下文窗口、多模态主动探测与思考强度配置**（[pkg/sdk/types.go](file:///Users/wangqi/CodeProject/AIProject/Owl/pkg/sdk/types.go)、[core/config/types.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/config/types.go)、[model_capabilities.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/model_capabilities.go)、[openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go)、[anthropic.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/anthropic.go)、[gemini.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/gemini.go)、[ollama.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/ollama.go)、[ModelsSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/ModelsSettingsTab.tsx)）：
  * 重构模型配置体验（参考 QwenPaw），支持自动拉取提供商模型列表、按单个模型配置上下文窗口（取消 `4096` 整除限制，直接支持 `128000` / `200000` / `1000000` 等任意整数）、最大输出上限、思考/推理强度（`auto`/`off`/`low`/`medium`/`high` 贯通 OpenAI / Anthropic / Gemini / Ollama 四协议）以及一键实时多模态视觉能力探测（`POST /api/v1/models/probe`）；点击左下角「管理供应商」直达模型与提供商设置页。
* **会话工作台增强：快捷滚动轴、会话内/全局检索、分支 Fork、复制与右键重命名**（[ChatNavRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ChatNavRail.tsx)、[GlobalSearchModal.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/GlobalSearchModal.tsx)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[turn-events.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/turn-events.ts)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)、[core/session/store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[routes_sessions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_sessions.go)）：
  * 居中紧凑型用户输入快捷定位滚动轴，支持 `Cmd/Ctrl+F` 会话内关键词搜索高亮与 `Cmd/Ctrl+Shift+F` 跨会话全局搜索直达；
  * 后端实现事务级 `ForkSession`（`POST /api/v1/sessions/:id/fork`），每轮 AI 完整回复仅在最底部聚合页脚展示一次「复制」与「分叉（Fork）」按钮（不在中间工具调用轮次重复出现）；侧边栏会话右键菜单新增「重命名」；项目详情面板支持行内自定义项目名称与简介，并在每个已挂载目录行尾提供一键「打开所在文件夹」（`POST /api/v1/workspaces/:id/open-folder` 支持按 `path_id` 精准定位）。
* **工具调用大输出全链路截断保护与前端轻量预览**（[shell_tool.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/shell_tool.go)、[fs_tools.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/fs_tools.go)、[runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)、[tool.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/tool.tsx)）：
  * 后端将 `TruncateHeadTail` 升级为 UTF-8 字符边界安全（避免中文截断乱码并统计省略行数），为 `fs_search` 单行命中结果增加 400 字符预览上限，并在 `sessionRunner.executeApprovedTool` 落库前施加全局 64 KB 通用头尾截断防线（全面覆盖内置工具、MCP 与插件工具）；
  * 前端工具卡片实现展开时按需格式化，默认对超长入参/输出展示「头+尾」轻量摘要并显示体积/行数与一键复制按钮，支持按需「展开全部 / 收起预览」防止 DOM 卡顿。
* **右侧栏多标签页内置交互终端（支持多工作区目录选择与 Windows 中文编码防乱码）**（[core/terminal/](file:///Users/wangqi/CodeProject/AIProject/Owl/core/terminal/)、[routes_terminals.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_terminals.go)、[TerminalPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/TerminalPanel.tsx)、[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)）：
  * 纯 Go（`CGO_ENABLED=0`）实现多标签交互终端管理器：macOS/Linux 原生 `/dev/ptmx` PTY（带优雅管道降级），Windows 自动启用 `pwsh`/`powershell` UTF-8 代码页（`chcp 65001` + `Console::Input/OutputEncoding = UTF8`）并内置流式 UTF-8 跨分片边界缓冲 + GB18030/GBK 自动兜底解码（`StreamDecoder`），彻底消除 Windows 下 `ping`/`dir` 及中文路径乱码；
  * 右侧栏新增「终端」Tab（支持多子标签页并发开启、ANSI 彩色渲染、↑/↓ 历史、中文 IME 保护、`^C` 中断与清屏）；当项目挂载多个工作区目录时，新建终端自动弹出目录选择器供用户指定工作目录。
* **AI 回复内联文件预览与语言图标（类 Antigravity / Codex 体验）**（[file_preview.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview.go)、[file_preview_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview_test.go)、[routes_workspaces.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_workspaces.go)、[FileTypeIcon.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/FileTypeIcon.tsx)、[FilePreviewModal.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/FilePreviewModal.tsx)、[MarkdownRenderer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/MarkdownRenderer.tsx)、[tool.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/tool.tsx)）：
  * 新增 `GET /api/v1/workspaces/file-preview` 与 `POST /api/v1/workspaces/reveal-file`（严格校验工作区边界、支持 `file://` URI / 相对路径 / 文件名定位、行号范围 `#L10-L20` 解析、二进制与超大文件保护）；
  * AI 回复中的 `file://` 链接与源码/配置文件引用自动渲染为带彩色语言图标（Go、TS、React TSX、JS、JSON、SQL、YAML、Shell、MD 等）的可点击文件 Chip，工具卡片与 Diff 审批中的文件路径同样支持一键点击打开深炭黑 `#14161a` 行号代码预览窗，支持行高亮定位、复制路径/代码及系统文件管理器定位。
* **工具自动转后台时长配置 + 转入前 10 秒实时交互倒计时**（[core/jobs/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/jobs/manager.go)、[promote_prompt_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/jobs/promote_prompt_test.go)、[core/session/bus.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/bus.go)、[core/session/scheduler.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/scheduler.go)、[routes_approvals_jobs.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_approvals_jobs.go)、[NotificationCenterHost.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/NotificationCenterHost.tsx)、[RuntimeSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/RuntimeSettingsTab.tsx)）：
  * 运行时设置支持热修改「自动转后台阈值」（`shell_sync_wait_sec`，3–600s）；
  * 长耗时终端命令即将达到自动转后台阈值的前 10 秒通过 SSE（`session.job_promote_prompt`）在右下角弹出实时倒计时卡片，提供 **转入后台**（`promote_now`）、**延长等待 +30s**（`extend`，可连续多次延长）与 **阻塞等待**（`block_wait`）三项选择，倒计时结束未操作则自动转入后台执行。
* **后台任务实时状态、工具审批消息中心、导航栏拖拽排序与系统原生导出保存**（[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)、[NotificationCenterHost.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/NotificationCenterHost.tsx)、[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)、[StatusBar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/StatusBar.tsx)、[routes_app.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_app.go)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)）：
  * 后台任务启动/转后台时立即推送 `session.job_updated` 实时可见，修正终态状态灯颜色并锁定已完成任务的唤醒开关，支持任务列表与日志区上下拖拽调高，点击工具卡片或回调日志的 `#job_id` 精准定位对应任务；
  * 工具审批从聊天流迁移至右下角堆叠弹窗并配套右下角「消息中心」抽屉与状态栏铃铛角标，审批完成后自动消隐；
  * 左侧导航栏默认顺序调整为 **会话 → 定时任务 → 工具 → 记忆 → 插件**，支持长按拖拽自由排序，「统计」移动至底部深色模式与设置之间；
  * 所有导出入口（会话 JSONL/Markdown、配置快照、排障诊断包 `.zip`）接入系统原生「保存文件」对话框选择导出路径。
* **并发排队修复、流式输出防卡死与全量 Windows 跨平台适配**（[core/session/store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[core/session/runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)、[fork_and_projection_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/fork_and_projection_test.go)、[shell_proc_windows.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/shell_proc_windows.go)、[proc_windows.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/jobs/proc_windows.go)、[core/mcp/proc_windows.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/proc_windows.go)、[scope_windows.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/workspace/scope_windows.go)）：
  * 实现 `ProjectChatMessages` / `SanitizeMessagesForLLM`、唤醒队列合并与 `lastLLMSeenSeq` 去重，彻底修复多后台任务并发回调或流式中追问导致的 DeepSeek / OpenAI `400 insufficient tool messages following tool_calls message` 异常；
  * 修复 Markdown 流式解析潜在死循环并引入组件级 `React.memo`、`requestAnimationFrame` 增量合批与 O(1) Token 估算，消除长输出卡顿；
  * 按 Unix / Windows 拆分进程组控制、PowerShell 命令执行与系统对话框及路径规范化，实现 macOS / Linux / Windows 三端纯 Go 构建全覆盖。
* **构建与测试验证**：
  * 前端：`tsc -b && vite build` **0 错误**（1.22s），红线检查（零紫色类、零原生 `<select>`）通过。
  * 后端：`CGO_ENABLED=0 go vet`（macOS、`GOOS=windows GOARCH=amd64` 与 `GOOS=linux GOARCH=amd64`）**0 警告**；全部 **21 个 Go 包** `CGO_ENABLED=0 go test -count=1` 全绿；8 个核心并发包 `go test -race` 零竞态通过。
  * 五端二进制已重新编译更新：[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl)（24 MB）、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless)（15 MB）、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64)（16 MB）、[bin/owl-windows-amd64.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64.exe)（26 MB）、[bin/owl-windows-amd64-headless.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64-headless.exe)（16 MB）。

---

## Phase 3（M3.1 – M3.3）：统一插件体系落地（PluginScope、双向 JSON-RPC 2.0 运行时与动态三层 UI 插槽）

### M3.1 插件清单、权限模型、隔离存储与 `PluginScope` 可逆回收（`core/plugin/` + `005_plugins.sql`）

* **数据库迁移与隔离存储**（[005_plugins.sql](file:///Users/wangqi/CodeProject/AIProject/Owl/core/storage/migrations/005_plugins.sql)、[kv.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/kv.go)）：
  * 新增 `plugins` 表持久化记录已安装插件的清单、运行类型（`builtin` / `frontend` / `subprocess`）、权限声明、配置 JSON、启停状态与运行错误信息；全面激活 `plugin_kv` 表作为按 `plugin_id` 强隔离的插件持久化键值存储（卸载时自动彻底清理）。
* **清单校验与最小权限白名单**（[manifest.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/manifest.go)、[installer.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/installer.go)）：
  * 定义标准 `plugin.json` Schema，内置 8 项最小权限声明校验（`storage:kv`、`ui:toast`、`ui:modal`、`ui:slots`、`session:read`、`session:send`、`tools:register`、`hooks:register`），禁止路径穿越与未授权工具/钩子声明；
  * 支持从本地目录与 `.zip` 归档包热安装（内置 Zip-Slip 穿越拦截、文件数与 32 MB 体积防护）。
* **`PluginScope` 严格 LIFO 零残留回收**（[scope.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/scope.go)、[manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/manager.go)）：
  * 落地 `sdk.PluginScope`，插件注册的每一项 Agent `Tool`、`LifecycleHook`、动态/静态 UI Slot 与外部子进程句柄均绑定 `DisposeFunc`；停用、卸载、重启或连续崩溃隔离时按逆序一键回滚，确保前端与内核零残留。

### M3.2 外部子进程插件运行时（双向 stdio JSON-RPC 2.0 网关）

* **跨平台双向 JSON-RPC 2.0 引擎**（[jsonrpc.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/jsonrpc.go)、[bridges.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/bridges.go)、[proc_unix.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/proc_unix.go)、[proc_windows.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/proc_windows.go)）：
  * 纯 Go（`CGO_ENABLED=0`）全双工 NDJSON 通信：宿主调用插件 `plugin.init` / `plugin.ping` / `plugin.shutdown` / `tool.execute` / `hook.invoke` / `ui.command`；插件按权限白名单回调宿主 `host.kv.*`、`host.ui.toast`、`host.ui.registerSlot` / `unregisterSlot`、`host.session.list`、`host.log`，每次调用均校验权限并统一写入 `audit_logs`；
  * 内置子进程崩溃检测与指数退避自动重启（60 秒内超过 3 次自动隔离为 `error` 状态并释放 `PluginScope`），Unix/Windows 分别通过进程组 `SIGKILL` 与 `taskkill /T /F` 彻底回收子进程树。

### M3.3 全 App 动态三层 UI 插槽、`AgentSDK` 宿主网关与两大内置示例插件

* **受控静态资源与 REST/SSE 网关**（[routes_plugins.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_plugins.go)、[api_http.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/api_http.go)、[services.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services.go)、[bus.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/bus.go)）：
  * 暴露完整 `/api/v1/plugins/*` 生命周期、安装、命令触发、KV 检查与 `/api/v1/plugins/:id/sdk` 宿主审计网关；停用插件后 `/plugins/{id}/*` 静态资源立即返回 `403 Forbidden`；新增 `plugin.updated`、`plugin.toast`、`slots.updated` SSE 热同步事件。
* **前端三层动态挂载与升级版「统一插件中心」**（[registry.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/slots/registry.ts)、[SlotHost.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/slots/SlotHost.tsx)、[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)、[PluginsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/PluginsView.tsx)）：
  * `SlotRegistry.syncRemotePluginSlots` 实时同步服务端活跃插槽，支持 `sidebar.apps`、`details.tabs`（右侧栏动态 Keep-Alive 插件页签）、`conversation.header.actions` 与 `statusbar.items` 热挂载与停用瞬间清空；
  * `SandboxedIframeView` 在不开启 `allow-same-origin` 的纯不透明沙箱（`sandbox="allow-scripts allow-forms"` + `connect-src 'none'`）下运行插件页面，通过 `postMessage` 完整桥接 `AgentSDK.ui.*` / `AgentSDK.storage.*` / `AgentSDK.session.*` / `AgentSDK.plugin.command`；
  * 升级 [PluginsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/PluginsView.tsx) 为三页签「统一插件中心」（已安装插件管理 + 权限与 `plugin_kv` 实时检查 / 内置示例与本地目录·ZIP 安装 / UI 扩展位全景）。
* **两大一键体验示例插件**（[demos.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/demos.go)、[cmd/owl/main.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/main.go)）：
  1. **Scratchpad Micro-App（`demo.scratchpad-app`）**：纯前端沙箱微应用，同时挂载 `sidebar.apps` 与右侧 `details.tabs`，演示严格 CSP 下通过 `AgentSDK.storage` 读写 SQLite `plugin_kv` 及读取会话列表；
  2. **JSON-RPC Inspector（`demo.jsonrpc-inspector`）**：跨平台真实外部子进程插件（`--plugin-demo-inspector`），双向 JSON-RPC 2.0 动态注册 Agent 工具 `plugin_text_metrics`、生命周期 Hook、状态栏胶囊、会话顶栏自检按钮及右侧栏实时监控面板，停用/卸载一键全量回收。
* **Phase 3 整体验证结果**：
  * 新增 [plugin_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/plugin_test.go) 与端到端 [plugin_e2e_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/plugin_e2e_test.go)；
  * 前端：`tsc -b && vite build` **0 错误**（1.21s），视觉红线检查通过；
  * 后端：`CGO_ENABLED=0 go vet`（macOS / Windows / Linux）**0 警告**；全部 **22 个 Go 包** `CGO_ENABLED=0 go test -count=1` 全绿；9 个并发核心包 `go test -race` 零竞态通过；
  * 五端二进制已重新编译更新：[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl)（24 MB）、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless)（16 MB）、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64)（17 MB）、[bin/owl-windows-amd64.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64.exe)（26 MB）、[bin/owl-windows-amd64-headless.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64-headless.exe)（17 MB）。

### M3.3.5 VS Code 风格主题插件体系与桌面端体验精修

* **自定义 CSS 主题与主题插件体系**（[core/config/types.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/config/types.go)、[core/plugin/manifest.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/manifest.go)、[core/plugin/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/manager.go)、[core/plugin/demos.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/demos.go)、[routes_plugins.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_plugins.go)、[themeEngine.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/utils/themeEngine.ts)、[RuntimeSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/RuntimeSettingsTab.tsx)）：
  * 插件清单新增 `ui:themes` 权限与 `themes` 声明（支持 `--owl-*` 色彩变量表与自定义 `css_entry` 样式表），暴露 `GET /api/v1/plugins/themes`，内置第三款一键示例插件 **Studio Theme Pack（`demo.theme-pack`）**（含 `Nord Frost`、`Everforest Slate` 与 `Editorial Paper` 三款主题）；
  * 设置页新增「主题与自定义 CSS 工作室」，支持内置/插件主题卡片切换、可视化快捷调色板、实时预览自定义 CSS 覆盖以及一键导出标准 `plugin.json` 主题插件清单。
* **对话工作台精修：完成自动折叠过程 + 用户消息回撤（Rewind）**（[turn-events.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ai/turn-events.ts)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[core/session/store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[core/session/scheduler.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/scheduler.go)、[routes_sessions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_sessions.go)）：
  * 对话执行完毕后，多步中间过程（工具调用、子智能体、中间文本与审批记录）默认折叠为单条摘要胶囊，仅直接呈现最终回复消息（流式执行中或搜索命中时自动展开）；
  * 用户每条消息旁新增「撤回」按钮与确认浮窗，后端实现事务级 `RewindToBeforeEvent`（`POST /api/v1/sessions/:id/rewind`），自动中止活跃任务、清理关联审批并回滚 `head_event_id`，撤回后原消息自动填回输入框。
* **UI 一致性与终端/窗口细节修复**：
  * 统一技能与工具、记忆中心、插件中心三处顶栏 Tab 样式与尺寸（[MemoryWorkbench.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/MemoryWorkbench.tsx)、[PluginsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/PluginsView.tsx)）；
  * 修复内置终端 zsh/zle 2 字节 ESC 控制序列（`\x1b=` / `\x1b>`）导致的 `⊠=⊠>` 符号显示异常（[TerminalPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/TerminalPanel.tsx)）；
  * 顶部标题栏与底部状态栏空白区域双击支持非全屏窗口最大化/还原（`POST /api/v1/system/toggle-maximize` → Wails `ToggleMaximise()`）；
  * 补齐 `common.all` 等全量 i18n 键值（全库 816 条键 0 缺失）；大幅扩展设置页日志与审计中心展示区域高度与宽度（[DiagnosticsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/DiagnosticsTab.tsx)、[SettingsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SettingsView.tsx)）。
* **验证**：新增 `TestRewindToBeforeEvent_RestoresStateAndAcceptsNewMessages` 与 `TestThemePackPlugin_InstallLifecycleAndValidation`，前端构建 + 红线审计 + 816 条 i18n 完整性检查 + 全 22 个 Go 包单测 + 9 个核心并发包 `-race` 零竞态全通过，五端二进制同步更新。

### M3.3.6 生态扩展、多模态对话工作台与上下文压缩迭代（✅ 2026-12-19 完成）

* **技能与工具 / MCP / 市场体系升级**：
  * **标准 MCP JSON 一键导入**（[core/mcp/import.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/import.go)、[import_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/import_test.go)、[routes_extensions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_extensions.go)、[mcpJson.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/utils/mcpJson.ts)、[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）：新增 `POST /api/v1/mcp/import`，兼容 `mcpServers`、数组与单对象标准 JSON 格式，支持粘贴或上传 `.json` 文件、客户端实时解析预览与跳过/覆盖冲突策略。
  * **市场「安装到项目」显式选择目标项目**（[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）：点击「安装到项目」时弹出项目选择框，不再默认安装至第一个项目。
  * **可插拔市场聚合架构（`market:provide` + 来源筛选 + 分页）**（[pkg/sdk/market.go](file:///Users/wangqi/CodeProject/AIProject/Owl/pkg/sdk/market.go)、[core/market/registry.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/market/registry.go)、[registry_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/market/registry_test.go)、[core/plugin/manifest.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/manifest.go)、[core/plugin/bridges.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/bridges.go)、[routes_extensions.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_extensions.go)）：新增 `market:provide` 权限（权限总数 10 项）与子进程 JSON-RPC `market.search` / `market.get_item` 协议，提供 `GET /api/v1/market/search` 聚合分页检索与 `market.updated` SSE 热同步，前端市场支持按来源筛选与翻页浏览。
  * **全局 + 各项目折叠卡片布局（方案 A）**（[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）：移除右上角全局/项目总切换器，在「技能」与「MCP」各自页签内以折叠卡片直观展示全局与每个项目工作区的配置。
  * **移除内置示例插件 + 纯网络 MCP 预置 + 默认关闭的实用办公 Skill + 详尽插件开发文档**：
    * 新增 [docs/PLUGIN_DEVELOPMENT.md](file:///Users/wangqi/CodeProject/AIProject/Owl/docs/PLUGIN_DEVELOPMENT.md)，完整涵盖 `plugin.json` 规范、10 项权限、双向 JSON-RPC 2.0 协议、可运行 Python 市场源插件与 Node.js 工具/钩子/UI 插件示例、前端微应用 CSP/AgentSDK 及主题包指南；
    * 删除内置示例插件（移除 `core/plugin/demos.go`、`core/plugin/demo_market.go`、`cmd/owl/main.go` 示例 CLI 参数及插件中心示例页签），单测迁移为自包含测试夹具（[plugin_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/plugin/plugin_test.go)、[plugin_e2e_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/plugin_e2e_test.go)）；
    * 替换内置 MCP 预置与市场目录为纯远程网络服务（SSE / Streamable HTTP，**零 `stdio` 命令行 MCP**）：内置 Context7、Exa AI 搜索、Tavily、高德地图 (SSE)、Playwright 远程浏览器 (SSE)、DeepWiki、Jina Reader、Firecrawl、魔搭社区 ModelScope MCP（[core/mcp/builtins.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/mcp/builtins.go)、[catalog.go](file:///Users/wangqi/CodeProject/AIProject/Owl/builtin/market-default/catalog.go)），并在「添加 MCP 服务」弹窗提供热门网络 MCP 一键填充；
    * 首次启动预置实用办公 Skill：`ppt-creator`、`word-editor`、`excel-analyst`、`pdf-toolkit`（[core/skill/builtins.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/builtins.go)、[builtins_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/skill/builtins_test.go)），**默认开关全部为关闭（`enabled: false`）**。
* **模型提供商预置与内置思考强度控制**：
  * 新增 [providerPresets.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/utils/providerPresets.ts)（参考 QwenPaw），按「国内厂商 / 国际厂商 / 本地部署」分类内置 20 家厂商配置与推荐模型（含内置上下文窗口、视觉与思考强度默认值）；[ModelsSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/ModelsSettingsTab.tsx) 支持一键套用厂商预置并在推理模型卡片行内直接切换思考强度；
  * 扩展 [model_capabilities.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/model_capabilities.go) 与 [openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go) 按 `baseURL` 适配 DashScope/ModelScope（`enable_thinking` + `thinking_budget`）、智谱/火山方舟（`thinking: { type }`）与 OpenAI 兼容端点（`reasoning_effort`）。
* **对话工作台深度升级（自动标题、快捷补全、图片粘贴/文件拖放、多模态视觉与 `/compact`）**：
  * **首条用户输入即时异步 LLM 自动命名**（[autotitle.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/autotitle.go)、[autotitle_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/autotitle_test.go)）：用户输入首条消息即触发（`ThinkingEffort: "off"`，中文 ≤ 10 字），不阻塞主回复流。
  * **会话顶栏纯图标统一紧凑排布**（[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)）：右侧按钮统一为 `h-7 w-7` 紧凑图标钮（`gap-0.5`），消除图文混排。
  * **纯净附件/技能胶囊 + `/` 技能与指令补全 + `@` 项目文件补全 + 键盘随动滚动**（[messageRefs.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/utils/messageRefs.ts)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[file_preview.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview.go)、[runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)）：彻底消除用户气泡与导航中的原始 `[Attached File: ...]` 字样；修复 `/` 快捷指令响应解析与展示卡片；`/` 支持分组补全已激活 Skill 与系统指令并显式注入 `SKILL.md`；`@` 支持检索项目文件（`GET /api/v1/workspaces/:id/files`）；方向键上下切换时浮层自动 `scrollIntoView` 跟随。
  * **粘贴图片、拖放文件与全协议多模态视觉**（[attachments.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/attachments.go)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[runner.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/runner.go)、[openai.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/openai.go)、[anthropic.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/anthropic.go)、[gemini.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/gemini.go)、[ollama.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/agent/ollama.go)）：支持 `Cmd/Ctrl+V` 粘贴截图、Web/Wails 原生拖拽文件与文件夹（`EnableFileDrop` + `window.files_dropped` SSE）、图片缩略图与大图 Lightbox 预览，以及 OpenAI/Anthropic/Gemini/Ollama 四协议原图视觉传参。
  * **手动上下文压缩指令 `/compact`**（[compact.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/compact.go)、[compact_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/compact_test.go)、[store.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/store.go)、[stats.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/stats.go)、[export.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/export.go)、[commands.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/channel/commands.go)）：支持 `/compact [focus]` 零迁移持久化压缩检查点，自动投影为摘要前导并保留最近一轮完整上下文，即时刷新会话 Token 占用并在对话流呈现可折叠压缩摘要卡片。
* **验证**：前端 `tsc -b && vite build` 0 错误、视觉与 `<select>` 红线审计通过、中英 i18n 876/876 键 0 缺失、三平台 `CGO_ENABLED=0 go vet` 0 告警、全部 **24 个 Go 包**（23 个含测包）`CGO_ENABLED=0 go test -count=1` 全绿、全部并发核心包 `-race` 零竞态通过，五端二进制同步更新（[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) 24M、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) 16M、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64) 17M、[bin/owl-windows-amd64.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64.exe) 27M、[bin/owl-windows-amd64-headless.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64-headless.exe) 17M）。

### M3.3.7 桌面端动效、终端行内补全、多介质预览、托盘浮窗与数据一致性强化（✅ 2026-12-19 完成）

* **全局统一动效、亮色护眼高对比度与对话工作台精修**：
  * **全局动效 Token 与微交互**（[index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)、[App.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/App.tsx)、[AppRail.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/AppRail.tsx)、[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)、[dialog.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/dialog.tsx)、[popover.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/popover.tsx)、[dropdown-menu.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/dropdown-menu.tsx)、[context-menu.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/context-menu.tsx)、[select.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/select.tsx)）：建立全局统一缓动与时长 Token（支持 `prefers-reduced-motion`），为视图切换、左右侧栏展开收起及全部浮层/弹窗补齐顺滑过渡动效；移除左侧栏底部信号图标，并为左上角 Logo 增加连续 5 次点击触发原生 WebView DevTools（`POST /api/v1/system/open-devtools` → `mainWin.OpenDevTools()`，[kernel.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/kernel.go)、[routes_app.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_app.go)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)）。
  * **亮色模式护眼与文字对比度调优**（[index.css](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/index.css)、[themeEngine.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/utils/themeEngine.ts)、[badge.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/badge.tsx)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)）：采用更柔和的暖灰纸感底色并显著提升正文/次要文本对比度与边框层次；同步加深 AI 回复中内联文件芯片的蓝色背景与文字对比度（[MarkdownRenderer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/MarkdownRenderer.tsx)）。
  * **紧凑间距、长用户消息渐变折叠与撤回按钮下置**（[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[SessionSidebar.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/SessionSidebar.tsx)）：收紧对话流与侧边栏项目间距；将用户消息「撤回」按钮迁移至气泡右下角固定操作条；超长用户消息默认折叠并呈现下半部分柔和渐变半隐藏遮罩，点击渐变区或展开按钮即可完整展开/收起（搜索命中时自动展开）。
  * **`/compact` 执行态锁发与原生拖放修复**（[useOwlStore.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/store/useOwlStore.ts)、[ChatWorkspace.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/ChatWorkspace.tsx)、[bus.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/bus.go)、[scheduler.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/scheduler.go)、[compact.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/session/compact.go)、[client.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/api/client.ts)、[main.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/main.tsx)）：触发 `/compact` 时推送压缩状态事件，发送按钮切入加载态并禁用重复发消息直至压缩完成；接入 Wails v3 `/wails/runtime.js` 原生拖拽事件桥接，彻底修复本地文件拖入输入框失效问题。
* **VS Code 风格项目文件树、图片/视频多介质预览与 xterm 行内补全终端**：
  * **项目文件树与文字截断修复**（[WorkspaceFileTree.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/WorkspaceFileTree.tsx)、[DetailsPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/DetailsPanel.tsx)、[file_preview.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview.go)、[routes_workspaces.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_workspaces.go)）：右侧「项目目录」下半区升级为按需懒加载、支持搜索过滤的 VS Code 风格项目文件树（`GET /api/v1/workspaces/:id/tree`），同步修复 `leading-none` 导致的目录/文件名下半部分裁切问题。
  * **图片与视频文件原生预览**（[file_preview.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview.go)、[routes_workspaces.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_workspaces.go)、[FilePreviewModal.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/FilePreviewModal.tsx)、[FileTypeIcon.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/FileTypeIcon.tsx)、[MarkdownRenderer.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/MarkdownRenderer.tsx)）：扩展 `FilePreviewResult` 媒体类型识别并新增 `GET /api/v1/workspaces/file-raw`（基于 `http.ServeContent` 支持原生 `206 Partial Content` 视频拖拽流式加载）；预览窗支持栅格图片棋盘格底纹、适配/100%/缩放与分辨率显示、SVG 预览/源码切换，以及 HTML5 `<video>` 播放器（含时长/分辨率与异常兜底）。
  * **行内光标终端与真 Shell Tab 补全**（[TerminalPanel.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/TerminalPanel.tsx)、[core/terminal/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/terminal/manager.go)、[routes_terminals.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_terminals.go)）：接入 `@xterm/xterm` + `@xterm/addon-fit` 实现行内光标交互体验，并新增 `POST /api/v1/terminals/:id/complete` 支持命令与路径 Tab 补全。
* **macOS 菜单栏贴合圆角浮窗、表单组件统一与设置页精修**：
  * **Lemon 风格 macOS 菜单栏状态面板**（[TrayPopoverView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/TrayPopoverView.tsx)、[run_wails.go](file:///Users/wangqi/CodeProject/AIProject/Owl/cmd/owl/run_wails.go)、[services_analytics.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services_analytics.go)、[routes_app.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/routes_app.go)）：重构系统托盘为原生浮窗面板（支持概览/明细切页、实时用量统计与快捷入口）；通过 `WindowOffset(0)` + 显示后二次对齐消除与菜单栏之间的空隙，并结合 `MacBackdropTransparent` + 全透明窗口底色 + `CornerRadius: 14` 实现无白角真圆角矩形效果。
  * **组件一致性与页面层级清理**：新增基于 Radix Popover 的 `DatePicker` / `DateTimePicker`（[date-picker.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/components/ui/date-picker.tsx)），全面替换记忆中心（[MemoryWorkbench.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/MemoryWorkbench.tsx)）与定时任务（[SchedulesView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SchedulesView.tsx)）中的原生日期时间输入框；将「导入 MCP JSON」合并为「添加 MCP 服务」弹窗内双页签（[SkillsAndToolsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SkillsAndToolsView.tsx)）；重构模型供应商卡片头部为两行层级以防长名称挤压按钮换行（[ModelsSettingsTab.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/settings/ModelsSettingsTab.tsx)）；过滤设置侧栏中误显的原生元数据空项 `builtin.settings.core`（[SettingsView.tsx](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/views/SettingsView.tsx)）。
* **删除项目全链路数据一致性保障**：
  * **事务级数据库级联删除与运行态/缓存清理**（[core/workspace/manager.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/workspace/manager.go)、[core/kernel/services.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/services.go)、[core/tools/registry.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/tools/registry.go)、[core/retrieval/retriever.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/retrieval/retriever.go)、[useOwlStore.ts](file:///Users/wangqi/CodeProject/AIProject/Owl/frontend/src/store/useOwlStore.ts)）：修复 `sessions.workspace_id ON DELETE SET NULL` 导致的孤儿会话残留问题；删除项目时在单 SQLite 事务内彻底级联清理所属会话、子智能体会话、消息事件、审批、授权、后台任务、渠道绑定、定时任务与运行记录、记忆分片（含 FTS5 触发器同步）与候选、技能/工具状态覆盖及工作区目录/MCP 配置，同时自动中止活跃运行、断开工作区 MCP、关闭终端、驱逐内存检索/工具缓存、清理应用内部记忆与附件目录（绝不触碰用户本地磁盘文件），并推送 SSE 通知前端即时刷新与清理状态。
* **验证**：新增 `TestWorkspacePreviewFile_ImageVideoAndRangeStreaming`、`TestWorkspaceListDirectory` 与覆盖 18 张表的 `TestWorkspaceDelete_CascadesSessionsAndRelatedData`（[file_preview_test.go](file:///Users/wangqi/CodeProject/AIProject/Owl/core/kernel/file_preview_test.go)）；前端 `tsc -b && vite build` 0 错误（1.64s）、UI 红线审计（零紫色类/零原生 `<select>`/零原生日期时间框）通过、中英 i18n **928/928** 键 0 缺失；三平台 `CGO_ENABLED=0 go vet` + macOS `go vet ./cmd/...` 0 警告；全部 **24 个 Go 包**（23 个含测包）`CGO_ENABLED=0 go test -count=1` 全绿；15 个并发核心包 `go test -race` 零竞态通过；五端精简二进制已重新编译更新（[bin/owl](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl) 25M、[bin/owl-headless](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-headless) 16M、[bin/owl-linux-amd64](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-linux-amd64) 18M、[bin/owl-windows-amd64.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64.exe) 27M、[bin/owl-windows-amd64-headless.exe](file:///Users/wangqi/CodeProject/AIProject/Owl/bin/owl-windows-amd64-headless.exe) 18M）。

---

## 下一阶段预览（Phase 3.4 & Phase 4：飞书实时协同与企业认证白标）

* **M3.4 飞书 WebSocket 长连接双向协同通道插件**：复用 `core/channel/` 网关与斜杠指令，支持跨端实时流式同步与高危操作本机操作人强身份绑定审批卡片
* **Phase 4 企业 SSO / OIDC 认证与自定义 `CredentialResolver` 动态凭证代理**、`brand.config.json` 企业锁定交付样板
