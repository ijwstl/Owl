package workspace

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func openTestDB(t *testing.T) *storage.DB {
	t.Helper()
	db, err := storage.Open(context.Background(), filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })
	return db
}

func TestManagerCRUDAndMultiRootPaths(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mgr := NewManager(db)

	dirA := filepath.Join(t.TempDir(), "repo-a")
	dirB := filepath.Join(t.TempDir(), "repo-b")
	dirC := filepath.Join(t.TempDir(), "repo-c")
	for _, d := range []string{dirA, dirB, dirC} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// Create with duplicate initial paths should deduplicate and preserve order.
	ws, err := mgr.Create(ctx, "Owl Core", "Main monorepo", []string{dirA, dirB, dirA + string(filepath.Separator)})
	if err != nil {
		t.Fatalf("Create failed: %v", err)
	}
	if ws.ID == "" {
		t.Fatal("expected non-empty workspace ID")
	}
	if !ws.MemoryEnabled {
		t.Fatal("expected default MemoryEnabled=true")
	}
	if ws.MemoryStorageMode != sdk.MemoryStorageAppData {
		t.Fatalf("expected default MemoryStorageMode=%q, got %q", sdk.MemoryStorageAppData, ws.MemoryStorageMode)
	}
	if len(ws.Paths) != 2 {
		t.Fatalf("expected 2 deduplicated paths, got %d", len(ws.Paths))
	}

	canonA, _ := CanonicalizePath(dirA)
	canonB, _ := CanonicalizePath(dirB)
	canonC, _ := CanonicalizePath(dirC)
	if ws.Paths[0].Path != canonA || ws.Paths[1].Path != canonB {
		t.Fatalf("expected ordered canonical paths [%s, %s], got [%s, %s]", canonA, canonB, ws.Paths[0].Path, ws.Paths[1].Path)
	}

	// Get roundtrip.
	got, err := mgr.Get(ctx, ws.ID)
	if err != nil {
		t.Fatalf("Get failed: %v", err)
	}
	if got.Name != "Owl Core" || got.Description != "Main monorepo" || len(got.Paths) != 2 {
		t.Fatalf("unexpected workspace from Get: %+v", got)
	}

	// Get missing returns sdk.ErrNotFound.
	if _, err := mgr.Get(ctx, "non-existent-id"); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound, got %v", err)
	}

	// Update name and description.
	updated, err := mgr.Update(ctx, ws.ID, "Owl Platform", "Updated desc")
	if err != nil {
		t.Fatalf("Update failed: %v", err)
	}
	if updated.Name != "Owl Platform" || updated.Description != "Updated desc" {
		t.Fatalf("Update did not persist: %+v", updated)
	}

	// SetMemoryConfig toggle and storage mode.
	memUpdated, err := mgr.SetMemoryConfig(ctx, ws.ID, false, sdk.MemoryStorageWorkspaceDotOwl)
	if err != nil {
		t.Fatalf("SetMemoryConfig failed: %v", err)
	}
	if memUpdated.MemoryEnabled {
		t.Fatal("expected MemoryEnabled=false")
	}
	if memUpdated.MemoryStorageMode != sdk.MemoryStorageWorkspaceDotOwl {
		t.Fatalf("expected MemoryStorageMode=%q, got %q", sdk.MemoryStorageWorkspaceDotOwl, memUpdated.MemoryStorageMode)
	}

	// Reject invalid memory storage mode.
	if _, err := mgr.SetMemoryConfig(ctx, ws.ID, true, sdk.MemoryStorageMode("invalid")); err == nil {
		t.Fatal("expected error for invalid memory_storage_mode")
	}

	// AddPath readonly.
	addedPath, err := mgr.AddPath(ctx, ws.ID, dirC, true)
	if err != nil {
		t.Fatalf("AddPath failed: %v", err)
	}
	if addedPath.Path != canonC || !addedPath.Readonly {
		t.Fatalf("unexpected added path: %+v", addedPath)
	}

	// Toggle readonly flag off -> on.
	if err := mgr.SetPathReadonly(ctx, ws.ID, addedPath.ID, false); err != nil {
		t.Fatalf("SetPathReadonly failed: %v", err)
	}
	got, err = mgr.Get(ctx, ws.ID)
	if err != nil {
		t.Fatalf("Get after SetPathReadonly failed: %v", err)
	}
	if len(got.Paths) != 3 || got.Paths[2].Readonly {
		t.Fatalf("expected 3rd path readonly=false, got %+v", got.Paths)
	}

	// RemovePath.
	if err := mgr.RemovePath(ctx, ws.ID, addedPath.ID); err != nil {
		t.Fatalf("RemovePath failed: %v", err)
	}
	got, err = mgr.Get(ctx, ws.ID)
	if err != nil {
		t.Fatalf("Get after RemovePath failed: %v", err)
	}
	if len(got.Paths) != 2 {
		t.Fatalf("expected 2 paths after RemovePath, got %d", len(got.Paths))
	}

	// List includes workspace and paths.
	list, err := mgr.List(ctx)
	if err != nil {
		t.Fatalf("List failed: %v", err)
	}
	if len(list) != 1 || list[0].ID != ws.ID || len(list[0].Paths) != 2 {
		t.Fatalf("unexpected List result: %+v", list)
	}

	// Delete cascades cleanly.
	if err := mgr.Delete(ctx, ws.ID); err != nil {
		t.Fatalf("Delete failed: %v", err)
	}
	if _, err := mgr.Get(ctx, ws.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound after Delete, got %v", err)
	}
	if err := mgr.Delete(ctx, ws.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound on second Delete, got %v", err)
	}
}

