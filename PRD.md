# Owl — 开源企业级桌面 Agent 需求与基础设计文档（v0.6）

> **项目名称**：Owl  
> **开源协议**：Apache License 2.0  
> **目标平台**：macOS / Windows / Linux（原生桌面端 + 纯 Go 无头/Web 模式）

---

# 第一部分：需求规格说明书（PRD）

## 1. 项目定位与目标

* **产品定位**：一款开源、轻量、高性能的桌面端 AI Agent 底座（对标 WorkBuddy 形态），采用 **“微内核 + 标准化扩展接口”** 设计。
* **核心受众**：
  * **个人/极客用户**：开箱即用，零冗余依赖，自由配置模型、工具与插件。
  * **团队/企业用户**：获取开源代码后，无需改动核心逻辑，通过**修改白标配置 + 接入内部认证/网关/凭证策略/市场插件 + 重新打包**，即可交付为企业内部专属办公助手。
* **核心工程红线**：
  * **轻量与流畅**：安装包体积控制在 **20MB 以内**，冷启动 **< 1s**，交互全程流畅无卡顿（**不硬性限制常驻内存**，允许对高频向量索引与常用插件视图做内存常驻/Keep-Alive 缓存，以内存换极速体验）。
  * **零重型运行时**：不内置 Chromium、Python 或 Node.js 运行时，高阶能力（如浏览器控制）按需以插件形式加载。
  * **纯 Go 内核与存储**：`core/`、`pkg/`、`builtin/` 及存储检索引擎零第三方 C 扩展依赖，独立编译与测试始终保持 `CGO_ENABLED=0`；桌面 GUI 壳基于 **Wails v3**，仅依赖操作系统原生 WebKit/GTK3，不引入额外 C 库。

---

## 2. 核心领域模型

### 2.1 工作区（Workspace）与「对话 / 任务」双模式

* **Workspace（项目/工作区）**：一个逻辑项目单元，可关联 **1 个或多个本地目录路径**（Multi-root Workspace），其下可挂载多个会话。
* **两种会话模式**：
  * **纯对话模式（Chat）**：不绑定任何 Workspace，聚焦问答、写作、记忆与知识库检索及无害只读查询；不挂载本地目录写工具与 Shell 工具。
  * **任务模式（Task）**：绑定一个 Workspace，开启完整工具链（工作区文件读写/Diff、代码与内容检索、Shell 执行、MCP/Skill 编排）。
  * **平滑升级**：允许在已有的「纯对话」会话中随时绑定一个 Workspace（UI 选择或指令 `/bind`），**就地升级为「任务」模式**，完整保留历史上下文。
* **多会话并发**：内核原生支持多个对话/任务并发执行（独立执行上下文与取消控制），桌面端与多 IM 通道互不阻塞。

### 2.2 统一渠道模型与多端实时同步

* **桌面端即特殊 IM 渠道**：Owl 桌面主界面在架构上抽象为内置渠道 `channel:desktop`，与飞书等外部 IM 渠道共享同一套消息路由、指令解析与会话引擎。
* **原生控制指令**：所有渠道天然支持斜杠指令（如 `/new`、`/sessions`、`/switch <id>`、`/bind <workspace>`、`/cancel`），用户可在 IM 中自由创建纯对话、切换会话，或将当前 IM 窗口绑定到某个项目（Workspace）的任务会话。
* **多端实时双向同步**：当某个 IM 通道绑定到指定会话时，Owl 桌面端与 IM 端**实时同步消息流、工具调用状态与审批卡片**；用户可在桌面端与 IM 端任意一侧继续对话或操作审批（幂等防重）。

---

## 3. 功能性需求

### 3.1 模型提供商与凭证管理（Model Provider）

* **多协议支持**：Phase 1 优先落地 **OpenAI 兼容协议**；架构原生预留 Anthropic、Gemini 及本地模型（Ollama / LM Studio）适配能力。
* **凭证获取解耦**：模型提供商接口抽象独立的**凭证获取方法**（`ResolveCredentials`）。个人用户默认从系统原生密钥链读取 API Key；企业二开时可自由覆写为通过 SSO Token 透传、内部票据换取或企业密钥网关动态下发员工凭证（无需员工手动填写 Key）。
* **网络与路由**：支持自定义 Base URL、HTTP/SOCKS5 代理、自定义请求头；支持模型能力标签（`Tool Calling`、`Vision`、`Reasoning`、最大上下文）及按角色绑定：
  * **主推理模型**：负责 Agent 核心规划与工具调用。
  * **轻量辅助模型**：负责会话标题生成、记忆提炼摘要、`research` 只读子智能体与上下文压缩。
  * **随时问模型（QuickAsk）**：专用于右侧/左侧临时「随时问」浮窗（与主会话及 ACP 引擎解耦，未配置时依次回退至轻量辅助模型与主推理模型）。
  * **Embedding 模型**：负责语义向量生成，用于升级混合检索。

### 3.2 本地存储、分级记忆与渐进式混合检索（Pure Go）

* **Append-only 会话事件流与导出**：所有会话消息、工具调用、审批变迁、子智能体回调与模式升级均以 **Append-only 事件流（`session_events`）** 持久化在 SQLite 中，天然支持会话分叉（Fork）与状态回放，并支持一键导出 **标准 JSONL** 或 **可读 Markdown**。
* **文件原生分级记忆与防污染治理（参考 QwenPaw 分级思想）**：
  * **用户可编辑的 Markdown 单一事实源**：核心指令与长期记忆以人类可读、可编辑的本地 Markdown 文件存储（SQLite 仅作派生检索索引），支持应用内直接可视化编辑：
    * **L0 指令层（`AGENTS.md`）**：全局与 Workspace 项目级自定义提示词/规范文件，实时热读注入 System Prompt，Agent 默认无写权限；
    * **L1 核心长期记忆（`MEMORY.md`）**：全局与项目级隔离，仅存放高价值稳定偏好/决策，受**硬性 Token 预算上限**约束，受限注入 System Prompt；
    * **L2 过程日志层（`memory/YYYY-MM-DD.md`）**：按天归档的阶段性笔记，**不直接注入 System Prompt**，仅通过 `memory_search` 按需召回，并支持时间衰减与超期自动归档；
    * **L3 瞬时上下文层**：当前会话窗口，超阈值自动滚动摘要压缩。
  * **防低质量对话污染护栏与灵活开关**：记忆系统支持**实时独立开关**（记忆总开关、**全局记忆开关**、**项目记忆开关**（支持按项目单独启停）及单会话**无痕模式 Incognito**）；默认禁止每轮对话盲目写入记忆；支持 `manual`（手动）与 `gated_auto`（质量门控 + **待审记忆收件箱 Staging Inbox**，默认经用户确认/编辑后再写入 `MEMORY.md`，禁止 Agent 粗暴覆盖）模式；写入前执行去重与冲突合并；项目记忆默认存于 Owl 数据目录隔离存放（防污染 Git 仓库），亦支持按项目切回 `.owl/` 跟随仓库同步。
