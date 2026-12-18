package skill

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
)

func TestEnsureBuiltinSkillsSeededDisabledByDefault(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)
	if err := mgr.EnsureBuiltinSkills(ctx); err != nil {
		t.Fatalf("EnsureBuiltinSkills: %v", err)
	}

	globals, err := mgr.ListSkills(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	expected := map[string]bool{
		"ppt-creator":   false,
		"word-editor":   false,
		"excel-analyst": false,
		"pdf-toolkit":   false,
	}
	for _, sk := range globals {
		if _, ok := expected[sk.Key]; ok {
			expected[sk.Key] = true
			if sk.Enabled {
				t.Fatalf("built-in skill %q must default to disabled (enabled=false)", sk.Key)
			}
		}
	}
	for slug, seen := range expected {
		if !seen {
			t.Fatalf("expected built-in skill %q to be seeded", slug)
		}
	}

	// User enables ppt-creator and deletes pdf-toolkit; subsequent EnsureBuiltinSkills must respect user changes.
	if err := mgr.SetEnabled(ctx, "ppt-creator", ScopeGlobal, "", true); err != nil {
		t.Fatalf("SetEnabled: %v", err)
	}
	if err := mgr.DeleteSkill(ctx, "pdf-toolkit", ScopeGlobal, ""); err != nil {
		t.Fatalf("DeleteSkill: %v", err)
	}
	if err := mgr.EnsureBuiltinSkills(ctx); err != nil {
		t.Fatalf("second EnsureBuiltinSkills: %v", err)
	}
	after, err := mgr.ListSkills(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ListSkills after: %v", err)
	}
	for _, sk := range after {
		if sk.Key == "ppt-creator" && !sk.Enabled {
			t.Fatalf("expected user-enabled ppt-creator to stay enabled across restarts")
		}
		if sk.Key == "pdf-toolkit" {
			t.Fatalf("deleted built-in skill pdf-toolkit must not be resurrected on restart")
		}
	}
}
