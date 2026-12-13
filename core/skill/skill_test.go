package skill

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

func setupTestEnv(t *testing.T) (string, *storage.DB, *workspace.Manager, *Manager) {
	t.Helper()
	ctx := context.Background()
	dataDir := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(dataDir, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open failed: %v", err)
	}
	t.Cleanup(func() { _ = db.Close() })

	wsMgr := workspace.NewManager(db)
	mgr := NewManager(dataDir, db, wsMgr)
	return dataDir, db, wsMgr, mgr
}

func TestSanitizeSlug(t *testing.T) {
	validCases := []struct {
		in   string
		want string
	}{
		{"code-review", "code-review"},
		{"  My Cool Skill  ", "my-cool-skill"},
		{"go_lint.v2", "go_lint.v2"},
		{"API: Helper & Validator!", "api-helper-validator"},
		{"代码审查", "代码审查"},
	}
	for _, tc := range validCases {
		if got := SanitizeSlug(tc.in); got != tc.want {
			t.Errorf("SanitizeSlug(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	invalidCases := []string{
		"",
		"   ",
		".",
		"..",
		"../secret",
		"..\\secret",
		"a/b",
		"a\\b",
		"a/../b",
		".hidden",
		"foo\x00bar",
		"---",
		"!!!",
		"foo..bar",
	}
	for _, raw := range invalidCases {
		if got := SanitizeSlug(raw); got != "" {
			t.Errorf("SanitizeSlug(%q) = %q, want empty (rejected)", raw, got)
		}
	}
}

func TestParseSkillMarkdown_FrontmatterFeatures(t *testing.T) {
	raw := "\uFEFF---\r\n" +
		"name: \"Go Concurrency Reviewer\" # trailing comment\r\n" +
		"description: >-\r\n" +
		"  Review Go packages for data races,\r\n" +
		"  goroutine leaks, and lock ordering.\r\n" +
		"\r\n" +
		"  Always cite file lines.\r\n" +
		"tags: [go, \"code review\", 'concurrency']\r\n" +
		"allowed-tools:\r\n" +
		"  - fs_read\r\n" +
		"  - fs_search\r\n" +
		"  - \"shell_exec\"\r\n" +
		"disable-model-invocation: true\r\n" +
		"homepage: https://example.com/docs#section\r\n" +
		"---\r\n\r\n" +
		"# Go Review Steps\r\n\r\n" +
		"1. Inspect mutex usage.\r\n"

	parsed := ParseSkillMarkdown("go-reviewer", raw)
	if parsed.Key != "go-reviewer" {
		t.Fatalf("Key = %q, want go-reviewer", parsed.Key)
	}
	if parsed.Name != "Go Concurrency Reviewer" {
		t.Fatalf("Name = %q, want Go Concurrency Reviewer", parsed.Name)
	}
	wantDesc := "Review Go packages for data races, goroutine leaks, and lock ordering.\nAlways cite file lines."
	if parsed.Description != wantDesc {
		t.Fatalf("Description = %q, want %q", parsed.Description, wantDesc)
	}
	wantTags := []string{"go", "code review", "concurrency"}
	if !reflect.DeepEqual(parsed.Tags, wantTags) {
		t.Fatalf("Tags = %#v, want %#v", parsed.Tags, wantTags)
	}
	wantTools := []string{"fs_read", "fs_search", "shell_exec"}
	if !reflect.DeepEqual(parsed.AllowedTools, wantTools) {
		t.Fatalf("AllowedTools = %#v, want %#v", parsed.AllowedTools, wantTools)
	}
	if !parsed.DisableModelInvocation {
		t.Fatalf("DisableModelInvocation = false, want true")
	}
	if parsed.Metadata["homepage"] != "https://example.com/docs#section" {
		t.Fatalf("Metadata[homepage] = %q", parsed.Metadata["homepage"])
	}
	if !strings.Contains(parsed.Body, "1. Inspect mutex usage.") {
		t.Fatalf("unexpected Body: %q", parsed.Body)
	}
}

func TestParseSkillMarkdown_QuotesLiteralAndFallbacks(t *testing.T) {
	t.Run("single quotes and literal description", func(t *testing.T) {
		raw := `---
name: 'It''s a Skill'
description: |-
  Line one
  Line two
tags:
- alpha
- beta
allowed_tools: fs_read, shell_exec
disable_model_invocation: false
---

Body line here.
`
		parsed := ParseSkillMarkdown("its-a-skill", raw)
		if parsed.Name != "It's a Skill" {
			t.Fatalf("Name = %q, want It's a Skill", parsed.Name)
		}
		if parsed.Description != "Line one\nLine two" {
			t.Fatalf("Description = %q, want Line one\\nLine two", parsed.Description)
		}
		if !reflect.DeepEqual(parsed.Tags, []string{"alpha", "beta"}) {
			t.Fatalf("Tags = %#v", parsed.Tags)
		}
		if !reflect.DeepEqual(parsed.AllowedTools, []string{"fs_read", "shell_exec"}) {
			t.Fatalf("AllowedTools = %#v", parsed.AllowedTools)
		}
		if parsed.DisableModelInvocation {
			t.Fatalf("DisableModelInvocation should be false")
		}
	})

	t.Run("no frontmatter fallback to slug and first body line", func(t *testing.T) {
		raw := "\n---\n# Release Checklist\n\nVerify tests pass before tagging.\n"
		parsed := ParseSkillMarkdown("release-checklist", raw)
		if parsed.Key != "release-checklist" || parsed.Name != "release-checklist" {
			t.Fatalf("got key=%q name=%q", parsed.Key, parsed.Name)
		}
		if parsed.Description != "Release Checklist" {
			t.Fatalf("Description = %q, want Release Checklist", parsed.Description)
		}
	})

	t.Run("format round trip", func(t *testing.T) {
		md := FormatSkillMarkdown(
			"REST: API Helper",
			"Handles \"JSON\" payloads: #1 tool",
			[]string{"api", "http:rest"},
			"## Steps\n\nValidate schema first.",
		)
		parsed := ParseSkillMarkdown("rest-api-helper", md)
		if parsed.Name != "REST: API Helper" {
			t.Fatalf("round-trip Name = %q", parsed.Name)
		}
		if parsed.Description != `Handles "JSON" payloads: #1 tool` {
			t.Fatalf("round-trip Description = %q", parsed.Description)
		}
		if !reflect.DeepEqual(parsed.Tags, []string{"api", "http:rest"}) {
			t.Fatalf("round-trip Tags = %#v", parsed.Tags)
		}
		if parsed.Body != "## Steps\n\nValidate schema first." {
			t.Fatalf("round-trip Body = %q", parsed.Body)
		}
	})
}

func TestManager_GlobalAndWorkspaceDiscoveryAndStorageModes(t *testing.T) {
	ctx := context.Background()
	dataDir, _, wsMgr, mgr := setupTestEnv(t)

	// Create two mounted workspace root dirs: path0 (readonly) and path1 (writable).
	repoRO := t.TempDir()
	repoRW := t.TempDir()
	ws, err := wsMgr.Create(ctx, "Owl Project", "Test workspace", []string{repoRO, repoRW})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}
	if err := wsMgr.SetPathReadonly(ctx, ws.ID, ws.Paths[0].ID, true); err != nil {
		t.Fatalf("set readonly: %v", err)
	}

	// 1. Save a Global skill with scripts/ and references/.
	globalRec, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "global-linter",
		Scope:       ScopeGlobal,
		Name:        "Global Linter",
		Description: "Runs standard linting rules",
		Tags:        []string{"lint", "global"},
		Body:        "Always run golangci-lint before committing.",
		Scripts: map[string]string{
			"check.sh":          "#!/bin/sh\necho ok\n",
			"scripts/nested.py": "print('nested')\n",
		},
		References: map[string]string{
			"rules.md": "# Lint Rules\n",
		},
	})
	if err != nil {
		t.Fatalf("SaveSkill global: %v", err)
	}
	if globalRec.Scope != ScopeGlobal || globalRec.SourceKind != SourceOwlGlobal {
		t.Fatalf("unexpected global record scope/source: %+v", globalRec)
	}
	wantGlobalFile := filepath.Join(dataDir, "skills", "global-linter", SkillFileName)
	if globalRec.FilePath != wantGlobalFile {
		t.Fatalf("global FilePath = %q, want %q", globalRec.FilePath, wantGlobalFile)
	}
	if !reflect.DeepEqual(globalRec.Scripts, []string{"check.sh", "nested.py"}) {
		t.Fatalf("global Scripts = %#v", globalRec.Scripts)
	}
	if !reflect.DeepEqual(globalRec.References, []string{"rules.md"}) {
		t.Fatalf("global References = %#v", globalRec.References)
	}
	if globalRec.Content == "" || globalRec.Body == "" {
		t.Fatalf("expected Content and Body populated on SaveSkill/GetSkill")
	}

	// 2. Save a Workspace skill under default MemoryStorageAppData.
	appWSRec, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "appdata-deploy",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "AppData Deploy",
		Description: "Project deployment checklist in AppData",
		Body:        "Deploy staging first.",
	})
	if err != nil {
		t.Fatalf("SaveSkill workspace app_data: %v", err)
	}
	if appWSRec.Scope != ScopeWorkspace || appWSRec.SourceKind != SourceOwlWorkspace || appWSRec.WorkspaceID != ws.ID {
		t.Fatalf("unexpected app_data workspace skill: %+v", appWSRec)
	}
	wantAppWSFile := filepath.Join(dataDir, "workspaces", ws.ID, "skills", "appdata-deploy", SkillFileName)
	if appWSRec.FilePath != wantAppWSFile {
		t.Fatalf("app_data FilePath = %q, want %q", appWSRec.FilePath, wantAppWSFile)
	}

	// 3. Switch workspace to MemoryStorageWorkspaceDotOwl -> must write to first WRITABLE root (repoRW, skipping readonly repoRO).
	ws, err = wsMgr.SetMemoryConfig(ctx, ws.ID, true, sdk.MemoryStorageWorkspaceDotOwl)
	if err != nil {
		t.Fatalf("SetMemoryConfig: %v", err)
	}
	dotOwlRec, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "dot-owl-skill",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "DotOwl Skill",
		Description: "Checked into .owl/skills",
		Body:        "Follow repo conventions.",
	})
	if err != nil {
		t.Fatalf("SaveSkill dot_owl: %v", err)
	}
	if dotOwlRec.SourceKind != SourceWorkspaceDotOwl || dotOwlRec.ReadOnly {
		t.Fatalf("unexpected dot_owl record: %+v", dotOwlRec)
	}
	canonRepoRW, _ := workspace.CanonicalizePath(repoRW)
	wantDotOwlFile := filepath.Join(canonRepoRW, ".owl", "skills", "dot-owl-skill", SkillFileName)
	if dotOwlRec.FilePath != wantDotOwlFile {
		t.Fatalf("dot_owl FilePath = %q, want %q", dotOwlRec.FilePath, wantDotOwlFile)
	}

	// 4. Plant auto-discovered external skills in .agents/skills and .claude/skills.
	agentsSkillDir := filepath.Join(repoRW, ".agents", "skills", "agent-helper")
	if err := os.MkdirAll(filepath.Join(agentsSkillDir, "scripts"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsSkillDir, SkillFileName), []byte("---\nname: Agent Helper\ndescription: External .agents skill\n---\n\nUse agent helper.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(agentsSkillDir, "scripts", "run.sh"), []byte("#!/bin/sh\necho hi\n"), 0o700); err != nil {
		t.Fatal(err)
	}

	claudeSkillDir := filepath.Join(repoRO, ".claude", "skills", "claude-helper")
	if err := os.MkdirAll(claudeSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(claudeSkillDir, SkillFileName), []byte("---\nname: Claude Helper\ndescription: External .claude skill\n---\n\nUse claude helper.\n"), 0o600); err != nil {
		t.Fatal(err)
	}

	// 5. Verify ListSkills per scope.
	globals, err := mgr.ListSkills(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatalf("ListSkills global: %v", err)
	}
	if len(globals) != 1 || globals[0].Key != "global-linter" || globals[0].Content != "" {
		t.Fatalf("unexpected global list: %+v", globals)
	}

	wsList, err := mgr.ListSkills(ctx, ScopeWorkspace, ws.ID)
	if err != nil {
		t.Fatalf("ListSkills workspace: %v", err)
	}
	byKey := make(map[string]SkillRecord, len(wsList))
	for _, s := range wsList {
		byKey[s.Key] = s
	}
	if len(wsList) != 4 {
		t.Fatalf("expected 4 workspace skills, got %d: %+v", len(wsList), wsList)
	}
	if byKey["appdata-deploy"].SourceKind != SourceOwlWorkspace || byKey["appdata-deploy"].ReadOnly {
		t.Fatalf("unexpected appdata-deploy: %+v", byKey["appdata-deploy"])
	}
	if byKey["dot-owl-skill"].SourceKind != SourceWorkspaceDotOwl || byKey["dot-owl-skill"].ReadOnly {
		t.Fatalf("unexpected dot-owl-skill: %+v", byKey["dot-owl-skill"])
	}
	if byKey["agent-helper"].SourceKind != SourceWorkspaceAgents || !byKey["agent-helper"].ReadOnly || !reflect.DeepEqual(byKey["agent-helper"].Scripts, []string{"run.sh"}) {
		t.Fatalf("unexpected agent-helper: %+v", byKey["agent-helper"])
	}
	if byKey["claude-helper"].SourceKind != SourceWorkspaceClaude || !byKey["claude-helper"].ReadOnly {
		t.Fatalf("unexpected claude-helper: %+v", byKey["claude-helper"])
	}

	// 6. Verify ListSkills("all", ws.ID) merges global + workspace with clear Scope tags.
	allList, err := mgr.ListSkills(ctx, ScopeAll, ws.ID)
	if err != nil {
		t.Fatalf("ListSkills all: %v", err)
	}
	if len(allList) != 5 {
		t.Fatalf("expected 5 merged skills, got %d", len(allList))
	}
}

