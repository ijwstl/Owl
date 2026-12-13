package memory

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ToolNameMemorySearch  = "memory_search"
	ToolNameMemoryPropose = "memory_propose"

	defaultToolSearchTopK = 5
	maxToolSearchTopK     = 20
)

var (
	_ sdk.Tool = (*SearchTool)(nil)
	_ sdk.Tool = (*ProposeTool)(nil)
)

// SearchTool implements the built-in memory_search sdk.Tool (L1 Auto, allowed in Chat & Task).
type SearchTool struct {
	mgr *Manager
}

// NewSearchTool creates a memory_search tool backed by Manager.
func NewSearchTool(mgr *Manager) *SearchTool {
	return &SearchTool{mgr: mgr}
}

func (t *SearchTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameMemorySearch,
		Description: "Search local long-term memory (core memory, daily notes, and knowledge chunks) using BM25/hybrid retrieval. Automatically respects incognito mode, live memory switches, and workspace isolation.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "query": {
      "type": "string",
      "description": "Keywords or natural-language query in Chinese or English."
    },
    "scope": {
      "type": "string",
      "enum": ["all", "global", "workspace"],
      "description": "Optional scope filter. Defaults to all active scopes for this session."
    },
    "tiers": {
      "type": "array",
      "items": {
        "type": "string",
        "enum": ["L1_core", "L2_daily", "knowledge"]
      },
      "description": "Optional list of memory tiers to search."
    },
    "top_k": {
      "type": "integer",
      "description": "Maximum number of hits to return (default 5, max 20)."
    },
    "include_archived": {
      "type": "boolean",
      "description": "Whether to include archived daily notes (default false)."
    }
  },
  "required": ["query"]
}`),
	}
}

func (t *SearchTool) AllowedInChat() bool { return true }

func (t *SearchTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, nil, nil
}

type memorySearchArgs struct {
	Query           string   `json:"query"`
	Scope           string   `json:"scope,omitempty"`
	Tiers           []string `json:"tiers,omitempty"`
	TopK            int      `json:"top_k,omitempty"`
	IncludeArchived bool     `json:"include_archived,omitempty"`
}

func (t *SearchTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.ToolResult, error) {
	var req memorySearchArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return toolErrorResult(ToolNameMemorySearch, fmt.Sprintf("invalid arguments: %v", err)), nil
	}
	req.Query = strings.TrimSpace(req.Query)
	if req.Query == "" {
		return toolErrorResult(ToolNameMemorySearch, "query must not be empty"), nil
	}

	if execCtx.Incognito {
		return marshalToolJSON(ToolNameMemorySearch, map[string]any{
			"status":  "disabled",
			"reason":  "incognito mode is active; memory search is disabled",
			"count":   0,
			"results": []sdk.SearchHit{},
		})
	}

	globalActive := t.mgr.IsGlobalMemoryActive(execCtx.Incognito)
	inWorkspace := execCtx.Workspace != nil && execCtx.Mode != sdk.SessionModeChat
	wsActive := inWorkspace && t.mgr.IsWorkspaceMemoryActive(execCtx.Workspace, execCtx.Incognito)

	reqScope := strings.TrimSpace(req.Scope)
	if reqScope == "" {
		reqScope = "all"
	}

	var scopes []string
	switch reqScope {
	case "all":
		if globalActive {
			scopes = append(scopes, ScopeGlobal)
		}
		if wsActive {
			scopes = append(scopes, ScopeWorkspace)
		}
	case ScopeGlobal:
		if globalActive {
			scopes = append(scopes, ScopeGlobal)
		}
	case ScopeWorkspace:
		if wsActive {
			scopes = append(scopes, ScopeWorkspace)
		}
	default:
		return toolErrorResult(ToolNameMemorySearch, fmt.Sprintf("invalid scope %q (expected all, global, or workspace)", reqScope)), nil
	}

	if len(scopes) == 0 {
		return marshalToolJSON(ToolNameMemorySearch, map[string]any{
			"status":  "disabled",
			"reason":  "memory is disabled for the requested scope",
			"count":   0,
			"results": []sdk.SearchHit{},
		})
	}

	topK := req.TopK
	if topK <= 0 {
		topK = defaultToolSearchTopK
	}
	if topK > maxToolSearchTopK {
		topK = maxToolSearchTopK
	}

	var wsID string
	if wsActive && execCtx.Workspace != nil {
		wsID = execCtx.Workspace.ID
	}

	hits, err := t.mgr.Retriever().Search(ctx, sdk.SearchQuery{
		Query:           req.Query,
		Scopes:          scopes,
		WorkspaceID:     wsID,
		Tiers:           req.Tiers,
		IncludeArchived: req.IncludeArchived,
		TopK:            topK,
	})
	if err != nil {
		return toolErrorResult(ToolNameMemorySearch, fmt.Sprintf("memory search failed: %v", err)), nil
	}
	if hits == nil {
		hits = []sdk.SearchHit{}
	}

	return marshalToolJSON(ToolNameMemorySearch, map[string]any{
		"status":  "ok",
		"scopes":  scopes,
		"count":   len(hits),
		"results": hits,
	})
}

// ProposeTool implements the built-in memory_propose sdk.Tool (L1 Auto, allowed in Chat & Task).
// Proposals enter the Staging Inbox (memory_candidates) and never directly overwrite AGENTS.md or MEMORY.md.
type ProposeTool struct {
	mgr *Manager
}

// NewProposeTool creates a memory_propose tool backed by Manager.
func NewProposeTool(mgr *Manager) *ProposeTool {
	return &ProposeTool{mgr: mgr}
}

func (t *ProposeTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameMemoryPropose,
		Description: "Propose a durable user preference, convention, or decision for Owl's Staging Inbox (never overwrites AGENTS.md or MEMORY.md directly). Respects incognito mode and all live memory toggles.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "content": {
      "type": "string",
      "description": "Concise, durable memory entry to propose."
    },
    "scope": {
      "type": "string",
      "enum": ["global", "workspace"],
      "description": "Target memory scope (default 'global'). Use 'workspace' only for project-specific facts."
    },
    "target_tier": {
      "type": "string",
      "enum": ["L1_core", "L2_daily"],
      "description": "Target tier: 'L1_core' for durable MEMORY.md (always requires review) or 'L2_daily' for daily process notes."
    }
  },
  "required": ["content"]
}`),
	}
}

