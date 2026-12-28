package logging

import (
	"archive/zip"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLoggerRedactionAndLiveLevelSwitch(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "logs", "owl.log")

	mgr, err := NewManager(Options{
		LogPath: logPath,
		Level:   "info",
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	ctx := WithTrace(context.Background(), TraceFields{
		TraceID:   "tr-1",
		SessionID: "sess-1",
		RunID:     "run-1",
	})
	log := mgr.ForContext(ctx, "agent")

	// Debug should be suppressed while level is info.
	log.Debug("hidden debug line")
	log.Info("calling model with Bearer eyJhbGciOiJIUzI1NiJ9.abcdef123456 and key sk-live-secret999999",
		slog.String("api_key", "sk-attr-secret-value"),
		slog.Int("prompt_tokens", 1234),
		slog.Group("headers", slog.String("Authorization", "Bearer top-secret-token")),
	)

	// Hot-switch log level to debug without restart.
	mgr.SetLevel("debug")
	log.Debug("visible debug after hot switch")

	rawBytes, err := os.ReadFile(logPath)
	if err != nil {
		t.Fatalf("read log file: %v", err)
	}
	content := string(rawBytes)

	if strings.Contains(content, "hidden debug line") {
		t.Fatalf("debug message should have been suppressed at info level")
	}
	if !strings.Contains(content, "visible debug after hot switch") {
		t.Fatalf("debug message missing after live SetLevel(debug)")
	}
	for _, leaked := range []string{"eyJhbGciOiJIUzI1NiJ9", "sk-live-secret999999", "sk-attr-secret-value", "top-secret-token"} {
		if strings.Contains(content, leaked) {
			t.Fatalf("sensitive secret leaked into logs: %q", leaked)
		}
	}
	if !strings.Contains(content, `"prompt_tokens":1234`) {
		t.Fatalf("harmless telemetry field prompt_tokens should NOT be redacted: %s", content)
	}

	// Verify structured log viewer query returns newest entries first (reverse-chronological).
	entries, err := mgr.ReadRecentLogs(LogFilter{
		SessionID: "sess-1",
		Component: "agent",
		Limit:     10,
	})
	if err != nil {
		t.Fatalf("ReadRecentLogs: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("expected 2 entries, got %d", len(entries))
	}
	if entries[0].Msg != "visible debug after hot switch" {
		t.Fatalf("expected newest entry first, got entries[0].Msg=%q entries[1].Msg=%q", entries[0].Msg, entries[1].Msg)
	}
	if !strings.HasPrefix(entries[1].Msg, "calling model with") {
		t.Fatalf("expected older entry second, got entries[1].Msg=%q", entries[1].Msg)
	}
}

func TestLogRotationAndDiagnosticsZip(t *testing.T) {
	tmp := t.TempDir()
	logPath := filepath.Join(tmp, "logs", "owl.log")

	mgr, err := NewManager(Options{
		LogPath:    logPath,
		Level:      "info",
		MaxBytes:   400, // tiny threshold to exercise rotation
		MaxBackups: 3,
	})
	if err != nil {
		t.Fatalf("NewManager: %v", err)
	}
	defer func() { _ = mgr.Close() }()

	payload := strings.Repeat("a", 120)
	for i := 0; i < 15; i++ {
		mgr.Logger().Info("rotation test entry", slog.Int("i", i), slog.String("pad", payload))
	}

	entries, err := os.ReadDir(filepath.Dir(logPath))
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}
	var gzCount int
	for _, e := range entries {
		if strings.HasSuffix(e.Name(), ".gz") {
			gzCount++
		}
	}
	if gzCount == 0 || gzCount > 3 {
		t.Fatalf("expected 1..3 rotated gz archives, got %d", gzCount)
	}

	// Export diagnostics zip and verify contents.
	zipPath := filepath.Join(tmp, "owl-diagnostics.zip")
	err = mgr.ExportDiagnosticsZip(zipPath, DiagnosticsInfo{
		AppName:        "Owl",
		AppVersion:     "0.1.0-dev",
		RedactedConfig: map[string]any{"note": "Bearer should-be-scrubbed-123456"},
		DBHealth:       map[string]any{"healthy": true},
	})
	if err != nil {
		t.Fatalf("ExportDiagnosticsZip: %v", err)
	}

	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		t.Fatalf("open zip: %v", err)
	}
	defer func() { _ = zr.Close() }()

	seen := map[string]bool{}
	for _, f := range zr.File {
		seen[f.Name] = true
		if f.Name == "config_redacted.json" {
			rc, err := f.Open()
			if err != nil {
				t.Fatalf("open config_redacted.json: %v", err)
			}
			buf := make([]byte, 4096)
			n, _ := rc.Read(buf)
			_ = rc.Close()
			if strings.Contains(string(buf[:n]), "should-be-scrubbed") {
				t.Fatalf("secret leaked in diagnostics config_redacted.json")
			}
		}
	}
	for _, required := range []string{"env.json", "config_redacted.json", "logs/owl.log"} {
		if !seen[required] {
			t.Fatalf("expected %q in diagnostics zip, saw %v", required, seen)
		}
	}
}
