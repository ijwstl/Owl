package kernel

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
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
}