* **渐进式混合检索**：未配 Embedding 模型时默认开启 SQLite **FTS5（BM25）** 检索；配置 Embedding 后自动升级为 **BM25 + 纯 Go 向量 + RRF 融合排序**，全链路零 C 扩展。

### 3.3 MCP 与 Skill 生态（含市场）

* **边界定义**：MCP 负责标准化外部工具与数据源连接；Skill 负责特定业务场景的 SOP（指令编排、依赖声明与可选脚本）。
* **MCP 协议支持**：支持 `stdio`（本地子进程）与 `SSE / Streamable HTTP`（远程服务）两种传输模式；对依赖本地环境（如 `npx`/`uvx`）的 MCP 提供环境检测与引导。
* **Skill 规范（纯 `SKILL.md`）**：原生兼容社区主流纯 **`SKILL.md`（YAML Frontmatter + Markdown 指令正文）+ 可选 `scripts/`、`references/` 目录**规范，无需额外 `manifest.json`。
  * 支持本地安装、卸载、启停与热重载，采用**渐进式披露**（启动仅注入名称与简介，按需读取正文）。
  * Skill 附带的脚本统一交由 **Agent 的 Shell 工具**执行，天然复用审批与审计链路。
* **市场插件化**：内核不硬编码市场逻辑，默认内置开源市场插件（支持 Git 索引源与多源配置）；企业可替换为私有市场插件（携带企业凭证拉取内部 Skill/MCP/插件）。

### 3.4 工具调用审批（Human-in-the-Loop）

* **三级风险策略**：
  * **L1 自动放行**：纯只读操作（读文件、检索、查日程）。
  * **L2 会话级授权**：低风险写操作，边界精确锁定在**当前任务绑定的 Workspace 所有目录路径内**，支持勾选「本次会话不再询问」；超出绑定路径的写操作自动升格为 L3。
  * **L3 强制审批**：高危/不可逆操作（Shell 执行、删除文件、工作区外写文件、外发消息/邮件、修改系统配置）。
* **持久化挂起与恢复**：命中审批时，Agent 执行状态与审批单持久化落盘至 SQLite（状态置为 `WAITING_APPROVAL`）并挂起等待；即便用户长时间未操作或桌面端重启，审批状态不丢失，确认后可从断点恢复执行（同时支持用户随时手动取消）。
* **可读化审批上下文**：审批卡片展示结构化意图摘要（命令高亮、文件 Diff 预览、触发来源标识），而非原始 JSON 参数。
* **跨端审批与身份强绑定**：审批卡片同步推送至桌面端及绑定的 IM 通道；IM 端（尤其是群聊场景）**强制校验操作人必须为本机绑定的同一用户身份**，拒绝非本人点击生效。

### 3.5 机器人通道（Bot Channels）

* **内网穿透友好**：默认优先支持 **WebSocket 长连接模式**（如飞书长连接），无需公网 IP 或 Webhook 回调地址；Webhook 模式作为可选扩展保留。
* **统一通道抽象**：屏蔽各 IM 平台差异，标准化收发文本/Markdown/交互卡片、附件上下传、斜杠指令解析及审批回调事件。

### 3.6 统一插件体系、全 App UI 插槽与“寄生微应用”（Plugin & Mini-App）

内核统一定义能力接口、UI 插槽契约与权限清单（`plugin.json`），支持 **3 种插件形态**无缝共存：

1. **内置模块（In-Process Built-in）**：Go 编写、编译进主程序（如默认桌面通道、飞书通道、默认开源市场、企业定制认证/市场），启动零开销。
2. **外部运行期插件（Subprocess + JSON-RPC 2.0）**：用户从市场自行安装，以独立子进程运行；内核通过 RPC 代理将其适配为与内置模块一致的标准接口（通道、市场、工具、浏览器控制、业务微应用等）。
3. **纯前端微应用（Frontend-Only Mini-App）**：无后端进程，仅包含 `plugin.json` 与静态前端资源（HTML/JS/CSS），跨平台零编译；通过沙箱 `<iframe>` 挂载在宿主面板插槽，调用 `window.AgentSDK` 复用宿主的模型、存储、通道与审批能力。

* **全 App 命名 UI 插槽与分级渲染**：宿主界面抽象为类型化的命名插槽（覆盖侧边栏、会话顶栏、输入框扩展区、对话消息卡片、右侧详情面板、状态栏、设置中心），按信任级别与组件粒度走三层渲染：
  * **编译期内置 / 企业 `custom/` 模块**：完全受信任，支持直接注册原生 React 组件挂载到任意插槽；
  * **运行期插件轻量控件**（按钮、状态条、配置表单、对话结构化卡片）：通过声明式 JSON/Schema 描述，由宿主 React 原生渲染，兼顾主题一致、零内存膨胀与弹窗不裁切；
  * **运行期插件 / 纯前端微应用独立视图**（侧边栏应用、右侧辅助面板、独立设置页）：通过沙箱 `<iframe>` 隔离渲染，并由 `window.AgentSDK.ui` 提供宿主级原生弹窗/Toast/主题同步桥接。
* **插件作用域自动回收（PluginScope）**：插件注册的所有工具、钩子、UI 插槽、路由与事件订阅均绑定至独立作用域，停用、卸载或进程崩溃时自动回滚清理，不留脏状态。
* **强制统一审计与隔离**：所有寄生微应用（无论子进程型或纯前端型）调用宿主模型、通道、审批等能力时，**强制经过宿主 RPC 网关的权限校验、生命周期钩子与 `AuditSink` 审计链路**；前端资源响应头默认下发严格 CSP，禁止绕过宿主直连外网。

