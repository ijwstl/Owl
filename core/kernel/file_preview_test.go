package kernel

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestWorkspacePreviewFile_ResolutionAndSecurity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	outsideDir := t.TempDir()

	// Create workspace files
	nestedDir := filepath.Join(wsDir, "core", "session")
	if err := os.MkdirAll(nestedDir, 0o755); err != nil {
		t.Fatalf("mkdir nested: %v", err)
	}
	goFile := filepath.Join(nestedDir, "runner.go")
	if err := os.WriteFile(goFile, []byte("package session\n\nfunc Run() {}\n"), 0o600); err != nil {
		t.Fatalf("write runner.go: %v", err)
	}
	binFile := filepath.Join(wsDir, "blob.bin")
	if err := os.WriteFile(binFile, []byte{0x89, 0x50, 0x4e, 0x47, 0x00, 0xff}, 0o600); err != nil {
		t.Fatalf("write blob.bin: %v", err)
	}
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write secret.txt: %v", err)
	}

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "demo", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	// 1. Absolute file:// URL with line range
	res, err := svc.Workspaces.PreviewFile(ctx, "file://"+filepath.ToSlash(goFile)+"#L2-L3", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile file:// failed: %v", err)
	}
	if res.Language != "go" || res.StartLine != 2 || res.EndLine != 3 || res.TotalLines != 4 {
		t.Fatalf("unexpected preview metadata: %+v", res)
	}
	if res.RelativePath != "core/session/runner.go" {
		t.Fatalf("expected relative_path core/session/runner.go, got %q", res.RelativePath)
	}

	// 2. Relative path lookup
	res2, err := svc.Workspaces.PreviewFile(ctx, "core/session/runner.go:3", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile relative failed: %v", err)
	}
	if res2.StartLine != 3 || res2.Name != "runner.go" {
		t.Fatalf("unexpected relative preview: %+v", res2)
	}

	// 3. Basename lookup inside workspace
	res3, err := svc.Workspaces.PreviewFile(ctx, "runner.go", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile basename failed: %v", err)
	}
	if res3.RelativePath != "core/session/runner.go" {
		t.Fatalf("expected basename match core/session/runner.go, got %q", res3.RelativePath)
	}

	// 4. Binary file detection
	resBin, err := svc.Workspaces.PreviewFile(ctx, "blob.bin", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile binary failed: %v", err)
	}
	if !resBin.IsBinary || resBin.Content != "" {
		t.Fatalf("expected binary file result, got %+v", resBin)
	}

	// 5. Reject file outside configured workspaces
	if _, err := svc.Workspaces.PreviewFile(ctx, outsideFile, "", ws.ID); !errors.Is(err, ErrPreviewOutsideWorkspace) {
		t.Fatalf("expected ErrPreviewOutsideWorkspace for outside file, got %v", err)
	}

	// 6. PreviewFile still rejects directories, while Reveal resolution allows directories inside workspace
	//    and rejects directories outside configured workspaces.
	if _, err := svc.Workspaces.PreviewFile(ctx, nestedDir, "", ws.ID); err == nil {
		t.Fatal("expected PreviewFile to reject directory path")
	}
	resolvedDir, _, _, _, isDir, err := svc.Workspaces.resolvePreviewTargetWithOptions(ctx, nestedDir, "", ws.ID, true)
	if err != nil || !isDir || resolvedDir == "" {
		t.Fatalf("expected reveal target to allow workspace dir, got resolved=%q isDir=%v err=%v", resolvedDir, isDir, err)
	}
	resolvedRelDir, _, _, _, isRelDir, err := svc.Workspaces.resolvePreviewTargetWithOptions(ctx, "core/session", "", ws.ID, true)
	if err != nil || !isRelDir || resolvedRelDir != resolvedDir {
		t.Fatalf("expected relative reveal target to resolve dir %q, got %q isDir=%v err=%v", resolvedDir, resolvedRelDir, isRelDir, err)
	}
	if _, _, _, _, _, err := svc.Workspaces.resolvePreviewTargetWithOptions(ctx, outsideDir, "", ws.ID, true); !errors.Is(err, ErrPreviewOutsideWorkspace) {
		t.Fatalf("expected ErrPreviewOutsideWorkspace for outside dir, got %v", err)
	}
}

