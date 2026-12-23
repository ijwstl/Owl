# Owl Phase 5 落地指南：纯 ACP 可插拔 Runtime、统一用户身份与局域网多 Owl 群聊

> **关联文档**：[PRD.md](../PRD.md)（v0.5 §3.9–3.11） · [DESIGN.md](../DESIGN.md)（v1.2 §11–12） · [HANDOFF.md](../HANDOFF.md)  
> **目标受众**：接手 Phase 5 编码实施的研发会话  
> **实施策略**：严格按 **Phase 5A → Phase 5B → Phase 5C** 顺序分期落地；每个子阶段独立完成编译、单测、竞态检测、UI 红线校验与端到端验证后再进入下一阶段。

---

## 0. 实施前必读约束与现有代码锚点

### 0.1 不可违反的工程红线
1. **纯 Go 核心红线**：`pkg/...`、`core/...`、`builtin/...` 必须 100% 保持 `CGO_ENABLED=0` 通过三平台 `go vet` 与单测；禁止引入任何带 CGO 的第三方依赖。
2. **数据库迁移单调递增**：已有 `001`–`006` 迁移严禁修改；本阶段严格新增：
   * `core/storage/migrations/007_agent_runtimes.sql`（Phase 5A）
   * `core/storage/migrations/008_users_and_lan_rooms.sql`（Phase 5B）
3. **安全与零明文凭证**：敏感 Token（`join_token`、注册中心令牌、企业 SSO Token、ACP 敏感环境变量）严禁写入 SQLite 或 `config.json`，统一通过 `SecretStore` 落盘系统密钥链；`PeerCard` 与群聊消息严禁泄露本机绝对路径。
4. **UI 与 i18n 铁律**：
   * 遵循 Owl **Amber-Obsidian** 语义配色体系，**严禁**出现 `purple` / `indigo` / `violet`；
   * **严禁**使用原生 `<select>` 与原生日期/时间输入框（统一用 `SimpleSelect`）；
   * 新增可见文案必须 100% 同步补齐 `frontend/src/i18n/locales/zh-CN.ts` 与 `en-US.ts`；
   * 后端新增任何 SSE 命名事件，**必须同步加入 `frontend/src/api/client.ts` 的 `SSE_NAMED_EVENTS` 白名单**。

### 0.2 关键现有代码锚点（优先复用，避免重复造轮子）

| 能力领域 | 现有文件 | 复用 / 改造方式 |
| :--- | :--- | :--- |
| SDK 身份与接口契约 | `pkg/sdk/interfaces.go`、`pkg/sdk/types.go` | 新增 `pkg/sdk/runtime.go`；在 `UserSession` 补齐 `UserName`/`AuthProvider`/`Department`/`AvatarURL` 并新增 `IdentityTokenVerifier` |
| 会话调度与执行器 | `core/session/runner.go`、`core/session/scheduler.go`、`core/session/store.go` | 将 `sessionRunner` 中的 ReAct 循环抽离至 `core/runtime/native`，`runner.go` 面向 `sdk.AgentRuntime` 调度 |
| 双向 stdio JSON-RPC & 进程组 | `core/plugin/jsonrpc.go`、`core/plugin/proc_unix.go`、`core/plugin/proc_windows.go` | 复用到 `core/runtime/acp`（建议抽公共传输/进程工具或按同构风格实现，确保子进程树在超时/取消/退出时无孤儿残留） |
| 持久化审批状态机 | `core/approval/`、`core/schedule/manager.go` | 复用三档审批策略（`allow_all` / `smart_deny` / `ask`），桥接 ACP `session/request_permission` 与群聊任务确认 |
| 通道网关与 `@` 路由 | `core/channel/gateway.go`、`core/channel/policy.go`、`core/channel/manager.go` | 群聊参考或接入通道路由语义，WebSocket 直接复用 `go.mod` 中已有的 `github.com/coder/websocket` |
| 微内核路由与前端桥接 | `core/kernel/kernel.go`、`core/kernel/api_http.go`、`core/kernel/routes_sessions.go` | 分别新增 `routes_runtimes.go`、`routes_lan_rooms.go`、`services_runtimes.go`、`services_lan_rooms.go` |

