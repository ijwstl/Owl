package skill

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"testing"

	"github.com/owl-agent/owl/core/storage"
)

func buildTestZip(t *testing.T, files map[string]string) []byte {
	t.Helper()
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	for name, content := range files {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}
	return buf.Bytes()
}

func TestImportSkillFromZipAndMarkdown(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)

	// 1. Multi-skill ZIP archive with bundled scripts & references.
	zipBytes := buildTestZip(t, map[string]string{
		"bundle-main/skills/alpha-skill/SKILL.md":          "---\nname: alpha-skill\ndescription: Alpha helper\ntags:\n  - dev\n---\n# Alpha\nRun script.",
		"bundle-main/skills/alpha-skill/scripts/run.sh":    "#!/bin/sh\necho hi\n",
		"bundle-main/skills/alpha-skill/references/doc.md": "# Ref\nDetails",
		"bundle-main/skills/beta-skill/SKILL.md":           "---\nname: beta-skill\ndescription: Beta helper\n---\n# Beta",
	})

	res, err := mgr.ImportFromZip(ctx, ImportZipInput{
		Scope:    ScopeGlobal,
		Filename: "bundle.zip",
		Data:     zipBytes,
	})
	if err != nil {
		t.Fatalf("ImportFromZip failed: %v", err)
	}
	if len(res.Imported) != 2 {
		t.Fatalf("expected 2 imported skills, got %d", len(res.Imported))
	}

	alpha, err := mgr.GetSkill(ctx, "alpha-skill", ScopeGlobal, "")
	if err != nil || !alpha.Enabled || len(alpha.Scripts) != 1 || len(alpha.References) != 1 {
		t.Fatalf("unexpected imported alpha-skill: rec=%+v err=%v", alpha, err)
	}

	// 2. Standalone SKILL.md upload.
	mdRes, err := mgr.ImportFromZip(ctx, ImportZipInput{
		Scope:    ScopeGlobal,
		Filename: "quick-lint.md",
		Data:     []byte("---\nname: quick-lint\ndescription: Fast lint rules\n---\n# Quick Lint\nCheck everything."),
	})
	if err != nil || len(mdRes.Imported) != 1 || mdRes.Imported[0].Key != "quick-lint" {
		t.Fatalf("ImportFromZip(markdown) failed: res=%+v err=%v", mdRes, err)
	}
}

func TestImportSkillFromGitHubURLs(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)

	repoZip := buildTestZip(t, map[string]string{
		"demo-skills-main/skills/deploy-check/SKILL.md":       "---\nname: deploy-check\ndescription: Deploy verifier\n---\n# Deploy Check",
		"demo-skills-main/skills/deploy-check/scripts/chk.py": "print('ok')\n",
		"demo-skills-main/skills/other/SKILL.md":              "---\nname: other\ndescription: Other\n---\n# Other",
	})

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/acme/demo-skills/zip/refs/heads/main" {
			w.Header().Set("Content-Type", "application/zip")
			_, _ = w.Write(repoZip)
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()

	// Import specific subpath via GitHub /tree/main/skills/deploy-check URL.
	res, err := mgr.ImportFromGitHub(ctx, ImportGitHubInput{
		Scope:        ScopeGlobal,
		URL:          "https://github.com/acme/demo-skills/tree/main/skills/deploy-check",
		HTTPClient:   srv.Client(),
		codeloadBase: srv.URL,
		apiBase:      srv.URL,
	})
	if err != nil {
		t.Fatalf("ImportFromGitHub failed: %v", err)
	}
	if len(res.Imported) != 1 || res.Imported[0].Key != "deploy-check" {
		t.Fatalf("expected only deploy-check imported from subpath, got %+v", res.Imported)
	}
	if len(res.Imported[0].Scripts) != 1 {
		t.Fatalf("expected bundled script preserved, got %+v", res.Imported[0].Scripts)
	}
}