func TestWorkspaceSearchFiles_AtMentionAutocomplete(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(wsDir, "src", "components"), 0o755); err != nil {
		t.Fatalf("mkdir components: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, "node_modules", "ignored"), 0o755); err != nil {
		t.Fatalf("mkdir node_modules: %v", err)
	}
	_ = os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("# Demo\n"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "src", "components", "ChatWorkspace.tsx"), []byte("export {}\n"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "node_modules", "ignored", "ChatWorkspace.tsx"), []byte("ignored\n"), 0o600)

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "demo-at", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	hits, err := svc.Workspaces.SearchFiles(ctx, ws.ID, "ChatWorkspace", 20)
	if err != nil {
		t.Fatalf("SearchFiles: %v", err)
	}
	if len(hits) != 1 || hits[0].RelativePath != "src/components/ChatWorkspace.tsx" {
		t.Fatalf("expected single non-node_modules match, got %+v", hits)
	}

	// Empty query returns shallow workspace entries including directories and README.md.
	allHits, err := svc.Workspaces.SearchFiles(ctx, ws.ID, "", 20)
	if err != nil {
		t.Fatalf("SearchFiles empty: %v", err)
	}
	if len(allHits) < 2 {
		t.Fatalf("expected multiple shallow entries for empty query, got %+v", allHits)
	}
}

func TestWorkspaceListDirectory_TreeAndSecurity(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	outsideDir := t.TempDir()

	if err := os.MkdirAll(filepath.Join(wsDir, "beta"), 0o755); err != nil {
		t.Fatalf("mkdir beta: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, "Alpha"), 0o755); err != nil {
		t.Fatalf("mkdir Alpha: %v", err)
	}
	_ = os.WriteFile(filepath.Join(wsDir, "README.md"), []byte("hello"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "a.go"), []byte("package a"), 0o600)
	_ = os.WriteFile(filepath.Join(wsDir, "Alpha", "nested.ts"), []byte("export {}"), 0o600)

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "tree-demo", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	entries, err := svc.Workspaces.ListDirectory(ctx, ws.ID, "")
	if err != nil {
		t.Fatalf("ListDirectory root: %v", err)
	}
	if len(entries) != 4 {
		t.Fatalf("expected 4 entries, got %+v", entries)
	}
	// Directories first, case-insensitive alphabetical, then files.
	if !entries[0].IsDir || entries[0].Name != "Alpha" || !entries[1].IsDir || entries[1].Name != "beta" {
		t.Fatalf("expected Alpha and beta dirs first, got %+v", entries)
	}
	if entries[2].IsDir || entries[2].Name != "a.go" || entries[3].Name != "README.md" {
		t.Fatalf("expected a.go then README.md, got %+v", entries)
	}

	subEntries, err := svc.Workspaces.ListDirectory(ctx, ws.ID, entries[0].Path)
	if err != nil {
		t.Fatalf("ListDirectory child: %v", err)
	}
	if len(subEntries) != 1 || subEntries[0].RelativePath != "Alpha/nested.ts" {
		t.Fatalf("unexpected child entries: %+v", subEntries)
	}

	if _, err := svc.Workspaces.ListDirectory(ctx, ws.ID, outsideDir); !errors.Is(err, ErrPreviewOutsideWorkspace) {
		t.Fatalf("expected ErrPreviewOutsideWorkspace for outside dir, got %v", err)
	}
}

func TestWorkspacePreviewFile_ImageVideoAndRangeStreaming(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	outsideDir := t.TempDir()

	imgPath := filepath.Join(wsDir, "sample.png")
	if err := os.WriteFile(imgPath, []byte{0x89, 'P', 'N', 'G', '\r', '\n', 0x1a, '\n', 0x00, 0x01}, 0o600); err != nil {
		t.Fatalf("write png: %v", err)
	}
	vidData := []byte("0123456789abcdefghijklmnopqrstuvwxyz")
	vidPath := filepath.Join(wsDir, "clip.mp4")
	if err := os.WriteFile(vidPath, vidData, 0o600); err != nil {
		t.Fatalf("write mp4: %v", err)
	}
	svgPath := filepath.Join(wsDir, "logo.svg")
	if err := os.WriteFile(svgPath, []byte(`<svg xmlns="http://www.w3.org/2000/svg"></svg>`), 0o600); err != nil {
		t.Fatalf("write svg: %v", err)
	}
	outsideVid := filepath.Join(outsideDir, "secret.mp4")
	_ = os.WriteFile(outsideVid, []byte("secret"), 0o600)

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "media-demo", "", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	imgRes, err := svc.Workspaces.PreviewFile(ctx, "sample.png", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile png: %v", err)
	}
	if imgRes.MediaKind != "image" || imgRes.MIMEType != "image/png" {
		t.Fatalf("expected image/png preview, got %+v", imgRes)
	}

	vidRes, err := svc.Workspaces.PreviewFile(ctx, "clip.mp4", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile mp4: %v", err)
	}
	if vidRes.MediaKind != "video" || vidRes.MIMEType != "video/mp4" {
		t.Fatalf("expected video/mp4 preview, got %+v", vidRes)
	}

	svgRes, err := svc.Workspaces.PreviewFile(ctx, "logo.svg", "", ws.ID)
	if err != nil {
		t.Fatalf("PreviewFile svg: %v", err)
	}
	if svgRes.MediaKind != "image" || svgRes.MIMEType != "image/svg+xml" || svgRes.IsBinary || svgRes.Content == "" {
		t.Fatalf("expected dual svg image+text preview, got %+v", svgRes)
	}

	// Verify HTTP Range streaming via /api/v1/workspaces/file-raw
	router := buildAPIEngine(k, svc)
	reqURL := "/api/v1/workspaces/file-raw?path=" + url.QueryEscape(vidPath) + "&workspace_id=" + url.QueryEscape(ws.ID)
	req := httptest.NewRequest(http.MethodGet, reqURL, nil)
	req.Header.Set("Range", "bytes=4-9")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("expected 206 Partial Content for range video stream, got %d (%s)", rec.Code, rec.Body.String())
	}
	if got := rec.Body.String(); got != "456789" {
		t.Fatalf("expected range bytes '456789', got %q", got)
	}
	if ct := rec.Header().Get("Content-Type"); ct != "video/mp4" {
		t.Fatalf("expected Content-Type video/mp4, got %q", ct)
	}

	// Outside workspace raw stream must be rejected
	badReq := httptest.NewRequest(http.MethodGet, "/api/v1/workspaces/file-raw?path="+url.QueryEscape(outsideVid)+"&workspace_id="+url.QueryEscape(ws.ID), nil)
	badRec := httptest.NewRecorder()
	router.ServeHTTP(badRec, badReq)
	if badRec.Code == http.StatusOK || badRec.Code == http.StatusPartialContent {
		t.Fatalf("expected outside file raw stream to be rejected, got %d", badRec.Code)
	}
}