---

## 1. Phase 5A：可插拔 `AgentRuntime` 与纯 ACP 驱动

### 1.1 目标边界
* **只实现纯 ACP 标准协议（JSON-RPC 2.0 over stdio）**，不写脆弱的私有 CLI 输出文本解析器。
* 支持 5 种引擎模式：`Owl Native`（默认）+ 4 个内置 ACP 预设（`Claude Code`、`Codex`、`Gemini CLI`、`DeepSeek Harness`）+ 用户自定义 ACP 命令。
* 完整支持 Multi-root Workspace（`cwd` + `additionalDirectories` 能力协商、老适配器降级提示、只读路径二次写保护）与审批桥接。

### 1.2 分步编码清单

#### Step 5A.1 — 定义 `pkg/sdk/runtime.go`
* 新增 `AgentRuntime`、`RuntimeCapabilities`、`RuntimeSessionSpec`、`RuntimeTurnRequest`、`RuntimeTurnResult`、`RuntimeEvent`、`RuntimeEventSink`、`WorkspaceRoot`（含 `Path`、`ReadOnly`）。
* 在 `RuntimeEvent` 中定义统一事件种类：`thinking_delta`、`content_delta`、`observed_tool_call`、`observed_tool_result`、`plan_update`、`usage`、`notice`。
* 在 `pkg/sdk/types.go` 的 `Session` 结构中补充 `RuntimeID string`（默认 `"owl-native"`）和 `ExternalSessionID string`。

#### Step 5A.2 — 数据库迁移与 Runtime 预设存储
* 新增 `core/storage/migrations/007_agent_runtimes.sql`（DDL 见 [DESIGN.md §11.5](../DESIGN.md)）：
  * 新建 `agent_runtimes` 表；
  * `sessions` 表增加 `runtime_id`（默认 `'owl-native'`）与 `external_session_id`（默认 `''`）及索引。
* 在 `core/storage/` 新增 `runtimes.go`，并在初始化时幂等写入内置预设（不覆盖用户自定义修改）：
  * `owl-native` (`kind: "native"`)
  * `acp-claude` (`command: "claude-agent-acp"`, `args: []`, `add_dir_flag: "--add-dir"`；已从归档的 `claude-code-acp` 迁移至 `@agentclientprotocol/claude-agent-acp`)
  * `acp-codex` (`command: "codex-acp"`, `args: []`)
  * `acp-gemini` (`command: "gemini"`, `args: ["--acp"]`)
  * `acp-dsh` (`command: "dsh"`, `args: ["--profile", "acp"]`)

#### Step 5A.3 — 无回归重构 `core/runtime/native`
* 将 `core/session/runner.go` 当前的 ReAct 主循环（`PromptComposer` → `ChatStream` → `executeToolBatch` → `approval.Manager` → `subagent`）封装为 `core/runtime/native.Runtime`，实现 `sdk.AgentRuntime`。
* `core/session/runner.go` 改为按 `session.RuntimeID` 从 `RuntimeRegistry` 获取对应 `AgentRuntime` 执行 `EnsureSession` + `RunTurn` + `Cancel`。
* **门禁**：完成此步立刻跑 `CGO_ENABLED=0 go test ./core/session/... ./core/schedule/... ./core/subagent/... ./core/kernel/...`，确保现有所有会话、定时任务、子智能体、`/compact`、`/rewind` 行为 0 回归。

