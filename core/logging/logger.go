package logging

import (
	"archive/zip"
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"time"
)

type traceCtxKey struct{}

// TraceFields holds correlation IDs attached across Session, Run, Tool, Job, and Subagent logs.
type TraceFields struct {
	TraceID   string
	SessionID string
	RunID     string
	JobID     string
	Component string
}

// WithTrace attaches correlation fields onto a context.
func WithTrace(ctx context.Context, tf TraceFields) context.Context {
	existing := TraceFromContext(ctx)
	if tf.TraceID != "" {
		existing.TraceID = tf.TraceID
	}
	if tf.SessionID != "" {
		existing.SessionID = tf.SessionID
	}
	if tf.RunID != "" {
		existing.RunID = tf.RunID
	}
	if tf.JobID != "" {
		existing.JobID = tf.JobID
	}
	if tf.Component != "" {
		existing.Component = tf.Component
	}
	return context.WithValue(ctx, traceCtxKey{}, existing)
}

// TraceFromContext extracts correlation fields from a context.
func TraceFromContext(ctx context.Context) TraceFields {
	if ctx == nil {
		return TraceFields{}
	}
	if v, ok := ctx.Value(traceCtxKey{}).(TraceFields); ok {
		return v
	}
	return TraceFields{}
}

// Options configures LoggerManager.
type Options struct {
	LogPath    string
	Level      string
	MaxBytes   int64
	MaxBackups int
	TeeWriter  io.Writer // Optional extra writer (e.g. os.Stderr during dev)
}

// LogEntry represents a parsed structured log line returned to the desktop Log Viewer.
type LogEntry struct {
	Time      string         `json:"time"`
	Level     string         `json:"level"`
	Msg       string         `json:"msg"`
	Component string         `json:"component,omitempty"`
	SessionID string         `json:"session_id,omitempty"`
	RunID     string         `json:"run_id,omitempty"`
	TraceID   string         `json:"trace_id,omitempty"`
	JobID     string         `json:"job_id,omitempty"`
	Extra     map[string]any `json:"extra,omitempty"`
}

// LogFilter filters recent log entries for in-app troubleshooting.
type LogFilter struct {
	Level     string `json:"level,omitempty"`
	Component string `json:"component,omitempty"`
	SessionID string `json:"session_id,omitempty"`
	Query     string `json:"query,omitempty"`
	Limit     int    `json:"limit,omitempty"`
}

// DiagnosticsInfo carries metadata bundled into owl-diagnostics.zip.
type DiagnosticsInfo struct {
	AppName        string `json:"app_name"`
	AppVersion     string `json:"app_version"`
	RedactedConfig any    `json:"redacted_config"`
	DBHealth       any    `json:"db_health"`
}

// Manager owns Owl's structured rotating logger with real-time level switching
// and diagnostics export.
type Manager struct {
	rotator  *RotatingFileWriter
	levelVar *slog.LevelVar
	logger   *slog.Logger
}

// NewManager initializes structured JSON logging with redaction and dynamic level control.
func NewManager(opts Options) (*Manager, error) {
	if opts.LogPath == "" {
		return nil, fmt.Errorf("log path must not be empty")
	}
	rotator, err := NewRotatingFileWriter(opts.LogPath, opts.MaxBytes, opts.MaxBackups)
	if err != nil {
		return nil, err
	}

	lv := &slog.LevelVar{}
	lv.Set(parseLevel(opts.Level))

	var sink io.Writer = rotator
	if opts.TeeWriter != nil {
		sink = io.MultiWriter(rotator, opts.TeeWriter)
	}

	jsonHandler := slog.NewJSONHandler(sink, &slog.HandlerOptions{
		Level: lv,
	})
	redacted := NewRedactingHandler(jsonHandler)

	return &Manager{
		rotator:  rotator,
		levelVar: lv,
		logger:   slog.New(redacted),
	}, nil
}

// Logger returns the root slog.Logger.
func (m *Manager) Logger() *slog.Logger { return m.logger }

// ForContext returns a logger enriched with correlation IDs carried in ctx.
func (m *Manager) ForContext(ctx context.Context, component string) *slog.Logger {
	tf := TraceFromContext(ctx)
	var attrs []any
	if component != "" {
		attrs = append(attrs, slog.String("component", component))
	} else if tf.Component != "" {
		attrs = append(attrs, slog.String("component", tf.Component))
	}
	if tf.TraceID != "" {
		attrs = append(attrs, slog.String("trace_id", tf.TraceID))
	}
	if tf.SessionID != "" {
		attrs = append(attrs, slog.String("session_id", tf.SessionID))
	}
	if tf.RunID != "" {
		attrs = append(attrs, slog.String("run_id", tf.RunID))
	}
	if tf.JobID != "" {
		attrs = append(attrs, slog.String("job_id", tf.JobID))
	}
	if len(attrs) == 0 {
		return m.logger
	}
	return m.logger.With(attrs...)
}

// SetLevel updates the active log level immediately without restarting Owl.
func (m *Manager) SetLevel(level string) {
	m.levelVar.Set(parseLevel(level))
}

// Level returns the active log level name.
func (m *Manager) Level() string {
	return strings.ToLower(m.levelVar.Level().String())
}

// Close flushes and closes the underlying rotating file writer.
func (m *Manager) Close() error {
	return m.rotator.Close()
}