### 3.7 生命周期钩子（Lifecycle Hooks）

* Phase 1 即在内核建立统一的生命周期钩子机制，覆盖模型调用前后（`BeforeLLMCall` / `AfterLLMCall`）、工具执行前后（`BeforeToolCall` / `AfterToolCall`）、消息收发及审计事件。
* 编译期模块与运行期插件均可按权限订阅或介入，用于实现**统一审计、敏感信息脱敏（DLP）、自定义记忆注入、额度限流**等企业能力。

### 3.8 运行时实时配置、子智能体调度、长任务回调与运维排查

* **运行时配置实时生效（热更新）**：用户对 Agent 运行时参数（模型总超时、首包超时、错误重试次数与退避策略、单轮最大 Tool 步数、上下文压缩阈值、Shell 后台化阈值、自定义提示词/`AGENTS.md`、日志级别等）的修改全部**实时生效，无需重启应用**。
* **自定义提示词与透明预览**：支持全局 `AGENTS.md` + Workspace 根目录 `AGENTS.md`（可选兼容 `CLAUDE.md`）+ 界面自定义 Prompt 分层热加载，并提供「查看最终组装的 System Prompt（含 Token 估算）」面板。
* **子智能体调度（Subagent Orchestration）**：支持主 Agent 派发上下文隔离的子智能体并行执行调研或子任务；子智能体天然复用同一内核与审计体系，高危审批自动冒泡至主会话与绑定 IM 渠道，主会话取消时级联中止，并限制最大递归深度与并发数。
* **长耗时异步任务与完成回调（Background Jobs & Callback）**：如 `shell_exec` 超过同步等待阈值时自动转入后台运行不阻塞主对话；任务完成（成功/失败/超时）后自动将结果摘要通过回调事件投递回原会话，唤醒 Agent 继续处理并推送至桌面端与绑定 IM 渠道。
* **配置导入/导出与诊断日志**：
  * **配置便携迁移**：支持将全量配置导出为标准 JSON 包并重新导入（导出时**默认脱敏剔除密钥链凭证**，亦支持用户口令加密导出凭证；导入前展示变更预览并尊重企业 `locked` 策略）。
  * **结构化滚动日志与诊断包**：全链路携带 `session_id` / `run_id` / `trace_id`，强制对密钥/Token 自动打码，支持界面实时查看与热切换 `DEBUG` 级别，并支持一键导出脱敏诊断包（`owl-diagnostics.zip`）以便快速排错。

### 3.9 企业认证、白标定制与分级配置加载

* **认证解耦与统一用户模型**：默认支持“无登录/本地模式”；预留标准 `AuthProvider` 接口（内置通用 **OIDC（SSO）** 与 **LDAP/AD** 模板及可选令牌校验能力 `VerifyIdentityToken`）。无论是本地免登录模式还是企业 SSO/LDAP 登录，均落入统一的本地 `users` 身份表（含 `user_id`、`user_name`、`display_name`、`email`、`department`、`auth_provider`），确保个人模式到企业模式平滑切换、零表结构重构，并统一归口审批人与群聊成员身份审计。
* **分级配置加载管线**：配置加载按标准化顺序执行，并在 v1.0 预留远端配置扩展点：
  1. **编译期白标默认配置**（`brand.config.json` 内嵌）
  2. **环境变量加载**（`EnvConfigLoader`，如 `OWL_*`）
  3. **本地配置文件加载**（`LocalFileConfigLoader`）
  4. **远端策略加载**（`RemoteConfigLoader`，**v1.0 预留空函数 stub**，不引入策略服务端，方便企业后续无痛接入动态下发）
  5. **锁定策略强制执行**（`LockPolicyEnforcer`）：对标记为 `locked: true` 的配置项（如默认模型网关、Shell 审批策略）强制覆盖本地修改，员工端只读不可改。

### 3.10 可插拔 Agent 运行引擎与纯 ACP 标准协议接入

* **执行循环解耦**：将单会话的 ReAct 执行引擎抽象为可插拔的 **`AgentRuntime`** 接口，使 Owl 自身内建 ReAct 循环（`OwlNativeRuntime`）与外部 Coding Agent 运行时处于平等扩展位，共享上层会话调度、持久化事件流、审批中心、定时任务、IM 通道与局域网群聊能力。
* **坚持纯 ACP 标准协议（Agent Client Protocol）**：不针对各家 CLI 编写脆弱的私有文本/JSONL 解析器，统一基于 **ACP（JSON-RPC 2.0 over stdio）** 标准协议接入外部 Agent：
  * **内置开箱预设**：`Claude Code`（`claude-code-acp`）、`Codex`（`codex-acp`）、`Gemini CLI`（`gemini --acp`）、`DeepSeek Harness`（`dsh --profile acp`），同时支持用户自定义任意符合 ACP 规范的本地命令与启动参数；
  * **环境探活与配置**：设置页提供本机命令检测、版本/能力探测（`initialize` 协商结果展示）与会话级 Runtime 选择（创建会话时选择运行引擎与对应模型）。
* **Multi-root 多目录工作区透传**：
  * 对接 ACP 标准的 **Additional Workspace Roots（`additionalDirectories`）** 能力协商：当目标 Agent 在 `initialize` 中声明支持多目录时，自动将当前 Project（Workspace）的首个可写路径作为主 `cwd`，其余关联路径按序通过 `additionalDirectories` 透传；
  * 若目标 ACP Adapter 尚未支持该能力，则在 UI 显式提示生效主目录，并支持按预设可选透传原生附加目录参数（如 `--add-dir`）优雅降级；对 Workspace 中标记为 `readonly` 的目录，在 Owl 权限桥接层执行二次写保护拦截。
* **统一观测与审批桥接**：外部 ACP Agent 自主执行的工具调用以**观测态（`observed: true`）**写入 `session_events` 并复用现有 `AITool` / `AIReasoning` 卡片渲染；其发起的 `session/request_permission` 请求统一桥接至 Owl 审批状态机，遵循当前会话/定时任务/群聊的三档审批策略。

### 3.11 局域网多 Owl 联机群聊与跨项目协作

