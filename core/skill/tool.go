package skill

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ToolNameSkillRead is the built-in tool name exposed to the Agent loop for progressive skill loading.
	ToolNameSkillRead = "skill_read"
)

var _ sdk.Tool = (*ReadTool)(nil)

// ReadTool implements the read-only `skill_read` sdk.Tool (L1 Auto, allowed in Chat & Task).
// It loads full SKILL.md instructions and absolute paths to bundled scripts/ and references/
// for skills active in the current session scope.
type ReadTool struct {
	mgr *Manager
}

// NewReadTool creates a skill_read tool backed by Manager.
func NewReadTool(mgr *Manager) *ReadTool {
	return &ReadTool{mgr: mgr}
}

func (t *ReadTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameSkillRead,
		Description: "Load the full SKILL.md instructions and bundled scripts/references paths for an enabled skill available in the current session (project/workspace skills override global skills in Task mode).",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "name": {
      "type": "string",
      "description": "Skill key (slug) or display name from the Available Skills catalog."
    }
  },
  "required": ["name"]
}`),
	}
}

func (t *ReadTool) AllowedInChat() bool { return true }

func (t *ReadTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, nil, nil
}

type skillReadArgs struct {
	Name string `json:"name"`
}

func (t *ReadTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrorResult("skill manager is not configured"), nil
	}

	var req skillReadArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return toolErrorResult(fmt.Sprintf("invalid arguments: %v", err)), nil
	}
	req.Name = strings.TrimSpace(req.Name)
	if req.Name == "" {
		return toolErrorResult("name must not be empty"), nil
	}
	if strings.Contains(req.Name, "..") || strings.ContainsAny(req.Name, "/\\\x00") {
		return toolErrorResult(fmt.Sprintf("invalid skill name %q", req.Name)), nil
	}

	rec, err := t.mgr.ResolveForSession(ctx, req.Name, execCtx.Mode, execCtx.Workspace)
	if err != nil {
		if errors.Is(err, sdk.ErrNotFound) {
			return toolErrorResult(t.formatNotFoundMessage(ctx, req.Name, execCtx)), nil
		}
		return toolErrorResult(fmt.Sprintf("failed to load skill %q: %v", req.Name, err)), nil
	}

	return sdk.ToolResult{
		ToolName: ToolNameSkillRead,
		Content:  formatSkillReadOutput(rec),
	}, nil
}

func (t *ReadTool) formatNotFoundMessage(ctx context.Context, requested string, execCtx sdk.ToolExecContext) string {
	active, err := t.mgr.ActiveSkillsForSession(ctx, execCtx.Mode, execCtx.Workspace)
	if err != nil || len(active) == 0 {
		return fmt.Sprintf("skill %q was not found or is disabled in the current %s session", requested, sessionModeLabel(execCtx.Mode))
	}
	keys := make([]string, 0, len(active))
	for _, s := range active {
		keys = append(keys, fmt.Sprintf("%s [%s]", s.Key, s.Scope))
	}
	return fmt.Sprintf(
		"skill %q was not found or is disabled in the current %s session. Available active skills: %s",
		requested,
		sessionModeLabel(execCtx.Mode),
		strings.Join(keys, ", "),
	)
}

func formatSkillReadOutput(rec *SkillRecord) string {
	absDir := mustAbsClean(rec.DirPath)
	absFile := mustAbsClean(rec.FilePath)

	var b strings.Builder
	fmt.Fprintf(&b, "# Skill: %s\n\n", rec.Name)
	fmt.Fprintf(&b, "- **Key**: `%s`\n", rec.Key)
	fmt.Fprintf(&b, "- **Scope**: `%s`\n", rec.Scope)
	if rec.WorkspaceID != "" {
		fmt.Fprintf(&b, "- **Workspace**: `%s`\n", rec.WorkspaceID)
	}
	fmt.Fprintf(&b, "- **Source**: `%s`\n", rec.SourceKind)
	fmt.Fprintf(&b, "- **File**: `%s`\n", absFile)
	fmt.Fprintf(&b, "- **Directory**: `%s`\n", absDir)
	if len(rec.Tags) > 0 {
		fmt.Fprintf(&b, "- **Tags**: %s\n", strings.Join(rec.Tags, ", "))
	}
	if len(rec.AllowedTools) > 0 {
		fmt.Fprintf(&b, "- **Allowed Tools**: %s\n", strings.Join(rec.AllowedTools, ", "))
	}

	b.WriteString("\n## Instructions\n\n")
	instructions := strings.TrimSpace(rec.Body)
	if instructions == "" {
		instructions = strings.TrimSpace(rec.Content)
	}
	b.WriteString(instructions)
	b.WriteByte('\n')

	if len(rec.Scripts) > 0 {
		b.WriteString("\n## Bundled Scripts\n\n")
		for _, rel := range rec.Scripts {
			absPath := filepath.Join(absDir, "scripts", filepath.FromSlash(rel))
			fmt.Fprintf(&b, "- `%s`\n", absPath)
		}
	}

	if len(rec.References) > 0 {
		b.WriteString("\n## Bundled References\n\n")
		for _, rel := range rec.References {
			absPath := filepath.Join(absDir, "references", filepath.FromSlash(rel))
			fmt.Fprintf(&b, "- `%s`\n", absPath)
		}
	}

	if len(rec.Files) > 0 {
		b.WriteString("\n## Bundled Files\n\n")
		for _, rel := range rec.Files {
			absPath := filepath.Join(absDir, filepath.FromSlash(rel))
			fmt.Fprintf(&b, "- `%s`\n", absPath)
		}
	}

	b.WriteString("\n> **Execution Policy**: Skill scripts are never executed automatically by `skill_read`. If this skill requires running any script, execute it via `shell_exec` using its absolute path under Owl's normal approval policy.\n")
	return b.String()
}

func mustAbsClean(p string) string {
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func sessionModeLabel(mode sdk.SessionMode) string {
	if mode == "" {
		return string(sdk.SessionModeChat)
	}
	return string(mode)
}

func toolErrorResult(msg string) sdk.ToolResult {
	return sdk.ToolResult{
		ToolName: ToolNameSkillRead,
		Content:  msg,
		IsError:  true,
	}
}

// LoadSkillInstructionsForSession resolves an active skill for the current session scope and formats
// its full SKILL.md instructions for direct system-prompt injection when invoked explicitly via `/`.
func (m *Manager) LoadSkillInstructionsForSession(ctx context.Context, nameOrKey string, mode sdk.SessionMode, ws *sdk.Workspace) (string, error) {
	if m == nil {
		return "", errors.New("skill manager is not configured")
	}
	rec, err := m.ResolveForSession(ctx, nameOrKey, mode, ws)
	if err != nil {
		return "", err
	}
	return formatSkillReadOutput(rec), nil
}