func TestResolveWorkspaceScopePrefixBoundary(t *testing.T) {
	base := t.TempDir()
	projDir := filepath.Join(base, "proj")
	evilDir := filepath.Join(base, "proj-evil")
	roDir := filepath.Join(base, "readonly-docs")
	for _, d := range []string{projDir, evilDir, roDir} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	ws := &sdk.Workspace{
		ID:   "ws-1",
		Name: "Boundary Test",
		Paths: []sdk.WorkspacePath{
			{ID: "p1", WorkspaceID: "ws-1", Path: projDir, Readonly: false},
			{ID: "p2", WorkspaceID: "ws-1", Path: roDir, Readonly: true},
		},
	}

	// Exact root match -> inside writable.
	scope, _, err := ResolveWorkspaceScope(ws, projDir)
	if err != nil || scope != ScopeInsideWritable {
		t.Fatalf("expected ScopeInsideWritable for root, got scope=%q err=%v", scope, err)
	}

	// Relative path resolves against ws.Paths[0].
	scope, canonRel, err := ResolveWorkspaceScope(ws, "src/main.go")
	if err != nil || scope != ScopeInsideWritable {
		t.Fatalf("expected ScopeInsideWritable for relative path, got scope=%q err=%v", scope, err)
	}
	canonProj, _ := CanonicalizePath(projDir)
	if canonRel != filepath.Join(canonProj, "src", "main.go") {
		t.Fatalf("unexpected canonical relative path: %q", canonRel)
	}

	// Prefix spoofing: /tmp/.../proj-evil/secret.txt must NEVER match /tmp/.../proj!
	scope, _, err = ResolveWorkspaceScope(ws, filepath.Join(evilDir, "secret.txt"))
	if err != nil || scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for prefix-spoofed dir %q, got scope=%q err=%v", evilDir, scope, err)
	}

	// Path traversal via ../proj-evil/secret.txt must resolve to ScopeOutside!
	scope, _, err = ResolveWorkspaceScope(ws, filepath.Join("..", "proj-evil", "secret.txt"))
	if err != nil || scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for relative traversal, got scope=%q err=%v", scope, err)
	}

	// Readonly root match.
	scope, _, err = ResolveWorkspaceScope(ws, filepath.Join(roDir, "spec.md"))
	if err != nil || scope != ScopeInsideReadonly {
		t.Fatalf("expected ScopeInsideReadonly for readonly root, got scope=%q err=%v", scope, err)
	}
}