* **核心定位**：面向多项目联调的真实研发场景（如前端 + 后端 + 客户端分别位于不同同事的电脑与代码仓库中），支持将多台局域网内的 Owl 节点拉入同一个协作群聊，实现**零本地写冲突、代码与密钥绝对本地隔离**的跨机跨仓协同。
* **依附项目（Workspace）的 1:1 绑定与独立会话**：
  * 每个 Owl 参与某个局域网群聊时，固定绑定**本机 1 个项目（Workspace）**（该项目本身可包含多个本地根路径与独立项目记忆）；
  * 群聊在每位参与同事本地对应一条**独立的群聊会话（`lan_group`）**，上下文严格隔离为「群聊消息流 + 绑定项目上下文/记忆」，不混入私聊记录；
  * 群聊记录在各参与节点本地 SQLite 持久化保存；**房间解散或退出后保留历史会话**，由用户自行决定留存或删除（暂不做阅后/解散即焚）。
* **网络拓扑与平滑演进**：
  * **第一阶段（Host-Spoke 零部署）**：由建群同事的 Owl 内置轻量 WebSocket Room Hub 托管房间，负责成员在线态同步、全局消息定序（`seq`）与断线补拉；其他同事通过局域网邀请地址/邀请码或局域网 mDNS 发现加入；
  * **第二阶段（可选注册中心 Registry）**：支持团队配置内网极简注册中心，各同事 Owl 上线后自动心跳上报安全名片（不含本地绝对路径），拉群时可直接从在线通讯录勾选同事的 Owl 发起邀请（数据面仍走局域网 Host 直连）；
  * **第三阶段（按需独立中继 Relay）**：保留将 Room Hub 逻辑独立打包为无头中继服务的能力，用于跨网段或房主离线不断线场景，客户端协议保持完全同构。
* **统一用户身份（User）与节点实例（Peer）分离**：
  * 群聊成员身份显式区分为**真实用户（`user_id`、`user_name`、`display_name`、`department`、`auth_provider`）**与**本机项目节点（`peer_id`、`agent_handle`、`project_name`、`runtime_label`）**，支持同一同事在多台设备上分别运行不同项目的 Owl，并天然解决企业内重名消歧；
  * 本地免登录模式自动维护稳定的本机 `users` 记录；未来接入公司 SSO / LDAP 登录后无缝承接企业权威 `user_id` 与 `user_name`，进群与注册中心上线支持携带身份凭证防局域网冒名，所有群聊发言与本机审批操作统一归口至同一 `user_id` 审计。
* **零远程执行（Zero RCE）与三档协同策略**：
  * 房间内仅传输文本消息、`@提及`、状态广播与主动分享的契约/摘要附件，**严禁远程节点直接触发本机工具执行**；被 `@` 的任务一律由对应同事本机 Owl 在本地项目内裁决执行；
  * 复用 Owl 统一的**全自动（`allow_all`）/ 智能（`smart_deny`）/ 审批模式（`ask`）**三档策略，统一管控「被 `@` 自动接收触发」「本机读写工具审批」及「群聊回复外发前草稿确认」；
  * 默认启用**显式 `@` 唤醒门控**与 **`max_auto_hops` 环路熔断**（防止多个 Agent 连续互相 `@` 陷入死循环，超限后挂起等待人类介入重置）。

### 3.12 局域网多设备统一控制（LAN Multi-Device Fleet Control）

* **核心定位**：面向个人开发者或小团队同时拥有多台局域网电脑（macOS / Windows / Linux）的场景，用户只需在主控电脑打开**一个 Owl 界面**，即可统一操控局域网内其他已安装并开启远程托管的 Owl 设备及其挂载的项目、本地文件、Git/SVN、终端与外置 ACP 引擎（如另一台电脑上的 Codex / Claude Code / Gemini CLI / DeepSeek Harness）。
* **执行主机边界（Execution Host Boundary）**：
  * 每台运行 Owl 的电脑（本机或局域网配对远端设备）都是独立的**执行主机**，各自独占本机文件系统、SQLite 会话与记忆、Git/SVN 仓库、内置 PTY 终端、模型 API Key 与 ACP 引擎进程；
  * 严禁跨机静默回退到本机执行：若远端设备断线（`unverifiable`）或令牌被撤销（`refused`），界面必须明确标示主机连接态，保留最后确认快照但禁止将远端任务错误路由至本机。
* **零部署局域网配对与凭据安全**：
  * 任意 Owl（macOS `.app`/`.dmg`、Windows NSIS/便携单文件 `.exe`、Linux headless）均内置「局域网远程控制服务」（**默认关闭**）；用户主动开启后自动监听局域网端口并生成高熵访问令牌与一键配对串（`owl-host://...`），支持随时重置令牌（立即令旧主控端失效）；
  * 局域网接口强制要求 `Authorization: Bearer <token>` 常量时间校验；本机被控令牌与已配对远端设备令牌**一律仅落盘 OS Keychain（`SecretStore`）**，绝不明文落盘至 SQLite 或配置文件。
* **多设备一屏聚合工作台（Option B）**：
  * 左侧会话侧边栏按**设备分组**一屏展示本机与所有已配对远端设备（含 OS 标识、实时在线/断连/鉴权失效状态点、待审批角标、以及各设备下的项目与会话，含 Codex / Claude Code / Owl Native 引擎图标）；
  * 点击任意设备下的项目或会话即可无缝切换当前主工作区上下文（聊天、引擎与模型切换、4 分区项目面板、远程目录浏览器、文件与 Diff 预览、Git/SVN 变更提交与 Graph、内置远程 PTY 终端、审批卡片与实时流式输出全部原生生效）；
  * 跨设备实时状态同步与审批聚合：即便当前正在操作本机或其他设备，远端设备的运行中状态与待审批请求仍通过本地内核聚合 SSE 实时反映在侧边栏并弹出通知。

## 4. 非功能性需求

* **凭证安全**：API Key、SSO Token、LDAP 凭证强制存储于操作系统原生密钥链（macOS Keychain / Linux Secret Service / Windows Credential Manager），禁止明文落盘。
* **插件沙箱与容错**：所有运行期插件必须声明 `permissions` 权限清单，宿主网关拦截越权调用；子进程插件崩溃自动隔离并支持受控重启，不影响主程序稳定性。
* **上游可维护性**：企业二开代码集中于 `custom/` 目录，与开源内核物理隔离，确保平滑合并上游开源更新。

---

# 第二部分：基础架构设计文档（Basic Design）