// ReadRecentLogs scans the active log file and returns the newest matching entries
// in reverse-chronological order (newest first).
func (m *Manager) ReadRecentLogs(filter LogFilter) ([]LogEntry, error) {
	_ = m.rotator.Sync()

	f, err := os.Open(m.rotator.Path())
	if os.IsNotExist(err) {
		return []LogEntry{}, nil
	}
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	limit := filter.Limit
	if limit <= 0 {
		limit = 200
	}
	minLevel := slog.Level(-999)
	if filter.Level != "" {
		minLevel = parseLevel(filter.Level)
	}
	queryLower := strings.ToLower(strings.TrimSpace(filter.Query))

	var matched []LogEntry
	scanner := bufio.NewScanner(f)
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		var raw map[string]any
		if err := json.Unmarshal([]byte(line), &raw); err != nil {
			continue
		}

		entry := LogEntry{
			Time:      asString(raw["time"]),
			Level:     strings.ToLower(asString(raw["level"])),
			Msg:       asString(raw["msg"]),
			Component: asString(raw["component"]),
			SessionID: asString(raw["session_id"]),
			RunID:     asString(raw["run_id"]),
			TraceID:   asString(raw["trace_id"]),
			JobID:     asString(raw["job_id"]),
		}
		if filter.Level != "" && parseLevel(entry.Level) < minLevel {
			continue
		}
		if filter.Component != "" && entry.Component != filter.Component {
			continue
		}
		if filter.SessionID != "" && entry.SessionID != filter.SessionID {
			continue
		}
		if queryLower != "" && !strings.Contains(strings.ToLower(line), queryLower) {
			continue
		}

		extra := map[string]any{}
		for k, v := range raw {
			switch k {
			case "time", "level", "msg", "component", "session_id", "run_id", "trace_id", "job_id":
			default:
				extra[k] = v
			}
		}
		if len(extra) > 0 {
			entry.Extra = extra
		}
		matched = append(matched, entry)
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	if len(matched) > limit {
		matched = matched[len(matched)-limit:]
	}
	for i, j := 0, len(matched)-1; i < j; i, j = i+1, j-1 {
		matched[i], matched[j] = matched[j], matched[i]
	}
	return matched, nil
}

// ExportDiagnosticsZip writes a sanitized diagnostic bundle containing environment
// telemetry, redacted configuration, SQLite health, and recent rotated logs.
func (m *Manager) ExportDiagnosticsZip(destPath string, info DiagnosticsInfo) error {
	_ = m.rotator.Sync()

	if err := os.MkdirAll(filepath.Dir(destPath), 0o700); err != nil {
		return fmt.Errorf("create diagnostics dir: %w", err)
	}
	outFile, err := os.OpenFile(destPath, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return fmt.Errorf("create diagnostics zip: %w", err)
	}
	zw := zip.NewWriter(outFile)

	// 1. env.json
	envPayload := map[string]any{
		"exported_at": time.Now().UTC().Format(time.RFC3339),
		"app_name":    info.AppName,
		"app_version": info.AppVersion,
		"os":          runtime.GOOS,
		"arch":        runtime.GOARCH,
		"go_version":  runtime.Version(),
		"log_level":   m.Level(),
		"db_health":   info.DBHealth,
	}
	if err := writeZipJSON(zw, "env.json", envPayload); err != nil {
		_ = zw.Close()
		_ = outFile.Close()
		return err
	}

	// 2. config_redacted.json
	if info.RedactedConfig != nil {
		rawCfg, err := json.MarshalIndent(info.RedactedConfig, "", "  ")
		if err != nil {
			_ = zw.Close()
			_ = outFile.Close()
			return err
		}
		// Defense-in-depth scrub on serialized config text.
		if err := writeZipBytes(zw, "config_redacted.json", []byte(RedactString(string(rawCfg)))); err != nil {
			_ = zw.Close()
			_ = outFile.Close()
			return err
		}
	}

	// 3. Active log file + up to 5 newest gzip archives.
	logDir := filepath.Dir(m.rotator.Path())
	logBase := filepath.Base(m.rotator.Path())
	if err := copyFileToZip(zw, m.rotator.Path(), filepath.ToSlash(filepath.Join("logs", logBase))); err != nil && !os.IsNotExist(err) {
		_ = zw.Close()
		_ = outFile.Close()
		return err
	}

	entries, _ := os.ReadDir(logDir)
	var archives []string
	prefix := logBase + "."
	for _, e := range entries {
		if !e.IsDir() && strings.HasPrefix(e.Name(), prefix) && strings.HasSuffix(e.Name(), ".gz") {
			archives = append(archives, e.Name())
		}
	}
	sort.Strings(archives)
	if len(archives) > 5 {
		archives = archives[len(archives)-5:]
	}
	for _, name := range archives {
		_ = copyFileToZip(zw, filepath.Join(logDir, name), filepath.ToSlash(filepath.Join("logs", name)))
	}

	if err := zw.Close(); err != nil {
		_ = outFile.Close()
		return err
	}
	return outFile.Close()
}

func parseLevel(s string) slog.Level {
	switch strings.ToLower(strings.TrimSpace(s)) {
	case "debug":
		return slog.LevelDebug
	case "warn", "warning":
		return slog.LevelWarn
	case "error":
		return slog.LevelError
	default:
		return slog.LevelInfo
	}
}

func asString(v any) string {
	if v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return s
	}
	return fmt.Sprint(v)
}

func writeZipJSON(zw *zip.Writer, name string, payload any) error {
	raw, err := json.MarshalIndent(payload, "", "  ")
	if err != nil {
		return err
	}
	return writeZipBytes(zw, name, raw)
}

func writeZipBytes(zw *zip.Writer, name string, data []byte) error {
	w, err := zw.Create(name)
	if err != nil {
		return err
	}
	_, err = w.Write(data)
	return err
}

func copyFileToZip(zw *zip.Writer, srcPath, zipPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	defer func() { _ = f.Close() }()

	w, err := zw.Create(zipPath)
	if err != nil {
		return err
	}
	_, err = io.Copy(w, f)
	return err
}
