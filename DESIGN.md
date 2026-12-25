# Owl — 详细技术设计文档（v1.3 / 含 Phase 5 ACP、局域网群聊与 Phase 6 多设备控制设计）

> **关联需求文档**：[PRD.md](file:///Users/wangqi/CodeProject/AIProject/Owl/PRD.md)（v0.6）  
> **设计范围**：覆盖 Owl 整体核心底座契约，细化 Phase 1–3 核心实现，在第 11–12 章定义 **Phase 5（纯 ACP 可插拔 `AgentRuntime` 与局域网多 Owl 联机群聊 / 注册中心演进）**，并在第 13 章定义 **Phase 6（局域网多设备统一控制 Option B）** 的完整协议、安全红线与存储设计。

---

## 1. 架构原则与性能体验策略

### 1.1 模块依赖红线

```text
cmd/owl (Wails v3 外壳、系统托盘、HTTP 中间件)
   │
   ├──▶ core/* (纯 Go 微内核业务实现，可独立 CGO_ENABLED=0 编译与单测)
   │       │
   │       └──▶ pkg/sdk (零内部依赖的纯 Go 接口与领域 DTO)
   │
   └──▶ builtin/* & custom/* (仅依赖 pkg/sdk，绝不 import core/* 内部包)
```

* **纯 Go 验证红线**：每次提交必须保证 `CGO_ENABLED=0 go test ./core/... ./pkg/... ./builtin/...` 全绿；仅 `cmd/owl` 在 macOS/Linux 下因 Wails v3 原生 WebView/GTK 绑定启用 CGO。
* **企业二开隔离**：`custom/` 下的模块通过统一 `Registry` 注册入口注入，无需改动 `core/` 任意文件。

### 1.2 启动速度与交互流畅度策略

遵循 **“安装包 < 20MB、冷启动 < 1s、交互丝滑流畅（不硬性限制常驻内存）”** 的工程策略：

1. **极速冷启动（< 1s）**：
   * 启动主路径只执行：`ConfigPipeline` 加载 → SQLite 打开与 Migration 检查 → 加载 Workspace/最近会话元数据 → 显示主窗口；
   * 后台异步完成：历史向量索引预热至内存、次要插件初始化、系统密钥链按需读取。
2. **以内存换极致流畅度**：
   * **Keep-Alive 视图容器**：侧边栏独立微应用（`<iframe>`）与右侧详情面板切换时默认采用保活挂载（隐藏而非销毁），切换零白屏闪烁、零状态丢失；
   * **向量索引内存常驻**：Phase 2 启用 Embedding 后，将活跃向量切片常驻内存缓存，余弦检索耗时控制在毫秒级；
   * **流式 60fps 节流渲染**：后端高频 Token 增量在前端以 `requestAnimationFrame`（~16ms 合帧）合并写入 Store，长对话采用虚拟滚动，避免高频 DOM 重排卡顿。

---

## 2. 本地存储与 SQLite 完整 DDL 设计（`core/storage`）

### 2.1 数据库驱动与连接策略

* 驱动：`modernc.org/sqlite`（纯 Go，内置 FTS5，无 CGO）。
* 数据目录：
  * macOS：`~/Library/Application Support/Owl/owl.db`
  * Linux：`$XDG_DATA_HOME/owl/owl.db`（回退 `~/.local/share/owl/owl.db`）
* 连接初始化 PRAGMA：
  ```sql
  PRAGMA journal_mode = WAL;
  PRAGMA synchronous = NORMAL;
  PRAGMA foreign_keys = ON;
  PRAGMA busy_timeout = 5000;
  PRAGMA temp_store = MEMORY;
  ```
* 并发策略：SQLite 写操作通过单写入池（`MaxOpenConns(1)` 的 Writer 或序列化事务封装）+ 只读连接池并发读（WAL 支持读写完全并发），彻底避免 `SQLITE_BUSY`。

### 2.2 核心表结构 DDL（`migrations/001_init.sql`）

```sql
-- 0. Schema 版本记录
CREATE TABLE IF NOT EXISTS schema_migrations (
    version     INTEGER PRIMARY KEY,
    applied_at  INTEGER NOT NULL
);

-- 1. 工作区（项目）主表
CREATE TABLE IF NOT EXISTS workspaces (
    id                  TEXT PRIMARY KEY,          -- ULID/UUIDv7
    name                TEXT NOT NULL,
    description         TEXT NOT NULL DEFAULT '',
    memory_enabled      INTEGER NOT NULL DEFAULT 1, -- 该项目记忆独立开关（1=开启, 0=关闭）
    memory_storage_mode TEXT NOT NULL DEFAULT 'app_data'
                        CHECK (memory_storage_mode IN ('app_data', 'workspace_dot_owl')), -- 默认数据目录防污染 Git
    created_at          INTEGER NOT NULL,          -- Unix ms
    updated_at          INTEGER NOT NULL
);

-- 2. 工作区关联目录（Multi-root，1 个或多个本地路径）
CREATE TABLE IF NOT EXISTS workspace_paths (
    id           TEXT PRIMARY KEY,
    workspace_id TEXT NOT NULL REFERENCES workspaces(id) ON DELETE CASCADE,
    path         TEXT NOT NULL,            -- 规范化后的绝对路径（EvalSymlinks + Clean）
    readonly     INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    UNIQUE(workspace_id, path)
);
CREATE INDEX IF NOT EXISTS idx_workspace_paths_ws ON workspace_paths(workspace_id);

-- 3. 会话主表（Chat / Task 双模式，支持就地升级、分支头指针、子智能体层级与无痕模式）
CREATE TABLE IF NOT EXISTS sessions (
    id                TEXT PRIMARY KEY,
    mode              TEXT NOT NULL CHECK (mode IN ('chat', 'task')),
    workspace_id      TEXT REFERENCES workspaces(id) ON DELETE SET NULL,
    parent_session_id TEXT REFERENCES sessions(id) ON DELETE CASCADE, -- 子智能体父会话 ID（根会话为 NULL）
    parent_run_id     TEXT NOT NULL DEFAULT '',
    subagent_role     TEXT NOT NULL DEFAULT '', -- 空串为主会话，非空如 'research'/'worker'
    incognito         INTEGER NOT NULL DEFAULT 0, -- 1 = 无痕模式（不读不写长期记忆）
    head_event_id     TEXT,                   -- 当前活跃分支最新事件 ID（支持未来 Fork）
    title             TEXT NOT NULL DEFAULT '新对话',
    status            TEXT NOT NULL DEFAULT 'idle'
                      CHECK (status IN ('idle', 'running', 'waiting_approval', 'error')),
    model_override    TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    updated_at        INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_sessions_ws ON sessions(workspace_id);
CREATE INDEX IF NOT EXISTS idx_sessions_parent ON sessions(parent_session_id);
CREATE INDEX IF NOT EXISTS idx_sessions_updated ON sessions(updated_at DESC);

-- 4. 渠道会话绑定表（支撑 desktop / feishu 多端同步与 /sessions /switch）
CREATE TABLE IF NOT EXISTS channel_bindings (
    channel_id            TEXT NOT NULL,   -- 如 'channel:desktop' / 'channel:feishu'
    external_chat_id      TEXT NOT NULL,   -- IM 会话/群 ID 或桌面窗口标签 ID
    session_id            TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    owner_channel_user_id TEXT NOT NULL DEFAULT '', -- 绑定的本机所有者在 IM 侧的用户 ID
    created_at            INTEGER NOT NULL,
    updated_at            INTEGER NOT NULL,
    PRIMARY KEY (channel_id, external_chat_id)
);
CREATE INDEX IF NOT EXISTS idx_channel_bindings_session ON channel_bindings(session_id);

-- 5. Append-only 会话事件流（核心不可变日志，天然支持回放、分叉与 JSONL 导出）
CREATE TABLE IF NOT EXISTS session_events (
    id              TEXT PRIMARY KEY,
    session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    seq             INTEGER NOT NULL,      -- 单会话内严格单调递增（1, 2, 3...）
    parent_event_id TEXT,                  -- 父事件 ID，支持未来树状分叉（Fork）
    run_id          TEXT NOT NULL DEFAULT '',
    event_type      TEXT NOT NULL CHECK (event_type IN (
        'user_message',
        'assistant_message',
        'tool_call',
        'tool_result',
        'approval_requested',
        'approval_resolved',
        'job_callback',
        'subagent_spawned',
        'subagent_completed',
        'mode_upgraded',
        'system_notice'
    )),
    source_channel  TEXT NOT NULL DEFAULT 'channel:desktop',
    payload_json    TEXT NOT NULL,         -- 结构化事件载荷（JSON）
    created_at      INTEGER NOT NULL,
    UNIQUE(session_id, seq)
);
CREATE INDEX IF NOT EXISTS idx_session_events_session_seq ON session_events(session_id, seq);
CREATE INDEX IF NOT EXISTS idx_session_events_parent ON session_events(parent_event_id);

-- 6. 持久化挂起审批单（重启不丢失，跨端条件更新防重，支持子智能体审批冒泡）
CREATE TABLE IF NOT EXISTS approvals (
    id                TEXT PRIMARY KEY,
    session_id        TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE, -- 面向用户展示的主会话 ID
    origin_session_id TEXT NOT NULL DEFAULT '', -- 实际触发审批的源会话 ID（子智能体冒泡时 != session_id）
    run_id            TEXT NOT NULL,
    tool_call_id      TEXT NOT NULL,        -- 对应 LLM tool_call_id
    source_type       TEXT NOT NULL CHECK (source_type IN ('agent', 'subagent', 'plugin')),
    source_id         TEXT NOT NULL DEFAULT 'core',
    tool_name         TEXT NOT NULL,
    risk_level        TEXT NOT NULL CHECK (risk_level IN ('L1', 'L2', 'L3')),
    summary_json      TEXT NOT NULL,        -- 可读化渲染载荷（命令高亮 / Unified Diff / 路径）
    args_json         TEXT NOT NULL,        -- 原始工具参数 JSON（供重启后执行）
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'approved', 'rejected', 'cancelled')),
    allow_session     INTEGER NOT NULL DEFAULT 0, -- L2 是否勾选「本次会话不再询问」
    operator_channel  TEXT NOT NULL DEFAULT '',
    operator_id       TEXT NOT NULL DEFAULT '',
    reject_reason     TEXT NOT NULL DEFAULT '',
    created_at        INTEGER NOT NULL,
    resolved_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_approvals_session_status ON approvals(session_id, status);

-- 7. 会话级 L2 免确认授权记录
CREATE TABLE IF NOT EXISTS session_l2_grants (
    session_id  TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    tool_name   TEXT NOT NULL,
    granted_at  INTEGER NOT NULL,
    PRIMARY KEY (session_id, tool_name)
);

-- 8. 记忆与知识库切片索引（Markdown 文件为单一事实源，本表为可重建派生检索索引）
CREATE TABLE IF NOT EXISTS memory_chunks (
    id              TEXT PRIMARY KEY,
    scope           TEXT NOT NULL CHECK (scope IN ('global', 'workspace')),
    tier            TEXT NOT NULL DEFAULT 'L2_daily'
                    CHECK (tier IN ('L1_core', 'L2_daily', 'knowledge')),
    workspace_id    TEXT,
    file_path       TEXT NOT NULL DEFAULT '', -- 对应 Markdown 文件路径
    file_mtime      INTEGER NOT NULL DEFAULT 0,
    archived        INTEGER NOT NULL DEFAULT 0, -- 1 = 已超期归档，默认不参与常规召回
    content         TEXT NOT NULL,         -- 原始可读内容
    tokenized_text  TEXT NOT NULL,         -- 经中英文分词/CJK Bigram 预处理后的检索文本
    embedding_blob  BLOB,                  -- 小端 float32 向量字节流（Phase 2 填充）
    embedding_dim   INTEGER NOT NULL DEFAULT 0,
    embedding_model TEXT NOT NULL DEFAULT '',
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_memory_chunks_scope_ws ON memory_chunks(scope, workspace_id, tier, archived);
CREATE INDEX IF NOT EXISTS idx_memory_chunks_file ON memory_chunks(file_path);

CREATE VIRTUAL TABLE IF NOT EXISTS memory_chunks_fts USING fts5(
    chunk_id UNINDEXED,
    tokenized_text,
    tokenize = 'unicode61 remove_diacritics 2'
);

CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ai AFTER INSERT ON memory_chunks BEGIN
    INSERT INTO memory_chunks_fts(chunk_id, tokenized_text) VALUES (new.id, new.tokenized_text);
END;
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_ad AFTER DELETE ON memory_chunks BEGIN
    DELETE FROM memory_chunks_fts WHERE chunk_id = old.id;
END;
CREATE TRIGGER IF NOT EXISTS trg_memory_chunks_au AFTER UPDATE OF tokenized_text ON memory_chunks BEGIN
    DELETE FROM memory_chunks_fts WHERE chunk_id = old.id;
    INSERT INTO memory_chunks_fts(chunk_id, tokenized_text) VALUES (new.id, new.tokenized_text);
END;

-- 9. 统一审计日志（Agent 与所有运行期插件/微应用强制写入）
CREATE TABLE IF NOT EXISTS audit_logs (
    id              TEXT PRIMARY KEY,
    actor           TEXT NOT NULL DEFAULT 'local',
    source          TEXT NOT NULL,         -- 'agent' 或 'plugin:<plugin_id>'
    session_id      TEXT NOT NULL DEFAULT '',
    action          TEXT NOT NULL,         -- 如 'llm.chat' / 'tool.exec' / 'approval.resolve'
    decision        TEXT NOT NULL,         -- 'allow' / 'deny' / 'pending' / 'error'
    payload_summary TEXT NOT NULL,         -- 脱敏后的摘要 JSON
    created_at      INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_audit_logs_time ON audit_logs(created_at DESC);
CREATE INDEX IF NOT EXISTS idx_audit_logs_source ON audit_logs(source, created_at DESC);

-- 10. 运行期插件专属隔离 KV 存储（预建表，Phase 3 启用）
CREATE TABLE IF NOT EXISTS plugin_kv (
    plugin_id  TEXT NOT NULL,
    key        TEXT NOT NULL,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL,
    PRIMARY KEY (plugin_id, key)
);

-- 11. 应用非敏感配置表（本地用户设置）
CREATE TABLE IF NOT EXISTS app_settings (
    key        TEXT PRIMARY KEY,
    value_json TEXT NOT NULL,
    updated_at INTEGER NOT NULL
);

-- 12. 长时间异步后台任务表（长耗时 Shell / 异步子智能体 / 插件回调）
CREATE TABLE IF NOT EXISTS background_jobs (
    id              TEXT PRIMARY KEY,
    session_id      TEXT NOT NULL REFERENCES sessions(id) ON DELETE CASCADE,
    run_id          TEXT NOT NULL DEFAULT '',
    job_type        TEXT NOT NULL CHECK (job_type IN ('shell', 'subagent', 'plugin')),
    status          TEXT NOT NULL DEFAULT 'running'
                    CHECK (status IN ('running', 'completed', 'failed', 'cancelled', 'interrupted')),
    description     TEXT NOT NULL,         -- 命令摘要或子智能体任务描述
    pid             INTEGER NOT NULL DEFAULT 0, -- Shell 进程组 PGID，供重启孤儿检测
    log_path        TEXT NOT NULL DEFAULT '',   -- 流式输出落盘日志文件
    exit_code       INTEGER,
    result_summary  TEXT NOT NULL DEFAULT '',
    notify_mode     TEXT NOT NULL DEFAULT 'wakeup_agent'
                    CHECK (notify_mode IN ('wakeup_agent', 'notify_only')),
    started_at      INTEGER NOT NULL,
    finished_at     INTEGER
);
CREATE INDEX IF NOT EXISTS idx_background_jobs_session ON background_jobs(session_id, status);

-- 13. 待审记忆收件箱（Staging Inbox，防止低质量对话直接污染 MEMORY.md）
CREATE TABLE IF NOT EXISTS memory_candidates (
    id                TEXT PRIMARY KEY,
    scope             TEXT NOT NULL CHECK (scope IN ('global', 'workspace')),
    workspace_id      TEXT,
    target_tier       TEXT NOT NULL DEFAULT 'L1_core'
                      CHECK (target_tier IN ('L1_core', 'L2_daily')),
    source_session_id TEXT NOT NULL DEFAULT '',
    proposed_content  TEXT NOT NULL,
    conflict_chunk_id TEXT NOT NULL DEFAULT '', -- 若检测到与已有记忆相似/冲突，供 UI 展示对比
    status            TEXT NOT NULL DEFAULT 'pending'
                      CHECK (status IN ('pending', 'accepted', 'rejected')),
    created_at        INTEGER NOT NULL,
    resolved_at       INTEGER
);
CREATE INDEX IF NOT EXISTS idx_memory_candidates_status ON memory_candidates(status, created_at DESC);
```

### 2.3 操作系统原生密钥链封装（`core/storage/keychain`）

* 采用纯 Go 密钥链适配（macOS Keychain / Linux Secret Service D-Bus，底层零 CGO）。
* 命名空间按白标 `appName` 隔离：`service = "com.owl." + slug(brand.AppName)`，避免个人版 Owl 与企业白标版 CorpOwl 互相覆盖凭证。
* Key 命名约定：`provider.<provider_id>.api_key`、`auth.<provider_id>.refresh_token`、`channel.<channel_id>.secret`。

### 2.4 事件流投影与标准一键导出（`core/session/export.go`）

* **上下文投影（Event Projection）**：从 `sessions.head_event_id` 沿 `parent_event_id` 回溯出线性事件链（单分支场景直接按 `seq ASC` 读取），按需投影为：
  1. **LLM 上下文 `[]sdk.ChatMessage`**（过滤 `system_notice` / `mode_upgraded` 等 UI 控制事件，聚合 `tool_call` 与对应 `tool_result`）；
  2. **前端渲染时间线**（保留审批记录、来源渠道徽章、模式升级分界线）。
* **一键导出**：
  * **标准 JSONL**：第 1 行输出元信息头 `{"type":"session_meta","schema_version":1,"session":...}`，后续每行一条完整 `session_events` JSON；
  * **可读 Markdown**：生成带标题、创建时间、绑定 Workspace 路径、对话正文、折叠 `<details>` 工具调用/Diff 与审批决策的整洁文档。

---

## 3. 分级配置、实时热更新、导入导出与结构化诊断日志（`core/config` + `core/logging`）

### 3.1 配置加载管线与白标锁定模型

```go
type ConfigLoader interface {
    Name() string
    Load(ctx context.Context) (*ConfigPatch, error)
}
```

启动加载严格按以下 **5 阶段管线**执行：

| 阶段 | Loader | 说明 |
| :--- | :--- | :--- |
| 1 | `BrandEmbeddedLoader` | 解析 `//go:embed brand.config.json`，产出初始配置与 `lockedPaths`（如 `models.defaultBaseUrl`、`approval.shellExec`、`auth.provider`） |
| 2 | `EnvConfigLoader` | 读取环境变量（`OWL_MODEL_BASE_URL`、`OWL_PROXY_URL`、`OWL_DATA_DIR`、`OWL_LOG_LEVEL` 等）覆盖非锁定默认值 |
| 3 | `LocalFileConfigLoader` | 加载本地 `config.json` 与 SQLite `app_settings` 中的用户偏好 |
| 4 | `RemoteConfigLoader` | **Phase 1 注入空实现 `NoopRemoteConfigLoader`**（直接返回 `nil, nil`，不触发网络调用）；企业二开可在 `custom/` 替换为 HTTP/gRPC 远端策略拉取器，并允许追加新的 `lockedPaths` |
| 5 | `LockPolicyEnforcer` | 遍历最终 `lockedPaths`，用 `BrandEmbedded`（及未来 `RemoteConfig`）的锁定值强制覆盖低优先级来源；记录 `EffectiveConfig.LockedPaths` 供前端渲染只读锁态 |

* **写保护校验**：前端保存任何配置变更时，`ConfigManager.Update()` 在落盘前校验目标字段是否命中 `LockedPaths`，命中直接返回 `ErrConfigLocked`，杜绝前端绕过。

### 3.2 Agent 运行时配置实时热更新（无重启生效）

`ConfigManager` 在内存中通过 **`atomic.Pointer[EffectiveConfig]`** 持有不可变配置快照：
* **读路径无锁零开销**：每次发起 LLM 请求、工具执行、子智能体派发或提示词拼装前，直接 `cfg := cfgMgr.Current()` 读取最新快照；
* **写路径原子生效**：用户修改任意设置后，经 `LockPolicyEnforcer` 校验 → 落盘 → 原子替换快照 → 发布 `config.updated` 事件（HTTP Client 代理/超时策略、动态 `slog.LevelVar`、内存缓存阈值立即刷新），**全程无需重启应用**。

核心可实时热调的 `RuntimeConfig` 参数：

```go
type RuntimeConfig struct {
    // 模型调用与容错
    LLMTimeoutSec          int     `json:"llm_timeout_sec"`            // 单次请求总超时（默认 120s）
    LLMFirstByteTimeoutSec int     `json:"llm_first_byte_timeout_sec"` // 流式首包 TTFT 超时，防假死（默认 30s）
    MaxRetries             int     `json:"max_retries"`                // 429/5xx/网络抖动重试次数（默认 3）
    RetryBackoffMs         int     `json:"retry_backoff_ms"`           // 指数退避基数（默认 1000ms）
    MaxToolTurns           int     `json:"max_tool_turns"`             // 单次对话最大 ReAct 轮次，防死循环（默认 25）
    ContextCompactRatio    float64 `json:"context_compact_ratio"`      // 触发上下文滚动摘要的窗口占比（默认 0.75）

    // Shell 与异步任务
    ShellSyncWaitSec       int     `json:"shell_sync_wait_sec"`        // 超过此秒数自动转后台 Job 并启用完成回调（默认 10s）
    ShellMaxTimeoutSec     int     `json:"shell_max_timeout_sec"`      // 后台 Shell 最大硬超时（默认 1800s）

    // 子智能体调度限流
    MaxSubagentDepth       int     `json:"max_subagent_depth"`         // 最大嵌套深度，防无限递归（默认 2）
    MaxConcurrentSubagents int     `json:"max_concurrent_subagents"`   // 单会话最大并行子智能体数（默认 4）

    // 分级记忆开关与防污染参数（全部实时热生效）
    MemoryEnabled          bool    `json:"memory_enabled"`             // 记忆系统总开关（默认 true）
    GlobalMemoryEnabled    bool    `json:"global_memory_enabled"`      // 全局记忆独立开关（默认 true）
    WorkspaceMemoryEnabled bool    `json:"workspace_memory_enabled"`   // 项目记忆独立开关（默认 true，同时受项目级开关控制）
    MemoryMode             string  `json:"memory_mode"`                // "manual" | "gated_auto"（默认 "gated_auto"）
    MemoryCoreTokenBudget  int     `json:"memory_core_token_budget"`   // MEMORY.md 注入上限（默认 2000 Tokens）
    MemoryDailyRetainDays  int     `json:"memory_daily_retain_days"`   // L2 每日笔记自动归档天数（默认 30 天）
    MemoryRequireApproval  bool    `json:"memory_require_approval"`    // 自动提炼进 L1 是否经待审收件箱（默认 true）

    // 运维与排错
    LogLevel               string  `json:"log_level"`                  // "debug" | "info" | "warn" | "error"（实时切换）
    DebugDumpLLMIO         bool    `json:"debug_dump_llm_io"`          // 排错开关：记录脱敏后的 LLM 请求/响应摘要
}
```

### 3.3 配置导出与导入（`core/config/portability.go`）

* **标准导出包（`owl-config-bundle.json`）**：含 `schema_version`、`exported_at`、模型提供商配置（不含明文 Key）、角色路由、`RuntimeConfig`、全局自定义提示词/`AGENTS.md`、Workspace 元信息模板、审批偏好与 MCP/Skill 列表。
* **凭证安全策略**：
  * **默认脱敏导出**：所有密钥链中的 API Key / Token 一律替换为 `"$KEYCHAIN_REQUIRED"`，杜绝明文密钥意外外泄；
  * **可选加密导出**：若用户勾选「携带凭证迁移」，要求用户输入一次性迁移口令，使用 **Argon2id + AES-256-GCM** 对凭证段加密封装。
* **安全导入**：导入前解析并向前端返回结构化 **Diff 预览**（新增项 / 覆盖项 / 因企业 `locked: true` 被自动跳过的锁定项），确认后以事务应用并立即热更新内存快照。

### 3.4 结构化滚动日志与一键诊断包（`core/logging`）

* **引擎**：基于 Go 标准库 `log/slog` + 动态 `slog.LevelVar`（修改 `RuntimeConfig.LogLevel` 后微秒级生效）。
* **滚动轮转**：写入应用数据目录下 `logs/owl.log`，单文件上限 20MB，保留最近 10 个 gzip 归档文件。
* **全链路关联字段**：每条日志强制携带 `trace_id`、`session_id`、`run_id`、`job_id`、`component`（如 `agent`/`tools`/`jobs`/`plugin`），方便按单次运行一键串联排查。
* **强制敏感信息脱敏（Redactor Handler）**：所有日志输出前经统一脱敏层，自动将 `Authorization`、`Bearer ...`、`sk-...`、`api_key`、`password`、`token` 等字段值打码为 `***REDACTED***`。
* **可视化排查与一键诊断包**：设置中心内置实时日志查看器（支持按级别、模块、`session_id` 过滤）；提供「一键导出诊断包（`owl-diagnostics.zip`）」功能，自动打包最近滚动日志 + 脱敏后的生效配置 + 系统/版本环境摘要 + SQLite 健康状态。

---

## 4. 核心领域状态机与多会话并发架构

### 4.1 Multi-root Workspace 与路径越界判定（`core/workspace`）

当工具请求操作路径 `targetPath` 时，执行统一校验函数 `ResolveWorkspaceScope(ws *Workspace, targetPath string)`：

1. 将相对路径基于 Workspace 第一个主目录（`workspace_paths[0]`）转为绝对路径，并做 `filepath.Clean`；
2. 对路径（若目标文件尚未创建，则对其最近已存在的祖先目录）执行 **`filepath.EvalSymlinks`**，彻底封堵软链接指向工作区外（如 `symlink -> /etc/passwd`）的逃逸攻击；
3. 遍历 `ws.Paths`（同样经过 `EvalSymlinks`）：
   * 命中某个非只读目录前缀 → 返回 `ScopeInsideWritable`（写操作归类 **L2**）；
   * 命中某个只读目录前缀 → 返回 `ScopeInsideReadonly`（写操作自动升格 **L3**）；
   * 未命中任何绑定目录 → 返回 `ScopeOutside`（写操作自动升格 **L3**，读操作按策略提示或 L1/L2 可配置）。

### 4.2 会话模式与「纯对话 → 任务」就地升级

* **Chat 模式**：`workspace_id == NULL`，Agent 工具白名单仅包含无本地目录写副作用的安全工具（Phase 1 为 `memory_search`、`memory_propose`、`job_status`/`job_kill` 与只读 `spawn_subagent`）。
* **UpgradeToTask(sessionID, workspaceID)**：
  1. 校验该会话当前不处于 `running` 或 `waiting_approval`（或等待当前轮次结束）；
  2. 事务内更新 `sessions.mode = 'task', workspace_id = ?`，向 `session_events` 追加 `mode_upgraded` 事件（记录新绑定的 Workspace 名称与路径列表）；
  3. 通过 EventBus 广播给所有已绑定渠道（桌面端立即展开工作区路径栏，IM 端回推确认提示）。

### 4.3 多会话并发调度器（`core/session/scheduler.go`）

```go
type Scheduler struct {
    mu      sync.RWMutex
    runners map[string]*SessionRunner // key = sessionID
}
```

* **隔离与并发模型**：
  * 不同 `sessionID` 拥有独立的 `SessionRunner` 与 Goroutine，**多会话完全并行执行**；
  * 同一个 `sessionID` 内部使用带缓冲的串行队列（或 `running` 互斥锁），保证同一会话的 `seq` 递增与上下文顺序严格一致；
  * 每个执行中的 Run 绑定独立 `runCtx, cancel := context.WithCancel(appCtx)`，桌面点击“停止”或 IM 发送 `/cancel` 立即中止当前 HTTP 流式请求或正在运行的子进程组（`syscall.Kill(-pgid, SIGKILL)`）。

### 4.4 Agent 主循环与「无阻塞持久化挂起」审批状态机

**核心工程亮点**：命中审批时**不长期挂起 Goroutine 等待内存 Channel**，而是将状态彻底落盘后结束本次执行切片；用户批准/拒绝时（无论是 3 秒后还是重启软件 3 小时后），通过事件驱动重新唤醒 `SessionRunner` 从断点无缝续跑。

```mermaid
stateDiagram-v2
    [*] --> IDLE
    IDLE --> RUNNING: 收到用户消息 / 恢复执行
    RUNNING --> TOOL_EVAL: 模型返回 tool_calls
    RUNNING --> IDLE: 模型返回最终文本 / 用户取消
    TOOL_EVAL --> EXECUTING: 命中 L1 或 已获会话 L2 授权
    TOOL_EVAL --> WAITING_APPROVAL: 命中 L2 首次或 L3，落盘审批单并释放 Goroutine
    WAITING_APPROVAL --> EXECUTING: 审批通过，原子更新状态并唤醒 Runner
    WAITING_APPROVAL --> RUNNING: 审批拒绝，写入拒绝结果让模型继续回复
    WAITING_APPROVAL --> IDLE: 用户手动取消
    EXECUTING --> RUNNING: 追加 tool_result 进入下一轮推理
```

**审批决议原子幂等逻辑（跨端防重复点击）**：

```sql
UPDATE approvals
SET status = ?, allow_session = ?, operator_channel = ?, operator_id = ?, reject_reason = ?, resolved_at = ?
WHERE id = ? AND status = 'pending';
```

* 若 `RowsAffected() == 0`，说明该审批单已被另一端（例如桌面端先于飞书）处理，直接返回 `ErrApprovalAlreadyResolved`，确保高危工具绝不执行两次。
* **IM 身份强校验**：当 `operator_channel != "channel:desktop"` 时，必须先调用 `adapter.VerifyOperator(ctx, operatorID)` 验证点击人与本机绑定所有者一致，不匹配则拒绝操作并写入 `audit_logs(decision='deny')`。
* **多工具调用批处理细节**：若模型单轮返回多个 `tool_calls`（如同时调用 1 个 `fs_read` + 1 个 `shell_exec`），按顺序逐一执行：先执行完 L1 的 `fs_read` 并写入 `tool_result`，遇到 L3 的 `shell_exec` 立即挂起；待 `shell_exec` 审批执行完毕后，检查同一 `assistant_message` 下是否还有未执行的剩余 `tool_calls`，依次续跑直至全部完成后再发起下一轮 LLM 调用。

### 4.5 子智能体调度与审批冒泡（`core/subagent`）

Owl 不引入第二套孤立的执行引擎，而是将**子智能体建模为绑定 `parent_session_id` 的受控 Child Session**：

* **天然复用与上下文隔离**：子智能体复用相同的 `SessionRunner`、`session_events` 持久化（可独立查看过程、导出 JSONL）、`LifecycleHook` 与 `AuditSink`；其内部数十轮搜索、读文件与试错细节完全隔绝在子会话中，执行完毕仅将精炼的 `FinalSummary` 回传父会话，防止主对话上下文膨胀。
* **角色模板（`SubagentProfile`）**：
  * `research`（只读调研）：仅授予 `fs_read`/`fs_list`/`fs_search`/`memory_search`，默认绑定轻量模型，快速低成本调研；
  * `worker`（任务执行）：继承父会话 Workspace（可配置只读或读写），支持完整工具链；
  * 支持用户在配置文件或插件中注册自定义角色 Profile。
* **同步 / 异步派发与并发控制**：主 Agent 通过内置工具 `spawn_subagent(role, task, async)` 发起调用：
  * 校验当前嵌套深度 `< RuntimeConfig.MaxSubagentDepth` 且活跃子智能体数 `< MaxConcurrentSubagents`；
  * `async=true`（推荐多路并行调研）时立即注册为 `background_jobs(job_type='subagent')` 并返回 `job_id`，完成后经统一回调唤醒父会话；
  * **审批冒泡（Approval Bubbling）**：子智能体触发 L2/L3 审批时，审批单写入 `session_id = rootSessionID, origin_session_id = childSessionID, source_type = 'subagent'`，直接冒泡推送至主会话的桌面端与绑定 IM 渠道；用户批准后精准唤醒对应子智能体续跑；
  * **级联取消**：主会话点击停止或 `/cancel` 时，通过 `parent_session_id` 递归取消所有运行中的子智能体与后台进程。

### 4.6 长时间异步任务与完成回调机制（`core/jobs`）

统一管理长耗时 `shell_exec`、异步子智能体与插件后台任务，做到 **“不卡对话、可观测、完成后主动回调续跑”**：

```mermaid
sequenceDiagram
    participant Agent as 主会话 Runner
    participant Tool as shell_exec 工具
    participant JobMgr as JobManager (core/jobs)
    participant Bus as SessionEventBus / IM

    Agent->>Tool: 调用 shell_exec("go test ./...")
    Tool->>JobMgr: 启动独立进程组，同步等待 shell_sync_wait_sec (如 10s)
    alt 10s 内完成
        JobMgr-->>Tool: 直接返回退出码与输出
    else 超过 10s 未结束（自动后台化）
        JobMgr-->>Tool: 落盘 background_jobs(running)，返回 job_id + 已输出片段
        Tool-->>Agent: 提示任务已转后台，完成后自动回调，释放主会话
        JobMgr-->>Bus: 实时流式推送终端日志至右侧详情面板
        Note over JobMgr: 3 分钟后命令执行结束 (exit_code=1)
        JobMgr->>JobMgr: 更新 background_jobs(failed) + 截取尾部摘要
        JobMgr->>Agent: 投递 job_callback 事件至回调队列
        alt 会话当前 idle 且 notify_mode=wakeup_agent
            Agent->>Agent: 自动唤醒新一轮推理，分析报错并给出修复方案
            Agent-->>Bus: 同步推送结果至桌面端与绑定 IM 渠道
        else 会话正在 running
            Agent->>Agent: 暂存 CallbackQueue，当前轮次结束立刻消费
        end
    end
```

* **安全与健壮性保障**：
  * **输出防爆上下文**：完整 stdout/stderr 落盘到独立 `log_path`，但回传给 Agent 回调的 `result_summary` 自动做头尾截断（默认保留尾部 4KB + 错误关键行），Agent 需要看全量时可按行号用 `fs_read` 读取 `log_path`；
  * **免打扰模式**：支持用户将某个长任务切为 `notify_only`，完成时仅弹窗/飞书通知而不自动触发 LLM 消耗 Token；
  * **重启孤儿检测**：Owl 重启时扫描 `background_jobs(status='running')`，校验 `pid` 是否仍存活；已退出则标记 `interrupted` 并向原会话写入 `system_notice`。

---

## 5. 统一渠道网关、指令路由与多端实时同步（`core/channel`）

### 5.1 内部事件总线（`SessionEventBus`）

内核维护轻量发布/订阅总线，向所有订阅该 `session_id` 的渠道推送 4 类实时帧：

| 事件类型 | 持久化 | 推送内容 |
| :--- | :--- | :--- |
| `session.stream_delta` | 否（内存高频） | 模型思考过程（`reasoning`）与正文增量分片，结束后落盘一条完整 `assistant_message` |
| `session.event_appended` | 是 | 任意写入 `session_events` 的新事件（消息、工具调用/结果、模式升级） |
| `session.approval_updated` | 是 | 新审批卡片生成，或被某端决议后同步更新另一端卡片为「已通过/已拒绝」 |
| `session.status_changed` | 是 | `idle` / `running` / `waiting_approval` / `error` 状态变更 |

### 5.2 统一指令路由器（Command Router）

所有渠道（`channel:desktop`、未来 `channel:feishu` 等）发来的文本输入，统一先过 `CommandRouter`：

| 指令 | 作用 |
| :--- | :--- |
| `/new [chat\|task] [workspace]` | 新建纯对话或直接绑定指定 Workspace 的任务，并将当前渠道切到新会话 |
| `/sessions [n]` | 列出最近会话（含模式图标、关联 Workspace、状态与编号） |
| `/switch <id\|编号>` | 将当前渠道窗口绑定切换到目标会话 |
| `/bind <workspace>` | 将当前纯对话绑定指定 Workspace 并就地升级为任务模式 |
| `/export [jsonl\|md]` | 导出当前会话为标准 JSONL 或 Markdown |
| `/cancel` | 立即中止当前会话正在运行的任务或取消挂起中的审批 |
| `/status` | 查看当前会话模式、绑定的 Workspace 路径、活跃模型与待审批数量 |

### 5.3 桌面端与 IM 实时双向同步流程

```mermaid
sequenceDiagram
    participant Feishu as 飞书渠道 (Phase 3)
    participant GW as ChannelGateway & CommandRouter
    participant Runner as SessionRunner
    participant Bus as SessionEventBus
    participant Desktop as 桌面端 (channel:desktop)

    Feishu->>GW: 发送消息 (查 channel_bindings -> session_A)
    GW->>Runner: Enqueue(session_A, user_msg, source="channel:feishu")
    Runner->>Bus: Broadcast(event_appended: user_message)
    Bus-->>Desktop: 实时渲染飞书发来的消息（带飞书徽章）
    Runner->>Bus: Broadcast(stream_delta...)
    Bus-->>Desktop: 实时流式输出回复
    Runner->>Bus: Broadcast(approval_requested: L3 shell_exec)
    Bus-->>Desktop: 弹出审批卡片
    Bus-->>Feishu: 推送飞书交互审批卡片
    Desktop->>GW: 用户在桌面点击「批准」
    GW->>Runner: ResolveApproval(id, approved) [原子防重]
    Runner->>Bus: Broadcast(approval_resolved)
    Bus-->>Feishu: 同步更新飞书卡片为「已在桌面端批准」
```

---

## 6. 模型客户端、凭证解析与生命周期钩子（`core/agent` + `core/hook`）

### 6.1 OpenAI 兼容模型客户端与凭证解耦

* 请求发往模型前调用 `CredentialResolver.Resolve(ctx, providerID, currentUserSession)` 获取 `Credentials{Headers map[string]string}`：
  * 默认实现 `KeychainCredentialResolver`：读系统密钥链中的 API Key，注入 `Authorization: Bearer <key>`；
  * 企业可在 `custom/` 注册自定义解析器（如动态刷新 OIDC Token 或调用内部票据中心）。
* 协议适配（Phase 1）：完整支持 OpenAI Chat Completions 流式 SSE：
  * 兼容标准 `delta.content`、DeepSeek/QwQ 等兼容接口的 `delta.reasoning_content`、`delta.tool_calls` 分片聚合；
  * 支持 HTTP/HTTPS/SOCKS5 代理、自定义附加 Header、可配置超时与 429/5xx 指数退避重试（仅非流式首包前重试）。

### 6.2 生命周期钩子管线（`core/hook`）

```go
type Pipeline struct {
    mu    sync.RWMutex
    hooks []sdk.LifecycleHook // 按 Priority 升序排列
}
```

* 执行时机：
  1. `OnBeforeLLMCall`：可修改/注入 System Prompt、执行企业数据脱敏（DLP）、检查配额限流；返回 error 则熔断请求并记审计；
  2. `OnAfterLLMCall`：统计 Token 消耗、触发异步记忆提取、写入审计；
  3. `OnBeforeToolCall`：工具参数二次合规校验/拦截；
  4. `OnAfterToolCall`：工具输出脱敏（避免把 `.env` 密钥直接送进大模型！）、结果审计。
* Phase 1 默认内置 `AuditLifecycleHook`（写入本地 SQLite `audit_logs`），后续企业 SIEM 上报器只需实现 `sdk.AuditSink` 即可接入。

### 6.3 分层提示词组装器（Prompt Composer & `AGENTS.md`）

每次发起 LLM 请求前，由 `PromptComposer` **实时热读并确定性拼装** System Prompt（修改任意提示词或 `AGENTS.md` 下一轮立即生效，无需重启）：

| 注入层级 | 来源 | 生效范围 | 容量与权限约束 |
| :--- | :--- | :--- | :--- |
| **P0：内核护栏** | Owl 内置系统模板（角色、工具格式、审批与安全约束） | 全部会话 | 不可被用户或插件覆写 |
| **P1：全局用户指令** | 应用配置目录 `AGENTS.md` + 设置界面自定义全局 Prompt | 全部会话 | 支持 Owl 界面内直接编辑与外部编辑器热加载 |
| **P2：项目级指令** | 当前 Workspace 每个绑定根目录下的 `AGENTS.md`（可选兼容 `CLAUDE.md` 与 `.owl/rules/*.md`） | 仅 Task 模式 | 按目录顺序去重拼接，单文件超出上限（如 16KB）显式截断并提醒 |
| **P3：精炼核心记忆** | 全局 `MEMORY.md` +（Task 模式下）当前 Workspace 专属 `MEMORY.md` | 非无痕会话 | 受 `RuntimeConfig.MemoryCoreTokenBudget`（默认 2000 Tokens）硬限制 |
| **P4：渐进式技能目录** | 已启用的 `SKILL.md` Frontmatter 摘要清单（Phase 2） | 全部会话 | 仅注入名称与一句话触发描述 |

* **白盒透明检查器**：后端提供 `SessionService.PreviewSystemPrompt(sessionID)`，用户可在桌面右侧详情面板随时查看当前会话最终拼装出的完整 System Prompt、各层级来源文件与 Token 占用估算。

---

## 7. Phase 1 内置工具集与风险策略（`core/tools`）

所有工具（内置、后续 MCP、插件工具）共享统一 `sdk.Tool` 接口，对 Agent 主循环完全透明。

| 工具名 | 说明 | Chat 模式可用 | 默认风险分级 | 审批卡片结构化预览（`summary_json`） |
| :--- | :--- | :---: | :---: | :--- |
| `memory_search` | 检索本地记忆（L2 每日笔记 + 知识切片，BM25 / RRF） | 是 | **L1 自动放行** | — |
| `memory_propose` | 向待审收件箱提议新增/更新记忆（**禁止直接覆写 `AGENTS.md`/`MEMORY.md`**） | 是 | **L1 自动放行**（进 Staging Inbox 需用户采纳） | — |
| `spawn_subagent` | 派发上下文隔离的子智能体（`research`/`worker`，同步或异步回调） | 仅只读角色 | **L1 自动放行**（子智能体高危工具自动冒泡审批） | — |
| `job_status` / `job_kill` | 查询后台长任务日志进度或终止后台任务 | 是 | 查询 **L1** / 终止 **L2** | 任务 ID、运行命令、运行时长 |
| `web_search` | 内置零配置免费实时网页搜索（AnySearch 匿名/可选 API Key，支持代理与 `research` 子智能体） | 是 | **L1 自动放行** | — |
| `fs_read` | 按行范围读取文件（带大文件截断保护，支持读后台任务 `log_path`） | 否 | **L1 自动放行** | — |
| `fs_list` | 列出目录树结构（自动忽略 `.git`/`node_modules`） | 否 | **L1 自动放行** | — |
| `fs_search` | 在 Workspace 内按 Glob/正则检索文件名与内容 | 否 | **L1 自动放行** | — |
| `fs_write` / `fs_edit` | 创建文件或精确替换编辑（自动生成 Unified Diff；**强制保护 `AGENTS.md`/`MEMORY.md` 禁止粗暴覆写**） | 否 | **Workspace 内 L2**<br>（越界/只读升格 **L3**） | 文件路径、变更行数统计、完整 **Unified Diff 视图** |
| `fs_delete` | 删除指定文件或目录 | 否 | **L3 强制审批** | 目标绝对路径、文件类型/影响数量警告 |
| `shell_exec` | 执行 Shell 命令（独立进程组；超过 `shell_sync_wait_sec` 自动后台化并注册完成回调） | 否 | **L3 强制审批** | 命令语法高亮、工作目录 `cwd`、环境变量摘要 |

> **安全细节**：`shell_exec` 在 macOS/Linux 上默认设置 `SysProcAttr{Setpgid: true}`，超时或用户 `/cancel` 时杀掉整个进程组，防止遗留孤儿后台子进程。

---

## 8. 文件原生分级记忆治理与纯 Go 检索引擎（`core/memory` + `core/retrieval`）

### 8.1 参考 QwenPaw 的文件原生分级记忆体系（Markdown 单一事实源）

区别于黑盒向量库，Owl 将**人类可读、可编辑的本地 Markdown 文件作为记忆的单一事实源（Source of Truth）**，SQLite `memory_chunks` + FTS5/向量仅作为可随时重建的派生索引（文件修改后通过 mtime/watcher 自动增量重索引）：

```text
<OwlDataDir>/memory/
├── AGENTS.md                        # L0：全局用户指令（仅用户编辑，Agent 无写权限）
├── MEMORY.md                        # L1：全局核心长期记忆（硬 Token 上限，受限注入 Prompt）
├── daily/
│   ├── 2026-12-12.md                # L2：按天过程笔记（绝不直接塞 Prompt，仅按需检索）
│   └── archive/                     # 超期（默认 30 天）自动归档目录，默认退出常规召回
└── workspaces/<workspace_id>/       # 项目级记忆默认存于数据目录（不污染客户 Git 仓库；亦可选挂载项目 .owl/）
    ├── MEMORY.md                    # L1：该项目专属核心记忆（与其他项目完全隔离）
    └── daily/YYYY-MM-DD.md          # L2：该项目每日过程笔记
```

| 记忆层级 | 载体 | Prompt 注入策略 | 生命周期与治理 |
| :--- | :--- | :--- | :--- |
| **L0：指令规范层** | 全局 `AGENTS.md` + Workspace 根目录 `AGENTS.md` | 每次全量热读注入 | **100% 人类掌控**，工具层拦截 Agent 写入 |
| **L1：核心长期记忆** | 全局 / Workspace 级 `MEMORY.md` | **受控注入**（硬上限默认 2000 Tokens） | 只存稳定偏好、架构决策与关键教训；用户随时可视化编辑 |
| **L2：过程情景记忆** | `daily/YYYY-MM-DD.md` | **绝不直接注入 System Prompt**，仅 `memory_search` 按需召回 | 检索打分乘以**时间衰减因子**；超期自动归档至 `archive/` |
| **L3：瞬时工作上下文** | 当前 `session_events` 窗口 | 当前推理上下文 | 达 `ContextCompactRatio` 触发滚动摘要压缩，不污染长期记忆 |

### 8.2 防止低质量对话污染上下文的 5 道专业护栏

针对业界 Agent 记忆越用越膨胀、低质量闲聊污染上下文的痛点，Owl 在架构上内置 5 道刚性防线：

1. **拒绝无脑每轮自动写记忆（模式可实时切换）**：
   * `manual`：仅当用户明确指示“记住这点”或在 UI 点击「从本会话提炼记忆」时触发；
   * `gated_auto`（默认）：仅在任务结束或会话空闲时触发，**前置质量门控**（单轮闲聊、纯一次性报错问答、无明确偏好/规则/决策信号的会话直接丢弃跳过），通过后才调用轻量模型抽取候选条目。
2. **「待审记忆收件箱（Staging Inbox）」人机共治机制**：
   * Agent 自动抽取或通过 `memory_propose` 提议进入 `L1 MEMORY.md` 的记忆，**不直接改写文件**，而是先写入 `memory_candidates(status='pending')`；
   * 用户在 Owl 侧边栏「记忆工作台」中查看候选卡片（含来源 `session_id` 链接及与旧记忆的对比），一键点击 **「采纳」/「编辑后采纳」/「丢弃」**；
   * 工具层对 `AGENTS.md` 与 `MEMORY.md` 施加写保护，彻底杜绝大模型调用 `fs_write` 误覆盖丢失全部记忆（解决 QwenPaw 社区高频痛点）。
3. **写前去重、冲突更新与硬预算整理（Consolidation）**：
   * 新候选写入前先跑本地 BM25/向量相似度检索：高度重复自动去重；与旧条目矛盾（如技术栈偏好变更）自动关联 `conflict_chunk_id`，以**覆盖更新提案**形式呈现而非并存两条冲突记忆；
   * 当 `MEMORY.md` 接近 `MemoryCoreTokenBudget` 上限时拒绝静默追加，提示用户触发 **「整理合并（Consolidation）」**——由模型生成合并精简后的 Unified Diff，经用户确认后瘦身写回。
4. **全局记忆 vs 项目记忆严格隔离与多级实时开关**：
   * **四层独立开关（全部实时生效）**：记忆总开关（`memory_enabled`）→ 全局记忆开关（`global_memory_enabled`）→ 项目记忆总开关（`workspace_memory_enabled`）与单项目独立开关（`workspaces.memory_enabled`）→ 单会话无痕模式（`sessions.incognito`）；
   * **清晰边界**：全局记忆仅存放跨项目通用偏好与规则；项目记忆按 `workspace_id` 物理隔离（默认存于 Owl 数据目录不污染 Git，亦支持按项目切回 `.owl/` 随仓库同步），项目 A 的记忆绝不泄漏到项目 B 或纯对话。
5. **所见即所得编辑 + 单会话「无痕模式（Incognito）」**：
   * 内置 Markdown 记忆编辑器，用户可像编辑本地笔记一样随时增删改 `AGENTS.md`、`MEMORY.md` 与每日笔记，保存即刻重索引并实时生效；
   * 任意会话支持一键勾选 **无痕模式（`sessions.incognito = 1`）**——该会话不注入 `MEMORY.md`、也不触发任何记忆抽取，做临时测试或杂项问答 100% 零污染。

### 8.3 解决 SQLite FTS5 中文检索痛点

SQLite 默认 `unicode61` 分词器会把连续中文当作一整段词，导致搜子串命不中。Owl 在写入 `memory_chunks` 时，用**纯 Go 轻量分词预处理函数**生成 `tokenized_text`：
* 英文/数字按词保留原样；
* 连续 CJK 汉字按 **单字 + 二元切分（Bigram）** 空格展开（例如 `"飞书审批卡片"` → `"飞书 书审 审批 批卡 卡片 飞 书 审 批 卡 片"`），搜索查询同样做预处理后再交由 FTS5 `bm25()` 打分，零外部词典依赖即可实现高质量中英文混合 BM25 检索。

### 8.4 自动升级 RRF 混合检索与时间衰减（Phase 1 建底座，Phase 2 接 Embedding）

```go
type Retriever interface {
    Index(ctx context.Context, chunk MemoryChunk) error
    Search(ctx context.Context, query SearchQuery) ([]SearchHit, error)
}
```

* **未配置 Embedding 模型**：纯 FTS5 `BM25` 检索（排除 `archived = 1`，对 `L2_daily` 叠加半衰期时间衰减权重 `decay = 1 / (1 + age_days / 14)`）；
* **已配置 Embedding 模型**：
  1. 内存常驻向量缓存（`map[string][]float32` 或连续扁平浮点数组，启动异步从 `memory_chunks.embedding_blob` 预热，充分利用无内存上限优势）；
  2. 并发执行 `FTS5 BM25 Top-50` + `纯 Go 内存余弦相似度 Top-50`；
  3. 按 **RRF + 时间衰减** 融合重排：`score(d) = (1/(60 + rank_bm25(d)) + 1/(60 + rank_vec(d))) * decay(d)`，返回最终 Top-K。

---

## 9. Wails v3 桌面桥接与前端三层 UI 插槽架构（`cmd/owl` + `frontend/`）

### 9.1 Wails v3 后端服务与系统托盘（`cmd/owl`）

利用 Wails v3 原生 `Service` 与 `AssetOptions.Middleware` 机制，保持入口清晰干净：

1. **绑定给前端的 Go Services**：
   * `AppService`：读取/热更新生效配置（含 `RuntimeConfig` 与 `lockedPaths`）、应用版本、品牌名、系统能力探测；
   * `WorkspaceService`：Workspace CRUD、原生系统目录选择器（Wails v3 `OpenFileDialog`）、多路径增删与只读切换；
   * `SessionService`：创建/列表/切换会话、`UpgradeToTask`、切换无痕模式、发送消息/斜杠指令、加载历史事件（含子智能体子轨迹）、取消运行、预览最终组装 System Prompt、一键导出 JSONL/Markdown；
   * `ApprovalService`：拉取当前挂起审批单（含子智能体冒泡审批）、执行批准/拒绝（含 L2 `allow_session`）；
   * `JobService`：查询运行中/历史后台任务、订阅流式终端日志、切换 `wakeup_agent`/`notify_only`、终止后台任务；
   * `MemoryService`：读取与保存 `AGENTS.md`/`MEMORY.md`/每日笔记、管理待审收件箱（采纳/编辑/丢弃）、触发手动提炼或 Consolidation 整理、查看记忆 Token 占用；
   * `ModelService`：模型提供商 CRUD、测试连通性、密钥链读写（前端永远只收到脱敏掩码 `sk-****1234`，绝不向前端回传明文 Key！）；
   * `DiagnosticsService`：配置一键导出/导入（支持 Diff 预览与可选口令加密）、实时日志流查询与热切换 `LogLevel`、一键导出 `owl-diagnostics.zip`；
   * `PluginService`：Phase 1 提供插槽清单与内置模块查询，Phase 3 补齐外部插件安装/启停与 `AgentSDK` RPC 网关。
2. **系统托盘（`app.SystemTray`）**：
   * 点击窗口关闭按钮时拦截并隐藏到托盘（保持后台任务与未来飞书长连接运行），托盘菜单提供「打开 Owl」「查看运行中任务」「退出 Owl」。
3. **受控静态路由中间件（`AssetOptions.Middleware`）**：
   * 拦截 `/plugins/{plugin_id}/*` 请求，校验插件处于启用状态并附带默认响应头 `Content-Security-Policy: default-src 'self'; script-src 'self'; style-src 'self' 'unsafe-inline'; connect-src 'none'; frame-ancestors 'self'`。

### 9.2 前端三层 UI 插槽体系（`frontend/src/slots/`）

前端建立与后端 `PluginScope` 对齐的 `SlotRegistry`：

```ts
export type SlotShape = 'single' | 'list' | 'keyed';
export type SlotTier = 'native' | 'declarative' | 'iframe';

export interface SlotRegistration {
  id: string;
  pluginId: string;
  slot: SlotID;
  tier: SlotTier;
  order?: number;
  // L1: 编译期内置/企业组件
  component?: React.ComponentType<SlotContextProps>;
  // L2: 声明式按钮/状态条/表单/消息卡片
  declarative?: DeclarativeSlotSpec;
  // L3: 沙箱 iframe 微应用入口
  iframe?: { title: string; icon?: string; url: string; keepAlive?: boolean };
}
```

* **Phase 1 预设核心插槽点**：
  * `sidebar.apps`（`keyed`）：最左侧应用切换栏（内置“对话/任务”主视图，后续挂载市场、插件微应用）；
  * `conversation.header.actions`（`list`）：会话顶部栏右侧操作（如一键导出 JSONL/MD、绑定/切换 Workspace）；
  * `conversation.input.dock`（`list`）：输入框工具栏扩展；
  * `chat.messageCard`（`keyed`）：消息流结构化卡片（内置 Diff 审批卡、命令审批卡、工具结果折叠卡）；
  * `details.tabs`（`keyed`）：右侧可折叠详情面板（文件预览、Diff 对比、后续微应用辅助栏）；
  * `statusbar.items`（`list`）：底部状态栏（当前模型、运行中会话计数、挂起审批提醒）；
  * `settings.pages`（`keyed`）：设置中心导航页（模型配置、工作区、审计日志、关于）。
* **Keep-Alive 渲染策略**：`sidebar.apps` 与 `details.tabs` 中 `keepAlive: true` 的 `<iframe>` / 面板在切换后通过 `hidden` 类保留 DOM 与状态，切换响应 < 16ms。

### 9.3 桌面主工作台布局草图

```text
+----+------------------+-------------------------------------+--------------------+
|App | [+] 新建对话/任务 | 会话标题 [Task][无痕○] [Prompt] [导出▾]| 右侧详情面板(可收起)|
|Rail|------------------|-------------------------------------| [终端Job|Diff|子代理]|
|    | ▸ 项目 A (2路径)  |  用户消息 [桌面 / 飞书]              |                    |
| 💬 |   • 修复构建脚本  |  助手流式回复 + 思考折叠块            | • Job #01 go test  |
| 🧠 |   • 梳理接口文档  |  [子智能体 research: 调研完成 ▸]      |   运行中 42s [查看] |
| 🧩 | ▸ 纯对话         |  +-------------------------------+  |   完成自动唤醒 ✓    |
| ⚙  |   • 架构方案讨论  |  | [L3 Shell 审批]  [批准] [拒绝] |  |                    |
|    |                  |  | $ git status && go test ./... |  |                    |
|    |                  |  +-------------------------------+  |                    |
|    |                  |-------------------------------------|                    |
|    |                  | [输入消息或 /bind /export ...] [发送] |                    |
+----+------------------+-------------------------------------+--------------------+
| 状态栏: GPT-4o | 运行中: 2 会话 | 后台任务: 1 | 待审批: 1 | 待审记忆: 2 | BM25     |
+----------------------------------------------------------------------------------+
```

---

## 10. Phase 1 详细工程拆分与验收清单

为确保开发过程节奏稳健、每步都可独立测试验收，Phase 1 按 **5 个里程碑**推进：

| 里程碑 | 核心模块与代码产物 | 验证方式与验收标准 |
| :--- | :--- | :--- |
| **M1.1 底座脚手架、存储、配置与日志** | 仓库目录初始化、`LICENSE`（Apache 2.0）、`brand.config.json`、`pkg/sdk` 核心接口、`core/storage`（SQLite WAL + 13 张表 DDL 迁移 + 原生密钥链）、`core/config`（5 阶段管线 + `atomic.Pointer` 运行时热更新 + 导入/导出与可选加密 + `NoopRemoteConfigLoader`）、`core/logging`（`log/slog` 滚动轮转 + 脱敏 Redactor + 热切换级别 + 诊断包导出） | `CGO_ENABLED=0 go test ./core/storage/... ./core/config/... ./core/logging/...` 全绿；运行时修改超时/重试/日志级别无重启实时生效；日志中不出现明文 API Key；配置导出默认脱敏 |
| **M1.2 模型、钩子、分层提示词、记忆与工具** | `core/agent`（OpenAI 兼容 SSE 客户端 + `CredentialResolver` + 实时超时/首包超时/重试 + `PromptComposer` 支持全局/项目 `AGENTS.md` 热读与预览）、`core/hook`（生命周期管线 + `AuditHook`）、`core/workspace`（Multi-root + 防软链接逃逸）、`core/memory` + `core/retrieval`（文件原生 L0/L1/L2 + 待审收件箱 `memory_candidates` + 去重/硬预算护栏 + CJK Bigram FTS5 BM25）、`core/tools`（内置工具集 + 写保护 `AGENTS.md`/`MEMORY.md` + Unified Diff） | 纯 Go 单测覆盖：超时重试与流式拼接、修改 `AGENTS.md` 下一轮实时生效、软链接越界自动判 L3、防覆写 `MEMORY.md` 拦截、待审记忆采纳与中英文 BM25 检索命中 |
| **M1.3 事件流、并发调度、审批、子智能体与长任务回调** | `core/session`（Append-only `session_events`、Chat→Task 升级、无痕模式、多会话并发 `Scheduler`、JSONL/Markdown 导出）、`core/approval`（持久化挂起状态机 + 原子防重 + 断电重启恢复）、`core/jobs`（长耗时 `shell_exec` 自动后台化 + 完成回调唤醒/排队 + 重启孤儿检测）、`core/subagent`（Child Session 派发 + 审批冒泡 + 级联取消 + 深度限流）、`core/channel`（EventBus + 斜杠指令路由器） | 集成测试验证：3 会话并行不互锁；L3 挂起后模拟进程重启仍可批准续跑；长耗时 Shell 超过阈值自动转后台并在结束后回调唤醒 Agent；子智能体 L3 审批正确冒泡至主会话并随主会话级联取消 |
| **M1.4 Wails v3 桌面外壳与前端工作台** | `cmd/owl`（Wails v3 入口、9 个 Services、系统托盘、`/plugins/*` CSP 中间件）、`builtin/channel-desktop`、`frontend/`（React+TS+Tailwind、三层 `SlotRegistry` 与 Keep-Alive 容器、三栏工作台、60fps 流式对话、Diff/命令审批卡、后台终端日志面板、Prompt 白盒预览、记忆工作台与待审收件箱、实时运行设置/导入导出/日志诊断页） | `wails3 dev` / `wails3 build` 在 macOS/Linux 成功运行；冷启动 < 1s；关闭窗口最小化到托盘；UI 正确显示锁定配置只读态与待审记忆提醒 |
| **M1.5 端到端闭环验收** | 全链路手工 + 自动化回归验收 | 1. 实时修改模型超时/重试/日志级别与 `AGENTS.md`，下一轮立即生效无需重启；<br>2. 纯对话 `/bind` 升级多目录任务，同时并发跑 2 个会话 + 派发 1 个调研子智能体；<br>3. 触发长耗时 Shell（如 `sleep 15 && echo done`）自动转后台，结束后回调自动唤醒 Agent 回复；<br>4. 触发 L2 Diff 审批与 L3 Shell 审批，**重启 Owl 后挂起审批仍可批准续跑**；<br>5. 记忆工作台审核采纳候选记忆、直接编辑 `MEMORY.md`，并在无痕会话验证不读不写记忆；<br>6. 一键导出会话（JSONL/MD）、配置包（脱敏）与诊断日志包（`owl-diagnostics.zip`） |

---

## 11. Phase 5A：可插拔 Agent Runtime 与纯 ACP 标准协议设计（`core/runtime`）

### 11.1 架构分层：从 ReAct 耦合到 `AgentRuntime` 抽象

在现有架构中，`core/session/runner.go` 直接耦合了 Owl 自研 ReAct 循环（`PromptComposer` → `ModelProvider.ChatStream` → `tools.Registry` → `approval.Manager`）。Phase 5A 将「单轮执行引擎」从 `sessionRunner` 中抽离为独立的 **`AgentRuntime`** 接口：

```text
SessionScheduler（并发调度 / 队列 / 持久化 / 定时任务 / IM 渠道 / LAN 群聊）
        │
        ▼
  sdk.AgentRuntime 接口（统一 Turn 生命周期 + 统一事件流）
   ├── core/runtime/native  (OwlNativeRuntime：保留现有完整 ReAct、记忆、Skills、Subagent)
   └── core/runtime/acp     (ACPAgentRuntime：纯 Go ACP JSON-RPC 2.0 over stdio 客户端)
        ├── Preset: claude-code (claude-code-acp)
        ├── Preset: codex       (codex-acp)
        ├── Preset: gemini      (gemini --acp)
        ├── Preset: dsh         (dsh --profile acp — DeepSeek Harness)
        └── Custom ACP Command  (用户自定义命令 + 参数 + 环境变量)
```

> **设计原则**：坚持**纯 ACP 标准协议**，不在内核编写各家 CLI 的私有 stdout/JSONL 文本解析器；复用 `core/plugin/jsonrpc.go` 的纯 Go 双向 `stdio` JSON-RPC 2.0 传输与跨平台进程组回收机制，保持 `CGO_ENABLED=0`。

### 11.2 核心 Go 接口与统一事件流（`pkg/sdk/runtime.go`）

```go
package sdk

import "context"

// AgentRuntime 抽象单个会话的一轮完整 Agent 执行（含思考、工具观测与权限回调）
type AgentRuntime interface {
	ID() string
	Kind() string // "native" | "acp"
	Capabilities(ctx context.Context) (RuntimeCapabilities, error)

	// EnsureSession 为指定 Owl 会话建立或恢复底层运行态，返回需持久化的外部会话 ID（native 返回空串）
	EnsureSession(ctx context.Context, spec RuntimeSessionSpec) (externalSessionID string, err error)

	// RunTurn 执行单轮输入并通过 sink 持续输出统一流式事件
	RunTurn(ctx context.Context, req RuntimeTurnRequest, sink RuntimeEventSink) (*RuntimeTurnResult, error)

	// Cancel 中止正在运行的 Turn（ACP 映射为 session/cancel）
	Cancel(ctx context.Context, sessionID, runID string) error

	// Close 回收该会话关联的子进程/句柄
	Close(ctx context.Context, sessionID string) error
}

type RuntimeCapabilities struct {
	SupportsMultiRoot     bool     // ACP initialize 协商出的 additionalDirectories 能力
	SupportsLoadSession   bool     // 是否支持 session/load 或 session/resume
	SupportsMCPServers    bool     // 是否支持 session/new 透传 mcpServers
	SupportsApprovalBridge bool    // 是否支持 session/request_permission 反向权限请求
	AvailableModels       []string // 可选：外部 Agent 暴露的可切换模型列表
}

type RuntimeSessionSpec struct {
	OwlSessionID      string
	ExternalSessionID string
	PrimaryCWD        string           // Workspace 首个可写路径
	AdditionalDirs    []WorkspaceRoot  // 其余路径（含 Readonly 标记）
	ModelOverride     string
	ApprovalPolicy    ApprovalPolicy   // allow_all | smart_deny | ask
	MCPServers        []MCPServerSpec  // 按需透传给 ACP Agent
}
```

* **观测态工具事件（`Observed` 语义）**：
  * `OwlNativeRuntime` 执行的工具调用保持现有 `tool_call` / `tool_result` 流程；
  * `ACPAgentRuntime` 从 `session/update` 收到外部工具调用/进度/结果后，向 `session_events` 写入相同 `event_type`，但在 `payload_json` 中附加 `"observed": true, "runtime_id": "<id>"`。Owl 内核**绝不对 `observed: true` 的事件二次执行工具**，前端直接复用 `AITool` / `AIReasoning` / `SubagentTrace` 组件呈现完整轨迹。

### 11.3 纯 ACP 协议映射与 Multi-root 多目录工作区处理

#### 1. 协议生命周期映射

| 阶段 | Owl → ACP Agent（JSON-RPC 请求） | ACP Agent → Owl（通知 / 反向请求） |
| :--- | :--- | :--- |
| **启动握手** | `initialize`（声明 Owl 客户端能力） | 返回 `agentCapabilities`（记录是否支持 `additionalDirectories`、`loadSession`、MCP 透传） |
| **建会话/恢复** | `session/new`（或存在 `external_session_id` 时调用 `session/load` / `session/resume`） | 返回 `sessionId`，持久化到 `sessions.external_session_id` |
| **执行对话** | `session/prompt`（携带本轮用户输入与附件上下文） | 持续推送 `session/update`（`agent_thought_chunk`、`agent_message_chunk`、`tool_call`、`tool_call_update`、`plan`） |
| **权限审批桥接** | 返回 `session/request_permission` 裁决结果（`allow_once` / `allow_always` / `reject_once` 等） | 反向发起 `session/request_permission` → Owl 映射为 `approval.Ticket` |
| **中断取消** | `session/cancel` | 结束当前 Turn 并返回 `stopReason: "cancelled"` |

#### 2. Multi-root 多目录工作区（对应 Zed Add Folder 与 ACP 规范）

ACP 协议已通过 **Additional Workspace Roots RFD** 正式支持多目录工作区，Owl 的 `workspaces` + `workspace_paths` 与之对齐策略如下：

1. **主目录与附加目录映射**：
   * 选取当前 Project 的首个 `readonly = 0` 路径作为 `cwd`（若全部只读则取首个路径）；
   * 其余所有关联路径按序组成 `additionalDirectories: []string`。
2. **能力协商与降级策略**：
   * **标准路径（Agent 声明支持 `additionalDirectories`）**：直接在 `session/new` / `session/load` / `session/resume` 中传递 `cwd` + `additionalDirectories`：
     ```json
     {
       "jsonrpc": "2.0",
       "id": 2,
       "method": "session/new",
       "params": {
         "cwd": "/work/frontend",
         "additionalDirectories": ["/work/shared-types", "/work/api-docs"],
         "mcpServers": []
       }
     }
     ```
   * **老版本 Adapter 兼容降级（未声明支持 `additionalDirectories`）**：
     * 仅传递主 `cwd`；
     * 若当前预设配置了可选的附加目录启动参数模板（如 Claude Code 适配器支持透传 `--add-dir <path>`），则在拉起子进程时按模板注入；
     * 若预设无降级参数，则在会话顶部与运行详情栏清晰提示「当前 ACP 引擎仅支持单主目录，已挂载主路径 `<name>`」，避免静默丢路径误导用户。
3. **只读路径二次守卫（Read-only Enforcement）**：
   * 因 ACP `additionalDirectories` 仅传递路径数组而不携带只读标志，当 ACP Agent 发起 `session/request_permission` 且目标文件路径落入 `workspace_paths.readonly = 1` 目录下的写/删操作时，Owl 权限桥接层强制将其升级为 **L3 高危人工审批**（即便是 `smart_deny` 模式也不自动放行），并高亮提示「目标位于项目只读路径」。

### 11.4 审批桥接策略

当 `ACPAgentRuntime` 收到 `session/request_permission` 时，统一路由至 Owl 的策略判定器（复用于桌面会话、定时任务与局域网群聊）：

* **`allow_all`（全自动）**：自动选择协议允许的放行选项直接应答（写入审计日志）；
* **`smart_deny`（智能）**：若请求归类为只读/工作区内低风险操作（且不在 `readonly = 1` 路径内），自动放行；涉及写文件、删除、Shell 执行或越界访问时，挂起并创建持久化审批单推送给桌面端/IM 端；
* **`ask`（审批模式）**：一律挂起等待用户审批卡片确认后再回传 JSON-RPC 响应。

### 11.5 数据库增量迁移（`migrations/007_agent_runtimes.sql`）

```sql
-- 1. 用户配置/内置的 ACP Runtime 注册表
CREATE TABLE IF NOT EXISTS agent_runtimes (
    id              TEXT PRIMARY KEY,          -- 如 'owl-native', 'acp-claude', 'acp-codex', 'acp-gemini', 'acp-dsh'
    name            TEXT NOT NULL,
    kind            TEXT NOT NULL CHECK (kind IN ('native', 'acp')),
    preset          TEXT NOT NULL DEFAULT '',  -- 'claude_code' | 'codex' | 'gemini' | 'dsh' | 'custom'
    command         TEXT NOT NULL DEFAULT '',  -- 如 'dsh', 'gemini', 'claude-code-acp'
    args_json       TEXT NOT NULL DEFAULT '[]',-- 如 '["--profile","acp"]'
    env_json        TEXT NOT NULL DEFAULT '{}',-- 非敏感附加环境变量（敏感凭证仍走系统密钥链）
    add_dir_flag    TEXT NOT NULL DEFAULT '',  -- 可选降级参数，如 '--add-dir'
    enabled         INTEGER NOT NULL DEFAULT 1,
    created_at      INTEGER NOT NULL,
    updated_at      INTEGER NOT NULL
);

-- 2. sessions 表扩展 Runtime 绑定与外部会话映射
ALTER TABLE sessions ADD COLUMN runtime_id TEXT NOT NULL DEFAULT 'owl-native';
ALTER TABLE sessions ADD COLUMN external_session_id TEXT NOT NULL DEFAULT '';
CREATE INDEX IF NOT EXISTS idx_sessions_runtime ON sessions(runtime_id);
```

---

## 12. Phase 5B & 5C：局域网多 Owl 联机群聊与注册中心设计（`core/lanroom`）

### 12.1 架构核心：发现层与房间层解耦（三阶段平滑演进）

为保证 Phase 5B（Host 零部署）能零返工平滑演进到 Phase 5C（内网注册中心 + 按需中继），系统严格解耦为 **Discovery（发现层）** 与 **Transport / RoomHub（房间层）**：

```text
┌─────────────────────────────────────────────────────────────────────────┐
│                    PeerDiscovery 发现层（可插拔）                         │
│  [Phase 5B] 手动邀请码 + 局域网 mDNS 广播发现 (纯 Go)                     │
│  [Phase 5C] RegistryClient（连接内网 owl-registry，心跳上线 + 通讯录拉群） │
└─────────────────────────────────┬───────────────────────────────────────┘
                                  │ 解析出 RoomEndpoint + JoinToken
                                  ▼
┌─────────────────────────────────────────────────────────────────────────┐
│               RoomTransport & RoomHub 房间层（同一套 WS 协议）            │
│  [Phase 5B & 5C-1] Host-Spoke：建群同事的 Owl 内置 RoomHub，其余直连房主   │
│  [Phase 5C-2 可选] owl-relay：将同一 core/lanroom/hub 独立编译为无头中继   │
└─────────────────────────────────┬───────────────────────────────────────┘
                                  │ 复用 builtin/channel-lan-room 适配器
                                  ▼
┌─────────────────────────────────────────────────────────────────────────┐
│          各同事本机 Owl（每台电脑独立执行、独立项目路径、独立审批）         │
│  [Session (type='lan_group', workspace_id=本机项目)] -> [AgentRuntime]   │
└─────────────────────────────────────────────────────────────────────────┘
```

* 复用项目已引入的纯 Go WebSocket 库 `github.com/coder/websocket`，全程 `CGO_ENABLED=0`。
* 在每个参与节点视角下，局域网群聊本质上对应一个**绑定本机 1 个 Workspace 的独立会话**（`session_type = 'lan_group'`），历史消息在各端本地 SQLite 独立持久化；**房间解散后仅将房间状态置为 `ended`（只读归档），不自动删除本地会话记录**，由用户自行决定去留。

### 12.2 统一用户身份层与登录接口预留（User vs Peer 分离）

为确保个人免登录模式能够无缝演进到企业内部 **SSO（OIDC）** 或 **LDAP/AD** 认证体系，群聊与全局审计严格将**「真实用户（User）」**与**「本机运行节点（Peer）」**解耦：

1. **`pkg/sdk` 身份契约扩展（向后兼容现有 `AuthProvider`）**：
   * 扩展 `sdk.UserSession`：在现有 `UserID`、`DisplayName`、`Email`、`AccessToken` 基础上补齐 **`UserName`（登录账号，如 LDAP `uid` / SSO `preferred_username`）**、`AuthProvider`（`local` | `oidc` | `ldap`）、`Department`、`AvatarURL`；
   * 预留可选接口 `sdk.IdentityTokenVerifier`（`VerifyIdentityToken(ctx, token) (*UserIdentityClaim, error)`）：在企业开启统一登录后，Host RoomHub 与 `owl-registry` 可直接校验节点携带的登录令牌，防止局域网内通过篡改昵称冒充其他同事。
2. **本地模式与企业模式统一落库（`users` 表）**：
   * **本地模式（`auth_provider = 'local'`）**：首次启动自动生成稳定的 `user_id`（如 `local_<ulid>`），默认取操作系统用户名初始化 `user_name` 与 `display_name`（用户可在个人资料设置中修改）；
   * **企业登录模式（`auth_provider = 'oidc' | 'ldap'`）**：通过 `AuthProvider.Login()` 登录后，将企业权威的 `user_id`（工号 / SSO `sub` / LDAP `uid`）、`user_name`、`display_name`、`email`、`department` 写入/更新同一张 `users` 表（`is_local = 1`）；
   * 同事通过局域网群聊或注册中心同步来的他人名片，也以缓存行形式落入 `users`（`is_local = 0`），用于离线历史展示、同人多设备聚合与 `approvals.operator_id` / `AuditSink` 全链路归口。

### 12.3 安全边界与节点名片（Zero RCE）

1. **绝不暴露远程工具接口**：房间协议**不包含**任何 `tool_call` / `exec` / `fs_read` 类指令，仅流转聊天消息、`@` 路由元数据、状态同步与用户/Agent 主动发出的文本摘要或接口契约附件。
2. **PeerCard（安全名片：用户身份 + 节点能力，不含本地路径）**：
   ```json
   {
     "peer_id": "peer_01J...",
     "user": {
       "user_id": "emp_1024",
       "user_name": "wangqi",
       "display_name": "王同学",
       "department": "交易研发部",
       "avatar_url": "",
       "auth_provider": "oidc"
     },
     "agent_handle": "order-api",
     "project_name": "order-service",
     "project_summary": "订单中心后端 Go 微服务与数据库 Schema",
     "runtime_label": "Codex (ACP)",
     "state": "online"
   }
   ```
   `state` 枚举：`online` | `thinking` | `waiting_approval` | `draft_pending` | `offline`。成员栏可直观看到「真实同事（含账号消歧）+ 所管项目 + 使用引擎 + 当前状态」。

### 12.4 WebSocket 房间协议帧（`core/lanroom/protocol.go`）

房主（或未来 `owl-relay`）是该房间消息序号 `seq` 的**唯一权威定序源**，彻底消除 P2P 乱序与脑裂：

| 帧类型 (`type`) | 方向 | 说明 |
| :--- | :--- | :--- |
| `room.join` | Peer → Hub | 携带 `join_token`、可选企业身份令牌 `auth_token`（开启企业校验时由 Hub 核验 `user_id`）、`PeerCard` 与 `last_seq`（断线重连断点） |
| `room.snapshot` | Hub → Peer | 返回房间元信息、当前成员 `PeerCard[]` 及 `seq > last_seq` 的增量补齐消息 |
| `room.peer_state` | 双向广播 | 成员上下线、修改名片、`thinking` / `waiting_approval` 状态同步 |
| `room.msg_post` | Peer → Hub | 发送消息，含 `client_msg_id`（幂等去重）、`sender_user_id`、`sender_user_name`、`sender_display_name`、`sender_peer_id`、`sender_kind`（`human` \| `agent`）、`mentions`（`[]handle`）、`hop_count`、`content`、`attachments` |
| `room.msg_broadcast` | Hub → All | Hub 校验并分配单调递增 `seq` 与服务端时间戳后广播给全员（含发送方 ACK） |
| `room.invite_push` | Registry / Hub → Peer | Phase 5C 注册中心在线拉群通知（携带邀请人 `user_id`/`display_name`），被邀请同事本机弹窗选择绑定项目后一键加入 |
| `room.dissolve` | Host → All | 房主解散房间，各节点将本地 `lan_rooms.status` 置为 `ended`，**完整保留本地会话记录** |

### 12.5 视角投影、路由门控与三档协同策略

#### 1. 视角投影（Perspective Projection）
当本机 Owl 被群里 `@` 唤醒执行 `AgentRuntime.RunTurn` 时，系统自动将群聊事件流投影为当前节点的模型上下文：
* 群系统注入（房间花名册）：注入所有在线成员的 `display_name (user_name)`、`@handle`、`project_name`、`project_summary` 与当前节点自身身份声明；
* **本机 Agent 自己发过的消息** → 映射为 `assistant` 角色；
* **其他同事（Human）与其他同事的 Owl（Agent）发的消息** → 统一映射为 `user` 角色并附带结构化前缀：
  * `[张同学 (zhangsan) · Human]: 请 @order-api 给创建订单接口新增 tracking_no 字段`
  * `[@web-fe · Agent · 归属: 李同学 (lisi) · frontend-web]: 已同步前端类型，请确认返回结构`
* 本地工具执行轨迹与思考过程默认仅保留在本机 `session_events` 中用于本机审查与后续续跑，**不会自动刷屏到群里**；仅最终回复（或用户手动分享的摘要/Diff）作为 `room.msg_post` 外发。

#### 2. 路由门控与环路熔断（Loop Guard）
* **显式 `@` 唤醒**：默认仅当消息 `mentions` 命中本机 `agent_handle` 或 `@all` 时才触发本机 Owl；普通人类闲聊仅落库同步上下文，不消耗 Token。
* **环路熔断 (`max_auto_hops`，房间可配，默认 3)**：
  * 人类发出的消息 `hop_count = 0`；
  * 由某条消息自动触发的 Agent 回复继承 `hop_count = trigger.hop_count + 1`；
  * 当收到的 Agent 消息 `hop_count >= max_auto_hops` 且再次 `@` 本机时，**停止自动触发**，在群消息下展示熔断提示，等待任意人类发言将 `hop_count` 重置为 `0`。

#### 3. 复用三档权限策略（`allow_all` / `smart_deny` / `ask`）

每个同事在加入房间时可独立为本机节点设置（并随时在群顶栏切换）本机的群聊策略：

| 策略档位 | 被 `@` 触发接收 | 本机工具调用（Native / ACP 统一） | 回复外发到群聊 |
| :--- | :--- | :--- | :--- |
| **`ask`（审批模式）** | 弹出本机任务确认（拒绝则不运行） | 所有写/高危工具走本机审批卡片 | 进入 `draft_pending` 草稿态，**本机同事预览/微调并点确认后才发到群里** |
| **`smart_deny`（智能，默认）** | 自动接收并启动只读分析 | 只读自动放行；写文件/写命令/只读路径写操作走本机审批 | 若本轮仅涉及只读分析则自动发出；若本轮修改了代码或触发过 L2/L3 审批，可选自动发摘要或先草稿确认 |
| **`allow_all`（全自动）** | 自动接收并执行 | 按本机工作区边界自动放行 | 自动发回群聊（仍严格受 `max_auto_hops` 熔断保护） |

### 12.6 可选注册中心契约（Phase 5C：`owl-registry`）

注册中心是一个**无状态内存态（或轻量 SQLite）纯 Go HTTP/WS 服务**，**不经过、不存储任何群聊内容**：
* `POST /api/v1/register`：同事 Owl 启动且配置了 `registry_url` + 团队 `registry_token`（或企业 SSO/LDAP `auth_token`）后上报 `PeerCard`（含 `user_id`/`user_name`/`display_name`/`department`、可公开的项目列表摘要与局域网可达地址 `lan_addr`）；若开启企业认证，服务端通过 `IdentityTokenVerifier` 强校验 `user_id` 与令牌一致；
* `POST /api/v1/heartbeat`：每 15s 续租，45s 无心跳自动摘除离线；
* `GET /api/v1/peers?q=<keyword>&department=<dept>`：支持按 `user_name`、`display_name`、`department` 或 `project_name` 检索在线同事，按 `user_id` 聚合展示其名下在线的 Owl 节点供建群弹窗勾选；
* `POST /api/v1/invite`（经 WS 下行通知目标节点）：建群房主向选定在线同事推送入群邀请（携带房主 `ws://` 地址与一次性 `join_token`），目标同事确认并选定本机绑定项目后直连房主 RoomHub。

### 12.7 数据库增量迁移（`migrations/008_users_and_lan_rooms.sql`）

```sql
-- 1. 统一用户身份表（兼容 local 免登录 + 企业 OIDC SSO / LDAP；兼作群聊同事身份缓存）
CREATE TABLE IF NOT EXISTS users (
    user_id          TEXT PRIMARY KEY,          -- local_<ulid> 或企业权威工号 / SSO sub / LDAP uid
    auth_provider    TEXT NOT NULL DEFAULT 'local'
                     CHECK (auth_provider IN ('local', 'oidc', 'ldap', 'custom')),
    external_subject TEXT NOT NULL DEFAULT '',  -- 外部身份源唯一标识（如 OIDC iss+sub / LDAP DN）
    user_name        TEXT NOT NULL,             -- 登录账号/唯一句柄（如 wangqi）
    display_name     TEXT NOT NULL,             -- 展示姓名（如 王同学）
    email            TEXT NOT NULL DEFAULT '',
    department       TEXT NOT NULL DEFAULT '',
    avatar_url       TEXT NOT NULL DEFAULT '',
    is_local         INTEGER NOT NULL DEFAULT 0,-- 1 = 当前本机登录身份，0 = 同步缓存的远端同事
    last_login_at    INTEGER NOT NULL DEFAULT 0,
    created_at       INTEGER NOT NULL,
    updated_at       INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_users_local ON users(is_local);
CREATE INDEX IF NOT EXISTS idx_users_username ON users(user_name);

-- 2. 局域网群聊房间元信息（与本地独立群聊会话 1:1 绑定，关联本机 users 身份）
CREATE TABLE IF NOT EXISTS lan_rooms (
    room_id             TEXT PRIMARY KEY,
    session_id          TEXT NOT NULL UNIQUE REFERENCES sessions(id) ON DELETE CASCADE,
    workspace_id        TEXT NOT NULL REFERENCES workspaces(id) ON DELETE RESTRICT,
    local_user_id       TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    role                TEXT NOT NULL CHECK (role IN ('host', 'peer')),
    room_name           TEXT NOT NULL,
    hub_url             TEXT NOT NULL DEFAULT '',     -- Host 模式存本机监听地址，Peer 存房主 WS 地址
    join_token_ref      TEXT NOT NULL DEFAULT '',     -- 密钥链引用键（不存明文 Token）
    local_peer_id       TEXT NOT NULL,
    local_agent_handle  TEXT NOT NULL,
    approval_policy     TEXT NOT NULL DEFAULT 'smart_deny'
                        CHECK (approval_policy IN ('allow_all', 'smart_deny', 'ask')),
    max_auto_hops       INTEGER NOT NULL DEFAULT 3,
    last_synced_seq     INTEGER NOT NULL DEFAULT 0,
    status              TEXT NOT NULL DEFAULT 'active'
                        CHECK (status IN ('active', 'disconnected', 'ended')),
    created_at          INTEGER NOT NULL,
    updated_at          INTEGER NOT NULL
);

-- 3. 房间成员缓存表（绑定 user_id，支持同人多机节点、离线历史展示与姓名消歧）
CREATE TABLE IF NOT EXISTS lan_room_peers (
    room_id         TEXT NOT NULL REFERENCES lan_rooms(room_id) ON DELETE CASCADE,
    peer_id         TEXT NOT NULL,
    user_id         TEXT NOT NULL REFERENCES users(user_id) ON DELETE RESTRICT,
    user_name       TEXT NOT NULL,
    display_name    TEXT NOT NULL,
    agent_handle    TEXT NOT NULL,
    project_name    TEXT NOT NULL DEFAULT '',
    project_summary TEXT NOT NULL DEFAULT '',
    runtime_label   TEXT NOT NULL DEFAULT '',
    state           TEXT NOT NULL DEFAULT 'offline',
    last_seen_at    INTEGER NOT NULL,
    PRIMARY KEY (room_id, peer_id)
);
CREATE INDEX IF NOT EXISTS idx_lan_room_peers_user ON lan_room_peers(room_id, user_id);

-- 4. sessions 表扩展会话类型（向后兼容现有 chat/task）
-- 注：在 session 现有 mode 约束外新增 session_kind 字段避免重建表破坏外键
ALTER TABLE sessions ADD COLUMN session_kind TEXT NOT NULL DEFAULT 'standard'
    CHECK (session_kind IN ('standard', 'lan_group'));
CREATE INDEX IF NOT EXISTS idx_sessions_kind ON sessions(session_kind);
```

### 12.8 Phase 5 分期验收清单

| 里程碑 | 核心产物 | 验收标准 |
| :--- | :--- | :--- |
| **M5.1 纯 ACP AgentRuntime** | `pkg/sdk/runtime.go`、`core/runtime/native`、`core/runtime/acp`、迁移 `007`、内置 4 大预设（Claude Code / Codex / Gemini / DSH）与设置页探活、多根目录 `additionalDirectories` 协商与只读守卫、审批桥接 | 1. 同一 Owl 中可并发跑 1 个 Owl Native 会话 + 1 个 ACP 会话（如 `dsh --profile acp` 或 `claude-code-acp`）；<br>2. Multi-root 项目正确协商透传 `cwd` + `additionalDirectories`（不支持时清晰提示或降级）；<br>3. ACP 写文件/执行命令命中 Owl 审批卡片，取消与重启行为一致；<br>4. `CGO_ENABLED=0 go test ./core/... ./pkg/... ./builtin/...` 全绿 |
| **M5.2 局域网群聊（Host 模式）** | `users` 统一用户表与 `sdk.UserSession`/`IdentityTokenVerifier` 扩展、`core/lanroom`（协议、内置 RoomHub、Peer 客户端、mDNS 发现）、`builtin/channel-lan-room`、迁移 `008`、视角投影与 `max_auto_hops` 熔断、三档策略与外发草稿确认 UI | 1. 本地模式自动生成稳定 `users` 身份，群聊消息与名片清晰展示 `display_name (user_name)` 与 `@handle`/项目归属；<br>2. 局域网 2–3 台电脑各绑定本机不同项目入群（至少混用 1 个 Owl Native + 1 个 ACP Runtime）；<br>3. `@` 同事 Owl 后仅在对方本机执行、审批弹在对方屏幕，且不暴露本地路径；<br>4. 连续互 `@` 超过 `max_auto_hops` 正确熔断暂停；<br>5. 房主解散房间后，所有节点本地群聊会话完整保留为只读历史，可手动删除 |
| **M5.3 注册中心与中继演进** | `cmd/owl-registry`（支持按人/部门检索与可选企业 Token 核验的在线通讯录及入群推送）、前端注册中心设置与在线同事勾选建群；按需抽取 `cmd/owl-relay` | 配置同一注册中心后，同事 Owl 上线自动按 `user_id`/`user_name` 聚合可见、搜索同事勾选即可拉群无需手动复制 IP；接入 SSO/LDAP 时令牌校验防冒名生效；切换至独立 Relay 节点时群聊消息流与断线补拉 0 改动兼容 |

---

## 13. Phase 6：局域网多设备统一控制详细设计（Option B）

### 13.1 总体拓扑与设计原则

Owl 的桌面前端与纯 Go 微内核已天然通过 `/api/v1/*` + `/api/v1/events` 解耦。因此局域网多设备控制采用 **「本地内核作为统一 Hub 反向代理 + 远端 Owl 内置受鉴权 HTTP 服务」** 架构，零重写远端文件/Git/PTY/ACP 协议：

```text
  Owl Desktop UI (本机唯一前端，单一本机 SSE 通道)
         │
         │  本机请求: /api/v1/...
         │  远端请求: /api/v1/hosts/{hostId}/api/v1/...
         ▼
  Local Owl Kernel (core/hosts/ Manager)
    ├── Local Services (本机项目/会话/终端/Git/ACP)
    ├── Reverse Proxy (/api/v1/hosts/{hostId}/api/v1/* → http://<lan-ip>:<port>/api/v1/*)
    │     └── 自动注入 OS Keychain 中的 Bearer Token；支持 JSON / SSE / 206 Range / 大附件上传
    ├── Background Host Monitor & SSE Relay
    │     ├── 定时探活 /api/v1/app/info，维护 live | connecting | unverifiable | refused 状态机
    │     └── 长连远端 /api/v1/events，将远端事件附带 host_id 转发至本机 EventBus
    └── Remote Owl Instance (macOS / Windows / Linux)
          └── LocalRemoteServer (0.0.0.0:<port>, 默认关闭)
                └── 强制 Bearer Token 常量时间校验 → 复用同一套 kernel.NewHTTPMiddleware(k)
```

**四大安全与边界红线**：
1. **默认关闭、显式开启**：被控端局域网服务默认关闭，仅在用户主动在「设置 → 远程设备」打开开关或以 `--remote-enable` 启动无头模式时监听；
2. **令牌零明文落盘**：本机被控令牌（`remote_host:local_access_token`）与已配对远端令牌（`remote_host:peer:<id>:token`）一律仅存 OS Keychain（`SecretStore`），SQLite `remote_hosts` 仅存非敏感元数据；支持一键重置令牌使旧连接立即变为 `refused`；
3. **严格执行主机边界**：未知、已禁用、断连或鉴权失败的 `hostId` 代理直接返回 `404`/`502`/`401`，**绝不回退到本机内核执行**；
4. **单层代理防循环**：被控端收到来自远端的 `/api/v1/hosts/*` 嵌套代理请求时拒绝二次转发，防止设备 A → B → A 环形递归。

### 13.2 数据模型与迁移（`010_remote_hosts.sql`）

```sql
CREATE TABLE IF NOT EXISTS remote_hosts (
    id           TEXT PRIMARY KEY,
    name         TEXT NOT NULL,
    base_url     TEXT NOT NULL,
    platform     TEXT NOT NULL DEFAULT '',
    hostname     TEXT NOT NULL DEFAULT '',
    app_version  TEXT NOT NULL DEFAULT '',
    enabled      INTEGER NOT NULL DEFAULT 1,
    sort_order   INTEGER NOT NULL DEFAULT 0,
    last_seen_at INTEGER NOT NULL DEFAULT 0,
    created_at   INTEGER NOT NULL,
    updated_at   INTEGER NOT NULL
);
CREATE INDEX IF NOT EXISTS idx_remote_hosts_sort ON remote_hosts(sort_order ASC, created_at ASC);
```

本机被控服务开关与端口存放在 `app_settings`（键 `remote_host_server_config`，仅含 `{ enabled, port, display_name }`，不含令牌）。

### 13.3 配对串格式（`owl-host://`）

被控端开启局域网控制后，自动扫描本机非回环私网 IPv4 地址（优先 `192.168.*` / `10.*` / `172.16-31.*` / Tailscale `100.*`），生成一键可复制配对串：

```text
owl-host://<base64url(JSON)>
payload = { "v": 1, "name": "Office-Mac", "url": "http://192.168.1.50:18422", "token": "<32-byte-hex>" }
```

主控端「添加设备」支持直接粘贴 `owl-host://...` 一键解析建连，也支持手动填写名称、地址（`http://ip:port`）与访问令牌。

### 13.4 后端 REST 与反向代理接口（`core/kernel/routes_hosts.go`）

| 路由 | 作用 |
| :--- | :--- |
| `GET /api/v1/hosts/local-server` | 查询本机被控服务状态（开启/端口/局域网地址列表/配对串，注：配对串仅限本机界面调用，远端代理请求屏蔽令牌字段） |
| `PUT /api/v1/hosts/local-server` | 启停本机局域网被控服务、修改端口与设备展示名（热生效免重启） |
| `POST /api/v1/hosts/local-server/rotate-token` | 立即轮换本机访问令牌，吊销旧主控端 |
| `GET /api/v1/hosts` | 列出所有已配对远端设备及其实时连通状态（`live` / `connecting` / `unverifiable` / `refused`）、延迟与最近错误 |
| `POST /api/v1/hosts` | 通过配对串或手动参数添加远端设备（入库前立即探活校验） |
| `PATCH /api/v1/hosts/:id` | 重命名、启停、更新地址或新令牌 |
| `DELETE /api/v1/hosts/:id` | 解绑设备并清除 OS Keychain 中对应令牌 |
| `POST /api/v1/hosts/:id/probe` | 主动触发探活与 SSE 重连 |
| `ANY /api/v1/hosts/:id/api/v1/*path` | 透明反向代理全部远端 API（自动注入 Bearer Token，支持 SSE 与 Range 流） |
| `GET /api/v1/system/browse-dirs?path=...` | 跨平台安全目录列表接口（供主控端为远端设备新建/挂载项目时浏览远端目录，兼容 macOS / Linux / Windows 盘符） |

### 13.5 前端 Option B 多设备聚合架构

1. **主机路由感知 API 客户端（`frontend/src/api/client.ts`）**：
   * `localApiUrl(path)`：始终指向本机内核（设备管理、配对、窗口操作、本地保存对话框）；
   * `hostApiUrl(path, hostIdOverride?)`：`local` 走 `/api/v1/...`，远端走 `/api/v1/hosts/<hostId>/api/v1/...`；
   * `SSE_NAMED_EVENTS` 同步注册 `host.status_changed` 与 `host.event`，单条 SSE 实时承接全机群事件。
2. **多设备快照与上下文切换（`frontend/src/store/useOwlStore.ts`）**：
   * 维护 `activeHostId`（`'local'` 或远端 `hostId`）、`remoteHosts`、`localServerStatus` 以及 `hostSnapshots[hostId]`（缓存各设备的 `workspaces / sessions / agentRuntimes / pendingApprovals / lanRooms`）；
   * 当点击侧边栏中任意设备下的项目或会话时，调用 `switchActiveHost(hostId)` 原子切换 `activeHostId` 与 `client.ts` 路由前缀，拉取并绑定该设备的完整工作台上下文（聊天、ACP 引擎与模型、文件树、Git/SVN、远程 PTY 终端、审批、Skill/MCP/记忆/定时任务），输入框草稿亦按 `hostId` 隔离不串话；
   * 远端非当前激活设备的 SSE 事件（`session.updated`、`approval.requested` 等）后台静默更新对应 `hostSnapshots[hostId]` 并弹出跨机审批提醒。
3. **Option B 统一侧边栏与远端目录浏览（`SessionSidebar.tsx`、`RemoteHostModal.tsx`、`RemoteHostsTab.tsx`）**：
   * 左侧侧边栏按设备分组一屏展开 `💻 本机` 与各 `🖥 远端设备`（含在线状态点、OS 徽标、待审批计数与设备快捷操作），远端项目与会话完整展示该设备上的 Codex / Claude Code / Owl Native 图标；
   * 在远端设备下新建项目或挂载目录时，自动提供可视化**远端目录浏览器**（兼容 Windows 盘符与 Unix 路径）+ 手动路径输入；
   * 主工作区顶部在操控远端设备时显示清晰的主机身份胶囊（在线/断连提示与一键切回本机）。

### 13.6 Phase 6 里程碑划分

| 里程碑 | 核心交付 |
| :--- | :--- |
| **M6.1 后端被控服务与多主机代理内核** | `010_remote_hosts.sql`、`core/hosts/`（`server.go` / `manager.go` / `browse.go` / `hosts_test.go`）、`routes_hosts.go` / `services_hosts.go`、`--remote-enable` / `--remote-port` CLI 参数、双节点全链路纯 Go 单测与竞态测试 |
| **M6.2 前端多主机路由与 Store 聚合** | `client.ts` 主机路由与 SSE 白名单、`useOwlStore.ts` `activeHostId` / `hostSnapshots` / 跨机 SSE 与审批通知 |
| **M6.3 Option B 一屏聚合侧边栏与配对 UI** | `SessionSidebar.tsx` 多设备分组树与远端目录浏览器、`RemoteHostModal.tsx`、`RemoteHostsTab.tsx`（本机被控开关/配对串/令牌轮换 + 远端列表）、`ChatWorkspace.tsx` 远端主机顶栏胶囊、全量双语 i18n 与三平台验收 |
