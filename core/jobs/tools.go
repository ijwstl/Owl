package jobs

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	ToolNameJobStatus = "job_status"
	ToolNameJobKill   = "job_kill"
)

var (
	_ sdk.Tool = (*StatusTool)(nil)
	_ sdk.Tool = (*KillTool)(nil)
)

// JobKillSummary is serialized into approval summary_json for job_kill calls.
type JobKillSummary struct {
	JobID       string `json:"job_id"`
	Description string `json:"description"`
	Status      string `json:"status"`
	ElapsedSec  int64  `json:"elapsed_sec"`
}

// StatusTool implements the built-in job_status sdk.Tool (L1 Auto, allowed in Chat & Task).
type StatusTool struct {
	mgr *Manager
}

// NewStatusTool creates the built-in job_status tool backed by Manager.
func NewStatusTool(mgr *Manager) *StatusTool {
	return &StatusTool{mgr: mgr}
}

func (t *StatusTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameJobStatus,
		Description: "Inspect the status, metadata, and latest 4KB log tail of a background job by job_id, or list all background jobs in the current session when job_id is omitted.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "job_id": {
      "type": "string",
      "description": "Optional background job ID to inspect. If omitted, lists all background jobs for the current session."
    }
  }
}`),
	}
}

func (t *StatusTool) AllowedInChat() bool { return true }

func (t *StatusTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, _ json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, nil, nil
}

type jobStatusArgs struct {
	JobID string `json:"job_id,omitempty"`
}

func (t *StatusTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrResult(ToolNameJobStatus, errors.New("job_status: job manager is not initialized"))
	}

	var args jobStatusArgs
	if len(bytes.TrimSpace(rawArgs)) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResult(ToolNameJobStatus, fmt.Errorf("job_status: invalid arguments: %w", err))
		}
	}

	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		list, err := t.mgr.ListBySession(ctx, execCtx.SessionID)
		if err != nil {
			return toolErrResult(ToolNameJobStatus, fmt.Errorf("job_status: list jobs: %w", err))
		}
		return marshalToolJSON(ToolNameJobStatus, map[string]any{
			"session_id": execCtx.SessionID,
			"count":      len(list),
			"jobs":       list,
		})
	}

	job, err := t.mgr.Get(ctx, jobID)
	if err != nil {
		return toolErrResult(ToolNameJobStatus, fmt.Errorf("job_status: %w", err))
	}
	logTail, err := t.mgr.ReadLogTail(ctx, jobID, defaultSummaryTailLen)
	if err != nil {
		return toolErrResult(ToolNameJobStatus, fmt.Errorf("job_status: read log tail: %w", err))
	}

	return marshalToolJSON(ToolNameJobStatus, map[string]any{
		"job":         job,
		"elapsed_sec": computeJobElapsedSec(job),
		"log_tail":    logTail,
	})
}

// KillTool implements the built-in job_kill sdk.Tool (L2 Session, allowed in Chat & Task).
type KillTool struct {
	mgr *Manager
}

// NewKillTool creates the built-in job_kill tool backed by Manager.
func NewKillTool(mgr *Manager) *KillTool {
	return &KillTool{mgr: mgr}
}

func (t *KillTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        ToolNameJobKill,
		Description: "Terminate a running background job (shell process group, async subagent, or plugin job) by job_id.",
		Parameters: json.RawMessage(`{
  "type": "object",
  "properties": {
    "job_id": {
      "type": "string",
      "description": "ID of the background job to terminate."
    }
  },
  "required": ["job_id"]
}`),
	}
}

func (t *KillTool) AllowedInChat() bool { return true }

type jobKillArgs struct {
	JobID string `json:"job_id"`
}

func (t *KillTool) EvaluateRisk(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	if t.mgr == nil {
		return "", nil, errors.New("job_kill: job manager is not initialized")
	}
	var args jobKillArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("job_kill: invalid arguments: %w", err)
	}
	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		return "", nil, errors.New("job_kill: job_id must not be empty")
	}

	job, err := t.mgr.Get(ctx, jobID)
	if err != nil {
		return "", nil, fmt.Errorf("job_kill: %w", err)
	}

	summary := JobKillSummary{
		JobID:       job.ID,
		Description: job.Description,
		Status:      job.Status,
		ElapsedSec:  computeJobElapsedSec(job),
	}
	return sdk.RiskL2Session, mustMarshalJSON(summary), nil
}

func (t *KillTool) Execute(ctx context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	if t.mgr == nil {
		return toolErrResult(ToolNameJobKill, errors.New("job_kill: job manager is not initialized"))
	}
	var args jobKillArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult(ToolNameJobKill, fmt.Errorf("job_kill: invalid arguments: %w", err))
	}
	jobID := strings.TrimSpace(args.JobID)
	if jobID == "" {
		return toolErrResult(ToolNameJobKill, errors.New("job_kill: job_id must not be empty"))
	}

	if err := t.mgr.Kill(ctx, jobID); err != nil {
		return toolErrResult(ToolNameJobKill, fmt.Errorf("job_kill: %w", err))
	}

	resp := map[string]any{
		"job_id": jobID,
		"status": StatusCancelled,
	}
	if job, err := t.mgr.Get(ctx, jobID); err == nil && job != nil {
		resp["status"] = job.Status
		resp["description"] = job.Description
		resp["elapsed_sec"] = computeJobElapsedSec(job)
	}
	return marshalToolJSON(ToolNameJobKill, resp)
}

func computeJobElapsedSec(job *sdk.BackgroundJob) int64 {
	if job == nil || job.StartedAt <= 0 {
		return 0
	}
	endMs := time.Now().UnixMilli()
	if job.FinishedAt != nil && *job.FinishedAt > 0 {
		endMs = *job.FinishedAt
	}
	if endMs <= job.StartedAt {
		return 0
	}
	return (endMs - job.StartedAt) / 1000
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func toolErrResult(toolName string, err error) (sdk.ToolResult, error) {
	return sdk.ToolResult{
		ToolName: toolName,
		Content:  err.Error(),
		IsError:  true,
	}, err
}

func marshalToolJSON(toolName string, payload any) (sdk.ToolResult, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return toolErrResult(toolName, fmt.Errorf("%s: marshal response: %w", toolName, err))
	}
	return sdk.ToolResult{
		ToolName: toolName,
		Content:  string(raw),
	}, nil
}