func TestManager_ProjectOverridesGlobal_EnableDisableAndPromptSummaries(t *testing.T) {
	ctx := context.Background()
	dataDir, db, wsMgr, mgr := setupTestEnv(t)

	repoDir := t.TempDir()
	ws, err := wsMgr.Create(ctx, "Override Repo", "", []string{repoDir})
	if err != nil {
		t.Fatalf("create workspace: %v", err)
	}

	// Global skills: "shared-skill", "global-only", and "manual-only" (DisableModelInvocation=true).
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "shared-skill",
		Scope:       ScopeGlobal,
		Name:        "Shared Skill",
		Description: "Global version of shared skill",
		Body:        "GLOBAL_INSTRUCTIONS",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "global-only",
		Scope:       ScopeGlobal,
		Name:        "Global Only",
		Description: "Available everywhere",
		Body:        "GLOBAL_ONLY_INSTRUCTIONS",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:                    "manual-only",
		Scope:                  ScopeGlobal,
		Name:                   "Manual Only",
		Description:            "Hidden from model catalog",
		DisableModelInvocation: true,
		Body:                   "MANUAL_INSTRUCTIONS",
	}); err != nil {
		t.Fatal(err)
	}

	// Workspace override for "shared-skill" + workspace-only skill.
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "shared-skill",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "Shared Skill",
		Description: "Project override of shared skill",
		Body:        "PROJECT_OVERRIDE_INSTRUCTIONS",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "project-only",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "Project Only",
		Description: "Only active in Task mode",
		Body:        "PROJECT_ONLY_INSTRUCTIONS",
	}); err != nil {
		t.Fatal(err)
	}

	// Chat mode: only global skills, no project override.
	chatActive, err := mgr.ActiveSkillsForSession(ctx, sdk.SessionModeChat, ws)
	if err != nil {
		t.Fatalf("ActiveSkillsForSession chat: %v", err)
	}
	if len(chatActive) != 3 {
		t.Fatalf("chat active count = %d, want 3", len(chatActive))
	}
	for _, s := range chatActive {
		if s.Scope != ScopeGlobal {
			t.Fatalf("chat mode leaked workspace skill: %+v", s)
		}
	}

	// Task mode: workspace "shared-skill" overrides global "shared-skill".
	taskActive, err := mgr.ActiveSkillsForSession(ctx, sdk.SessionModeTask, ws)
	if err != nil {
		t.Fatalf("ActiveSkillsForSession task: %v", err)
	}
	if len(taskActive) != 4 {
		t.Fatalf("task active count = %d, want 4: %+v", len(taskActive), taskActive)
	}
	activeMap := make(map[string]SkillRecord, len(taskActive))
	for _, s := range taskActive {
		activeMap[s.Key] = s
	}
	if activeMap["shared-skill"].Scope != ScopeWorkspace {
		t.Fatalf("expected shared-skill to be overridden by workspace, got scope=%q", activeMap["shared-skill"].Scope)
	}
	if activeMap["shared-skill"].Description != "Project override of shared skill" {
		t.Fatalf("unexpected overridden description: %q", activeMap["shared-skill"].Description)
	}
	if _, ok := activeMap["manual-only"]; !ok {
		t.Fatalf("expected manual-only to remain in ActiveSkillsForSession")
	}

	// BuildPromptSummaries filters out DisableModelInvocation=true and formats exact progressive lines.
	summaries, err := mgr.BuildPromptSummaries(ctx, sdk.SessionModeTask, ws)
	if err != nil {
		t.Fatalf("BuildPromptSummaries: %v", err)
	}
	if len(summaries) != 3 {
		t.Fatalf("expected 3 summaries (excluding manual-only), got %d: %#v", len(summaries), summaries)
	}
	joined := strings.Join(summaries, "\n")
	wantSharedLine := "- **Shared Skill** [workspace]: Project override of shared skill (call `skill_read` with name=\"shared-skill\" to load full instructions)"
	if !strings.Contains(joined, wantSharedLine) {
		t.Fatalf("missing expected summary line:\nwant: %s\ngot:\n%s", wantSharedLine, joined)
	}
	if strings.Contains(joined, "manual-only") {
		t.Fatalf("DisableModelInvocation skill must be excluded from BuildPromptSummaries:\n%s", joined)
	}

	// Disable global-only and workspace shared-skill, verify SQLite persistence via fresh Manager.
	if err := mgr.SetEnabled(ctx, "global-only", ScopeGlobal, "", false); err != nil {
		t.Fatalf("SetEnabled global-only false: %v", err)
	}
	if err := mgr.SetEnabled(ctx, "shared-skill", ScopeWorkspace, ws.ID, false); err != nil {
		t.Fatalf("SetEnabled shared-skill workspace false: %v", err)
	}

	freshMgr := NewManager(dataDir, db, wsMgr)
	globalList, err := freshMgr.ListSkills(ctx, ScopeGlobal, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range globalList {
		if s.Key == "global-only" && s.Enabled {
			t.Fatalf("expected global-only disabled after reload from SQLite")
		}
		if s.Key == "shared-skill" && !s.Enabled {
			t.Fatalf("disabling workspace shared-skill should not disable global shared-skill")
		}
	}

	// Because workspace shared-skill is disabled, Task mode falls back to enabled global shared-skill
	// and omits disabled global-only.
	taskAfterDisable, err := freshMgr.ActiveSkillsForSession(ctx, sdk.SessionModeTask, ws)
	if err != nil {
		t.Fatal(err)
	}
	afterMap := make(map[string]SkillRecord, len(taskAfterDisable))
	for _, s := range taskAfterDisable {
		afterMap[s.Key] = s
	}
	if _, exists := afterMap["global-only"]; exists {
		t.Fatalf("disabled global-only should not be active")
	}
	if afterMap["shared-skill"].Scope != ScopeGlobal {
		t.Fatalf("expected fallback to global shared-skill when workspace override is disabled, got %+v", afterMap["shared-skill"])
	}

	// Re-enable workspace shared-skill.
	if err := freshMgr.SetEnabled(ctx, "shared-skill", ScopeWorkspace, ws.ID, true); err != nil {
		t.Fatal(err)
	}
	taskAfterReenable, err := freshMgr.ActiveSkillsForSession(ctx, sdk.SessionModeTask, ws)
	if err != nil {
		t.Fatal(err)
	}
	foundWS := false
	for _, s := range taskAfterReenable {
		if s.Key == "shared-skill" && s.Scope == ScopeWorkspace {
			foundWS = true
		}
	}
	if !foundWS {
		t.Fatalf("expected workspace shared-skill active after re-enabling")
	}
}

