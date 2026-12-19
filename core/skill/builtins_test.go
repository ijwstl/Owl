package skill

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestEnsureBuiltinSkillsDefaultsAndUpgradeSeeding(t *testing.T) {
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
	expectedEnabled := map[string]bool{
		"ppt-creator":   false,
		"word-editor":   false,
		"excel-analyst": false,
		"pdf-toolkit":   false,
		"make-skill":    true,
	}
	seen := map[string]bool{}
	for _, sk := range globals {
		if wantEnabled, ok := expectedEnabled[sk.Key]; ok {
			seen[sk.Key] = true
			if sk.Enabled != wantEnabled {
				t.Fatalf("built-in skill %q enabled=%v, want %v", sk.Key, sk.Enabled, wantEnabled)
			}
		}
	}
	for slug := range expectedEnabled {
		if !seen[slug] {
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

func TestEnsureBuiltinSkillsLegacyV1UpgradeAddsMakeSkillOnly(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)
	globalDir := mgr.GlobalSkillsDir()
	if err := os.MkdirAll(globalDir, 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}
	// Simulate an existing v1 installation where the user previously deleted all 4 office skills.
	if err := os.WriteFile(filepath.Join(globalDir, legacyBuiltinSeedMarkerFile), []byte("seeded\n"), 0o600); err != nil {
		t.Fatalf("write legacy marker: %v", err)
	}

	if err := mgr.EnsureBuiltinSkills(ctx); err != nil {
		t.Fatalf("EnsureBuiltinSkills on legacy v1: %v", err)
	}

	globals, err := mgr.ListSkills(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ListSkills: %v", err)
	}
	if len(globals) != 1 || globals[0].Key != "make-skill" || !globals[0].Enabled {
		t.Fatalf("expected only make-skill (enabled=true) seeded on v1 upgrade, got %+v", globals)
	}
}

func TestSkillSaveToolInstallsAndEnablesSkill(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)
	changed := false
	tool := NewSaveTool(mgr, func() { changed = true })

	if !tool.AllowedInChat() {
		t.Fatal("skill_save must be allowed in Chat mode")
	}

	args, _ := json.Marshal(map[string]any{
		"key":         "release-checklist",
		"description": "Standard release verification steps",
		"scope":       "global",
		"tags":        []string{"ops", "release"},
		"body":        "# Release Checklist\n1. Run tests\n2. Tag build",
		"scripts":     map[string]string{"verify.sh": "#!/bin/sh\necho ok\n"},
	})
	risk, _, err := tool.EvaluateRisk(ctx, sdk.ToolExecContext{Mode: sdk.SessionModeChat}, args)
	if err != nil || risk != sdk.RiskL2Session {
		t.Fatalf("expected RiskL2Session, got risk=%s err=%v", risk, err)
	}

	res, err := tool.Execute(ctx, sdk.ToolExecContext{Mode: sdk.SessionModeChat}, args)
	if err != nil || res.IsError {
		t.Fatalf("skill_save Execute failed: res=%+v err=%v", res, err)
	}
	if !changed || !strings.Contains(res.Content, "/release-checklist") {
		t.Fatalf("expected onChanged fired and /release-checklist in output, got changed=%v content=%q", changed, res.Content)
	}

	saved, err := mgr.GetSkill(ctx, "release-checklist", ScopeGlobal, "")
	if err != nil || !saved.Enabled || len(saved.Scripts) != 1 {
		t.Fatalf("unexpected saved skill: rec=%+v err=%v", saved, err)
	}
}
