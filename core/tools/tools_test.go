package tools

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

type stubChatTool struct {
	name          string
	allowedInChat bool
}

func (s *stubChatTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        s.name,
		Description: "stub tool",
		Parameters:  json.RawMessage(`{"type":"object"}`),
	}
}
func (s *stubChatTool) AllowedInChat() bool { return s.allowedInChat }
func (s *stubChatTool) EvaluateRisk(context.Context, sdk.ToolExecContext, json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	return sdk.RiskL1Auto, json.RawMessage(`{}`), nil
}
func (s *stubChatTool) Execute(context.Context, sdk.ToolExecContext, json.RawMessage) (sdk.ToolResult, error) {
	return sdk.ToolResult{ToolName: s.name, Content: "ok"}, nil
}

func TestUnifiedDiff(t *testing.T) {
	// Identical content produces empty diff.
	diff, added, removed := UnifiedDiff("hello.go", "a\nb\n", "a\nb\n")
	if diff != "" || added != 0 || removed != 0 {
		t.Fatalf("expected empty diff for identical content, got diff=%q +%d/-%d", diff, added, removed)
	}

	// New file creation.
	diff, added, removed = UnifiedDiff("new.txt", "", "line1\nline2\nline3\n")
	if added != 3 || removed != 0 {
		t.Fatalf("expected +3/-0, got +%d/-%d", added, removed)
	}
	if !strings.Contains(diff, "--- a/new.txt\n+++ b/new.txt\n") || !strings.Contains(diff, "@@ -0,0 +1,3 @@") {
		t.Fatalf("unexpected creation diff:\n%s", diff)
	}

	// Middle edit with 3 lines of context and separate hunks.
	var beforeLines, afterLines []string
	for i := 1; i <= 20; i++ {
		line := fmt.Sprintf("line-%02d", i)
		beforeLines = append(beforeLines, line)
		switch i {
		case 3:
			afterLines = append(afterLines, "line-03-edited")
		case 18:
			afterLines = append(afterLines, "line-18-edited", "line-18-extra")
		default:
			afterLines = append(afterLines, line)
		}
	}
	before := strings.Join(beforeLines, "\n") + "\n"
	after := strings.Join(afterLines, "\n") + "\n"

	diff, added, removed = UnifiedDiff("/src/app.go", before, after)
	if added != 3 || removed != 2 {
		t.Fatalf("expected +3/-2, got +%d/-%d\ndiff:\n%s", added, removed, diff)
	}
	if !strings.Contains(diff, "--- a/src/app.go\n+++ b/src/app.go\n") {
		t.Fatalf("missing unified diff headers:\n%s", diff)
	}
	if strings.Count(diff, "@@ ") != 2 {
		t.Fatalf("expected 2 separate hunks, got diff:\n%s", diff)
	}
	if !strings.Contains(diff, "-line-03\n+line-03-edited\n") || !strings.Contains(diff, "+line-18-extra\n") {
		t.Fatalf("diff missing expected edits:\n%s", diff)
	}

	// Large differing file triggers fallback without hanging or OOM.
	var bigA, bigB strings.Builder
	for i := 0; i < 2500; i++ {
		fmt.Fprintf(&bigA, "old-row-%d\n", i)
		fmt.Fprintf(&bigB, "new-row-%d\n", i)
	}
	diff, added, removed = UnifiedDiff("big.txt", bigA.String(), bigB.String())
	if added != 2500 || removed != 2500 || !strings.Contains(diff, "@@ -1,2500 +1,2500 @@") {
		t.Fatalf("unexpected fallback diff stats: +%d/-%d", added, removed)
	}
}

