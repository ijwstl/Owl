package memory

import (
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// MaxProjectInstructionBytes is the per-file size cap (16KB) for workspace instruction files
	// (AGENTS.md, CLAUDE.md, .owl/rules/*.md).
	MaxProjectInstructionBytes = 16 * 1024
)

const owlKernelGuardrailsPrompt = `You are Owl, a secure, local-first AI agent assisting the user across chat and workspace tasks.

Core Discipline:
- Follow workspace boundaries strictly; never attempt to escape allowed workspace roots or bypass HITL approvals.
- Use available tools carefully and accurately, citing verified outputs rather than guessing file contents or command results.
- Never directly overwrite AGENTS.md or MEMORY.md via file write/edit tools. To record durable preferences, conventions, or decisions, use the memory_propose tool so changes pass through the Staging Inbox review.`

// PromptSection describes a single provenance-tracked layer inside the composed System Prompt.
type PromptSection struct {
	Layer     string `json:"layer"` // "P0" | "P1" | "P2" | "P3" | "P4"
	Title     string `json:"title"`
	Source    string `json:"source"`
	Content   string `json:"content"`
	Tokens    int    `json:"tokens"`
	Truncated bool   `json:"truncated,omitempty"`
}

// ComposedPrompt is the deterministic, inspectable result returned by PromptComposer.Compose.
type ComposedPrompt struct {
	FullPrompt  string          `json:"full_prompt"`
	TotalTokens int             `json:"total_tokens"`
	Sections    []PromptSection `json:"sections"`
}

// ComposeInput carries per-request session context for real-time System Prompt assembly.
type ComposeInput struct {
	Mode           sdk.SessionMode
	Workspace      *sdk.Workspace
	Incognito      bool
	ApprovalPolicy sdk.SessionApprovalPolicy
	SubagentRole   string
	ActiveTools    []sdk.ToolMetadata
	SkillSummaries []string
}

// PromptComposer hot-reads instruction files, runtime config, and active core memories on every
// LLM turn to assemble Owl's 5-layer (P0-P4) System Prompt without restart.
type PromptComposer struct {
	memory *Manager
	cfgMgr *config.Manager
}

// NewPromptComposer creates a PromptComposer backed by a Memory Manager and Config Manager.
func NewPromptComposer(mem *Manager, cfgMgr *config.Manager) *PromptComposer {
	if cfgMgr == nil && mem != nil {
		cfgMgr = mem.cfgMgr
	}
	return &PromptComposer{
		memory: mem,
		cfgMgr: cfgMgr,
	}
}

func (c *PromptComposer) runtimeConfig() config.RuntimeConfig {
	if c.cfgMgr != nil {
		if cfg := c.cfgMgr.Current(); cfg != nil {
			return cfg.Runtime
		}
	}
	if c.memory != nil {
		return c.memory.runtimeConfig()
	}
	return config.DefaultEffectiveConfig().Runtime
}