#### Step 5A.4 — 实现纯 Go `core/runtime/acp`
建议目录拆分：
* `core/runtime/acp/protocol.go`：ACP JSON-RPC 2.0 结构体定义（`initialize`、`session/new`、`session/load`、`session/resume`、`session/prompt`、`session/update`、`session/request_permission`、`session/cancel`）。
* `core/runtime/acp/client.go`：基于 `stdio` 的双向 JSON-RPC 客户端与跨平台进程组管理（macOS/Linux `Setpgid`、Windows Job Object/进程树回收；子进程 `stderr` 重定向到 `core/logging` 结构化日志便于排错）。
* `core/runtime/acp/runtime.go`：实现 `sdk.AgentRuntime`：
  1. **握手与能力缓存**：启动子进程后发 `initialize`，解析 `agentCapabilities`（记录 `supportsAdditionalDirectories`、`supportsLoadSession`、`supportsMCPServers`）。
  2. **Multi-root 路径映射**：
     * 选 `Workspace` 首个 `readonly == false` 路径为 `cwd`（全只读则取首路径）；其余路径构成 `additionalDirectories`；
     * 若 Agent 声明支持 `additionalDirectories`，直接随 `session/new` / `session/load` 传递；
     * 若不支持且预设配了 `add_dir_flag`（如 `--add-dir`），在拉起进程时附加参数；否则通过 `notice` 事件提醒 UI「当前引擎仅支持主目录」。
  3. **观测态落库**：解析 `session/update` 的思考增量、文本增量、工具调用/更新、执行计划，写入 `session_events` 时附加 `"observed": true, "runtime_id": ...`，Owl 不二次执行工具。
  4. **双向权限审批桥接**：收到 Agent 反向请求 `session/request_permission` 时：
     * 先做**只读路径守卫**：若目标路径落在 `workspace_paths.readonly = 1` 下且涉及写/删，强制按高危人工审批处理（即使 `smart_deny` 也不自动放行）；
     * 再按当前会话/定时任务/群聊的 `ApprovalPolicy`（`allow_all` / `smart_deny` / `ask`）自动放行或挂起创建 `approval.Ticket` 推送桌面/IM，待用户批准/拒绝后返回对应 ACP 权限应答；
     * 若用户点击停止（`Cancel`），立即发送 `session/cancel` 并解除挂起。
* `core/runtime/acp/probe.go`：连通性探活（检查 `exec.LookPath(command)`、拉起执行 `initialize` 校验握手与能力清单，超时 5s 自动关闭）。

#### Step 5A.5 — HTTP API 与前端工作台接入
* 新增 `core/kernel/routes_runtimes.go` 与 `services_runtimes.go`：
  * `GET /api/v1/runtimes`、`POST /api/v1/runtimes`、`PUT /api/v1/runtimes/:id`、`DELETE /api/v1/runtimes/:id`、`POST /api/v1/runtimes/:id/probe`；
  * `POST /api/v1/sessions` 与 `PATCH /api/v1/sessions/:id` 支持传入 `runtime_id`；
  * `SSE_NAMED_EVENTS` 如新增 `runtime.updated` 同步登记到 `frontend/src/api/client.ts`。
* 前端改造：
  * 设置中心新增「Agent 引擎（Runtimes）」页签（预设展示、本机命令检测、一键探活展示能力标签如「多目录」「审批桥接」「MCP 透传」、支持新增自定义 ACP 引擎）；
  * 新建对话/欢迎屏及会话顶部支持选择运行引擎（`Owl Native` / 已启用的 ACP 引擎）；
  * 对 `observed: true` 工具事件无缝复用 `AITool` / `AIReasoning` 卡片，并在卡片微标显示来源 Runtime（遵守 Amber-Obsidian 配色，严禁紫色系）。

#### Step 5A.6 — Phase 5A 专项测试
* 在 `core/runtime/acp/runtime_test.go` 中编写一个纯 Go Mock ACP stdio 子进程（`TestHelperProcess` 模式，零外部 CLI 依赖，可在任意 CI 跑通），完整覆盖：
  1. `initialize` 协商成功 + `additionalDirectories` 透传；
  2. 老适配器无 `additionalDirectories` 时的降级提示；
  3. 流式思考/正文 + 观测态工具调用落库（确认不触发 Owl 本地工具二次执行）；
  4. `session/request_permission` 桥接（`allow_all` 自动放行、`ask` 挂起后批准/拒绝、`readonly` 路径写操作强制拦截）；
  5. `Cancel` 触发 `session/cancel` 并干净回收子进程，`-race` 零竞态。

