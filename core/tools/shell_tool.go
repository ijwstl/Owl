package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultShellSyncWaitSec   = 10
	defaultShellMaxTimeoutSec = 1800
	maxShellOutputBytes       = 32 * 1024
)

// ShellJobPromoter bridges shell_exec to core/jobs so commands exceeding
// RuntimeConfig.ShellSyncWaitSec automatically promote to background jobs with completion callbacks.
type ShellJobPromoter interface {
	RunOrPromote(ctx context.Context, execCtx sdk.ToolExecContext, command, cwd string, syncWait, maxTimeout time.Duration) (output string, exitCode int, jobID string, err error)
}

// ShellExecTool executes local shell commands via /bin/sh -c inside an isolated process group.
// Always classified as sdk.RiskL3Always and unavailable in Chat mode.
type ShellExecTool struct {
	cfgMgr   *config.Manager
	mu       sync.RWMutex
	promoter ShellJobPromoter
}

// NewShellExecTool constructs the built-in shell_exec tool.
// Both cfgMgr and promoter may be nil (falling back to safe defaults and direct process-group execution).
func NewShellExecTool(cfgMgr *config.Manager, promoter ShellJobPromoter) *ShellExecTool {
	return &ShellExecTool{
		cfgMgr:   cfgMgr,
		promoter: promoter,
	}
}

// SetPromoter attaches or replaces the ShellJobPromoter at runtime (e.g., when wiring core/jobs).
func (t *ShellExecTool) SetPromoter(promoter ShellJobPromoter) {
	t.mu.Lock()
	t.promoter = promoter
	t.mu.Unlock()
}

func (t *ShellExecTool) getPromoter() ShellJobPromoter {
	t.mu.RLock()
	p := t.promoter
	t.mu.RUnlock()
	return p
}

type shellExecArgs struct {
	Command    string `json:"command"`
	Cwd        string `json:"cwd,omitempty"`
	TimeoutSec int    `json:"timeout_sec,omitempty"`
}

// ShellExecSummary is serialized into approval summary_json for shell_exec calls.
type ShellExecSummary struct {
	Command    string `json:"command"`
	Cwd        string `json:"cwd"`
	TimeoutSec int    `json:"timeout_sec"`
}