func TestRegistryFilteringAndDisposeFunc(t *testing.T) {
	reg := NewRegistry()
	disposeChat := reg.Register(&stubChatTool{name: "memory_search", allowedInChat: true})
	disposeBuiltins := RegisterBuiltinTools(reg, t.TempDir(), nil, nil)

	chatSchemas := reg.SchemasForMode(sdk.SessionModeChat)
	if len(chatSchemas) != 1 || chatSchemas[0].Name != "memory_search" {
		t.Fatalf("expected only memory_search in Chat mode, got %+v", chatSchemas)
	}

	taskSchemas := reg.SchemasForMode(sdk.SessionModeTask)
	if len(taskSchemas) != 8 {
		t.Fatalf("expected 8 tools in Task mode, got %d", len(taskSchemas))
	}

	// Re-registering memory_search with a new instance: disposing the old registration must NOT delete the new one.
	disposeChat2 := reg.Register(&stubChatTool{name: "memory_search", allowedInChat: true})
	if err := disposeChat(); err != nil {
		t.Fatalf("disposeChat failed: %v", err)
	}
	if _, ok := reg.Get("memory_search"); !ok {
		t.Fatal("stale DisposeFunc unexpectedly deleted newer registration")
	}

	// Disposing the active registration removes it cleanly (and is idempotent).
	if err := disposeChat2(); err != nil {
		t.Fatalf("disposeChat2 failed: %v", err)
	}
	if err := disposeChat2(); err != nil {
		t.Fatalf("second disposeChat2 failed: %v", err)
	}
	if _, ok := reg.Get("memory_search"); ok {
		t.Fatal("expected memory_search to be removed after dispose")
	}

	// Disposing all builtins leaves registry empty.
	if err := disposeBuiltins(); err != nil {
		t.Fatalf("disposeBuiltins failed: %v", err)
	}
	if len(reg.List()) != 0 {
		t.Fatalf("expected empty registry after disposeBuiltins, got %d", len(reg.List()))
	}
}

