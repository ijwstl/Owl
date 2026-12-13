# Owl

Owl 是一款基于 **Wails v3 + 纯 Go (`CGO_ENABLED=0`) 微内核 + React / TypeScript / Tailwind + shadcn/ui** 构建的开源桌面端 AI Agent 工作台（Apache 2.0 协议），优先支持 macOS 与 Linux。

## 核心特性

* **纯 Go 单二进制微内核**：全栈 SQLite（`modernc.org/sqlite` + FTS5）+ 原生 BM25 与纯 Go 向量混合检索（RRF 融合），配置 Embedding 模型后自动升级混合检索。
* **多模型与多协议支持**：原生支持 OpenAI Compatible、Anthropic、Google Gemini、Ollama 协议与自动拉取模型列表；预留企业级 `CredentialResolver` 动态鉴权扩展接口。
* **对话与项目工作区双模式**：支持纯对话与多目录绑定项目任务（可平滑升级），支持会话置顶、状态呼吸灯、标题+正文全文检索与 JSONL / Markdown 一键导出。
* **安全审批与后台任务**：支持默认 / 智能 / 全部允许三种执行模式、跨重启持久化的工具审批流、长耗时 Shell 后台化与异步回调，以及 `research` / `worker` 子智能体编排。
* **分级记忆系统**：支持全局与项目级记忆开关，内置每日笔记 → 待审收件箱 → 长期记忆 → 全局指令（`AGENTS.md`）工作台与实时提示词构成查看。
* **技能（`SKILL.md`）、MCP 与插件市场**：严格隔离全局与项目级配置，内置纯 Go MCP Client（`stdio` / `Streamable HTTP` / `SSE`）与可插拔市场，记录来源与版本溯源。
* **定时任务与用量统计**：内置纯 Go 定时调度引擎（Cron / 固定间隔 / 单次，支持手动与 Agent 自主创建）、模型与 Token 用量统计面板及 macOS 菜单栏实时状态视图。

## 快速开始

### 环境要求

* Go 1.24+
* Node.js 20+ & npm

### 安装前端依赖并运行

```bash
# 1. 安装前端依赖
npm --prefix frontend install

# 2. 构建并启动 Wails v3 原生桌面端（macOS / Linux）
make build-desktop && ./bin/owl

# 或以本地浏览器 / 纯 Go 无头模式启动（http://127.0.0.1:18420）
make dev-web

# 运行全量纯 Go 单元测试（CGO_ENABLED=0）
make test
```

## 文档

* 产品需求文档：[PRD.md](PRD.md)
* 详细架构设计：[DESIGN.md](DESIGN.md)
* 研发进度记录：[PROGRESS.md](PROGRESS.md)

## 开源协议

本项目基于 [Apache License 2.0](LICENSE) 开源。
