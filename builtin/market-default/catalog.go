package marketdefault

import "github.com/owl-agent/owl/pkg/sdk"

const (
	// ProviderID identifies the built-in open-source marketplace provider.
	ProviderID = "market-default"

	// ProviderName is the human-readable display name of the default marketplace.
	ProviderName = "Owl Open-Source Marketplace"

	// BuiltinSourceID is the immutable source ID for the curated starter catalog bundled with Owl.
	BuiltinSourceID = "builtin-oss"

	// BuiltinSourceName is the display name for the bundled open-source starter catalog.
	BuiltinSourceName = "Owl Open-Source Catalog"
)

// BuiltinCatalog returns a fresh deep copy of Owl's curated open-source starter catalog
// containing production-ready SKILL.md workflows and popular MCP server templates.
func BuiltinCatalog() []sdk.MarketItem {
	items := make([]sdk.MarketItem, len(curatedCatalog))
	for i := range curatedCatalog {
		items[i] = cloneMarketItem(curatedCatalog[i])
	}
	return items
}

var curatedCatalog = []sdk.MarketItem{
	// ---- Pure SKILL.md Skills ----
	{
		ID:          "builtin:skill:code-review-sop",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "code-review-sop",
		DisplayName: "Code Review SOP",
		Description: "Structured pull-request and diff review workflow covering correctness, concurrency, security, edge cases, and maintainability.",
		Author:      "Owl Community",
		Version:     "1.0.0",
		Tags:        []string{"code-review", "pr", "quality", "engineering", "sop"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "code-review-sop",
			Content: `---
name: code-review-sop
description: Perform a thorough, signal-focused code review covering correctness, concurrency, security, performance, and test coverage.
version: 1.0.0
tags:
  - code-review
  - pr
  - quality
---

# Code Review Standard Operating Procedure

Use this workflow whenever reviewing a pull request, git diff, or module implementation.

## 1. Context & Intent Check
- Inspect the changed files and commit/PR summary first so you understand **what** problem is being solved and **what** boundaries must remain untouched.
- Verify the change stays within scope and avoids unintended drive-by refactors.

## 2. Correctness & Edge Cases
- Trace boundary inputs: empty strings, zero/negative values, nil pointers, missing keys, partial failures, and large inputs.
- Check error propagation: are errors wrapped with context, never silently swallowed, and classified properly (not found vs invalid input vs transient failure)?
- Verify resource cleanup: file handles, DB rows/transactions, HTTP response bodies, child processes, and context cancellation.

## 3. Concurrency & State Safety
- Identify shared mutable state and verify mutex/channel discipline (no lock inversion, no holding locks across blocking I/O).
- Verify goroutines have clear termination guarantees and cannot leak on cancellation or error paths.

## 4. Security & Data Hygiene
- Check authentication/authorization boundaries, path traversal guards, SQL parameterization, and command injection defenses.
- Confirm secrets, tokens, and PII are never logged or committed.

## 5. Output Format
Present findings grouped by severity:
1. **Blocker** (bugs, security flaws, data loss, race conditions) — include exact file, line range, failure scenario, and concrete fix.
2. **Suggestion** (maintainability, clarity, performance, missing tests).
3. **Nit** (optional style improvements).

End with a concise merge readiness summary and the exact verification commands to run.
`,
		},
	},
	{
		ID:          "builtin:skill:git-commit-pr",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "git-commit-pr",
		DisplayName: "Git Commit & PR Helper",
		Description: "Draft atomic Conventional Commits messages, validate clean staging sets, and generate structured pull request descriptions.",
		Author:      "Owl Community",
		Version:     "1.0.0",
		Tags:        []string{"git", "commit", "pr", "conventional-commits", "workflow"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "git-commit-pr",
			Content: `---
name: git-commit-pr
description: Generate Conventional Commit messages and structured PR descriptions from git status and diffs.
version: 1.0.0
tags:
  - git
  - commit
  - pr
---

# Git Commit & PR Helper

## 1. Inspect Repository State
- Inspect staged and unstaged changes (for example via git status and git diff --staged).
- Flag stray debug prints, accidental secret files, or unrelated edits before committing.

## 2. Conventional Commit Format
Draft concise commit messages following:
` + "`<type>(<scope>): <imperative summary>`" + `

Allowed types:
- ` + "`feat`" + `: user-visible capability or API addition
- ` + "`fix`" + `: bug fix
- ` + "`refactor`" + `: structural change without behavior change
- ` + "`test`" + `: test additions or fixes
- ` + "`docs`" + `: documentation changes
- ` + "`chore`" + `: build, tooling, or maintenance updates

Guidelines:
- Keep the subject line under 72 characters in imperative mood ("add", "fix", "remove").
- Explain **why** in the body when the motivation or trade-off is non-obvious.

## 3. Pull Request Description Template
Structure PR descriptions with:
- **Summary**: 2-4 bullet points capturing user-facing impact and architectural intent.
- **Key Changes**: grouped by subsystem/module.
- **Verification**: exact test/lint/build commands executed and observed results.
- **Risk & Rollback**: migration notes, feature flags, or rollback steps if applicable.
`,
		},
	},
	{
		ID:          "builtin:skill:arch-design-doc",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "arch-design-doc",
		DisplayName: "Architecture & Design Doc Writer",
		Description: "Author crisp RFCs, ADRs, and technical design documents with explicit trade-offs, failure modes, and rollout plans.",
		Author:      "Owl Community",
		Version:     "1.0.0",
		Tags:        []string{"architecture", "rfc", "adr", "design-doc", "documentation"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "arch-design-doc",
			Content: `---
name: arch-design-doc
description: Produce structured RFCs, Architecture Decision Records (ADRs), and system design documents with concrete trade-offs and failure analysis.
version: 1.0.0
tags:
  - architecture
  - rfc
  - adr
  - design
---

# Architecture & Design Document Workflow

## 1. Clarify Problem & Constraints
Before drafting, anchor every design in concrete facts:
- **Problem Statement**: What fails or is missing today?
- **Goals & Non-Goals**: Explicitly list what is out of scope to prevent scope creep.
- **Constraints**: Latency budgets, offline/local-first requirements, security boundaries, backwards compatibility, and operational limits.

## 2. Document Structure
Organize the design doc into scannable sections:
1. **Executive Summary** (3-5 sentences)
2. **Context & Requirements** (functional + non-functional)
3. **Proposed Architecture** (component responsibilities, data flow, Mermaid diagram)
4. **Data Model & Interfaces** (schemas, Go/TS contracts, error semantics)
5. **Alternatives Considered** (at least 2 viable options with pros/cons and why rejected)
6. **Failure Modes & Security** (timeouts, partial writes, permission isolation, auditability)
7. **Testing & Rollout Plan** (unit/integration strategy, migration safety, rollback path)

## 3. Quality Bar
- Prefer concrete types, paths, and invariants over abstract buzzwords.
- Call out open questions explicitly with a recommended default for each.
`,
		},
	},
	{
		ID:          "builtin:skill:go-ts-refactor-debug",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "go-ts-refactor-debug",
		DisplayName: "Go/TypeScript Refactor & Debug SOP",
		Description: "Systematic root-cause debugging, race-safe Go refactoring, and strict TypeScript type-safety workflow for full-stack codebases.",
		Author:      "Owl Community",
		Version:     "1.0.0",
		Tags:        []string{"golang", "typescript", "debugging", "refactoring", "testing"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "go-ts-refactor-debug",
			Content: `---
name: go-ts-refactor-debug
description: Root-cause debugging and safe incremental refactoring workflow for Go backends and TypeScript frontends.
version: 1.0.0
tags:
  - go
  - typescript
  - debugging
  - refactor
---

# Go & TypeScript Refactor and Debug SOP

## 1. Reproduce Before Fixing
- Capture the exact failing command, stack trace, or minimal test case before editing production code.
- Formulate a testable hypothesis for the root cause rather than applying speculative band-aids.

## 2. Go Backend Checklist
- Check ` + "`context.Context`" + ` propagation, cancellation paths, and bounded timeouts on I/O and subprocesses.
- Verify mutex scopes, channel ownership, and ` + "`go vet`" + ` / ` + "`go test -count=1`" + ` results.
- Keep interfaces small and consumer-defined; avoid circular package imports.
- Ensure pure-Go (` + "`CGO_ENABLED=0`" + `) compatibility when required by the project.

## 3. TypeScript Frontend Checklist
- Eliminate ` + "`any`" + ` leaks at API boundaries; align frontend DTO interfaces strictly with backend JSON tags.
- Audit React/UI effects for stale closures, missing cleanup functions, and race conditions on async fetches.
- Verify build and typecheck (` + "`tsc --noEmit`" + `) cleanly after every structural edit.

## 4. Safe Refactoring Protocol
1. Add or confirm characterization tests covering existing behavior.
2. Refactor in small, independently compilable steps.
3. Re-run the full relevant test suite and report exact commands and outcomes.
`,
		},
	},
	{
		ID:          "builtin:skill:api-security-checklist",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "skill",
		Name:        "api-security-checklist",
		DisplayName: "API Security Checklist",
		Description: "Actionable OWASP API Security Top 10 audit workflow covering authN/authZ, injection, SSRF, secrets, and audit logging.",
		Author:      "Owl Community",
		Version:     "1.0.0",
		Tags:        []string{"security", "owasp", "api", "audit", "appsec"},
		Homepage:    "https://github.com/owl-agent/owl",
		SkillTemplate: &sdk.MarketSkillTemplate{
			Slug: "api-security-checklist",
			Content: `---
name: api-security-checklist
description: Audit HTTP/RPC APIs and desktop-to-backend bridges against OWASP API Security risks.
version: 1.0.0
tags:
  - security
  - api
  - owasp
  - audit
---

# API Security Audit Checklist

## 1. Authentication & Authorization
- **BOLA / Object-Level AuthZ**: Verify every endpoint validates caller ownership/scope (e.g., workspace/tenant ID) on the requested object ID.
- **Function-Level AuthZ**: Confirm admin/destructive operations enforce explicit role or operator checks server-side.
- **Token Hygiene**: Reject unsigned/expired tokens, validate audience/issuer, and store credentials in OS Keychain or secret managers—never plaintext config files.

## 2. Input Validation & Injection Defense
- Validate types, lengths, enum allowlists, and canonicalized filesystem paths (prevent ` + "`../`" + ` traversal and symlink escapes).
- Use parameterized SQL queries exclusively; never interpolate untrusted input into SQL or shell commands.

## 3. SSRF, Egress & Resource Limits
- Validate outbound URLs (scheme allowlist ` + "`http`/`https`" + `, private IP / metadata endpoint controls where appropriate).
- Enforce request body size limits, response size caps (` + "`io.LimitReader`" + `), timeouts, and rate limits.

## 4. Data Exposure & Auditability
- Ensure error responses never leak stack traces, internal credentials, or sensitive headers.
- Record security-sensitive mutations and tool executions to an append-only audit log with actor, action, target, and decision.
`,
		},
	},

	// ---- Popular MCP Server Templates ----
	{
		ID:          "builtin:mcp:filesystem",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "filesystem",
		DisplayName: "Filesystem MCP Server",
		Description: "Official Model Context Protocol server for secure directory listing, file reading, writing, and searching within allowed paths.",
		Author:      "Model Context Protocol",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "filesystem", "files", "local", "official"},
		Homepage:    "https://github.com/modelcontextprotocol/servers/tree/main/src/filesystem",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "filesystem",
			Description:   "Read, write, search, and inspect files inside allowed directories via MCP.",
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-filesystem", "."},
			RiskLevel:     sdk.RiskL2Session,
			AllowedInChat: false,
			RequiresBin:   "npx",
		},
	},
	{
		ID:          "builtin:mcp:fetch",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "fetch",
		DisplayName: "Fetch MCP Server",
		Description: "Official MCP web fetch server that retrieves web pages and converts HTML content into clean Markdown for LLM consumption.",
		Author:      "Model Context Protocol",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "web", "fetch", "http", "markdown", "official"},
		Homepage:    "https://github.com/modelcontextprotocol/servers/tree/main/src/fetch",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "fetch",
			Description:   "Fetch remote URLs and convert web content to Markdown.",
			Transport:     "stdio",
			Command:       "uvx",
			Args:          []string{"mcp-server-fetch"},
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
			RequiresBin:   "uvx",
		},
	},
	{
		ID:          "builtin:mcp:git",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "git",
		DisplayName: "Git MCP Server",
		Description: "Official MCP server for inspecting Git repositories: status, diffs, logs, branches, commits, and search.",
		Author:      "Model Context Protocol",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "git", "vcs", "repository", "official"},
		Homepage:    "https://github.com/modelcontextprotocol/servers/tree/main/src/git",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "git",
			Description:   "Inspect and operate on local Git repositories via MCP.",
			Transport:     "stdio",
			Command:       "uvx",
			Args:          []string{"mcp-server-git"},
			RiskLevel:     sdk.RiskL2Session,
			AllowedInChat: false,
			RequiresBin:   "uvx",
		},
	},
	{
		ID:          "builtin:mcp:memory",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "memory",
		DisplayName: "Memory / Knowledge Graph MCP",
		Description: "Official persistent knowledge-graph MCP server storing entities, relations, and observations across sessions.",
		Author:      "Model Context Protocol",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "memory", "knowledge-graph", "entities", "official"},
		Homepage:    "https://github.com/modelcontextprotocol/servers/tree/main/src/memory",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "memory",
			Description:   "Persistent entity-relation knowledge graph server over MCP.",
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-memory"},
			RiskLevel:     sdk.RiskL2Session,
			AllowedInChat: true,
			RequiresBin:   "npx",
		},
	},
	{
		ID:          "builtin:mcp:sequential-thinking",
		SourceID:    BuiltinSourceID,
		SourceName:  BuiltinSourceName,
		Kind:        "mcp",
		Name:        "sequential-thinking",
		DisplayName: "Sequential Thinking MCP",
		Description: "Official MCP server providing structured step-by-step reasoning, branching hypotheses, and iterative problem decomposition.",
		Author:      "Model Context Protocol",
		Version:     "1.0.0",
		Tags:        []string{"mcp", "reasoning", "thinking", "planning", "official"},
		Homepage:    "https://github.com/modelcontextprotocol/servers/tree/main/src/sequentialthinking",
		MCPTemplate: &sdk.MarketMCPTemplate{
			Name:          "sequential-thinking",
			Description:   "Dynamic, reflective step-by-step problem solving via MCP.",
			Transport:     "stdio",
			Command:       "npx",
			Args:          []string{"-y", "@modelcontextprotocol/server-sequential-thinking"},
			RiskLevel:     sdk.RiskL1Auto,
			AllowedInChat: true,
			RequiresBin:   "npx",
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