func TestFSReadListSearchTools(t *testing.T) {
	ctx := context.Background()
	wsDir := t.TempDir()

	// Populate directory tree including ignored folders.
	mustWrite := func(rel, content string) {
		t.Helper()
		full := filepath.Join(wsDir, rel)
		if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", full, err)
		}
		if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
			t.Fatalf("write %s: %v", full, err)
		}
	}
	mustWrite("main.go", "package main\n\nfunc hello() string {\n\treturn \"owl-token\"\n}\n")
	mustWrite("sub/deep/note.md", "hello owl-token in markdown\nsecond line\n")
	mustWrite(".git/config", "owl-token inside git should be ignored\n")
	mustWrite("node_modules/pkg/index.js", "owl-token inside node_modules should be ignored\n")
	mustWrite(".DS_Store", "ignored")
	mustWrite("large.txt", strings.Repeat("0123456789abcdef\n", 5000)) // ~85KB > 64KB cap

	execCtx := sdk.ToolExecContext{
		SessionID: "sess-1",
		Mode:      sdk.SessionModeTask,
		Workspace: &sdk.Workspace{
			ID:    "ws-1",
			Paths: []sdk.WorkspacePath{{ID: "p1", WorkspaceID: "ws-1", Path: wsDir}},
		},
	}

	// fs_read range
	readTool := NewFSReadTool()
	risk, _, err := readTool.EvaluateRisk(ctx, execCtx, json.RawMessage(`{"path":"main.go","start_line":3,"end_line":4}`))
	if err != nil || risk != sdk.RiskL1Auto {
		t.Fatalf("expected L1 for fs_read, got risk=%q err=%v", risk, err)
	}
	res, err := readTool.Execute(ctx, execCtx, json.RawMessage(`{"path":"main.go","start_line":3,"end_line":4}`))
	if err != nil || res.IsError {
		t.Fatalf("fs_read failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "3: func hello() string {") || !strings.Contains(res.Content, "4: \treturn \"owl-token\"") || strings.Contains(res.Content, "1: package main") {
		t.Fatalf("unexpected fs_read ranged content:\n%s", res.Content)
	}

	// fs_read large file truncation cap
	largeRes, err := readTool.Execute(ctx, execCtx, json.RawMessage(`{"path":"large.txt"}`))
	if err != nil || largeRes.IsError {
		t.Fatalf("fs_read large.txt failed: %v", err)
	}
	if !strings.Contains(largeRes.Content, "truncated at 65536 bytes") {
		t.Fatalf("expected truncation notice for large.txt, got len=%d", len(largeRes.Content))
	}

	// fs_list ignores .git, node_modules, .DS_Store and respects max_depth
	listTool := NewFSListTool()
	listRes, err := listTool.Execute(ctx, execCtx, json.RawMessage(`{"max_depth":2}`))
	if err != nil || listRes.IsError {
		t.Fatalf("fs_list failed: %v", err)
	}
	if strings.Contains(listRes.Content, ".git") || strings.Contains(listRes.Content, "node_modules") || strings.Contains(listRes.Content, ".DS_Store") {
		t.Fatalf("fs_list leaked ignored entries:\n%s", listRes.Content)
	}
	if !strings.Contains(listRes.Content, "main.go") || !strings.Contains(listRes.Content, "sub/deep/") {
		t.Fatalf("fs_list missing expected entries:\n%s", listRes.Content)
	}
	if strings.Contains(listRes.Content, "sub/deep/note.md") {
		t.Fatalf("fs_list exceeded max_depth=2:\n%s", listRes.Content)
	}

	// fs_search across workspace with glob filter
	searchTool := NewFSSearchTool()
	searchRes, err := searchTool.Execute(ctx, execCtx, json.RawMessage(`{"pattern":"owl-token"}`))
	if err != nil || searchRes.IsError {
		t.Fatalf("fs_search failed: %v", err)
	}
	if !strings.Contains(searchRes.Content, "main.go:4:") || !strings.Contains(searchRes.Content, "note.md:1:") {
		t.Fatalf("fs_search missing matches:\n%s", searchRes.Content)
	}
	if strings.Contains(searchRes.Content, ".git") || strings.Contains(searchRes.Content, "node_modules") {
		t.Fatalf("fs_search should skip ignored directories:\n%s", searchRes.Content)
	}

	globRes, err := searchTool.Execute(ctx, execCtx, json.RawMessage(`{"pattern":"owl-token","glob":"*.go"}`))
	if err != nil || globRes.IsError {
		t.Fatalf("fs_search glob failed: %v", err)
	}
	if !strings.Contains(globRes.Content, "main.go:4:") || strings.Contains(globRes.Content, "note.md") {
		t.Fatalf("fs_search glob filter mismatch:\n%s", globRes.Content)
	}
}

func TestFSWriteEditDeleteAndSymlinkEscalation(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	roDir := filepath.Join(base, "ro")
	outsideDir := filepath.Join(base, "outside")
	owlDataDir := filepath.Join(base, "owl-data")
	for _, d := range []string{wsDir, roDir, outsideDir, owlDataDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// Create symlink inside writable workspace pointing outside!
	escapeLink := filepath.Join(wsDir, "escape")
	if err := os.Symlink(outsideDir, escapeLink); err != nil {
		t.Fatalf("symlink escape: %v", err)
	}

	execCtx := sdk.ToolExecContext{
		SessionID: "sess-write",
		Mode:      sdk.SessionModeTask,
		Workspace: &sdk.Workspace{
			ID: "ws-1",
			Paths: []sdk.WorkspacePath{
				{ID: "p1", WorkspaceID: "ws-1", Path: wsDir, Readonly: false},
				{ID: "p2", WorkspaceID: "ws-1", Path: roDir, Readonly: true},
			},
		},
	}

	writeTool := NewFSWriteTool(owlDataDir)
	editTool := NewFSEditTool(owlDataDir)
	deleteTool := NewFSDeleteTool(owlDataDir)

	// 1. fs_write inside writable workspace -> L2 with Unified Diff summary.
	writeArgs := json.RawMessage(`{"path":"pkg/hello.txt","content":"alpha\nbeta\n"}`)
	risk, summaryRaw, err := writeTool.EvaluateRisk(ctx, execCtx, writeArgs)
	if err != nil {
		t.Fatalf("fs_write EvaluateRisk failed: %v", err)
	}
	if risk != sdk.RiskL2Session {
		t.Fatalf("expected L2 for writable workspace write, got %q", risk)
	}
	var wSum FSWriteSummary
	if err := json.Unmarshal(summaryRaw, &wSum); err != nil {
		t.Fatalf("unmarshal write summary: %v", err)
	}
	if wSum.Scope != workspace.ScopeInsideWritable || wSum.AddedLines != 2 || wSum.RemovedLines != 0 || !strings.Contains(wSum.Diff, "+alpha\n+beta\n") {
		t.Fatalf("unexpected write summary: %+v", wSum)
	}

	res, err := writeTool.Execute(ctx, execCtx, writeArgs)
	if err != nil || res.IsError {
		t.Fatalf("fs_write Execute failed: %+v err=%v", res, err)
	}

	// 2. fs_write through symlink pointing outside workspace -> MUST escalate to L3!
	escapeArgs, _ := json.Marshal(map[string]any{
		"path":    filepath.Join("escape", "newdir", "escaped.txt"),
		"content": "should require L3",
	})
	risk, summaryRaw, err = writeTool.EvaluateRisk(ctx, execCtx, escapeArgs)
	if err != nil {
		t.Fatalf("fs_write symlink EvaluateRisk failed: %v", err)
	}
	if risk != sdk.RiskL3Always {
		t.Fatalf("expected L3 escalation for symlink escape write, got %q", risk)
	}
	var escSum FSWriteSummary
	_ = json.Unmarshal(summaryRaw, &escSum)
	if escSum.Scope != workspace.ScopeOutside {
		t.Fatalf("expected ScopeOutside for symlink escape, got %q", escSum.Scope)
	}

	// 3. fs_write inside readonly root -> MUST escalate to L3!
	roArgs, _ := json.Marshal(map[string]any{
		"path":    filepath.Join(roDir, "doc.txt"),
		"content": "readonly target",
	})
	risk, _, err = writeTool.EvaluateRisk(ctx, execCtx, roArgs)
	if err != nil || risk != sdk.RiskL3Always {
		t.Fatalf("expected L3 for readonly root write, got risk=%q err=%v", risk, err)
	}

	// 4. fs_edit inside writable workspace -> L2 with Unified Diff preview, then Execute.
	editArgs := json.RawMessage(`{"path":"pkg/hello.txt","old_text":"beta","new_text":"gamma"}`)
	risk, editSumRaw, err := editTool.EvaluateRisk(ctx, execCtx, editArgs)
	if err != nil || risk != sdk.RiskL2Session {
		t.Fatalf("expected L2 for fs_edit inside writable ws, got risk=%q err=%v", risk, err)
	}
	var eSum FSEditSummary
	if err := json.Unmarshal(editSumRaw, &eSum); err != nil {
		t.Fatalf("unmarshal edit summary: %v", err)
	}
	if eSum.AddedLines != 1 || eSum.RemovedLines != 1 || !strings.Contains(eSum.Diff, "-beta\n+gamma\n") {
		t.Fatalf("unexpected edit summary: %+v", eSum)
	}
	if _, err := editTool.Execute(ctx, execCtx, editArgs); err != nil {
		t.Fatalf("fs_edit Execute failed: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(wsDir, "pkg", "hello.txt"))
	if err != nil || string(data) != "alpha\ngamma\n" {
		t.Fatalf("unexpected edited file content: %q (err=%v)", string(data), err)
	}

	// fs_edit rejects missing old_text.
	if _, _, err := editTool.EvaluateRisk(ctx, execCtx, json.RawMessage(`{"path":"pkg/hello.txt","old_text":"missing","new_text":"x"}`)); err == nil {
		t.Fatal("expected error when old_text does not exist")
	}

	// 5. fs_delete ALWAYS returns L3 with canonical path, is_dir, and affected_files.
	delArgs := json.RawMessage(`{"path":"pkg"}`)
	risk, delSumRaw, err := deleteTool.EvaluateRisk(ctx, execCtx, delArgs)
	if err != nil || risk != sdk.RiskL3Always {
		t.Fatalf("expected L3 for fs_delete, got risk=%q err=%v", risk, err)
	}
	var dSum FSDeleteSummary
	if err := json.Unmarshal(delSumRaw, &dSum); err != nil {
		t.Fatalf("unmarshal delete summary: %v", err)
	}
	if !dSum.IsDir || dSum.AffectedFiles != 1 {
		t.Fatalf("unexpected delete summary: %+v", dSum)
	}
	if _, err := deleteTool.Execute(ctx, execCtx, delArgs); err != nil {
		t.Fatalf("fs_delete Execute failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(wsDir, "pkg")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected pkg directory to be deleted, stat err=%v", err)
	}
}

func TestProtectedMemoryFileRejection(t *testing.T) {
	ctx := context.Background()
	base := t.TempDir()
	wsDir := filepath.Join(base, "ws")
	owlDataDir := filepath.Join(base, "owl-data")

	protectedFiles := []string{
		filepath.Join(wsDir, "AGENTS.md"),
		filepath.Join(wsDir, ".owl", "MEMORY.md"),
		filepath.Join(owlDataDir, "memory", "AGENTS.md"),
		filepath.Join(owlDataDir, "memory", "MEMORY.md"),
		filepath.Join(owlDataDir, "memory", "workspaces", "ws-1", "MEMORY.md"),
	}
	for _, f := range protectedFiles {
		if err := os.MkdirAll(filepath.Dir(f), 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", f, err)
		}
		if err := os.WriteFile(f, []byte("human curated rule\n"), 0o644); err != nil {
			t.Fatalf("write %s: %v", f, err)
		}
	}

	// Symlink inside workspace pointing to protected global MEMORY.md.
	sneakyLink := filepath.Join(wsDir, "innocent.txt")
	if err := os.Symlink(filepath.Join(owlDataDir, "memory", "MEMORY.md"), sneakyLink); err != nil {
		t.Fatalf("symlink sneakyLink: %v", err)
	}

	execCtx := sdk.ToolExecContext{
		SessionID: "sess-mem",
		Mode:      sdk.SessionModeTask,
		Workspace: &sdk.Workspace{
			ID:    "ws-1",
			Paths: []sdk.WorkspacePath{{ID: "p1", WorkspaceID: "ws-1", Path: wsDir}},
		},
	}

	writeTool := NewFSWriteTool(owlDataDir)
	editTool := NewFSEditTool(owlDataDir)
	deleteTool := NewFSDeleteTool(owlDataDir)

	targets := append(append([]string{}, protectedFiles...), sneakyLink)
	for _, target := range targets {
		wArgs, _ := json.Marshal(map[string]any{"path": target, "content": "clobbered"})
		if _, _, err := writeTool.EvaluateRisk(ctx, execCtx, wArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_write EvaluateRisk(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}
		if _, err := writeTool.Execute(ctx, execCtx, wArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_write Execute(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}

		eArgs, _ := json.Marshal(map[string]any{"path": target, "old_text": "human", "new_text": "bot"})
		if _, _, err := editTool.EvaluateRisk(ctx, execCtx, eArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_edit EvaluateRisk(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}
		if _, err := editTool.Execute(ctx, execCtx, eArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_edit Execute(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}

		dArgs, _ := json.Marshal(map[string]any{"path": target})
		if _, _, err := deleteTool.EvaluateRisk(ctx, execCtx, dArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_delete EvaluateRisk(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}
		if _, err := deleteTool.Execute(ctx, execCtx, dArgs); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
			t.Fatalf("fs_delete Execute(%q): expected ErrProtectedMemoryFile, got %v", target, err)
		}
	}

	// Deleting a directory containing protected memory files (.owl/) must also be rejected!
	dotOwlDel, _ := json.Marshal(map[string]any{"path": filepath.Join(wsDir, ".owl")})
	if _, _, err := deleteTool.EvaluateRisk(ctx, execCtx, dotOwlDel); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
		t.Fatalf("fs_delete(.owl) EvaluateRisk: expected ErrProtectedMemoryFile, got %v", err)
	}
	if _, err := deleteTool.Execute(ctx, execCtx, dotOwlDel); !errors.Is(err, sdk.ErrProtectedMemoryFile) {
		t.Fatalf("fs_delete(.owl) Execute: expected ErrProtectedMemoryFile, got %v", err)
	}
}

type mockShellPromoter struct {
	gotCmd      string
	gotCwd      string
	gotSyncWait time.Duration
	gotMaxWait  time.Duration
	returnJobID string
	returnOut   string
	returnExit  int
}

func (m *mockShellPromoter) RunOrPromote(_ context.Context, _ sdk.ToolExecContext, command, cwd string, syncWait, maxTimeout time.Duration) (string, int, string, error) {
	m.gotCmd = command
	m.gotCwd = cwd
	m.gotSyncWait = syncWait
	m.gotMaxWait = maxTimeout
	return m.returnOut, m.returnExit, m.returnJobID, nil
}

func TestShellExecDirectCancellationAndPromoter(t *testing.T) {
	wsDir := t.TempDir()
	execCtx := sdk.ToolExecContext{
		SessionID: "sess-sh",
		Mode:      sdk.SessionModeTask,
		Workspace: &sdk.Workspace{
			ID:    "ws-1",
			Paths: []sdk.WorkspacePath{{ID: "p1", WorkspaceID: "ws-1", Path: wsDir}},
		},
	}

	cfgMgr := config.NewManager(config.Options{
		LocalPath: filepath.Join(t.TempDir(), "config.json"),
	})
	if _, err := cfgMgr.Load(context.Background()); err != nil {
		t.Fatalf("cfgMgr.Load failed: %v", err)
	}
	if _, err := cfgMgr.Update(context.Background(), map[string]any{
		"runtime": map[string]any{
			"shell_sync_wait_sec":   7,
			"shell_max_timeout_sec": 120,
		},
	}); err != nil {
		t.Fatalf("cfgMgr.Update failed: %v", err)
	}

	// 1. EvaluateRisk always returns L3 with structured summary.
	shellTool := NewShellExecTool(cfgMgr, nil)
	risk, sumRaw, err := shellTool.EvaluateRisk(context.Background(), execCtx, json.RawMessage(`{"command":"echo hi"}`))
	if err != nil || risk != sdk.RiskL3Always {
		t.Fatalf("expected L3 for shell_exec, got risk=%q err=%v", risk, err)
	}
	var shSum ShellExecSummary
	if err := json.Unmarshal(sumRaw, &shSum); err != nil {
		t.Fatalf("unmarshal shell summary: %v", err)
	}
	canonWS, _ := workspace.CanonicalizePath(wsDir)
	if shSum.Command != "echo hi" || shSum.Cwd != canonWS || shSum.TimeoutSec != 120 {
		t.Fatalf("unexpected shell summary: %+v", shSum)
	}

	// 2. Direct execution success and stdout capture.
	res, err := shellTool.Execute(context.Background(), execCtx, json.RawMessage(`{"command":"pwd && echo owl-ok"}`))
	if err != nil || res.IsError {
		t.Fatalf("shell_exec direct failed: res=%+v err=%v", res, err)
	}
	if !strings.Contains(res.Content, "Exit code: 0") || !strings.Contains(res.Content, "owl-ok") || !strings.Contains(res.Content, canonWS) {
		t.Fatalf("unexpected shell_exec output:\n%s", res.Content)
	}

	// 3. Direct execution caps large output cleanly (>32KB).
	bigRes, err := shellTool.Execute(context.Background(), execCtx, json.RawMessage(`{"command":"i=0; while [ $i -lt 1500 ]; do echo 012345678901234567890123456789_$i; i=$((i+1)); done"}`))
	if err != nil || bigRes.IsError {
		t.Fatalf("shell_exec large output failed: %v", err)
	}
	if !strings.Contains(bigRes.Content, "truncated") || !strings.Contains(bigRes.Content, "_0") || !strings.Contains(bigRes.Content, "_1499") {
		t.Fatalf("expected head/tail truncation preserving start and end, got len=%d", len(bigRes.Content))
	}

	// 4. Context cancellation kills the entire child process group!
	pidFile := filepath.Join(wsDir, "child.pid")
	cmdStr := fmt.Sprintf("sleep 60 & echo $! > %s.tmp && mv %s.tmp %s; wait", pidFile, pidFile, pidFile)
	cancelCtx, cancel := context.WithCancel(context.Background())
	defer cancel()

	type execOutcome struct {
		res sdk.ToolResult
		err error
	}
	doneCh := make(chan execOutcome, 1)
	go func() {
		args, _ := json.Marshal(map[string]any{"command": cmdStr})
		r, e := shellTool.Execute(cancelCtx, execCtx, args)
		doneCh <- execOutcome{res: r, err: e}
	}()

	// Wait for child PID to appear.
	var childPID int
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		raw, rerr := os.ReadFile(pidFile)
		if rerr == nil {
			if pid, perr := strconv.Atoi(strings.TrimSpace(string(raw))); perr == nil && pid > 0 {
				childPID = pid
				break
			}
		}
		time.Sleep(25 * time.Millisecond)
	}
	if childPID <= 0 {
		cancel()
		t.Fatal("timed out waiting for background child process PID")
	}

	// Cancel context and assert Execute returns promptly.
	cancel()
	select {
	case out := <-doneCh:
		if !errors.Is(out.err, context.Canceled) {
			t.Fatalf("expected context.Canceled, got err=%v res=%+v", out.err, out.res)
		}
	case <-time.After(3 * time.Second):
		t.Fatal("shell_exec did not terminate promptly after context cancellation")
	}

	// Verify the grandchild sleep process in the process group is actually dead (ESRCH).
	killed := false
	killDeadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(killDeadline) {
		if err := syscall.Kill(childPID, 0); errors.Is(err, syscall.ESRCH) {
			killed = true
			break
		}
		time.Sleep(25 * time.Millisecond)
	}
	if !killed {
		_ = syscall.Kill(childPID, syscall.SIGKILL)
		t.Fatalf("expected child process %d in process group to be killed on cancel, still alive", childPID)
	}

	// 5. Promoter delegation passes live RuntimeConfig timeouts and returns promoted JobID.
	promoter := &mockShellPromoter{
		returnJobID: "job-123",
		returnOut:   "building...",
	}
	promotedTool := NewShellExecTool(cfgMgr, promoter)
	pRes, err := promotedTool.Execute(context.Background(), execCtx, json.RawMessage(`{"command":"go test ./..."}`))
	if err != nil || pRes.IsError {
		t.Fatalf("promoted shell_exec failed: res=%+v err=%v", pRes, err)
	}
	if pRes.JobID != "job-123" {
		t.Fatalf("expected JobID=job-123, got %q", pRes.JobID)
	}
	if promoter.gotSyncWait != 7*time.Second || promoter.gotMaxWait != 120*time.Second {
		t.Fatalf("expected live timeouts (7s, 120s), got (%v, %v)", promoter.gotSyncWait, promoter.gotMaxWait)
	}
	if promoter.gotCwd != canonWS {
		t.Fatalf("expected cwd=%q, got %q", canonWS, promoter.gotCwd)
	}
}
