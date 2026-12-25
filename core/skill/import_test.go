package skill

import (
	"archive/zip"
	"bytes"
	"context"
	"net/http"
	"net/http/httptest"
	"os"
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

func TestImportSkillFromZipPreservesAllBundledFiles(t *testing.T) {
	ctx := context.Background()
	tmp := t.TempDir()
	db, err := storage.Open(ctx, filepath.Join(tmp, "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	mgr := NewManager(tmp, db, nil)

	pngBytes := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a, 0x00, 0xff, 0xfe}
	var buf bytes.Buffer
	zw := zip.NewWriter(&buf)
	writeEntry := func(name string, data []byte) {
		t.Helper()
		w, err := zw.Create(name)
		if err != nil {
			t.Fatalf("zip create %s: %v", name, err)
		}
		if _, err := w.Write(data); err != nil {
			t.Fatalf("zip write %s: %v", name, err)
		}
	}
	writeEntry("rich-skill/SKILL.md", []byte("---\nname: rich-skill\ndescription: Rich bundled skill\n---\n# Rich\nUse assets and templates."))
	writeEntry("rich-skill/scripts/run.sh", []byte("#!/bin/sh\necho ok\n"))
	writeEntry("rich-skill/references/guide.md", []byte("# Guide\n"))
	writeEntry("rich-skill/assets/logo.png", pngBytes)
	writeEntry("rich-skill/templates/report.json", []byte(`{"version":1}`))
	writeEntry("rich-skill/helper.py", []byte("#!/usr/bin/env python3\nprint('hi')\n"))
	writeEntry("rich-skill/references/blob.bin", []byte{0x00, 0x01, 0x80, 0xff})
	if err := zw.Close(); err != nil {
		t.Fatalf("zip close: %v", err)
	}

	res, err := mgr.ImportFromZip(ctx, ImportZipInput{
		Scope:    ScopeGlobal,
		Filename: "rich-skill.zip",
		Data:     buf.Bytes(),
	})
	if err != nil {
		t.Fatalf("ImportFromZip failed: %v", err)
	}
	if len(res.Imported) != 1 {
		t.Fatalf("expected 1 skill, got %d", len(res.Imported))
	}

	rec, err := mgr.GetSkill(ctx, "rich-skill", ScopeGlobal, "")
	if err != nil {
		t.Fatalf("GetSkill failed: %v", err)
	}
	if len(rec.Scripts) != 1 || len(rec.References) != 2 {
		t.Fatalf("expected 1 script and 2 reference files, got scripts=%v refs=%v", rec.Scripts, rec.References)
	}
	if len(rec.Files) != 3 {
		t.Fatalf("expected 3 extra bundled files (assets/logo.png, helper.py, templates/report.json), got %v", rec.Files)
	}

	gotPNG, err := os.ReadFile(filepath.Join(rec.DirPath, "assets", "logo.png"))
	if err != nil || !bytes.Equal(gotPNG, pngBytes) {
		t.Fatalf("expected binary assets/logo.png preserved verbatim, err=%v got=%x", err, gotPNG)
	}
	gotTemplate, err := os.ReadFile(filepath.Join(rec.DirPath, "templates", "report.json"))
	if err != nil || string(gotTemplate) != `{"version":1}` {
		t.Fatalf("expected templates/report.json preserved, err=%v got=%q", err, string(gotTemplate))
	}
	gotHelper, err := os.ReadFile(filepath.Join(rec.DirPath, "helper.py"))
	if err != nil || len(gotHelper) == 0 {
		t.Fatalf("expected sibling helper.py preserved, err=%v", err)
	}
	gotBinRef, err := os.ReadFile(filepath.Join(rec.DirPath, "references", "blob.bin"))
	if err != nil || !bytes.Equal(gotBinRef, []byte{0x00, 0x01, 0x80, 0xff}) {
		t.Fatalf("expected binary references/blob.bin preserved, err=%v got=%x", err, gotBinRef)
	}
}