func TestReadTool_ChatAndTaskModes(t *testing.T) {
	ctx := context.Background()
	_, _, wsMgr, mgr := setupTestEnv(t)

	repoDir := t.TempDir()
	ws, err := wsMgr.Create(ctx, "Tool Test WS", "", []string{repoDir})
	if err != nil {
		t.Fatal(err)
	}

	_, err = mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "deploy",
		Scope:       ScopeGlobal,
		Name:        "Deploy Helper",
		Description: "Global deploy steps",
		Body:        "GLOBAL_DEPLOY_BODY",
		Scripts:     map[string]string{"preflight.sh": "#!/bin/sh\necho global\n"},
		References:  map[string]string{"checklist.md": "# Global Checklist\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	wsSkill, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "deploy",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "Deploy Helper",
		Description: "Project deploy steps",
		Body:        "PROJECT_DEPLOY_BODY",
		Scripts:     map[string]string{"deploy.sh": "#!/bin/sh\necho project\n"},
		References:  map[string]string{"runbook.md": "# Project Runbook\n"},
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "ws-secret",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "Workspace Only",
		Description: "Only for task sessions",
		Body:        "WS_ONLY_BODY",
	})
	if err != nil {
		t.Fatal(err)
	}

	tool := NewReadTool(mgr)
	if tool.Schema().Name != ToolNameSkillRead {
		t.Fatalf("schema name = %q, want %q", tool.Schema().Name, ToolNameSkillRead)
	}
	if !tool.AllowedInChat() {
		t.Fatalf("skill_read must be allowed in Chat mode")
	}
	risk, _, err := tool.EvaluateRisk(ctx, sdk.ToolExecContext{}, json.RawMessage(`{"name":"deploy"}`))
	if err != nil || risk != sdk.RiskL1Auto {
		t.Fatalf("EvaluateRisk = (%q, %v), want (%q, nil)", risk, err, sdk.RiskL1Auto)
	}

	// 1. Chat mode: loads global "deploy" even by display name, and blocks workspace-only skill.
	chatRes, err := tool.Execute(ctx, sdk.ToolExecContext{
		Mode:      sdk.SessionModeChat,
		Workspace: ws, // even if Workspace happens to be set, Chat mode must ignore workspace skills
	}, json.RawMessage(`{"name":"Deploy Helper"}`))
	if err != nil || chatRes.IsError {
		t.Fatalf("chat skill_read failed: res=%+v err=%v", chatRes, err)
	}
	if !strings.Contains(chatRes.Content, "GLOBAL_DEPLOY_BODY") || strings.Contains(chatRes.Content, "PROJECT_DEPLOY_BODY") {
		t.Fatalf("chat mode should read global skill, got:\n%s", chatRes.Content)
	}
	if !strings.Contains(chatRes.Content, "shell_exec") {
		t.Fatalf("expected shell_exec policy reminder in tool output:\n%s", chatRes.Content)
	}

	chatWSRes, err := tool.Execute(ctx, sdk.ToolExecContext{
		Mode:      sdk.SessionModeChat,
		Workspace: ws,
	}, json.RawMessage(`{"name":"ws-secret"}`))
	if err != nil || !chatWSRes.IsError {
		t.Fatalf("expected workspace-only skill to fail in Chat mode, got res=%+v err=%v", chatWSRes, err)
	}

	// 2. Task mode: prefers project override, includes absolute paths for scripts & references + reminder.
	taskRes, err := tool.Execute(ctx, sdk.ToolExecContext{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
	}, json.RawMessage(`{"name":"deploy"}`))
	if err != nil || taskRes.IsError {
		t.Fatalf("task skill_read failed: res=%+v err=%v", taskRes, err)
	}
	if !strings.Contains(taskRes.Content, "PROJECT_DEPLOY_BODY") {
		t.Fatalf("expected project override body in Task mode:\n%s", taskRes.Content)
	}
	wantScriptAbs := filepath.Join(wsSkill.DirPath, "scripts", "deploy.sh")
	wantRefAbs := filepath.Join(wsSkill.DirPath, "references", "runbook.md")
	if !filepath.IsAbs(wantScriptAbs) || !strings.Contains(taskRes.Content, wantScriptAbs) {
		t.Fatalf("expected absolute script path %q in output:\n%s", wantScriptAbs, taskRes.Content)
	}
	if !filepath.IsAbs(wantRefAbs) || !strings.Contains(taskRes.Content, wantRefAbs) {
		t.Fatalf("expected absolute reference path %q in output:\n%s", wantRefAbs, taskRes.Content)
	}
	if !strings.Contains(taskRes.Content, "shell_exec") {
		t.Fatalf("expected shell_exec reminder in output:\n%s", taskRes.Content)
	}

	// 3. Disabled skill cannot be loaded by skill_read.
	if err := mgr.SetEnabled(ctx, "ws-secret", ScopeWorkspace, ws.ID, false); err != nil {
		t.Fatal(err)
	}
	disabledRes, err := tool.Execute(ctx, sdk.ToolExecContext{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
	}, json.RawMessage(`{"name":"ws-secret"}`))
	if err != nil || !disabledRes.IsError {
		t.Fatalf("expected disabled skill to return error result, got res=%+v err=%v", disabledRes, err)
	}

	// 4. Path traversal rejected cleanly.
	traversalRes, err := tool.Execute(ctx, sdk.ToolExecContext{
		Mode:      sdk.SessionModeTask,
		Workspace: ws,
	}, json.RawMessage(`{"name":"../etc/passwd"}`))
	if err != nil || !traversalRes.IsError {
		t.Fatalf("expected path traversal error result, got res=%+v err=%v", traversalRes, err)
	}
}

