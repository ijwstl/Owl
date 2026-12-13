package hook

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	// AuditHookName is the canonical name of the built-in AuditLifecycleHook.
	AuditHookName = "audit"

	// AuditHookPriority places AuditLifecycleHook late in the pipeline so DLP/policy
	// hooks with lower priority numbers run first.
	AuditHookPriority = 1000

	defaultMaxPreviewRunes = 512
	redactedValue          = "***REDACTED***"
)

var (
	auditSensitiveKeyFragments = []string{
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

	inlineSecretPattern = regexp.MustCompile(
		`(?i)\b(api[_-]?key|access[_-]?token|refresh[_-]?token|password|passwd|secret|authorization|cookie)\b(\s*[:=]\s*)(?:"[^"]*"|'[^']*'|[^\s,;]+)`)
)

type auditMetaCtxKey struct{}

// AuditMeta carries optional audit attribution metadata via context.Context.
type AuditMeta struct {
	Actor      string
	Source     string
	SessionID  string
	RunID      string
	ProviderID string
	Model      string
}

// WithAuditMeta attaches audit metadata onto ctx without overwriting non-empty existing fields
// unless provided in meta.
func WithAuditMeta(ctx context.Context, meta AuditMeta) context.Context {
	existing := AuditMetaFromContext(ctx)
	if meta.Actor != "" {
		existing.Actor = meta.Actor
	}
	if meta.Source != "" {
		existing.Source = meta.Source
	}
	if meta.SessionID != "" {
		existing.SessionID = meta.SessionID
	}
	if meta.RunID != "" {
		existing.RunID = meta.RunID
	}
	if meta.ProviderID != "" {
		existing.ProviderID = meta.ProviderID
	}
	if meta.Model != "" {
		existing.Model = meta.Model
	}
	return context.WithValue(ctx, auditMetaCtxKey{}, existing)
}

// AuditMetaFromContext extracts AuditMeta from ctx.
func AuditMetaFromContext(ctx context.Context) AuditMeta {
	if ctx == nil {
		return AuditMeta{}
	}
	if v, ok := ctx.Value(auditMetaCtxKey{}).(AuditMeta); ok {
		return v
	}
	return AuditMeta{}
}

// AuditOption configures an AuditLifecycleHook.
type AuditOption func(*AuditLifecycleHook)

// WithAuditActor sets the default actor field on emitted AuditEvents.
func WithAuditActor(actor string) AuditOption {
	return func(h *AuditLifecycleHook) {
		if strings.TrimSpace(actor) != "" {
			h.actor = strings.TrimSpace(actor)
		}
	}
}

// WithAuditSource sets the default source field on emitted AuditEvents (e.g. "agent" or "plugin:<id>").
func WithAuditSource(source string) AuditOption {
	return func(h *AuditLifecycleHook) {
		if strings.TrimSpace(source) != "" {
			h.source = strings.TrimSpace(source)
		}
	}
}

// WithMaxPreviewRunes overrides the maximum rune length of sanitized text previews.
func WithMaxPreviewRunes(n int) AuditOption {
	return func(h *AuditLifecycleHook) {
		if n > 0 {
			h.maxPreviewRunes = n
		}
	}
}

// AuditLifecycleHook implements sdk.LifecycleHook (Priority 1000) to record sanitized,
// size-bounded summary events for llm.chat and tool.exec into an sdk.AuditSink.
type AuditLifecycleHook struct {
	sink            sdk.AuditSink
	actor           string
	source          string
	maxPreviewRunes int
}

var _ sdk.LifecycleHook = (*AuditLifecycleHook)(nil)

// NewAuditLifecycleHook creates an AuditLifecycleHook backed by sink.
func NewAuditLifecycleHook(sink sdk.AuditSink, opts ...AuditOption) *AuditLifecycleHook {
	h := &AuditLifecycleHook{
		sink:            sink,
		actor:           "local",
		source:          "agent",
		maxPreviewRunes: defaultMaxPreviewRunes,
	}
	for _, opt := range opts {
		if opt != nil {
			opt(h)
		}
	}
	return h
}

func (h *AuditLifecycleHook) Name() string  { return AuditHookName }
func (h *AuditLifecycleHook) Priority() int { return AuditHookPriority }

func (h *AuditLifecycleHook) OnBeforeLLMCall(ctx context.Context, req *sdk.ChatRequest) error {
	if h.sink == nil {
		return nil
	}
	meta := AuditMetaFromContext(ctx)
	trace := logging.TraceFromContext(ctx)

	sessionID := firstNonEmpty(meta.SessionID, trace.SessionID)
	runID := firstNonEmpty(meta.RunID, trace.RunID)
	providerID := meta.ProviderID
	model := meta.Model
	msgCount := 0
	toolCount := 0
	maxTokens := 0

	if req != nil {
		sessionID = firstNonEmpty(req.SessionID, sessionID)
		runID = firstNonEmpty(req.RunID, runID)
		providerID = firstNonEmpty(req.ProviderID, providerID)
		model = firstNonEmpty(req.Model, model)
		msgCount = len(req.Messages)
		toolCount = len(req.Tools)
		maxTokens = req.MaxTokens
	}

	summary := struct {
		Phase        string `json:"phase"`
		ProviderID   string `json:"provider_id,omitempty"`
		Model        string `json:"model,omitempty"`
		RunID        string `json:"run_id,omitempty"`
		MessageCount int    `json:"message_count"`
		ToolCount    int    `json:"tool_count"`
		MaxTokens    int    `json:"max_tokens,omitempty"`
	}{
		Phase:        "before",
		ProviderID:   providerID,
		Model:        model,
		RunID:        runID,
		MessageCount: msgCount,
		ToolCount:    toolCount,
		MaxTokens:    maxTokens,
	}

	return h.emit(ctx, meta, sessionID, "llm.chat", "allow", summary)
}

func (h *AuditLifecycleHook) OnAfterLLMCall(ctx context.Context, resp *sdk.ChatResponse) error {
	if h.sink == nil {
		return nil
	}
	meta := AuditMetaFromContext(ctx)
	trace := logging.TraceFromContext(ctx)

	sessionID := firstNonEmpty(meta.SessionID, trace.SessionID)
	runID := firstNonEmpty(meta.RunID, trace.RunID)

	summary := struct {
		Phase          string `json:"phase"`
		ProviderID     string `json:"provider_id,omitempty"`
		Model          string `json:"model,omitempty"`
		RunID          string `json:"run_id,omitempty"`
		FinishReason   string `json:"finish_reason,omitempty"`
		PromptTokens   int    `json:"prompt_tokens"`
		OutputTokens   int    `json:"output_tokens"`
		ToolCallCount  int    `json:"tool_call_count"`
		ContentLength  int    `json:"content_length"`
		ContentPreview string `json:"content_preview,omitempty"`
	}{
		Phase:      "after",
		ProviderID: meta.ProviderID,
		Model:      meta.Model,
		RunID:      runID,
	}

	if resp != nil {
		summary.FinishReason = resp.FinishReason
		summary.PromptTokens = resp.PromptTokens
		summary.OutputTokens = resp.OutputTokens
		summary.ToolCallCount = len(resp.ToolCalls)
		summary.ContentLength = len(resp.Content)
		summary.ContentPreview = h.sanitizeText(resp.Content)
	}

	return h.emit(ctx, meta, sessionID, "llm.chat", "allow", summary)
}

func (h *AuditLifecycleHook) OnBeforeToolCall(ctx context.Context, call *sdk.ToolCall) error {
	if h.sink == nil {
		return nil
	}
	meta := AuditMetaFromContext(ctx)
	trace := logging.TraceFromContext(ctx)
	sessionID := firstNonEmpty(meta.SessionID, trace.SessionID)
	runID := firstNonEmpty(meta.RunID, trace.RunID)

	summary := struct {
		Phase       string `json:"phase"`
		RunID       string `json:"run_id,omitempty"`
		ToolCallID  string `json:"tool_call_id,omitempty"`
		ToolName    string `json:"tool_name,omitempty"`
		ArgsLength  int    `json:"args_length"`
		ArgsPreview string `json:"args_preview,omitempty"`
	}{
		Phase: "before",
		RunID: runID,
	}

	if call != nil {
		summary.ToolCallID = call.ID
		summary.ToolName = call.Name
		summary.ArgsLength = len(call.Arguments)
		summary.ArgsPreview = h.sanitizeJSONPayload(call.Arguments)
	}

	return h.emit(ctx, meta, sessionID, "tool.exec", "allow", summary)
}

func (h *AuditLifecycleHook) OnAfterToolCall(ctx context.Context, result *sdk.ToolResult) error {
	if h.sink == nil {
		return nil
	}
	meta := AuditMetaFromContext(ctx)
	trace := logging.TraceFromContext(ctx)
	sessionID := firstNonEmpty(meta.SessionID, trace.SessionID)
	runID := firstNonEmpty(meta.RunID, trace.RunID)

	decision := "allow"
	summary := struct {
		Phase          string `json:"phase"`
		RunID          string `json:"run_id,omitempty"`
		ToolCallID     string `json:"tool_call_id,omitempty"`
		ToolName       string `json:"tool_name,omitempty"`
		IsError        bool   `json:"is_error"`
		JobID          string `json:"job_id,omitempty"`
		ContentLength  int    `json:"content_length"`
		ContentPreview string `json:"content_preview,omitempty"`
	}{
		Phase: "after",
		RunID: runID,
	}

	if result != nil {
		summary.ToolCallID = result.ToolCallID
		summary.ToolName = result.ToolName
		summary.IsError = result.IsError
		summary.JobID = result.JobID
		summary.ContentLength = len(result.Content)
		summary.ContentPreview = h.sanitizeText(result.Content)
		if result.IsError {
			decision = "error"
		}
	}

	return h.emit(ctx, meta, sessionID, "tool.exec", decision, summary)
}

func (h *AuditLifecycleHook) emit(ctx context.Context, meta AuditMeta, sessionID, action, decision string, summary any) error {
	raw, err := json.Marshal(summary)
	if err != nil {
		return fmt.Errorf("marshal audit summary for %s: %w", action, err)
	}

	evt := sdk.AuditEvent{
		ID:             storage.NewID(),
		Actor:          firstNonEmpty(meta.Actor, h.actor),
		Source:         firstNonEmpty(meta.Source, h.source),
		SessionID:      sessionID,
		Action:         action,
		Decision:       decision,
		PayloadSummary: json.RawMessage(raw),
		CreatedAt:      time.Now().UnixMilli(),
	}
	if err := h.sink.Record(ctx, evt); err != nil {
		return fmt.Errorf("record audit event %s: %w", action, err)
	}
	return nil
}

func (h *AuditLifecycleHook) sanitizeJSONPayload(raw json.RawMessage) string {
	trimmed := strings.TrimSpace(string(raw))
	if trimmed == "" {
		return ""
	}
	var parsed any
	if err := json.Unmarshal([]byte(trimmed), &parsed); err != nil {
		return h.sanitizeText(trimmed)
	}
	scrubbed := scrubAny(parsed)
	encoded, err := json.Marshal(scrubbed)
	if err != nil {
		return h.sanitizeText(trimmed)
	}
	return truncateRunes(string(encoded), h.maxPreviewRunes)
}

func (h *AuditLifecycleHook) sanitizeText(s string) string {
	if s == "" {
		return ""
	}
	clean := scrubText(s)
	return truncateRunes(clean, h.maxPreviewRunes)
}

func scrubAny(v any) any {
	switch val := v.(type) {
	case map[string]any:
		out := make(map[string]any, len(val))
		for k, sub := range val {
			if isAuditSensitiveKey(k) {
				out[k] = redactedValue
				continue
			}
			out[k] = scrubAny(sub)
		}
		return out
	case []any:
		out := make([]any, len(val))
		for i, item := range val {
			out[i] = scrubAny(item)
		}
		return out
	case string:
		return scrubText(val)
	default:
		return val
	}
}

func scrubText(s string) string {
	out := logging.RedactString(s)
	out = inlineSecretPattern.ReplaceAllString(out, `${1}${2}`+redactedValue)
	return out
}

func isAuditSensitiveKey(key string) bool {
	lower := strings.ToLower(strings.TrimSpace(key))
	if lower == "" {
		return false
	}
	if strings.HasSuffix(lower, "_tokens") || lower == "tokens" || strings.Contains(lower, "token_budget") {
		return false
	}
	for _, frag := range auditSensitiveKeyFragments {
		if strings.Contains(lower, frag) {
			return true
		}
	}
	return false
}

func truncateRunes(s string, maxRunes int) string {
	if maxRunes <= 0 || utf8.RuneCountInString(s) <= maxRunes {
		return s
	}
	runes := []rune(s)
	if maxRunes <= 3 {
		return string(runes[:maxRunes])
	}
	return string(runes[:maxRunes-3]) + "..."
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}
