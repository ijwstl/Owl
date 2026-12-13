package logging

import (
	"context"
	"log/slog"
	"regexp"
	"strings"
)

const redactedToken = "***REDACTED***"

var (
	sensitiveKeyFragments = []string{
		"authorization",
		"api_key",
		"apikey",
		"access_token",
		"refresh_token",
		"password",
		"passwd",
		"secret",
		"credential",
		"cookie",
		"token",
	}

	secretValuePatterns = []*regexp.Regexp{
		regexp.MustCompile(`(?i)Bearer\s+[A-Za-z0-9._\-+/=]{8,}`),
		regexp.MustCompile(`\bsk-[A-Za-z0-9_\-]{8,}\b`),
		regexp.MustCompile(`\bgh[pousr]_[A-Za-z0-9]{16,}\b`),
		regexp.MustCompile(`\bxox[baprs]-[A-Za-z0-9\-]{10,}\b`),
	}
)

// RedactString scrubs known credential patterns from arbitrary log strings.
func RedactString(s string) string {
	out := s
	for _, pat := range secretValuePatterns {
		out = pat.ReplaceAllString(out, redactedToken)
	}
	return out
}

func isSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	// Allow harmless token-count telemetry fields like prompt_tokens / output_tokens / max_tokens.
	if strings.HasSuffix(lower, "_tokens") || lower == "tokens" || strings.Contains(lower, "token_budget") {
		return false
	}
	for _, frag := range sensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func redactAttr(a slog.Attr) slog.Attr {
	if isSensitiveKey(a.Key) {
		return slog.String(a.Key, redactedToken)
	}
	switch a.Value.Kind() {
	case slog.KindString:
		return slog.String(a.Key, RedactString(a.Value.String()))
	case slog.KindGroup:
		group := a.Value.Group()
		cleaned := make([]any, 0, len(group))
		for _, sub := range group {
			cleaned = append(cleaned, redactAttr(sub))
		}
		return slog.Group(a.Key, cleaned...)
	default:
		return a
	}
}

// RedactingHandler wraps any slog.Handler to guarantee secrets are scrubbed from
// every attribute and message before hitting disk or UI viewers.
type RedactingHandler struct {
	inner slog.Handler
}

func NewRedactingHandler(inner slog.Handler) *RedactingHandler {
	return &RedactingHandler{inner: inner}
}

func (h *RedactingHandler) Enabled(ctx context.Context, level slog.Level) bool {
	return h.inner.Enabled(ctx, level)
}

func (h *RedactingHandler) Handle(ctx context.Context, rec slog.Record) error {
	clean := slog.NewRecord(rec.Time, rec.Level, RedactString(rec.Message), rec.PC)
	rec.Attrs(func(a slog.Attr) bool {
		clean.AddAttrs(redactAttr(a))
		return true
	})
	return h.inner.Handle(ctx, clean)
}

func (h *RedactingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	cleaned := make([]slog.Attr, len(attrs))
	for i, a := range attrs {
		cleaned[i] = redactAttr(a)
	}
	return &RedactingHandler{inner: h.inner.WithAttrs(cleaned)}
}

func (h *RedactingHandler) WithGroup(name string) slog.Handler {
	return &RedactingHandler{inner: h.inner.WithGroup(name)}
}
