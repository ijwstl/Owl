package mcp

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
)

func TestEnsureBuiltinNetworkMCPPresets(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(db, nil, nil, nil)
	if err := mgr.EnsureBuiltinPresets(ctx, tmp); err != nil {
		t.Fatalf("EnsureBuiltinPresets: %v", err)
	}

	list, err := mgr.ListServers(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ListServers: %v", err)
	}
	if len(list) < 5 {
		t.Fatalf("expected at least 5 network MCP presets, got %d", len(list))
	}

	foundNames := make(map[string]bool)
	for _, srv := range list {
		foundNames[srv.Name] = true
		if srv.Transport != TransportSSE && srv.Transport != TransportHTTP {
			t.Fatalf("built-in MCP %q must be network-only (sse/http), got %q", srv.Name, srv.Transport)
		}
		if srv.Command != "" {
			t.Fatalf("built-in MCP %q must not have stdio command, got %q", srv.Name, srv.Command)
		}
		if srv.Enabled {
			t.Fatalf("built-in MCP %q must start disabled by default", srv.Name)
		}
	}
	for _, reqName := range []string{"context7", "exa-search", "tavily", "amap-maps", "playwright-sse"} {
		if !foundNames[reqName] {
			t.Fatalf("expected built-in MCP preset %q", reqName)
		}
	}

	// Deleting one preset and re-running EnsureBuiltinPresets must not resurrect it.
	if err := mgr.DeleteServer(ctx, list[0].ID); err != nil {
		t.Fatalf("DeleteServer: %v", err)
	}
	deletedName := list[0].Name
	if err := mgr.EnsureBuiltinPresets(ctx, tmp); err != nil {
		t.Fatalf("second EnsureBuiltinPresets: %v", err)
	}
	after, _ := mgr.ListServers(ctx, ScopeGlobal, "")
	for _, srv := range after {
		if srv.Name == deletedName {
			t.Fatalf("deleted preset %q was resurrected", deletedName)
		}
	}
}