func (t *ShellExecTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "shell_exec",
		Description: "Execute a shell command via /bin/sh -c in an isolated process group. Always requires explicit L3 approval. Long-running commands promote to background jobs when a job promoter is attached.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"command": {"type": "string", "description": "Shell command to run via /bin/sh -c."},
				"cwd": {"type": "string", "description": "Working directory (defaults to workspace primary root)."},
				"timeout_sec": {"type": "integer", "description": "Optional timeout override in seconds (capped by runtime shell_max_timeout_sec)."}
			},
			"required": ["command"]
		}`),
	}
}

func (t *ShellExecTool) AllowedInChat() bool { return false }

func (t *ShellExecTool) resolveTimeouts(requestedTimeoutSec int) (syncWait time.Duration, maxTimeout time.Duration, maxTimeoutSec int) {
	syncSec := defaultShellSyncWaitSec
	maxSec := defaultShellMaxTimeoutSec

	if t.cfgMgr != nil {
		if cfg := t.cfgMgr.Current(); cfg != nil {
			if cfg.Runtime.ShellSyncWaitSec > 0 {
				syncSec = cfg.Runtime.ShellSyncWaitSec
			}
			if cfg.Runtime.ShellMaxTimeoutSec > 0 {
				maxSec = cfg.Runtime.ShellMaxTimeoutSec
			}
		}
	}

	effectiveMaxSec := maxSec
	if requestedTimeoutSec > 0 && requestedTimeoutSec < effectiveMaxSec {
		effectiveMaxSec = requestedTimeoutSec
	}
	return time.Duration(syncSec) * time.Second, time.Duration(effectiveMaxSec) * time.Second, effectiveMaxSec
}

func (t *ShellExecTool) resolveCwd(execCtx sdk.ToolExecContext, rawCwd string) (string, error) {
	cwdInput := strings.TrimSpace(rawCwd)
	if cwdInput == "" {
		if execCtx.Workspace != nil && len(execCtx.Workspace.Paths) > 0 && strings.TrimSpace(execCtx.Workspace.Paths[0].Path) != "" {
			cwdInput = execCtx.Workspace.Paths[0].Path
		} else {
			wd, err := os.Getwd()
			if err != nil {
				return "", fmt.Errorf("resolve working directory: %w", err)
			}
			cwdInput = wd
		}
	}
	_, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, cwdInput)
	if err != nil {
		return "", err
	}
	return canon, nil
}

func (t *ShellExecTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args shellExecArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("shell_exec: invalid arguments: %w", err)
	}
	if strings.TrimSpace(args.Command) == "" {
		return "", nil, errors.New("shell_exec: command must not be empty")
	}
	cwd, err := t.resolveCwd(execCtx, args.Cwd)
	if err != nil {
		return "", nil, fmt.Errorf("shell_exec: %w", err)
	}
	_, _, timeoutSec := t.resolveTimeouts(args.TimeoutSec)

	summary := ShellExecSummary{
		Command:    args.Command,
		Cwd:        cwd,
		TimeoutSec: timeoutSec,
	}
	return sdk.RiskL3Always, mustMarshalJSON(summary), nil
}

func (t *ShellExecTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args shellExecArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("shell_exec", fmt.Errorf("shell_exec: invalid arguments: %w", err))
	}
	if strings.TrimSpace(args.Command) == "" {
		return toolErrResult("shell_exec", errors.New("shell_exec: command must not be empty"))
	}

	cwd, err := t.resolveCwd(execCtx, args.Cwd)
	if err != nil {
		return toolErrResult("shell_exec", fmt.Errorf("shell_exec: %w", err))
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return toolErrResult("shell_exec", fmt.Errorf("shell_exec: invalid cwd %s: %w", cwd, err))
	}
	if !info.IsDir() {
		return toolErrResult("shell_exec", fmt.Errorf("shell_exec: cwd %s is not a directory", cwd))
	}

	syncWait, maxTimeout, _ := t.resolveTimeouts(args.TimeoutSec)

	if promoter := t.getPromoter(); promoter != nil {
		output, exitCode, jobID, perr := promoter.RunOrPromote(ctx, execCtx, args.Command, cwd, syncWait, maxTimeout)
		capped := TruncateHeadTail(output, maxShellOutputBytes)
		if jobID != "" {
			msg := fmt.Sprintf("Command promoted to background job %s (will notify upon completion).", jobID)
			if strings.TrimSpace(capped) != "" {
				msg += "\n\nInitial output:\n" + capped
			}
			return sdk.ToolResult{
				ToolName: "shell_exec",
				Content:  msg,
				IsError:  perr != nil,
				JobID:    jobID,
			}, perr
		}
		if perr != nil {
			content := fmt.Sprintf("Command failed: %v", perr)
			if strings.TrimSpace(capped) != "" {
				content += "\n\nOutput:\n" + capped
			}
			return sdk.ToolResult{
				ToolName: "shell_exec",
				Content:  content,
				IsError:  true,
			}, perr
		}
		return formatShellResult(capped, exitCode), nil
	}

	// Direct execution fallback when no ShellJobPromoter is attached.
	return runShellDirect(ctx, args.Command, cwd, maxTimeout)
}

func runShellDirect(ctx context.Context, command, cwd string, maxTimeout time.Duration) (sdk.ToolResult, error) {
	runCtx, cancel := context.WithTimeout(ctx, maxTimeout)
	defer cancel()

	buf := newHeadTailBuffer(maxShellOutputBytes)
	cmd := newShellCommand(command)
	cmd.Dir = cwd
	cmd.Stdout = buf
	cmd.Stderr = buf

	if err := cmd.Start(); err != nil {
		return toolErrResult("shell_exec", fmt.Errorf("shell_exec: start command: %w", err))
	}
	pgid := cmd.Process.Pid

	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()

	var waitErr error
	var ctxErr error

	select {
	case waitErr = <-waitDone:
		// Process exited cleanly or with exit code before timeout/cancel.
	case <-runCtx.Done():
		ctxErr = runCtx.Err()
		// Kill the entire process tree/group so background child processes cannot leak.
		killShellProcessTree(pgid)
		waitErr = <-waitDone
	}

	output := buf.String()

	if ctxErr != nil {
		var reason string
		if errors.Is(ctxErr, context.DeadlineExceeded) && ctx.Err() == nil {
			reason = fmt.Sprintf("command timed out after %s and process group was terminated", maxTimeout)
		} else {
			reason = fmt.Sprintf("command cancelled (%v) and process group was terminated", ctxErr)
		}
		content := reason
		if strings.TrimSpace(output) != "" {
			content += "\n\nPartial output:\n" + output
		}
		return sdk.ToolResult{
			ToolName: "shell_exec",
			Content:  content,
			IsError:  true,
		}, ctxErr
	}

	exitCode := 0
	if waitErr != nil {
		var exitErr *exec.ExitError
		if errors.As(waitErr, &exitErr) {
			exitCode = exitErr.ExitCode()
		} else {
			return toolErrResult("shell_exec", fmt.Errorf("shell_exec: wait command: %w", waitErr))
		}
	}

	return formatShellResult(output, exitCode), nil
}

func formatShellResult(output string, exitCode int) sdk.ToolResult {
	var b strings.Builder
	fmt.Fprintf(&b, "Exit code: %d", exitCode)
	if output != "" {
		b.WriteString("\n")
		b.WriteString(output)
	}
	return sdk.ToolResult{
		ToolName: "shell_exec",
		Content:  b.String(),
		IsError:  exitCode != 0,
	}
}

// TruncateHeadTail caps s to maxBytes by preserving UTF-8 rune-safe head and tail halves
// with an explicit truncation notice in the middle.
func TruncateHeadTail(s string, maxBytes int) string {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s
	}
	headEnd := maxBytes / 2
	for headEnd > 0 && !utf8.RuneStart(s[headEnd]) {
		headEnd--
	}
	tailStart := len(s) - (maxBytes - headEnd)
	if tailStart < headEnd {
		tailStart = headEnd
	}
	for tailStart < len(s) && !utf8.RuneStart(s[tailStart]) {
		tailStart++
	}
	droppedBytes := tailStart - headEnd
	droppedLines := strings.Count(s[headEnd:tailStart], "\n")
	if droppedLines > 0 {
		return s[:headEnd] + fmt.Sprintf("\n... [truncated %d bytes / ~%d lines] ...\n", droppedBytes, droppedLines) + s[tailStart:]
	}
	return s[:headEnd] + fmt.Sprintf("\n... [truncated %d bytes] ...\n", droppedBytes) + s[tailStart:]
}

// headTailBuffer is a thread-safe bounded io.Writer that retains up to headCap bytes from the
// start and tailCap bytes from the end without ever exceeding headCap+tailCap memory.
type headTailBuffer struct {
	mu        sync.Mutex
	headCap   int
	tailCap   int
	head      []byte
	tail      []byte
	tailPos   int
	tailTotal int
}

func newHeadTailBuffer(maxBytes int) *headTailBuffer {
	if maxBytes < 2 {
		maxBytes = 2
	}
	headCap := maxBytes / 2
	tailCap := maxBytes - headCap
	return &headTailBuffer{
		headCap: headCap,
		tailCap: tailCap,
	}
}

func (b *headTailBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()

	origLen := len(p)
	if len(b.head) < b.headCap {
		need := b.headCap - len(b.head)
		if len(p) <= need {
			b.head = append(b.head, p...)
			return origLen, nil
		}
		b.head = append(b.head, p[:need]...)
		p = p[need:]
	}

	if len(p) > 0 && b.tailCap > 0 {
		if b.tail == nil {
			b.tail = make([]byte, b.tailCap)
		}
		b.tailTotal += len(p)
		if len(p) >= b.tailCap {
			copy(b.tail, p[len(p)-b.tailCap:])
			b.tailPos = 0
		} else {
			first := b.tailCap - b.tailPos
			if len(p) <= first {
				copy(b.tail[b.tailPos:], p)
				b.tailPos = (b.tailPos + len(p)) % b.tailCap
			} else {
				copy(b.tail[b.tailPos:], p[:first])
				rest := p[first:]
				copy(b.tail, rest)
				b.tailPos = len(rest) % b.tailCap
			}
		}
	}

	return origLen, nil
}

func (b *headTailBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()

	if b.tailTotal == 0 {
		return string(b.head)
	}
	if b.tailTotal <= b.tailCap {
		out := make([]byte, 0, len(b.head)+b.tailTotal)
		out = append(out, b.head...)
		out = append(out, b.tail[:b.tailTotal]...)
		return string(out)
	}

	dropped := b.tailTotal - b.tailCap
	notice := fmt.Sprintf("\n... [truncated %d bytes] ...\n", dropped)
	out := make([]byte, 0, len(b.head)+len(notice)+b.tailCap)
	out = append(out, b.head...)
	out = append(out, notice...)
	out = append(out, b.tail[b.tailPos:]...)
	out = append(out, b.tail[:b.tailPos]...)
	return string(out)
}