// Compose hot-reads all applicable prompt layers (P0 -> P1 -> P2 -> P3 -> P4) and returns
// the assembled prompt with section provenance and token estimates.
func (c *PromptComposer) Compose(ctx context.Context, in ComposeInput) (*ComposedPrompt, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	rt := c.runtimeConfig()
	sections := make([]PromptSection, 0, 8)

	// P0: Immutable Owl kernel guardrails and dynamic runtime session context.
	sections = append(sections, newPromptSection(
		"P0",
		"Owl Kernel Guardrails",
		"builtin:kernel",
		owlKernelGuardrailsPrompt,
		false,
	))
	if envBlock := buildRuntimeEnvironmentPrompt(in); envBlock != "" {
		sections = append(sections, newPromptSection(
			"P0",
			"Session Environment & Active Capabilities",
			"runtime:session_context",
			envBlock,
			false,
		))
	}

	// P1: Global AGENTS.md + RuntimeConfig.CustomSystemPrompt.
	if c.memory != nil {
		globalAgents, err := c.memory.ReadGlobalAgents()
		if err != nil {
			return nil, fmt.Errorf("read global AGENTS.md: %w", err)
		}
		if trimmed := strings.TrimSpace(globalAgents); trimmed != "" {
			sections = append(sections, newPromptSection(
				"P1",
				"Global Instructions (AGENTS.md)",
				c.memory.GlobalAgentsPath(),
				trimmed,
				false,
			))
		}
	}
	if custom := strings.TrimSpace(rt.CustomSystemPrompt); custom != "" {
		sections = append(sections, newPromptSection(
			"P1",
			"Custom System Prompt",
			"runtime_config:custom_system_prompt",
			custom,
			false,
		))
	}

	// P2 (Task mode only): Workspace AGENTS.md (fallback CLAUDE.md) + .owl/rules/*.md.
	if in.Mode == sdk.SessionModeTask && in.Workspace != nil {
		p2Sections, err := loadWorkspaceInstructions(in.Workspace)
		if err != nil {
			return nil, err
		}
		sections = append(sections, p2Sections...)
	}

	// P3: Refined core memory (MEMORY.md), respecting all 4 live switches + incognito
	// and strictly capped by RuntimeConfig.MemoryCoreTokenBudget.
	if c.memory != nil && !in.Incognito {
		budget := rt.MemoryCoreTokenBudget
		if budget <= 0 {
			budget = defaultCoreTokenBudget
		}
		remaining := budget

		if c.memory.IsGlobalMemoryActive(in.Incognito) && remaining > 0 {
			globalMem, err := c.memory.ReadCoreMemory(ScopeGlobal, nil)
			if err != nil {
				return nil, fmt.Errorf("read global MEMORY.md: %w", err)
			}
			if trimmed := strings.TrimSpace(globalMem); trimmed != "" {
				capped, truncated := truncateToTokenBudget(trimmed, remaining)
				if capped != "" {
					src, _ := c.memory.CoreMemoryPath(ScopeGlobal, nil)
					sec := newPromptSection("P3", "Global Core Memory", src, capped, truncated)
					sections = append(sections, sec)
					remaining -= sec.Tokens
					if remaining < 0 {
						remaining = 0
					}
				}
			}
		}

		if in.Mode == sdk.SessionModeTask &&
			c.memory.IsWorkspaceMemoryActive(in.Workspace, in.Incognito) &&
			remaining > 0 {
			wsMem, err := c.memory.ReadCoreMemory(ScopeWorkspace, in.Workspace)
			if err != nil {
				return nil, fmt.Errorf("read workspace MEMORY.md: %w", err)
			}
			if trimmed := strings.TrimSpace(wsMem); trimmed != "" {
				capped, truncated := truncateToTokenBudget(trimmed, remaining)
				if capped != "" {
					src, _ := c.memory.CoreMemoryPath(ScopeWorkspace, in.Workspace)
					sec := newPromptSection("P3", "Workspace Core Memory", src, capped, truncated)
					sections = append(sections, sec)
				}
			}
		}
	}

	// P4: Optional progressive skill summary catalog.
	if len(in.SkillSummaries) > 0 {
		cleanSkills := make([]string, 0, len(in.SkillSummaries))
		for _, s := range in.SkillSummaries {
			trimmed := strings.TrimSpace(s)
			if trimmed != "" {
				cleanSkills = append(cleanSkills, trimmed)
			}
		}
		if len(cleanSkills) > 0 {
			sections = append(sections, newPromptSection(
				"P4",
				"Available Skills",
				"skills:catalog",
				strings.Join(cleanSkills, "\n"),
				false,
			))
		}
	}

	parts := make([]string, 0, len(sections))
	for _, sec := range sections {
		parts = append(parts, fmt.Sprintf("## [%s] %s\n\n%s", sec.Layer, sec.Title, sec.Content))
	}
	full := strings.Join(parts, "\n\n---\n\n")

	return &ComposedPrompt{
		FullPrompt:  full,
		TotalTokens: EstimateTokens(full),
		Sections:    sections,
	}, nil
}

func newPromptSection(layer, title, source, content string, truncated bool) PromptSection {
	return PromptSection{
		Layer:     layer,
		Title:     title,
		Source:    source,
		Content:   content,
		Tokens:    EstimateTokens(content),
		Truncated: truncated,
	}
}