func TestWorkspaceDelete_CascadesSessionsAndRelatedData(t *testing.T) {
	ctx := context.Background()
	dataDir := t.TempDir()
	wsDir := t.TempDir()
	keepFile := filepath.Join(wsDir, "keep.txt")
	if err := os.WriteFile(keepFile, []byte("do not touch user disk files"), 0o600); err != nil {
		t.Fatalf("write keepFile: %v", err)
	}

	k, err := New(ctx, Options{DataDir: dataDir})
	if err != nil {
		t.Fatalf("boot kernel: %v", err)
	}
	defer func() { _ = k.Close() }()

	svc := k.Services()
	ws, err := svc.Workspaces.Create(ctx, "cascade-proj", "test cascade", []string{wsDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	// Create a direct (non-workspace) session that MUST survive deletion.
	directSess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:  sdk.SessionModeChat,
		Title: "Direct Session",
	})
	if err != nil {
		t.Fatalf("create direct session: %v", err)
	}

	// Create a workspace root session + subagent child session + events + approvals + jobs + bindings + grants.
	wsSess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:        sdk.SessionModeTask,
		WorkspaceID: ws.ID,
		Title:       "Project Session",
	})
	if err != nil {
		t.Fatalf("create workspace session: %v", err)
	}
	subSess, err := k.Sessions.CreateSession(ctx, session.CreateSessionInput{
		Mode:            sdk.SessionModeTask,
		WorkspaceID:     ws.ID,
		ParentSessionID: wsSess.ID,
		SubagentRole:    "researcher",
		Title:           "Subagent Session",
	})
	if err != nil {
		t.Fatalf("create subagent session: %v", err)
	}
	if _, err := k.Sessions.AppendEvent(ctx, wsSess.ID, "run-1", "channel:desktop", sdk.EventUserMessage, map[string]any{"content": "hello"}); err != nil {
		t.Fatalf("append event: %v", err)
	}

	now := time.Now().UnixMilli()
	w := k.DB.Writer()
	if _, err := w.ExecContext(ctx, `
		INSERT INTO channel_bindings(channel_id, external_chat_id, session_id, owner_channel_user_id, created_at, updated_at)
		VALUES ('channel:desktop', 'desktop:test-cascade', ?, 'local', ?, ?)
	`, wsSess.ID, now, now); err != nil {
		t.Fatalf("insert channel_binding: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO approvals(id, session_id, origin_session_id, run_id, tool_call_id, source_type, source_id, tool_name, risk_level, summary_json, args_json, status, created_at)
		VALUES ('appr-1', ?, ?, 'run-1', 'tc-1', 'agent', 'core', 'shell_exec', 'L2', '{}', '{}', 'pending', ?)
	`, wsSess.ID, wsSess.ID, now); err != nil {
		t.Fatalf("insert approval: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO session_l2_grants(session_id, tool_name, granted_at) VALUES (?, 'shell_exec', ?)
	`, wsSess.ID, now); err != nil {
		t.Fatalf("insert l2 grant: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO background_jobs(id, session_id, run_id, job_type, status, description, started_at)
		VALUES ('job-1', ?, 'run-1', 'shell', 'completed', 'test job', ?)
	`, wsSess.ID, now); err != nil {
		t.Fatalf("insert background_job: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO memory_chunks(id, scope, tier, workspace_id, file_path, content, tokenized_text, created_at, updated_at)
		VALUES ('mc-ws-1', 'workspace', 'L1_core', ?, 'MEMORY.md', 'ws secret fact', 'ws secret fact', ?, ?)
	`, ws.ID, now, now); err != nil {
		t.Fatalf("insert memory_chunk: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO memory_candidates(id, scope, workspace_id, target_tier, source_session_id, proposed_content, status, created_at)
		VALUES ('cand-ws-1', 'workspace', ?, 'L1_core', ?, 'proposal', 'pending', ?)
	`, ws.ID, wsSess.ID, now); err != nil {
		t.Fatalf("insert memory_candidate: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO skill_states(skill_key, scope, workspace_id, enabled, updated_at) VALUES ('demo-skill', 'workspace', ?, 1, ?)
	`, ws.ID, now); err != nil {
		t.Fatalf("insert skill_states: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO tool_states(tool_name, scope, workspace_id, enabled, updated_at) VALUES ('shell_exec', 'workspace', ?, 0, ?)
	`, ws.ID, now); err != nil {
		t.Fatalf("insert tool_states: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO skill_provenance(skill_key, scope, workspace_id, source_id, version, installed_at, updated_at) VALUES ('demo-skill', 'workspace', ?, 'builtin', '1.0', ?, ?)
	`, ws.ID, now, now); err != nil {
		t.Fatalf("insert skill_provenance: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO scheduled_tasks(id, name, kind, cron_expr, prompt, target_mode, workspace_id, session_policy, session_id, created_at, updated_at)
		VALUES ('sched-ws-1', 'ws job', 'cron', '0 * * * *', 'ping', 'task', ?, 'dedicated', ?, ?, ?)
	`, ws.ID, wsSess.ID, now, now); err != nil {
		t.Fatalf("insert scheduled_task: %v", err)
	}
	if _, err := w.ExecContext(ctx, `
		INSERT INTO scheduled_task_runs(id, task_id, session_id, trigger_type, status, started_at)
		VALUES ('run-sched-1', 'sched-ws-1', ?, 'manual', 'completed', ?)
	`, wsSess.ID, now); err != nil {
		t.Fatalf("insert scheduled_task_run: %v", err)
	}

	// Execute workspace deletion via WorkspaceService
	if err := svc.Workspaces.Delete(ctx, ws.ID); err != nil {
		t.Fatalf("WorkspaceService.Delete failed: %v", err)
	}

	assertCount := func(table, where string, arg any) {
		t.Helper()
		var cnt int
		q := "SELECT COUNT(1) FROM " + table + " WHERE " + where
		if err := k.DB.Reader().QueryRowContext(ctx, q, arg).Scan(&cnt); err != nil {
			t.Fatalf("count %s: %v", table, err)
		}
		if cnt != 0 {
			t.Fatalf("expected 0 rows in %s (%s), got %d", table, where, cnt)
		}
	}

	assertCount("workspaces", "id = ?", ws.ID)
	assertCount("workspace_paths", "workspace_id = ?", ws.ID)
	assertCount("sessions", "id = ?", wsSess.ID)
	assertCount("sessions", "id = ?", subSess.ID)
	assertCount("sessions", "workspace_id = ?", ws.ID)
	assertCount("session_events", "session_id = ?", wsSess.ID)
	assertCount("channel_bindings", "session_id = ?", wsSess.ID)
	assertCount("approvals", "session_id = ?", wsSess.ID)
	assertCount("session_l2_grants", "session_id = ?", wsSess.ID)
	assertCount("background_jobs", "session_id = ?", wsSess.ID)
	assertCount("memory_chunks", "workspace_id = ?", ws.ID)
	assertCount("memory_chunks_fts", "chunk_id = ?", "mc-ws-1")
	assertCount("memory_candidates", "workspace_id = ?", ws.ID)
	assertCount("skill_states", "workspace_id = ?", ws.ID)
	assertCount("tool_states", "workspace_id = ?", ws.ID)
	assertCount("skill_provenance", "workspace_id = ?", ws.ID)
	assertCount("scheduled_tasks", "workspace_id = ?", ws.ID)
	assertCount("scheduled_task_runs", "task_id = ?", "sched-ws-1")

	// Direct (non-workspace) session MUST still exist and NOT have been touched.
	if _, err := k.Sessions.GetSession(ctx, directSess.ID); err != nil {
		t.Fatalf("expected direct session to survive workspace delete, got %v", err)
	}
	// User's local project directory & files MUST NOT be deleted from disk.
	if _, err := os.Stat(keepFile); err != nil {
		t.Fatalf("expected local disk file to remain untouched, got %v", err)
	}
}