---

## 2. Phase 5B：统一用户身份层 + 局域网多 Owl 群聊（Host 模式）

### 2.1 目标边界
* 建立统一 `users` 表与 `UserSession` / `IdentityTokenVerifier` 契约，严格分离「真实用户（User）」与「本机项目节点（Peer）」。
* 支持局域网内多台 Owl 以 **Host-Spoke（房主内置轻量 RoomHub）** 组成群聊：每个 Owl 在一个群里绑定本机 **1 个 Project（Workspace）**，对应 1 条独立持久化的 `lan_group` 会话，房间解散后各端保留历史由用户自决。
* 严格守住 **Zero RCE** 边界，复用三档策略（`allow_all` / `smart_deny` / `ask`）+ 视角投影 + `@` 门控 + `max_auto_hops` 熔断。

### 2.2 分步编码清单

#### Step 5B.1 — 补齐 `pkg/sdk` 身份契约与 `users` 持久化
* `pkg/sdk/types.go`：扩展 `UserSession` 补充 `UserName`、`AuthProvider`、`Department`、`AvatarURL`；新增 `UserIdentityClaim`。
* `pkg/sdk/interfaces.go`：新增可选接口 `IdentityTokenVerifier`（`VerifyIdentityToken(ctx, token) (*UserIdentityClaim, error)`），与现有 `AuthProvider` 解耦兼容。
* 新增 `core/storage/migrations/008_users_and_lan_rooms.sql`（完整 DDL 见 [DESIGN.md §12.7](../DESIGN.md)）：
  * `users`、`lan_rooms`、`lan_room_peers`、`sessions.session_kind`（`standard` | `lan_group`）。
* 新增 `core/storage/users.go`：
  * 启动时检查 `users` 是否存在 `is_local = 1` 记录；若无则自动生成 `user_id = "local_" + ulid`、`auth_provider = "local"`，以系统当前用户名初始化 `user_name` 与 `display_name`；
  * 提供 `UpsertLocalUser`、`UpsertRemoteUser`、`GetLocalUser` 接口。

#### Step 5B.2 — 实现 `core/lanroom/` 核心模块
建议目录拆分：
* `core/lanroom/protocol.go`：定义 `PeerCard`（嵌套 `UserCard`：`user_id`/`user_name`/`display_name`/`department`/`avatar_url`/`auth_provider` + 节点字段 `peer_id`/`agent_handle`/`project_name`/`project_summary`/`runtime_label`/`state`）及 7 类 WebSocket JSON 帧（`room.join`、`room.snapshot`、`room.peer_state`、`room.msg_post`、`room.msg_broadcast`、`room.invite_push`、`room.dissolve`）。**严格白名单反序列化，绝不接受任何工具/命令执行字段。**
* `core/lanroom/hub.go`：内置 Host RoomHub（使用 `github.com/coder/websocket`）：
  * 监听局域网可用端口（支持配置固定端口或自动分配），生成高熵一次性/房间级 `join_token`（房主侧存系统密钥链）；
  * 若配置了 `IdentityTokenVerifier`，在 `room.join` 时校验 `auth_token` 并强制以核验后的 `user_id`/`user_name` 覆盖客户端声明（防冒名）；
  * 维护房间单调递增 `seq`、幂等 `client_msg_id` 去重、内存+SQLite 环形缓存供 `last_seq` 断线补拉；
  * 成员断开更新 `state = "offline"` 广播；房主调用 `Dissolve` 时广播 `room.dissolve` 后优雅关闭监听，不删除本地会话。