## 1. 技术栈选型

| 层级 | 选型 | 选型理由 |
| :--- | :--- | :--- |
| **桌面端框架** | **Wails v3** | 原生支持系统托盘（IM 后台常驻）、多窗口、自定义 HTTP 路由与系统原生 WebView，单二进制交付（~15MB） |
| **核心后端** | **Go (1.23+)** | 协程天然适配多会话并发、IM 长连接与子进程管理，核心层保持纯 Go 零第三方 C 依赖 |
| **前端界面** | **React + TypeScript + Tailwind CSS** | 组件生态成熟，易于实现实时对话流、Diff 审批卡片与沙箱 `<iframe>` 微应用挂载 |
| **本地存储与检索** | **纯 Go SQLite (`modernc.org/sqlite`) + FTS5 + 纯 Go 向量 RRF** | 单文件嵌入式存储，无 CGO 扩展依赖；默认 BM25 可用，配 Embedding 后自动升级 RRF 混合检索 |
| **跨进程通信** | **JSON-RPC 2.0 (stdio / UDS / Named Pipe)** | 与 MCP 协议同构，支持任意语言编写外部子进程插件，并支持流式通知（Stream Notification） |

> **关于 CGO 说明**：Wails v3 桌面外壳在 macOS（Cocoa/WKWebView）与 Linux（GTK3/WebKit2GTK）上依赖系统 GUI 原生绑定（需 CGO），而 Owl 的全部核心业务、存储与检索引擎（`core/`、`pkg/`、`builtin/`）均保持 **100% 纯 Go（无第三方 C 依赖）**，支持在无头测试/服务端模式下以 `CGO_ENABLED=0` 独立编译运行。

## 2. 总体架构分层

```text
+-------------------------------------------------------------------------+
|                    Frontend & Mini-Apps (Wails v3 WebView)              |
|  [UI Slot Registry: Native React / Schema Cards / Sandbox <iframe>]     |
|  [Desktop Channel UI]  [Approval & Diff Card]  [window.AgentSDK Bridge] |
+---------------------------+------------------------------+--------------+
                            | Wails v3 Events / Bindings   | postMessage + CSP
+---------------------------v------------------------------v--------------+
|                        Core Microkernel (Pure Go)                       |
|  [Config Pipeline]  [Channel Gateway & Command Router (/new /sessions)] |
|  [Workspace & Session Manager (Chat -> Task, Concurrent Runs)]          |
|  [Agent Engine + Hook Pipeline]  [Persistent Approval State Machine]    |
|  [MCP Client & Pure SKILL.md Runtime]  [Append-only Events + RRF Store] |
|  [Plugin Host + PluginScope + JSON-RPC Gateway (AuthZ & Audit Enforce)] |
+---------------------------+------------------------------+--------------+
                            | Go Interfaces (pkg/sdk)      | JSON-RPC / Static
+---------------------------v------------------------------v--------------+
|          Built-in & Custom Modules (In-Process)          | External     |
|  [channel-desktop] [channel-feishu] [auth-default]       | Subprocess   |
|  [market-default]  [custom/* 企业二开目录]                 | & Frontend   |
+----------------------------------------------------------+--------------+
```

## 3. 仓库目录结构（Monorepo）

```text
owl/
├── LICENSE                    # Apache License 2.0
├── brand.config.json          # 企业白标配置（App名、图标、默认接口、锁定策略）
├── cmd/owl/                   # Wails v3 入口、系统托盘、DeepLink/回环回调、静态插件路由
├── core/                      # 微内核（纯 Go，企业二开无需修改）
│   ├── config/                # 分级配置加载管线（brand -> env -> file -> remote stub -> lock）
│   ├── workspace/             # Multi-root Workspace 管理与路径越界校验
│   ├── session/               # 会话管理（Chat/Task 升级、多会话并发、事件回放/分叉/导出）
│   ├── channel/               # 统一渠道网关、多端实时同步、斜杠指令路由器
│   ├── agent/                 # Agent ReAct 主循环、多模型客户端与角色路由
│   ├── hook/                  # 生命周期钩子管线（LLM/Tool/Message/Audit）
│   ├── approval/              # 持久化挂起审批状态机（L1/L2/L3、跨端幂等、身份校验）
│   ├── retrieval/             # 纯 Go SQLite FTS5(BM25) + 向量检索 + RRF 融合引擎
│   ├── mcp/                   # MCP Client (stdio / SSE / Streamable HTTP)
│   ├── skill/                 # 纯 SKILL.md 解析、渐进式加载与本地管理
│   ├── plugin/                # 运行期插件托管、PluginScope 自动回收、JSON-RPC 网关、权限/审计校验
│   └── storage/               # modernc SQLite 封装 + 操作系统原生密钥链封装
├── pkg/sdk/                   # 【核心边界】对外暴露的 Go Interface 与数据结构定义
├── builtin/                   # 开源版默认内置实现（可插拔）
│   ├── channel-desktop/       # 桌面端内置渠道适配器（Wails v3 实时事件桥接）
│   ├── channel-feishu/        # 飞书 WebSocket 长连接通道
│   ├── auth-default/          # 本地模式 + 通用 OIDC / LDAP 实现
│   └── market-default/        # 默认开源 Skill/MCP/插件市场
├── custom/                    # 【企业二开专属目录】默认为空，隔离上游更新冲突
└── frontend/                  # React + TypeScript + Tailwind 前端工程（含全 App UI Slot 注册表）
```

## 4. 核心扩展点接口草案（`pkg/sdk`）