func TestManager_DeleteAndSecurityBoundaries(t *testing.T) {
	ctx := context.Background()
	dataDir, db, wsMgr, mgr := setupTestEnv(t)

	repoDir := t.TempDir()
	ws, err := wsMgr.Create(ctx, "Delete WS", "", []string{repoDir})
	if err != nil {
		t.Fatal(err)
	}

	// 1. Save, toggle state, and delete a Global skill -> removes dir and SQLite skill_states row.
	rec, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:   "temp-skill",
		Scope: ScopeGlobal,
		Name:  "Temp Skill",
		Body:  "Temporary instructions",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.SetEnabled(ctx, "temp-skill", ScopeGlobal, "", false); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteSkill(ctx, "temp-skill", ScopeGlobal, ""); err != nil {
		t.Fatalf("DeleteSkill global failed: %v", err)
	}
	if _, statErr := os.Stat(rec.DirPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected skill dir removed, stat err = %v", statErr)
	}
	var count int
	if err := db.Reader().QueryRowContext(ctx, `SELECT COUNT(1) FROM skill_states WHERE skill_key = 'temp-skill'`).Scan(&count); err != nil {
		t.Fatal(err)
	}
	if count != 0 {
		t.Fatalf("expected skill_states cleaned up, found %d rows", count)
	}

	// Deleting again returns sdk.ErrNotFound.
	if err := mgr.DeleteSkill(ctx, "temp-skill", ScopeGlobal, ""); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected sdk.ErrNotFound on second delete, got %v", err)
	}

	// 2. External .agents/skills must NOT be deletable via DeleteSkill.
	extDir := filepath.Join(repoDir, ".agents", "skills", "external-skill")
	if err := os.MkdirAll(extDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(extDir, SkillFileName), []byte("---\nname: External\n---\nKeep me.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteSkill(ctx, "external-skill", ScopeWorkspace, ws.ID); err == nil {
		t.Fatalf("expected DeleteSkill to refuse deleting external .agents skill")
	}
	if _, err := os.Stat(filepath.Join(extDir, SkillFileName)); err != nil {
		t.Fatalf("external skill should still exist on disk: %v", err)
	}

	// 3. Reject path traversal in SaveSkill key and Scripts/References asset paths.
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:   "../escape",
		Scope: ScopeGlobal,
		Body:  "nope",
	}); err == nil {
		t.Fatalf("expected SaveSkill to reject traversal key")
	}
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:     "safe-key",
		Scope:   ScopeGlobal,
		Body:    "body",
		Scripts: map[string]string{"../evil.sh": "rm -rf /"},
	}); err == nil {
		t.Fatalf("expected SaveSkill to reject traversal script path")
	}
	if err := mgr.DeleteSkill(ctx, "../escape", ScopeGlobal, ""); err == nil {
		t.Fatalf("expected DeleteSkill to reject traversal key")
	}

	// 4. Symlink safety: if a skill dir inside Owl root is a symlink to outside, DeleteSkill unlinks only the symlink.
	outsideDir := t.TempDir()
	outsideFile := filepath.Join(outsideDir, SkillFileName)
	if err := os.WriteFile(outsideFile, []byte("---\nname: Outside\n---\nDo not delete target.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	globalRoot := filepath.Join(dataDir, "skills")
	if err := os.MkdirAll(globalRoot, 0o700); err != nil {
		t.Fatal(err)
	}
	linkPath := filepath.Join(globalRoot, "linked-skill")
	if err := os.Symlink(outsideDir, linkPath); err != nil {
		t.Skipf("symlink unsupported in environment: %v", err)
	}
	if err := mgr.DeleteSkill(ctx, "linked-skill", ScopeGlobal, ""); err != nil {
		t.Fatalf("DeleteSkill symlink failed: %v", err)
	}
	if _, err := os.Lstat(linkPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("expected symlink removed, err=%v", err)
	}
	if _, err := os.Stat(outsideFile); err != nil {
		t.Fatalf("symlink target outside Owl root must NOT be deleted: %v", err)
	}
}

func TestManager_WorkspaceDeleteReplaceAssetsAndNameOverride(t *testing.T) {
	ctx := context.Background()
	_, _, wsMgr, mgr := setupTestEnv(t)

	repoRO := t.TempDir()
	repoRW := t.TempDir()
	ws, err := wsMgr.Create(ctx, "Workspace Ops", "", []string{repoRO, repoRW})
	if err != nil {
		t.Fatal(err)
	}
	if err := wsMgr.SetPathReadonly(ctx, ws.ID, ws.Paths[0].ID, true); err != nil {
		t.Fatal(err)
	}

	// 1. Same Name (different Key) override: workspace skill overrides global skill in Task mode.
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "global-review",
		Scope:       ScopeGlobal,
		Name:        "Code Review",
		Description: "Global review",
		Body:        "Global review instructions",
	}); err != nil {
		t.Fatal(err)
	}
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "project-review",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "code review",
		Description: "Project review",
		Body:        "Project review instructions",
	}); err != nil {
		t.Fatal(err)
	}
	active, err := mgr.ActiveSkillsForSession(ctx, sdk.SessionModeTask, ws)
	if err != nil {
		t.Fatal(err)
	}
	if len(active) != 1 || active[0].Key != "project-review" || active[0].Scope != ScopeWorkspace {
		t.Fatalf("expected project-review to override global-review by Name, got %+v", active)
	}

	// Delete owl_workspace skill cleanly.
	if err := mgr.DeleteSkill(ctx, "project-review", ScopeWorkspace, ws.ID); err != nil {
		t.Fatalf("DeleteSkill owl_workspace failed: %v", err)
	}
	if _, err := mgr.GetSkill(ctx, "project-review", ScopeWorkspace, ws.ID); !errors.Is(err, sdk.ErrNotFound) {
		t.Fatalf("expected ErrNotFound after workspace delete, got %v", err)
	}

	// 2. ReplaceAssets prunes stale scripts/references when saving updates, and raw Content works directly.
	if _, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:        "asset-skill",
		Scope:      ScopeGlobal,
		Content:    "---\nname: Asset Skill\ndescription: Manages bundled files\n---\n\nOriginal body.\n",
		Scripts:    map[string]string{"old.sh": "#!/bin/sh\necho old\n", "keep.sh": "#!/bin/sh\necho keep\n"},
		References: map[string]string{"old.md": "old"},
	}); err != nil {
		t.Fatal(err)
	}
	updated, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:           "asset-skill",
		Scope:         ScopeGlobal,
		Name:          "Asset Skill",
		Description:   "Updated bundled files",
		Body:          "Updated body.",
		Scripts:       map[string]string{"keep.sh": "#!/bin/sh\necho updated\n"},
		References:    map[string]string{},
		ReplaceAssets: true,
	})
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(updated.Scripts, []string{"keep.sh"}) {
		t.Fatalf("expected stale script pruned, got %#v", updated.Scripts)
	}
	if len(updated.References) != 0 {
		t.Fatalf("expected stale references pruned, got %#v", updated.References)
	}

	// 3. Writable .owl/skills is deletable; readonly .owl/skills is refused.
	ws, err = wsMgr.SetMemoryConfig(ctx, ws.ID, true, sdk.MemoryStorageWorkspaceDotOwl)
	if err != nil {
		t.Fatal(err)
	}
	dotRec, err := mgr.SaveSkill(ctx, SaveSkillInput{
		Key:         "writable-dot-owl",
		Scope:       ScopeWorkspace,
		WorkspaceID: ws.ID,
		Name:        "Writable DotOwl",
		Body:        "Can be deleted.",
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteSkill(ctx, "writable-dot-owl", ScopeWorkspace, ws.ID); err != nil {
		t.Fatalf("expected writable .owl/skills deletion to succeed: %v", err)
	}
	if _, statErr := os.Stat(dotRec.DirPath); !errors.Is(statErr, os.ErrNotExist) {
		t.Fatalf("expected writable .owl/skills dir removed, err=%v", statErr)
	}

	roSkillDir := filepath.Join(repoRO, ".owl", "skills", "ro-dot-owl")
	if err := os.MkdirAll(roSkillDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(roSkillDir, SkillFileName), []byte("---\nname: RO DotOwl\n---\nImmutable.\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := mgr.DeleteSkill(ctx, "ro-dot-owl", ScopeWorkspace, ws.ID); err == nil {
		t.Fatalf("expected DeleteSkill to refuse deleting skill in readonly workspace root")
	}
	if _, err := os.Stat(filepath.Join(roSkillDir, SkillFileName)); err != nil {
		t.Fatalf("readonly .owl/skills file must remain intact: %v", err)
	}
}