* `core/lanroom/client.go`：Peer WebSocket 客户端，支持心跳保活、指数退避自动重连、`last_seq` 断点续传与本机状态变更上报（`thinking` / `waiting_approval` / `draft_pending` / `online`）。
* `core/lanroom/discovery.go`：抽象 `PeerDiscovery` 接口；Phase 5B 实现「邀请链接/房间码解析（`owl-room://...`）」与可选纯 Go 局域网 mDNS 发现。
* `core/lanroom/orchestrator.go`：
  * **视角投影**：拉取群聊历史构造 `RuntimeTurnRequest`，将房间花名册（含 `display_name (user_name)`、`@handle`、`project_name`、`project_summary`）注入系统上下文；仅将本机 Agent 自己的历史回复标为 `assistant`，他人人类与其他 Owl 标为带结构化前缀的 `user`；
  * **`@` 门控与 `max_auto_hops` 熔断**：默认仅命中本机 `@handle` 或 `@all` 唤醒；人类消息重置 `hop_count = 0`，Agent 链式回复递增 `hop_count`，达到 `max_auto_hops`（默认 3）自动挂起并写入 `system_notice` 提示人类介入；
  * **三档策略状态机**：
    * `ask`：被 `@` 触发先建本机任务确认单；工具审批按 `ask` 走；生成回复进入 `draft_pending` 待本机同事确认/微调后才发 `room.msg_post`；
    * `smart_deny`（默认）：自动接收只读分析；写/高危工具走本机审批；无代码修改时自动回复，发生过代码修改时支持草稿确认或摘要发出；
    * `allow_all`：自动接收、执行并回复（仍受 `max_auto_hops` 熔断保护）。
  * **兼容 `OwlNativeRuntime` 与 `ACPAgentRuntime`**：因为群聊协调器只调用 `session.Scheduler` / `sdk.AgentRuntime`，不同同事可以在同一个群里自由混用 Owl Native、Claude Code、Codex、Gemini CLI、DSH。

#### Step 5B.3 — `builtin/channel-lan-room/` 与后端 API
* 将局域网群聊事件接回 `EventBus`（新增事件如 `lan_room.updated`、`lan_room.peer_updated`、`lan_room.draft_pending`，同步加入 `frontend/src/api/client.ts` 的 `SSE_NAMED_EVENTS` 白名单）。
* 新增 `core/kernel/routes_lan_rooms.go` & `services_lan_rooms.go`：
  * 个人身份设置：`GET/PUT /api/v1/user/profile`；
  * 房间管理：`POST /api/v1/lan-rooms`（建房 Host）、`POST /api/v1/lan-rooms/join`（加入 Peer）、`GET /api/v1/lan-rooms`、`GET /api/v1/lan-rooms/:id`、`PATCH /api/v1/lan-rooms/:id/policy`、`POST /api/v1/lan-rooms/:id/dissolve`、`POST /api/v1/lan-rooms/:id/leave`；
  * 消息与草稿：`POST /api/v1/lan-rooms/:id/messages`、`POST /api/v1/lan-rooms/:id/drafts/:draftId/send`、`DELETE /api/v1/lan-rooms/:id/drafts/:draftId`。

#### Step 5B.4 — 前端 UI 落地
* **侧边栏归属**：每个 `lan_group` 会话归属在其绑定的 Project 下，带专属群聊徽章与在线/已解散状态点；已解散房间仍保留在列表内可查阅或手动右键删除。
* **创建 / 加入群聊弹窗**：选择绑定本机 1 个 Project、选择运行引擎（Owl Native / ACP）、设置本机 `@handle` 与三档策略；建房后提供一键复制邀请码与局域网地址。
* **群聊主视图**：
  * 顶栏展示房间名、成员数、当前本机绑定项目、本机三档策略切换器（复用 `ApprovalModePopover` 风格）、邀请码按钮、解散/退出按钮；
  * 右侧成员花名册抽屉：展示每位成员的 `display_name (user_name)`、`@handle`、`project_name`、`runtime_label` 与实时状态徽标（在线 / 思考中 / 等待对方审批 / 草稿待确认 / 离线）；
  * 输入框支持 `@` 自动补全群成员句柄；
  * 本机处于 `draft_pending` 时，在输入框上方弹出可编辑的「外发草稿确认条」（支持修改文本后发送或丢弃）；
  * 房主解散后顶部展示只读归档横幅，禁用发送框，保留全部历史与导出能力。