```go
package sdk

import "context"

// 1. 配置加载器扩展点（按管线顺序依次合并）
type ConfigLoader interface {
	Name() string
	Load(ctx context.Context) (*ConfigPatch, error)
}

// 2. 认证扩展点（支持本地 / OIDC / LDAP / 企业自研 SSO）
type AuthProvider interface {
	ID() string
	Login(ctx context.Context, req LoginRequest) (*UserSession, error)
	Refresh(ctx context.Context, refreshToken string) (*UserSession, error)
	Logout(ctx context.Context, sessionID string) error
}

// 3. 模型凭证解析器（个人读密钥链，企业可覆写为 SSO Token 透传或内部密钥网关）
type CredentialResolver interface {
	Resolve(ctx context.Context, providerID string, session *UserSession) (*Credentials, error)
}

// 4. 模型提供商扩展点
type ModelProvider interface {
	ID() string
	ListModels(ctx context.Context) ([]ModelMeta, error)
	ChatStream(ctx context.Context, req ChatRequest) (<-chan ChatChunk, error)
	Embed(ctx context.Context, texts []string) ([][]float32, error)
}

// 5. 统一渠道扩展点（桌面端 channel:desktop 与飞书/企微/钉钉共享同一抽象）
type ChannelAdapter interface {
	ID() string
	Start(ctx context.Context, onEvent func(ChannelEvent)) error
	Stop(ctx context.Context) error
	SendMessage(ctx context.Context, msg OutboundMessage) error
	SendApprovalCard(ctx context.Context, req ApprovalRequest) error
	VerifyOperator(ctx context.Context, channelUserID string) (bool, error) // 跨端审批身份校验
}

// 6. 审批策略扩展点（支持企业自定义规则或对接 OA 审批流）
type ApprovalPolicy interface {
	Evaluate(ctx context.Context, call ToolCall, ws *Workspace) (RiskLevel, Decision, error)
}

// 7. 生命周期钩子扩展点（脱敏、审计、自定义记忆、插件拦截）
type LifecycleHook interface {
	Name() string
	Priority() int
	OnBeforeLLMCall(ctx context.Context, req *ChatRequest) error
	OnAfterLLMCall(ctx context.Context, resp *ChatResponse) error
	OnBeforeToolCall(ctx context.Context, call *ToolCall) error
	OnAfterToolCall(ctx context.Context, result *ToolResult) error
}

// 8. 审计日志上报扩展点（本地 SQLite / 企业 SIEM）
type AuditSink interface {
	Record(ctx context.Context, event AuditEvent) error
}

// 9. 插件作用域与可逆副作用（停用/卸载/崩溃时一键回滚释放所有注册项）
type DisposeFunc func() error

type PluginScope interface {
	PluginID() string
	OnDispose(fn DisposeFunc) // 绑定 Tool / Hook / Slot / Channel / 监听器的清理回调
	Dispose() error
}
```

## 5. 核心 SQLite 数据模型草图

所有状态持久化存储于单一本地 SQLite 文件中（纯 Go `modernc.org/sqlite`，启用 WAL 模式保障并发读写与事务一致性）：

| 表名 | 核心字段 | 用途说明 |
| :--- | :--- | :--- |
| `workspaces` | `id`, `name`, `description`, `created_at` | 项目/工作区主表 |
| `workspace_paths` | `workspace_id`, `path`, `readonly` | 工作区关联的 1 个或多个本地目录路径（Multi-root） |
| `sessions` | `id`, `mode` (`chat`/`task`), `workspace_id` (可空), `head_event_id`, `title`, `status`, `updated_at` | 会话主表；`chat` 绑定 `workspace_id` 后原地升级为 `task`；`head_event_id` 指向当前活跃分支头事件 |
| `channel_bindings` | `channel_id`, `external_chat_id`, `session_id`, `updated_at` | IM 会话窗口与 Owl 内部 `session_id` 的绑定关系（支撑 `/sessions` `/switch` 与多端实时同步） |
| `session_events` | `id`, `session_id`, `seq`, `parent_event_id` (可空), `event_type`, `source_channel`, `payload_json`, `created_at` | **Append-only 会话事件流**：只追加不原地覆写，完整记录用户消息、助手回复、工具调用/结果、审批变迁与模式升级 |
| `approvals` | `id`, `session_id`, `run_id`, `tool_call_json`, `risk_level`, `status` (`pending`/`approved`/`rejected`/`cancelled`), `operator_id`, `created_at`, `resolved_at` | 持久化挂起审批单，重启可恢复，更新带状态条件防并发重复审批 |
| `memory_chunks` + `memory_chunks_fts` | `id`, `scope`, `workspace_id`, `content`, `embedding_blob`, `embedding_model` | 知识库与记忆切片；`FTS5` 虚拟表支持默认 BM25，`embedding_blob` 存在时自动启用纯 Go 向量 + RRF 融合 |
| `audit_logs` | `id`, `actor`, `source` (`agent`/`plugin:<id>`), `action`, `payload_summary`, `decision`, `created_at` | 本地统一审计日志（Agent 与所有寄生微应用强制写入） |
| `remote_hosts` | `id`, `name`, `base_url`, `platform`, `hostname`, `app_version`, `enabled`, `sort_order`, `last_seen_at` | 已配对局域网远端 Owl 设备元数据（Phase 6，对应 Bearer 令牌仅存系统密钥链） |

### 5.1 Append-only 事件流、会话分叉与标准导出

* **事件类型与只追加模型**：`session_events.event_type` 涵盖 `user_message`、`assistant_message`、`tool_call`、`tool_result`、`approval_requested`、`approval_resolved`、`mode_upgraded`、`system_notice`。单会话内 `seq` 严格单调递增，历史事件不可原地修改。
* **天然支持分叉（Fork）与状态回放**：每条事件通过 `parent_event_id` 串成有向无环链表，配合 `sessions.head_event_id` 指针，未来可从任意历史节点分叉出新分支进行尝试，或按事件流精确重建模型上下文与 UI 轨迹。
* **一键导出标准格式**：内核内置导出器，支持将任意会话按时间顺序无损导出为：
  * **标准 JSONL（`.jsonl`）**：每行一条完整事件 JSON，天然兼容脚本分析、Agent 评测（Eval）、人工排查与跨端数据迁移；
  * **可读 Markdown（`.md`）**：渲染对话内容、代码块、工具调用摘要与审批记录，便于归档与分享。

## 6. 运行期插件、全 App UI 插槽与“寄生微应用”协议设计

### 6.1 插件清单（`plugin.json`）

通过 `runtime.type` 区分外部子进程插件（`binary`）与纯前端微应用（`frontend-only`），并通过 `ui.slots` 声明挂载到全 App 的具体插槽位置：