func (t *ProposeTool) AllowedInChat() bool { return true }

func (t *ProposeTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, nil, nil
}

type memoryProposeArgs struct {
	Content    string `json:"content"`
	Scope      string `json:"scope,omitempty"`
	TargetTier string `json:"target_tier,omitempty"`
}

func (t *ProposeTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, args json.RawMessage) (sdk.ToolResult, error) {
	var req memoryProposeArgs
	if err := json.Unmarshal(args, &req); err != nil {
		return toolErrorResult(ToolNameMemoryPropose, fmt.Sprintf("invalid arguments: %v", err)), nil
	}
	req.Content = strings.TrimSpace(req.Content)
	if req.Content == "" {
		return toolErrorResult(ToolNameMemoryPropose, "content must not be empty"), nil
	}

	if execCtx.Incognito {
		return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
			"status": "skipped",
			"reason": "incognito mode is active; memory writes are disabled",
		})
	}

	scope := strings.TrimSpace(req.Scope)
	if scope == "" {
		scope = ScopeGlobal
	}
	tier := strings.TrimSpace(req.TargetTier)
	if tier == "" {
		tier = TierL1Core
	}

	switch scope {
	case ScopeGlobal:
		if !t.mgr.IsGlobalMemoryActive(execCtx.Incognito) {
			return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
				"status": "skipped",
				"reason": "global memory is disabled",
			})
		}
	case ScopeWorkspace:
		if execCtx.Mode == sdk.SessionModeChat || execCtx.Workspace == nil {
			return toolErrorResult(ToolNameMemoryPropose, "workspace scope requires an active workspace task session"), nil
		}
		if !t.mgr.IsWorkspaceMemoryActive(execCtx.Workspace, execCtx.Incognito) {
			return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
				"status": "skipped",
				"reason": "workspace memory is disabled",
			})
		}
	default:
		return toolErrorResult(ToolNameMemoryPropose, fmt.Sprintf("invalid scope %q (expected global or workspace)", scope)), nil
	}

	cand := sdk.MemoryCandidate{
		Scope:           scope,
		TargetTier:      tier,
		SourceSessionID: execCtx.SessionID,
		ProposedContent: req.Content,
	}
	var targetWS *sdk.Workspace
	if scope == ScopeWorkspace && execCtx.Workspace != nil {
		cand.WorkspaceID = execCtx.Workspace.ID
		targetWS = execCtx.Workspace
	}

	res, staged, err := t.mgr.ProposeCandidate(ctx, cand, targetWS)
	if err != nil {
		return toolErrorResult(ToolNameMemoryPropose, fmt.Sprintf("propose memory failed: %v", err)), nil
	}
	if res == nil {
		return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
			"status": "skipped",
			"reason": "duplicate entry or memory disabled",
		})
	}
	if staged {
		return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
			"status":            "pending_approval",
			"candidate_id":      res.ID,
			"scope":             res.Scope,
			"target_tier":       res.TargetTier,
			"conflict_chunk_id": res.ConflictChunkID,
		})
	}
	return marshalToolJSON(ToolNameMemoryPropose, map[string]any{
		"status":      "saved_to_daily",
		"scope":       res.Scope,
		"target_tier": res.TargetTier,
	})
}

func toolErrorResult(name, msg string) sdk.ToolResult {
	return sdk.ToolResult{
		ToolName: name,
		Content:  msg,
		IsError:  true,
	}
}

func marshalToolJSON(name string, payload any) (sdk.ToolResult, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return toolErrorResult(name, fmt.Sprintf("marshal tool response: %v", err)), nil
	}
	return sdk.ToolResult{
		ToolName: name,
		Content:  string(raw),
	}, nil
}