func buildRuntimeEnvironmentPrompt(in ComposeInput) string {
	var b strings.Builder

	if in.Mode == sdk.SessionModeTask && in.Workspace != nil {
		b.WriteString("- Session Mode: Project Task (local project workspace bound)\n")
		wsName := strings.TrimSpace(in.Workspace.Name)
		if wsName == "" {
			wsName = in.Workspace.ID
		}
		fmt.Fprintf(&b, "- Bound Workspace: %s", wsName)
		if desc := strings.TrimSpace(in.Workspace.Description); desc != "" {
			fmt.Fprintf(&b, " — %s", desc)
		}
		b.WriteString("\n")
		if len(in.Workspace.Paths) > 0 {
			b.WriteString("- Mounted Directories:\n")
			for _, wp := range in.Workspace.Paths {
				p := strings.TrimSpace(wp.Path)
				if p == "" {
					continue
				}
				perm := "read-write"
				if wp.Readonly {
					perm = "read-only"
				}
				fmt.Fprintf(&b, "  - %s [%s]\n", p, perm)
			}
		}
		b.WriteString("- Subagent Rules: Both \"research\" (read-only) and \"worker\" (workspace tools) subagent roles are allowed via spawn_subagent.\n")
	} else {
		b.WriteString("- Session Mode: Direct Chat (NO local project workspace bound)\n")
		b.WriteString("- Workspace & Local Tool Boundaries: You are currently in a standalone Direct Chat conversation without a bound project folder. Local filesystem tools (fs_*) and shell execution (shell_exec) are NOT available. If the user asks to inspect/edit local files or run commands, clearly explain that they should bind a project workspace to this conversation first.\n")
		b.WriteString("- Subagent Rules: ONLY read-only subagents (role=\"research\") are permitted via spawn_subagent. NEVER request role=\"worker\" in Direct Chat mode.\n")
	}

	if role := strings.TrimSpace(in.SubagentRole); role != "" {
		fmt.Fprintf(&b, "- Current Agent Identity: Child subagent with role=%q.\n", role)
	}

	switch in.ApprovalPolicy {
	case sdk.SessionApprovalSmart:
		b.WriteString("- Execution Approval Policy: smart (routine workspace edits are auto-approved; high-risk actions such as deletes and shell commands require user confirmation).\n")
	case sdk.SessionApprovalAllowAll:
		b.WriteString("- Execution Approval Policy: allow_all (workspace tool calls are auto-approved within workspace bounds; protected memory files and kernel guardrails remain enforced).\n")
	case sdk.SessionApprovalDefault:
		b.WriteString("- Execution Approval Policy: default (file writes/edits, deletes, and shell commands require user confirmation).\n")
	}

	if in.Incognito {
		b.WriteString("- Privacy Mode: Incognito active — long-term memory injection and persistence are disabled for this session.\n")
	}

	if len(in.ActiveTools) > 0 {
		b.WriteString("\nActive Tools Available in This Session (invoke ONLY tools from this list):\n")
		for _, t := range in.ActiveTools {
			name := strings.TrimSpace(t.Name)
			if name == "" {
				continue
			}
			tag := strings.TrimSpace(t.Category)
			if tag == "" {
				tag = "tool"
			}
			if t.Category == "mcp" && strings.TrimSpace(t.SourceName) != "" {
				tag = "mcp:" + strings.TrimSpace(t.SourceName)
			}
			desc := summarizeSingleLine(t.Description, 140)
			if desc != "" {
				fmt.Fprintf(&b, "- %s (%s): %s\n", name, tag, desc)
			} else {
				fmt.Fprintf(&b, "- %s (%s)\n", name, tag)
			}
		}
	}

	return strings.TrimSpace(b.String())
}

func summarizeSingleLine(raw string, maxRunes int) string {
	s := strings.Join(strings.Fields(strings.TrimSpace(raw)), " ")
	if s == "" {
		return ""
	}
	if idx := strings.Index(s, ". "); idx > 0 && idx < maxRunes {
		s = s[:idx+1]
	}
	runes := []rune(s)
	if len(runes) > maxRunes {
		return strings.TrimSpace(string(runes[:maxRunes-1])) + "…"
	}
	return s
}

