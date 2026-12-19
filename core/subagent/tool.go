package subagent

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/core/jobs"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// ToolNameSpawnSubagent is the built-in tool name for spawning isolated child subagents.
	ToolNameSpawnSubagent = "spawn_subagent"
)

var _ sdk.Tool = (*SpawnTool)(nil)

// SpawnTool implements the built-in spawn_subagent sdk.Tool.
// It is L1 Auto-allowed (any dangerous tool invoked inside the child bubbles its own L2/L3
// approval ticket to the root session) and allowed in Chat mode strictly for ReadonlyOnly roles.
type SpawnTool struct {
	orch *Orchestrator
}

// NewSpawnTool creates a spawn_subagent tool backed by Orchestrator.
func NewSpawnTool(orch *Orchestrator) *SpawnTool {
	return &SpawnTool{orch: orch}
}

func (t *SpawnTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameSpawnSubagent,
		Description: "Spawn an isolated child subagent session to perform read-only research or workspace task execution without bloating the main conversation context. Supports synchronous summaries or asynchronous background execution with automatic completion callbacks.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "role": {
      "type": "string",
      "description": "Subagent profile role to spawn (default \"research\"). Built-in roles: \"research\" (read-only, allowed in chat and task modes) and \"worker\" (full workspace tools, task mode only)."
    },
    "task": {
      "type": "string",
      "description": "Clear, self-contained task description for the subagent to execute."
    },
    "async": {
      "type": "boolean",
      "description": "When true, runs the subagent as an asynchronous background job and wakes up the parent session upon completion."
    },
    "notify_mode": {
      "type": "string",
      "enum": ["wakeup_agent", "notify_only"],
      "description": "Optional callback notification mode when async=true (default \"wakeup_agent\")."
    }
  },
  "required": ["task"]
}`),
	}
}

func (t *SpawnTool) AllowedInChat() bool { return true }

type spawnToolArgs struct {
	Role       string `json:"role,omitempty"`
	Task       string `json:"task"`
	Async      bool   `json:"async,omitempty"`
	NotifyMode string `json:"notify_mode,omitempty"`
}

func parseSpawnArgs(rawArgs json.RawMessage) (spawnToolArgs, error) {
	if len(bytes.TrimSpace(rawArgs)) == 0 {
		return spawnToolArgs{}, errors.New("spawn_subagent: task must not be empty")
	}
	var args spawnToolArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return spawnToolArgs{}, fmt.Errorf("spawn_subagent: invalid arguments: %w", err)
	}
	args.Role = strings.TrimSpace(args.Role)
	if args.Role == "" {
		args.Role = RoleResearch
	}
	args.Task = strings.TrimSpace(args.Task)
	if args.Task == "" {
		return spawnToolArgs{}, errors.New("spawn_subagent: task must not be empty")
	}
	args.NotifyMode = strings.TrimSpace(args.NotifyMode)
	if args.NotifyMode != "" &&
		args.NotifyMode != jobs.NotifyModeWakeupAgent &&
		args.NotifyMode != jobs.NotifyModeNotifyOnly {
		return spawnToolArgs{}, fmt.Errorf("spawn_subagent: invalid notify_mode %q", args.NotifyMode)
	}
	return args, nil
}

func (t *SpawnTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	if t.orch == nil {
		return "", nil, errors.New("spawn_subagent: orchestrator is not initialized")
	}
	args, err := parseSpawnArgs(rawArgs)
	if err != nil {
		return "", nil, err
	}
	profile, ok := t.orch.GetProfile(args.Role)
	if !ok {
		return "", nil, fmt.Errorf("%w: %q", ErrUnknownProfile, args.Role)
	}
	if execCtx.Mode == sdk.SessionModeChat && !profile.ReadonlyOnly {
		return "", nil, fmt.Errorf("%w: role %q is not read-only and cannot be spawned in chat mode; upgrade the session to task mode with a workspace first", ErrChatModeRestricted, profile.Name)
	}
	return sdk.RiskL1Auto, nil, nil
}

func (t *SpawnTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.orch == nil {
		return toolErrResult(ToolNameSpawnSubagent, errors.New("spawn_subagent: orchestrator is not initialized"))
	}
	args, err := parseSpawnArgs(rawArgs)
	if err != nil {
		return toolErrResult(ToolNameSpawnSubagent, err)
	}
	profile, ok := t.orch.GetProfile(args.Role)
	if !ok {
		return toolErrResult(ToolNameSpawnSubagent, fmt.Errorf("%w: %q", ErrUnknownProfile, args.Role))
	}
	if execCtx.Mode == sdk.SessionModeChat && !profile.ReadonlyOnly {
		return toolErrResult(ToolNameSpawnSubagent, fmt.Errorf("%w: role %q is not read-only and cannot be spawned in chat mode; upgrade the session to task mode with a workspace first", ErrChatModeRestricted, profile.Name))
	}

	res, err := t.orch.Spawn(ctx, SpawnRequest{
		ParentSessionID:        execCtx.SessionID,
		ParentRunID:            execCtx.RunID,
		SourceChannel:          execCtx.SourceChannel,
		Role:                   args.Role,
		Task:                   args.Task,
		Async:                  args.Async,
		NotifyMode:             args.NotifyMode,
		ApprovalPolicyOverride: execCtx.ApprovalPolicy,
		UnattendedDenyOnAsk:    execCtx.UnattendedDenyOnAsk,
	})
	if err != nil {
		return toolErrResult(ToolNameSpawnSubagent, err)
	}

	raw, marshalErr := json.Marshal(res)
	if marshalErr != nil {
		return toolErrResult(ToolNameSpawnSubagent, fmt.Errorf("spawn_subagent: marshal result: %w", marshalErr))
	}

	return sdk.ToolResult{
		ToolName: ToolNameSpawnSubagent,
		Content:  string(raw),
		JobID:    res.JobID,
	}, nil
}

func toolErrResult(toolName string, err error) (sdk.ToolResult, error) {
	return sdk.ToolResult{
		ToolName: toolName,
		Content:  err.Error(),
		IsError:  true,
	}, err
}
