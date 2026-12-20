package storage

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/pkg/sdk"
)

func TestBuiltinRuntimesSeedAndCRUD(t *testing.T) {
	ctx := context.Background()
	dbPath := filepath.Join(t.TempDir(), "runtimes.db")

	db, err := Open(ctx, dbPath)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	defer db.Close()

	list, err := db.ListRuntimes(ctx)
	if err != nil {
		t.Fatalf("ListRuntimes: %v", err)
	}
	if len(list) != 5 {
		t.Fatalf("expected 5 built-in runtimes, got %d", len(list))
	}
	if list[0].ID != sdk.DefaultRuntimeID || list[0].Kind != sdk.RuntimeKindNative {
		t.Fatalf("expected owl-native first, got %+v", list[0])
	}

	// Modify a built-in preset and re-run EnsureBuiltinRuntimes to verify user edits are preserved.
	claude, err := db.GetRuntime(ctx, "acp-claude")
	if err != nil {
		t.Fatalf("GetRuntime acp-claude: %v", err)
	}
	claude.Command = "/custom/bin/claude-code-acp"
	claude.Enabled = false
	if _, err := db.UpsertRuntime(ctx, *claude); err != nil {
		t.Fatalf("UpsertRuntime acp-claude: %v", err)
	}
	if err := db.EnsureBuiltinRuntimes(ctx); err != nil {
		t.Fatalf("EnsureBuiltinRuntimes: %v", err)
	}
	reloaded, err := db.GetRuntime(ctx, "acp-claude")
	if err != nil {
		t.Fatalf("GetRuntime reloaded: %v", err)
	}
	if reloaded.Command != "/custom/bin/claude-code-acp" || reloaded.Enabled {
		t.Fatalf("expected user edits to survive seeding, got %+v", reloaded)
	}

	// Create and delete a custom ACP runtime.
	custom, err := db.UpsertRuntime(ctx, sdk.AgentRuntimeConfig{
		ID:      "acp-custom-test",
		Name:    "Custom ACP",
		Kind:    sdk.RuntimeKindACP,
		Command: "my-acp-agent",
		Args:    []string{"--stdio"},
		Env:     map[string]string{"FOO": "bar"},
		Enabled: true,
	})
	if err != nil {
		t.Fatalf("UpsertRuntime custom: %v", err)
	}
	if custom.Builtin || custom.Preset != "custom" || len(custom.Args) != 1 || custom.Env["FOO"] != "bar" {
		t.Fatalf("unexpected custom runtime: %+v", custom)
	}

	if err := db.DeleteRuntime(ctx, "acp-claude"); err == nil {
		t.Fatalf("expected built-in runtime deletion to fail")
	}
	if err := db.DeleteRuntime(ctx, custom.ID); err != nil {
		t.Fatalf("DeleteRuntime custom: %v", err)
	}
	if _, err := db.GetRuntime(ctx, custom.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after delete, got %v", err)
	}
}
