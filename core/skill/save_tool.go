package skill

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ToolNameSkillSave is the built-in tool name allowing the Agent (e.g. via `make-skill`)
	// to distill conversation workflows into a pure SKILL.md package and install it into Owl.
	ToolNameSkillSave = "skill_save"
)

var _ sdk.Tool = (*SaveTool)(nil)

// SaveTool implements the `skill_save` sdk.Tool (L2 Session approval, allowed in Chat & Task).
type SaveTool struct {
	mgr       *Manager
	onChanged func()
}

// NewSaveTool creates a skill_save tool backed by Manager.
func NewSaveTool(mgr *Manager, onChanged func()) *SaveTool {
	return &SaveTool{mgr: mgr, onChanged: onChanged}
}

func (t *SaveTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameSkillSave,
		Description: "Create or update a reusable Owl SKILL.md skill (with optional bundled scripts/ and references/) and install it into Global or current Workspace skills so it can be invoked via /<key>.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "key": {
      "type": "string",
      "description": "Lowercase kebab-case skill slug (e.g. release-checklist, api-debug). Used as directory name and /<key> command."
    },
    "name": {
      "type": "string",
      "description": "Skill display name or slug."
    },
    "description": {
      "type": "string",
      "description": "One-sentence summary of what the skill does and when to trigger it."
    },
    "scope": {
      "type": "string",
      "enum": ["global", "workspace"],
      "description": "Install scope: 'global' for all conversations, or 'workspace' for the currently bound project workspace."
    },
    "tags": {
      "type": "array",
      "items": { "type": "string" },
      "description": "2-5 concise classification tags."
    },
    "content": {
      "type": "string",
      "description": "Full raw SKILL.md content including YAML frontmatter (preferred). If omitted, body + metadata fields are formatted automatically."
    },
    "body": {
      "type": "string",
      "description": "Markdown instructions body without YAML frontmatter (used when content is omitted)."
    },
    "scripts": {
      "type": "object",
      "additionalProperties": { "type": "string" },
      "description": "Optional helper scripts map: relative path under scripts/ -> text content."
    },
    "references": {
      "type": "object",
      "additionalProperties": { "type": "string" },
      "description": "Optional reference docs map: relative path under references/ -> text content."
    },
    "enabled": {
      "type": "boolean",
      "description": "Whether to enable the installed skill immediately (defaults to true)."
    }
  },
  "required": ["key", "description"]
}`),
	}
}

func (t *SaveTool) AllowedInChat() bool { return true }

type skillSaveArgs struct {
	Key         string            `json:"key"`
	Name        string            `json:"name,omitempty"`
	Description string            `json:"description,omitempty"`
	Scope       string            `json:"scope,omitempty"`
	Tags        []string          `json:"tags,omitempty"`
	Content     string            `json:"content,omitempty"`
	Body        string            `json:"body,omitempty"`
	Scripts     map[string]string `json:"scripts,omitempty"`
	References  map[string]string `json:"references,omitempty"`
	Enabled     *bool             `json:"enabled,omitempty"`
}

func (t *SaveTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var req skillSaveArgs
	_ = json.Unmarshal(args, &req)
	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = ScopeGlobal
	}
	wsName := ""
	if scope == ScopeWorkspace && execCtx.Workspace != nil {
		wsName = execCtx.Workspace.Name
	}
	summary, _ := json.Marshal(map[string]any{
		"skill_key":        SanitizeSlug(req.Key),
		"scope":            scope,
		"workspace":        wsName,
		"description":      strings.TrimSpace(req.Description),
		"scripts_count":    len(req.Scripts),
		"references_count": len(req.References),
	})
	return sdk.RiskL2Session, summary, nil
}

func (t *SaveTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return saveToolError("skill manager is not configured"), nil
	}
	var req skillSaveArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return saveToolError(fmt.Sprintf("invalid arguments: %v", err)), nil
	}

	slug := SanitizeSlug(req.Key)
	if slug == "" {
		slug = SanitizeSlug(req.Name)
	}
	if slug == "" {
		return saveToolError("key must be a valid non-empty slug (e.g. my-workflow)"), nil
	}
	if strings.TrimSpace(req.Content) == "" && strings.TrimSpace(req.Body) == "" {
		return saveToolError("either content (full SKILL.md) or body (markdown instructions) must be provided"), nil
	}

	scope := strings.ToLower(strings.TrimSpace(req.Scope))
	if scope == "" {
		scope = ScopeGlobal
	}
	wsID := ""
	if scope == ScopeWorkspace {
		if execCtx.Workspace == nil || strings.TrimSpace(execCtx.Workspace.ID) == "" {
			return saveToolError("cannot install into workspace scope because this session has no bound workspace; use scope=\"global\" instead"), nil
		}
		wsID = execCtx.Workspace.ID
	} else if scope != ScopeGlobal {
		return saveToolError(fmt.Sprintf("invalid scope %q (expected 'global' or 'workspace')", scope)), nil
	}

	name := strings.TrimSpace(req.Name)
	if name == "" {
		name = slug
	}

	rec, err := t.mgr.SaveSkill(ctx, SaveSkillInput{
		Key:           slug,
		Scope:         scope,
		WorkspaceID:   wsID,
		Name:          name,
		Description:   strings.TrimSpace(req.Description),
		Tags:          req.Tags,
		Content:       req.Content,
		Body:          req.Body,
		Scripts:       req.Scripts,
		References:    req.References,
		ReplaceAssets: len(req.Scripts) > 0 || len(req.References) > 0,
		SourceID:      "make-skill",
		SourceItemID:  "make-skill:" + slug,
		Version:       "1.0.0",
	})
	if err != nil {
		return saveToolError(fmt.Sprintf("failed to save skill %q: %v", slug, err)), nil
	}

	enableNow := true
	if req.Enabled != nil {
		enableNow = *req.Enabled
	}
	if err := t.mgr.SetEnabled(ctx, rec.Key, rec.Scope, rec.WorkspaceID, enableNow); err != nil {
		return saveToolError(fmt.Sprintf("skill saved to %s, but failed to update enabled state: %v", rec.FilePath, err)), nil
	}
	rec.Enabled = enableNow
	if t.onChanged != nil {
		t.onChanged()
	}

	var b strings.Builder
	fmt.Fprintf(&b, "Installed Owl skill `%s` successfully.\n", rec.Key)
	fmt.Fprintf(&b, "- **Scope**: `%s`\n", rec.Scope)
	if rec.WorkspaceID != "" {
		fmt.Fprintf(&b, "- **Workspace ID**: `%s`\n", rec.WorkspaceID)
	}
	fmt.Fprintf(&b, "- **Enabled**: `%v`\n", rec.Enabled)
	fmt.Fprintf(&b, "- **File**: `%s`\n", mustAbsClean(rec.FilePath))
	if len(rec.Scripts) > 0 {
		fmt.Fprintf(&b, "- **Scripts**: %s\n", strings.Join(rec.Scripts, ", "))
	}
	if len(rec.References) > 0 {
		fmt.Fprintf(&b, "- **References**: %s\n", strings.Join(rec.References, ", "))
	}
	fmt.Fprintf(&b, "- **Invoke**: type `/%s` in any conversation or manage it in Skills & Tools.", rec.Key)

	return sdk.ToolResult{
		ToolName: ToolNameSkillSave,
		Content:  b.String(),
	}, nil
}

func saveToolError(msg string) sdk.ToolResult {
	return sdk.ToolResult{
		ToolName: ToolNameSkillSave,
		Content:  msg,
		IsError:  true,
	}
}