func TestResolveWorkspaceScopeSymlinkEscape(t *testing.T) {
	base := t.TempDir()
	wsDir := filepath.Join(base, "workspace")
	outsideDir := filepath.Join(base, "outside")
	if err := os.MkdirAll(wsDir, 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}
	if err := os.MkdirAll(outsideDir, 0o755); err != nil {
		t.Fatalf("mkdir outsideDir: %v", err)
	}

	// Create an existing file outside workspace.
	outsideFile := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outsideFile, []byte("top-secret"), 0o644); err != nil {
		t.Fatalf("write outsideFile: %v", err)
	}

	// Symlink inside workspace -> existing directory outside workspace.
	escapeDirLink := filepath.Join(wsDir, "escape-dir")
	if err := os.Symlink(outsideDir, escapeDirLink); err != nil {
		t.Fatalf("symlink escape-dir: %v", err)
	}

	// Symlink inside workspace -> existing file outside workspace.
	escapeFileLink := filepath.Join(wsDir, "escape-file")
	if err := os.Symlink(outsideFile, escapeFileLink); err != nil {
		t.Fatalf("symlink escape-file: %v", err)
	}

	// Dangling symlink inside workspace -> nonexistent file outside workspace!
	danglingTarget := filepath.Join(outsideDir, "future-dir", "future-secret.txt")
	danglingLink := filepath.Join(wsDir, "dangling-escape")
	if err := os.Symlink(danglingTarget, danglingLink); err != nil {
		t.Fatalf("symlink dangling-escape: %v", err)
	}

	// Symlink loop should return an error rather than hanging.
	loopA := filepath.Join(wsDir, "loop-a")
	loopB := filepath.Join(wsDir, "loop-b")
	if err := os.Symlink(loopB, loopA); err != nil {
		t.Fatalf("symlink loop-a: %v", err)
	}
	if err := os.Symlink(loopA, loopB); err != nil {
		t.Fatalf("symlink loop-b: %v", err)
	}

	ws := &sdk.Workspace{
		ID:   "ws-symlink",
		Name: "Symlink Test",
		Paths: []sdk.WorkspacePath{
			{ID: "p1", WorkspaceID: "ws-symlink", Path: wsDir, Readonly: false},
		},
	}

	canonOutside, _ := CanonicalizePath(outsideDir)

	// 1. Existing file accessed via symlinked dir inside workspace -> MUST be ScopeOutside.
	scope, canon, err := ResolveWorkspaceScope(ws, filepath.Join(escapeDirLink, "secret.txt"))
	if err != nil {
		t.Fatalf("ResolveWorkspaceScope existing via symlink dir failed: %v", err)
	}
	if scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for symlink dir escape, got %q (canon=%q)", scope, canon)
	}
	if canon != filepath.Join(canonOutside, "secret.txt") {
		t.Fatalf("unexpected canonical path %q", canon)
	}

	// 2. Direct file symlink pointing outside -> MUST be ScopeOutside.
	scope, _, err = ResolveWorkspaceScope(ws, escapeFileLink)
	if err != nil || scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for symlink file escape, got scope=%q err=%v", scope, err)
	}

	// 3. Nonexistent child file under symlinked directory pointing outside -> MUST be ScopeOutside!
	scope, canon, err = ResolveWorkspaceScope(ws, filepath.Join(escapeDirLink, "new-sub", "pwn.txt"))
	if err != nil {
		t.Fatalf("ResolveWorkspaceScope nonexistent child under symlink dir failed: %v", err)
	}
	if scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for nonexistent child under symlink escape, got %q (canon=%q)", scope, canon)
	}
	if canon != filepath.Join(canonOutside, "new-sub", "pwn.txt") {
		t.Fatalf("unexpected canonical path %q", canon)
	}

	// 4. Dangling symlink pointing to nonexistent outside path -> MUST be ScopeOutside!
	scope, canon, err = ResolveWorkspaceScope(ws, danglingLink)
	if err != nil {
		t.Fatalf("ResolveWorkspaceScope dangling symlink failed: %v", err)
	}
	if scope != ScopeOutside {
		t.Fatalf("expected ScopeOutside for dangling symlink escape, got %q (canon=%q)", scope, canon)
	}
	if canon != filepath.Join(canonOutside, "future-dir", "future-secret.txt") {
		t.Fatalf("unexpected canonical path %q", canon)
	}

	// 5. Symlink loop must fail cleanly.
	if _, _, err := ResolveWorkspaceScope(ws, loopA); err == nil {
		t.Fatal("expected error for symlink loop")
	}
}