func loadWorkspaceInstructions(ws *sdk.Workspace) ([]PromptSection, error) {
	seenRoots := make(map[string]struct{}, len(ws.Paths))
	seenFiles := make(map[string]struct{})
	var sections []PromptSection

	addFile := func(title, path string) (bool, error) {
		canonical := canonicalFileKey(path)
		if _, dup := seenFiles[canonical]; dup {
			return true, nil
		}

		raw, err := os.ReadFile(path)
		if errors.Is(err, os.ErrNotExist) {
			return false, nil
		}
		if err != nil {
			return false, fmt.Errorf("read workspace instruction %q: %w", path, err)
		}

		seenFiles[canonical] = struct{}{}
		content, truncated := truncateUTF8Bytes(raw, MaxProjectInstructionBytes)
		trimmed := strings.TrimSpace(content)
		if trimmed == "" {
			return true, nil
		}
		sections = append(sections, newPromptSection("P2", title, path, trimmed, truncated))
		return true, nil
	}

	for _, wp := range ws.Paths {
		root := strings.TrimSpace(wp.Path)
		if root == "" {
			continue
		}
		rootKey := canonicalFileKey(root)
		if _, dup := seenRoots[rootKey]; dup {
			continue
		}
		seenRoots[rootKey] = struct{}{}

		// Prefer AGENTS.md; fall back to CLAUDE.md only if AGENTS.md is absent.
		agentsPath := filepath.Join(root, "AGENTS.md")
		foundAgents, err := addFile("Workspace Instructions (AGENTS.md)", agentsPath)
		if err != nil {
			return nil, err
		}
		if !foundAgents {
			claudePath := filepath.Join(root, "CLAUDE.md")
			if _, err := addFile("Workspace Instructions (CLAUDE.md)", claudePath); err != nil {
				return nil, err
			}
		}

		// Load optional project rules under .owl/rules/*.md in deterministic order.
		ruleMatches, err := filepath.Glob(filepath.Join(root, ".owl", "rules", "*.md"))
		if err != nil {
			return nil, fmt.Errorf("glob workspace rules under %q: %w", root, err)
		}
		sort.Strings(ruleMatches)
		for _, rulePath := range ruleMatches {
			info, err := os.Stat(rulePath)
			if err != nil || info.IsDir() {
				continue
			}
			title := fmt.Sprintf("Workspace Rule (%s)", filepath.Base(rulePath))
			if _, err := addFile(title, rulePath); err != nil {
				return nil, err
			}
		}
	}

	return sections, nil
}

func canonicalFileKey(path string) string {
	cleaned := filepath.Clean(path)
	if resolved, err := filepath.EvalSymlinks(cleaned); err == nil {
		return resolved
	}
	return cleaned
}

func truncateUTF8Bytes(raw []byte, maxBytes int) (string, bool) {
	if len(raw) <= maxBytes {
		return string(raw), false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(raw[cut]) {
		cut--
	}
	notice := fmt.Sprintf("\n\n[Truncated: file exceeded %dKB limit (%d bytes total)]", maxBytes/1024, len(raw))
	return string(raw[:cut]) + notice, true
}

func truncateToTokenBudget(text string, maxTokens int) (string, bool) {
	if maxTokens <= 0 {
		return "", true
	}
	if EstimateTokens(text) <= maxTokens {
		return text, false
	}

	const notice = "\n\n[Truncated to fit MemoryCoreTokenBudget]"
	runes := []rune(text)

	if EstimateTokens(notice) >= maxTokens {
		lo, hi := 0, len(runes)
		for lo < hi {
			mid := (lo + hi + 1) / 2
			if EstimateTokens(string(runes[:mid])) <= maxTokens {
				lo = mid
			} else {
				hi = mid - 1
			}
		}
		return strings.TrimSpace(string(runes[:lo])), true
	}

	lo, hi := 0, len(runes)
	for lo < hi {
		mid := (lo + hi + 1) / 2
		candidate := strings.TrimRight(string(runes[:mid]), " \t\r\n") + notice
		if EstimateTokens(candidate) <= maxTokens {
			lo = mid
		} else {
			hi = mid - 1
		}
	}

	prefix := strings.TrimRight(string(runes[:lo]), " \t\r\n")
	if prefix == "" {
		return "", true
	}
	return prefix + notice, true
}
