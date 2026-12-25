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
	if len(list) != 6 {
		t.Fatalf("expected 6 built-in runtimes, got %d", len(list))
	}
	if list[0].ID != sdk.DefaultRuntimeID || list[0].Kind != sdk.RuntimeKindNative {
		t.Fatalf("expected owl-native first, got %+v", list[0])
	}
	opencode, err := db.GetRuntime(ctx, "acp-opencode")
	if err != nil {
		t.Fatalf("GetRuntime acp-opencode: %v", err)
	}
	if opencode.Command != "opencode" || len(opencode.Args) != 1 || opencode.Args[0] != "acp" || !opencode.Builtin {
		t.Fatalf("unexpected default acp-opencode preset: %+v", opencode)
	}

	// Modify a built-in preset and re-run EnsureBuiltinRuntimes to verify user edits are preserved.
	claude, err := db.GetRuntime(ctx, "acp-claude")
	if err != nil {
		t.Fatalf("GetRuntime acp-claude: %v", err)
	}
	if claude.Command != "claude-agent-acp" {
		t.Fatalf("expected default acp-claude command claude-agent-acp, got %q", claude.Command)
	}

	// Simulate an untouched legacy DB row ("claude-code-acp") -> should auto-migrate to "claude-agent-acp".
	claude.Command = "claude-code-acp"
	if _, err := db.UpsertRuntime(ctx, *claude); err != nil {
		t.Fatalf("UpsertRuntime legacy claude-code-acp: %v", err)
	}
	if err := db.EnsureBuiltinRuntimes(ctx); err != nil {
		t.Fatalf("EnsureBuiltinRuntimes migration: %v", err)
	}
	migrated, err := db.GetRuntime(ctx, "acp-claude")
	if err != nil {
		t.Fatalf("GetRuntime migrated: %v", err)
	}
	if migrated.Command != "claude-agent-acp" {
		t.Fatalf("expected legacy claude-code-acp to auto-migrate to claude-agent-acp, got %q", migrated.Command)
	}

	// Custom absolute command path MUST survive EnsureBuiltinRuntimes untouched.
	migrated.Command = "/custom/bin/claude-agent-acp"
	migrated.Enabled = false
	if _, err := db.UpsertRuntime(ctx, *migrated); err != nil {
		t.Fatalf("UpsertRuntime acp-claude: %v", err)
	}
	if err := db.EnsureBuiltinRuntimes(ctx); err != nil {
		t.Fatalf("EnsureBuiltinRuntimes: %v", err)
	}
	reloaded, err := db.GetRuntime(ctx, "acp-claude")
	if err != nil {
		t.Fatalf("GetRuntime reloaded: %v", err)
	}
	if reloaded.Command != "/custom/bin/claude-agent-acp" || reloaded.Enabled {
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