#### Step 5B.5 — Phase 5B 专项集成测试
* 在 `core/lanroom/lanroom_e2e_test.go` 中同进程启动 `1 Host + 2 Peers`（各自独立内存/临时目录 SQLite、独立临时项目路径、其中至少 1 个挂 Mock ACP Runtime），验证：
  1. 三端消息定序 `seq` 完全一致，模拟 Peer 断线重连后 `last_seq` 补齐无丢无重；
  2. `@peer-b` 仅触发 Peer B 本机运行，Peer A/C 保持静默；
  3. 视角投影正确区分 `Human` / `Agent` 与 `display_name (user_name)`，且 `PeerCard` 不含任何本机绝对路径；
  4. `ask` 模式下草稿拦截与确认外发；`smart_deny` 下写操作仅弹在目标 Peer 本机；
  5. 互 `@` 超过 `max_auto_hops` 自动熔断，人类发言后计数器归零；
  6. 房主 `Dissolve` 后，三端本地会话状态切为 `ended` 且历史记录 100% 保留；
  7. 开启 Mock `IdentityTokenVerifier` 时，伪造 `user_id` 的节点被 Hub 拒绝。

---

## 3. Phase 5C：可选注册中心（`owl-registry`）与独立中继（`owl-relay`）

### 3.1 `cmd/owl-registry`（极简在线通讯录，不转发聊天内容）
* 独立纯 Go 二进制（`CGO_ENABLED=0`，零外部数据库依赖，内存表 + TTL 清理即可）；
* 接口：`POST /api/v1/register`、`POST /api/v1/heartbeat`、`GET /api/v1/peers?q=&department=`（按 `user_id` 聚合名下在线 Owl 节点）、`POST /api/v1/invite` + WS 推送通道；
* Owl 客户端新增 `core/lanroom/discovery_registry.go` 实现 `PeerDiscovery`，并在设置中心提供「团队注册中心（地址 + 密钥/企业令牌）」配置项与建群「在线同事搜索勾选」界面。

### 3.2 `cmd/owl-relay`（按需独立中继）
* 直接复用 `core/lanroom/hub.go`，不重复实现房间协议；
* 仅需将房间创建/连接地址配置为内网 Relay URL，客户端零协议改动即可获得跨网段与房主关机不断线能力。

---

## 4. 每阶段合并前必跑验收门禁

```bash
# 1. 前端构建与类型校验
/opt/homebrew/bin/fnm exec --using=default npm --prefix frontend run build

# 2. UI 红线检查（严禁紫色系、原生 <select>、原生日期时间框）
! grep -rnE 'purple|indigo|violet|<select[ >]|type="(date|datetime-local|time)"' frontend/src/

# 3. 中英文 i18n 键 100% 对称校验（可按项目脚本或 node 快速比对 zh-CN.ts / en-US.ts）

# 4. 三平台纯 Go 静态检查
/opt/homebrew/bin/go vet -tags "nomsgpack private_mac_apis" ./...
GOOS=windows GOARCH=amd64 CGO_ENABLED=0 /opt/homebrew/bin/go vet ./...
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 /opt/homebrew/bin/go vet -tags headless ./cmd/owl ./core/... ./pkg/... ./builtin/...

# 5. 全量纯 Go 单元测试（含新增 runtime / lanroom 包）
CGO_ENABLED=0 /opt/homebrew/bin/go test -count=1 ./core/... ./pkg/... ./builtin/...

# 6. 并发竞态检测
/opt/homebrew/bin/go test -count=1 -race \
  ./core/runtime/... ./core/lanroom/... ./core/session/... \
  ./core/approval/... ./core/schedule/... ./core/channel/... ./core/kernel/...
```