```json
{
  "id": "com.corp.auto-reply",
  "name": "智能消息自动回复",
  "version": "1.0.0",
  "runtime": {
    "type": "binary",
    "entry": "./bin/auto-reply"
  },
  "ui": {
    "slots": [
      {
        "slot": "sidebar.apps",
        "mode": "iframe",
        "title": "自动回复",
        "icon": "message-square",
        "entry": "./ui/index.html"
      },
      {
        "slot": "conversation.input.dock",
        "mode": "declarative",
        "icon": "sparkles",
        "label": "智能草拟回复",
        "command": "auto_reply.draft"
      },
      {
        "slot": "statusbar.items",
        "mode": "declarative",
        "id": "auto-reply-status",
        "label": "自动回复: 运行中",
        "command": "auto_reply.toggle"
      }
    ]
  },
  "permissions": [
    "llm:chat",
    "channel:feishu:subscribe",
    "channel:feishu:send",
    "approval:request",
    "storage:kv"
  ]
}
```

> 若 `runtime.type` 为 `"frontend-only"`，无需提供 `entry` 后端二进制，宿主直接按 `ui.slots` 挂载其前端入口，微应用前端通过 `window.AgentSDK` 经宿主网关调用模型、存储、审批与通道能力。

### 6.2 全 App UI 插槽体系与三层分级渲染

借鉴类型化插槽设计，Owl 前端将整个应用划分为标准命名插槽，支持 `Single`（单占位）、`List`（有序列表）与 `Keyed`（按键分发）三种组合形态，并按**信任级别与组件粒度**采用三层渲染策略：

| 渲染层级 | 适用对象 | 典型挂载插槽（Slot ID） | 组合形态 | 核心优势 |
| :--- | :--- | :--- | :--- | :--- |
| **L1：原生 React 组件** | 编译期 `builtin/` 与企业 `custom/` 受信任模块 | 任意插槽（含根布局与核心面板） | `Single` / `List` / `Keyed` | 随 `wails3 build` 一起编译，零隔离损耗、完全共享状态与样式 |
| **L2：声明式 JSON / Schema** | 外部运行期插件的**轻量高频控件与卡片** | `conversation.input.dock`（输入框扩展）<br>`conversation.header.actions`（会话顶栏）<br>`statusbar.items`（状态栏）<br>`contextMenu.items`（右键菜单）<br>`chat.messageCard`（消息流结构化卡片）<br>`settings.form`（插件配置表单） | `List` / `Keyed` | 由 Owl 宿主 React 原生渲染，**0 iframe 内存开销**、主题 100% 一致、不裁切菜单且不破坏安全沙箱 |
| **L3：沙箱 `<iframe>`** | 外部运行期插件与纯前端微应用的**独立复杂视图** | `sidebar.apps`（左侧独立微应用）<br>`details.tabs`（右侧辅助面板 Tab）<br>`settings.pages`（设置中心独立页）<br>`modal.view`（宿主托管模态框） | `Keyed` / `Single` | 最强 DOM/JS 隔离与跨框架自由（React/Vue/原生 HTML 均可），守住企业安全边界 |

> **解决 `<iframe>` 固有局限**：针对 iframe 弹窗被裁切、主题割裂与快捷键隔离问题，`window.AgentSDK.ui` 提供原生宿主桥接能力——包括 `showModal` / `showToast` / `showContextMenu`（委托宿主在顶层窗口渲染）以及 `onThemeChange`（实时下发深浅色与 CSS 主题变量）。

### 6.3 插件作用域与可逆副作用（PluginScope）

* **注册即绑定作用域**：插件启动后，其注册的所有 MCP/本地 Tool、Lifecycle Hook、UI Slot 声明、HTTP 静态路由、渠道适配器与事件监听，统一登记到该插件专属的 `PluginScope`。
* **一键自动清理**：当插件被用户停用、卸载、热重载或子进程异常崩溃时，宿主自动执行 `scope.Dispose()` 逆序回滚全部副作用，确保无僵尸监听、无残留按钮、无脏状态。

### 6.4 双向 JSON-RPC 2.0 能力表

| 方向 | 方法命名空间 | 核心能力说明 |
| :--- | :--- | :--- |
| **宿主 → 插件** | `plugin.init` / `plugin.shutdown` | 注入插件配置与运行环境，优雅启停 |
| **宿主 → 插件** | `plugin.on_event` | 推送订阅事件（通道新消息、审批结果、流式 LLM 分片回推、声明式按钮命令点击） |
| **插件 → 宿主** | `host.llm.chat` / `host.llm.embed` | 复用宿主模型、网关与限流策略（**强制经 Hook 与统一审计**） |
| **插件 → 宿主** | `host.channel.send` | 通过指定渠道发送消息或卡片（**强制经统一审计**） |
| **插件 → 宿主** | `host.approval.request` | 唤起带插件来源标识的审批弹窗或跨端卡片，挂起等待决策 |
| **插件 → 宿主** | `host.ui.showModal` / `showToast` / `updateSlot` | 委托宿主弹出顶层模态框/提示，或动态更新状态栏/卡片数据 |
| **插件 → 宿主** | `host.skills.install` | 供市场插件调用，将 Skill / MCP / 插件注册到内核 |
| **插件 → 宿主** | `host.storage.get` / `set` | 读写该插件专属隔离的 KV 存储空间 |

### 6.5 微应用安全挂载与强制审计链路

1. Wails v3 通过受控本地路由 `/plugins/{plugin_id}/*` 托管插件静态资源，响应头强制附带严格 CSP（默认 `default-src 'self'; connect-src 'none'`），杜绝微应用绕过宿主直连外网。
2. L3 级别独立视图以 `<iframe sandbox="allow-scripts">` 加载，仅通过 `postMessage` 桥接轻量 `window.AgentSDK`。
3. 宿主网关收到微应用调用后，统一执行：`权限清单校验 (plugin.json) → 生命周期钩子 (脱敏/限流) → 审计落盘 (AuditSink) → 执行目标能力`。

## 7. 企业白标与分级配置锁定机制（`brand.config.json`）

配置加载遵循标准化管线，并保证最终锁定策略不可被本地绕过：

```text
brand.config.json (编译期默认)
  ──▶ EnvConfigLoader (环境变量)
  ──▶ LocalFileConfigLoader (本地配置文件)
  ──▶ RemoteConfigLoader (v1.0 预留空函数 stub)
  ──▶ LockPolicyEnforcer (应用 locked: true 强制覆盖)
```