func TestIsProtectedMemoryPath(t *testing.T) {
	dataDir := filepath.Join(t.TempDir(), "owl-data")
	wsDir := filepath.Join(t.TempDir(), "project")
	if err := os.MkdirAll(filepath.Join(dataDir, "memory", "workspaces", "ws-1"), 0o755); err != nil {
		t.Fatalf("mkdir dataDir: %v", err)
	}
	if err := os.MkdirAll(filepath.Join(wsDir, ".owl"), 0o755); err != nil {
		t.Fatalf("mkdir wsDir: %v", err)
	}

	cases := []struct {
		name      string
		path      string
		protected bool
	}{
		{"global AGENTS.md", filepath.Join(dataDir, "memory", "AGENTS.md"), true},
		{"global MEMORY.md", filepath.Join(dataDir, "memory", "MEMORY.md"), true},
		{"workspace app_data MEMORY.md", filepath.Join(dataDir, "memory", "workspaces", "ws-1", "MEMORY.md"), true},
		{"workspace app_data memory.md lowercase", filepath.Join(dataDir, "memory", "workspaces", "ws-1", "memory.md"), true},
		{"repo AGENTS.md", filepath.Join(wsDir, "AGENTS.md"), true},
		{"nested agents.md lowercase", filepath.Join(wsDir, "sub", "agents.md"), true},
		{"workspace .owl/MEMORY.md", filepath.Join(wsDir, ".owl", "MEMORY.md"), true},
		{"workspace .OWL/memory.md mixed case", filepath.Join(wsDir, ".OWL", "memory.md"), true},
		{"daily memory note allowed", filepath.Join(dataDir, "memory", "daily", "2026-12-12.md"), false},
		{"normal README.md allowed", filepath.Join(wsDir, "README.md"), false},
		{"unrelated repo MEMORY.md outside .owl allowed", filepath.Join(wsDir, "docs", "MEMORY.md"), false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := IsProtectedMemoryPath(tc.path, dataDir)
			if got != tc.protected {
				t.Fatalf("IsProtectedMemoryPath(%q, %q) = %v, want %v", tc.path, dataDir, got, tc.protected)
			}
		})
	}
}

func TestWorkspaceSortOrderAndReorder(t *testing.T) {
	ctx := context.Background()
	db := openTestDB(t)
	mgr := NewManager(db)

	dir1 := filepath.Join(t.TempDir(), "p1")
	dir2 := filepath.Join(t.TempDir(), "p2")
	dir3 := filepath.Join(t.TempDir(), "p3")
	for _, d := range []string{dir1, dir2, dir3} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			t.Fatalf("mkdir %s: %v", d, err)
		}
	}

	// Newly created projects should appear at the top of the list.
	ws1, err := mgr.Create(ctx, "First", "", []string{dir1})
	if err != nil {
		t.Fatalf("Create ws1: %v", err)
	}
	ws2, err := mgr.Create(ctx, "Second", "", []string{dir2})
	if err != nil {
		t.Fatalf("Create ws2: %v", err)
	}
	ws3, err := mgr.Create(ctx, "Third", "", []string{dir3})
	if err != nil {
		t.Fatalf("Create ws3: %v", err)
	}

	assertOrder := func(want ...string) {
		t.Helper()
		list, err := mgr.List(ctx)
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if len(list) != len(want) {
			t.Fatalf("got %d workspaces, want %d", len(list), len(want))
		}
		for i, id := range want {
			if list[i].ID != id {
				t.Fatalf("index %d: got %s (%s), want %s", i, list[i].ID, list[i].Name, id)
			}
		}
	}

	assertOrder(ws3.ID, ws2.ID, ws1.ID)

	// Toggling project memory or updating metadata must NOT jump the workspace to the top.
	if _, err := mgr.SetMemoryConfig(ctx, ws1.ID, false, sdk.MemoryStorageAppData); err != nil {
		t.Fatalf("SetMemoryConfig ws1: %v", err)
	}
	if _, err := mgr.Update(ctx, ws2.ID, "Second Renamed", "desc"); err != nil {
		t.Fatalf("Update ws2: %v", err)
	}
	assertOrder(ws3.ID, ws2.ID, ws1.ID)

	// Explicit Reorder persists custom ordering and ignores unknown/duplicate IDs.
	reordered, err := mgr.Reorder(ctx, []string{ws1.ID, "nonexistent", ws3.ID, ws1.ID})
	if err != nil {
		t.Fatalf("Reorder: %v", err)
	}
	if len(reordered) != 3 || reordered[0].ID != ws1.ID || reordered[1].ID != ws3.ID || reordered[2].ID != ws2.ID {
		t.Fatalf("unexpected reordered list: %+v", reordered)
	}
	assertOrder(ws1.ID, ws3.ID, ws2.ID)

	// Another SetMemoryConfig on the last workspace still preserves custom order.
	if _, err := mgr.SetMemoryConfig(ctx, ws2.ID, false, sdk.MemoryStorageWorkspaceDotOwl); err != nil {
		t.Fatalf("SetMemoryConfig ws2: %v", err)
	}
	assertOrder(ws1.ID, ws3.ID, ws2.ID)
}