```json
{
  "appName": "CorpOwl",
  "auth": {
    "provider": "oidc",
    "issuerUrl": "https://sso.corp.internal",
    "locked": true
  },
  "models": {
    "defaultBaseUrl": "https://ai-gateway.corp.internal/v1",
    "allowCustomProviders": false,
    "locked": true
  },
  "approval": {
    "shellExec": "always_ask",
    "locked": true
  },
  "builtinPlugins": [
    "builtin/channel-desktop",
    "builtin/channel-feishu",
    "custom/market-corp"
  ]
}
```

---

# 第三部分：MVP（v1.0）分阶段实施路线图

| 阶段 | 核心交付物 | 验收标准 |
| :--- | :--- | :--- |
| **Phase 1：纯 Go 内核与桌面闭环** | Wails v3 骨架（含系统托盘与前端 UI Slot 基础注册表，macOS/Linux）+ 纯 Go SQLite（`session_events` Append-only 事件流、JSONL/Markdown 一键导出、FTS5/BM25）与系统密钥链 + 分级配置加载管线（含远端空 stub）+ OpenAI 兼容模型与 `CredentialResolver` + Multi-root Workspace 与「对话→任务」升级 + 多会话并发 + 生命周期钩子 + 统一渠道模型（`channel:desktop` 与 `/new` `/sessions` `/bind` 路由）+ L1/L2/L3 本地工具与持久化挂起审批 | 可并发运行多个对话与任务；纯对话可随时绑定多目录 Workspace 升级为任务；会话支持一键导出标准 JSONL/Markdown；调用本地文件/Shell 弹出 Diff/命令审批卡片且重启后挂起不丢失；Hook 与本地审计生效 |
| **Phase 2：混合检索、MCP 与纯 `SKILL.md` 生态** | 纯 Go 向量检索 + RRF 混合排序（配置 Embedding 自动升级）+ MCP Client（stdio/HTTP）+ 纯 `SKILL.md` 加载器（脚本交由 Agent Shell 执行）+ 市场插件化接口与默认开源市场 + Anthropic/Gemini/Ollama 适配器 | 无 Embedding 时 BM25 正常检索，配好后自动切换 RRF 混合检索；通过默认市场一键安装 Skill/MCP 并在对话中立即生效 |
| **Phase 3：统一插件体系与飞书实时协同** | 双向 JSON-RPC 网关 + `plugin.json` 权限校验 + `PluginScope` 可逆作用域自动回收 + 全 App 三层 UI 插槽挂载（声明式 JSON 控件/卡片 + 沙箱 `<iframe>` 面板 + `AgentSDK.ui` 桥接，强制 CSP 与宿主统一审计）+ 飞书 WebSocket 长连接插件 + 多端实时会话同步与审批身份强绑定 | 飞书内通过 `/sessions` `/bind` 绑定项目任务并与 Owl 桌面端实时双向同步对话；高危操作在飞书卡片仅限本机绑定本人审批；跑通“纯前端微应用”与“子进程寄生插件（含轻量槽位 + 独立面板）”各 1 个 Demo，停用卸载无残留 |
| **Phase 4：企业白标与认证交付** | `AuthProvider` 接口 + OIDC/LDAP 模板 + 企业 `CredentialResolver` 示例 + `brand.config.json` 编译期注入与锁定校验 + `custom/` 二开样板工程 | 修改 `brand.config.json` 并在 `custom/` 注入企业扩展后，单命令 `wails3 build` 产出带企业 SSO、自动凭证注入与配置锁定的 macOS/Linux 安装包 |
| **Phase 5A：可插拔 Agent Runtime（纯 ACP）** | `AgentRuntime` 抽象层 + `OwlNativeRuntime` 重构 + 纯 Go `ACPAgentRuntime`（stdio JSON-RPC 2.0、`additionalDirectories` 多根工作区协商、审批桥接、观测态工具轨迹）+ Claude Code / Codex / Gemini CLI / DeepSeek Harness (`dsh --profile acp`) 内置预设与探活 | 在 Owl 内新建对话可自由切换 `Owl Native` 或任一 ACP Agent；多目录项目自动透传 `cwd` + `additionalDirectories`；外部 Agent 请求写/Shell 权限时统一弹出 Owl 审批卡片并遵循三档策略 |
| **Phase 5B：局域网多 Owl 群聊（Host 模式）** | 统一 `users` 用户表与 `AuthProvider` 身份预留 + 发现层/传输层解耦契约 + 内置 WebSocket Room Hub（Host-Spoke + 全局 `seq` 断线补拉 + 邀请码/mDNS）+ 绑定 Project 的独立 `lan_group` 会话 + 视角投影 + `@` 门控 + `max_auto_hops` 环路熔断 + 三档群聊协同策略 | 多台局域网电脑上的 Owl 各绑定本机不同项目拉入同一群聊（可混用 Owl Native 与 ACP Runtime），消息与名片清晰体现 `user_id`/`user_name` 与节点归属；`@` 指定同事 Owl 仅在其本机按其本地权限执行并回复；房主解散后各端历史会话完整保留可随时查阅或删除 |
| **Phase 5C：可选注册中心与中继演进** | 极简纯 Go 内网注册中心（`owl-registry`：支持按 `user_name`/`display_name`/部门检索的在线通讯录、可选 SSO/LDAP 令牌校验与一键拉群推送）+ 按需独立中继服务（`owl-relay`：复用同构 Room Hub 支持跨网段与房主离线续聊） | 配置注册中心后同事 Owl 上线即按真实用户身份出现在线列表，创建群聊直接搜索同事勾选拉人无需复制 IP；切换到 Relay 模式客户端群聊协议 0 改动 |
| **Phase 6：局域网多设备统一控制（Option B）** | 每台 Owl 内置可选局域网被控服务（默认关闭、Keychain 令牌与 `owl-host://` 配对串、支持重置令牌）+ 本机 `core/hosts/` 多主机管理器（迁移 `010`、状态机 `live/connecting/unverifiable/refused`、REST/SSE 反向代理与跨机 SSE 聚合、远程目录浏览）+ 左侧按设备分组一屏聚合侧边栏与远端设备上下文条 | 在本机 Owl 中通过配对串一键接入局域网多台 macOS/Windows/Linux Owl，左侧一屏展示各设备项目与会话（含各自 Codex/Claude Code 图标与运行/审批状态），点击任意远端会话无缝操控该设备的对话、ACP 引擎、文件树、Git/SVN、内置终端与审批流，且断线绝不误回退本机 |
