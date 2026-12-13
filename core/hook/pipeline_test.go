package hook

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

type stubHook struct {
	name         string
	priority     int
	onBeforeLLM  func(ctx context.Context, req *sdk.ChatRequest) error
	onAfterLLM   func(ctx context.Context, resp *sdk.ChatResponse) error
	onBeforeTool func(ctx context.Context, call *sdk.ToolCall) error
	onAfterTool  func(ctx context.Context, result *sdk.ToolResult) error
}

func (s *stubHook) Name() string  { return s.name }
func (s *stubHook) Priority() int { return s.priority }

func (s *stubHook) OnBeforeLLMCall(ctx context.Context, req *sdk.ChatRequest) error {
	if s.onBeforeLLM != nil {
		return s.onBeforeLLM(ctx, req)
	}
	return nil
}

func (s *stubHook) OnAfterLLMCall(ctx context.Context, resp *sdk.ChatResponse) error {
	if s.onAfterLLM != nil {
		return s.onAfterLLM(ctx, resp)
	}
	return nil
}

func (s *stubHook) OnBeforeToolCall(ctx context.Context, call *sdk.ToolCall) error {
	if s.onBeforeTool != nil {
		return s.onBeforeTool(ctx, call)
	}
	return nil
}

func (s *stubHook) OnAfterToolCall(ctx context.Context, result *sdk.ToolResult) error {
	if s.onAfterTool != nil {
		return s.onAfterTool(ctx, result)
	}
	return nil
}

type mockAuditSink struct {
	mu     sync.Mutex
	events []sdk.AuditEvent
	err    error
}

func (m *mockAuditSink) Record(_ context.Context, event sdk.AuditEvent) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.err != nil {
		return m.err
	}
	m.events = append(m.events, event)
	return nil
}

func (m *mockAuditSink) Events() []sdk.AuditEvent {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := make([]sdk.AuditEvent, len(m.events))
	copy(out, m.events)
	return out
}

func TestPipelinePriorityAndTieBreakOrder(t *testing.T) {
	var order []string
	makeHook := func(name string, prio int) sdk.LifecycleHook {
		return &stubHook{
			name:     name,
			priority: prio,
			onBeforeLLM: func(_ context.Context, _ *sdk.ChatRequest) error {
				order = append(order, fmt.Sprintf("%d:%s", prio, name))
				return nil
			},
		}
	}

	p := NewPipeline()
	p.Register(makeHook("zeta", 50))
	p.Register(makeHook("beta", 10))
	p.Register(makeHook("alpha", 10))
	p.Register(makeHook("first", -5))
	p.Register(makeHook("last", 1000))

	if err := p.BeforeLLMCall(context.Background(), &sdk.ChatRequest{}); err != nil {
		t.Fatalf("BeforeLLMCall failed: %v", err)
	}

	want := []string{"-5:first", "10:alpha", "10:beta", "50:zeta", "1000:last"}
	if strings.Join(order, ",") != strings.Join(want, ",") {
		t.Fatalf("unexpected execution order: got %v, want %v", order, want)
	}
}

func TestPipelineDisposeFuncRemoval(t *testing.T) {
	var order []string
	record := func(name string, prio int) sdk.LifecycleHook {
		return &stubHook{
			name:     name,
			priority: prio,
			onBeforeTool: func(_ context.Context, _ *sdk.ToolCall) error {
				order = append(order, name)
				return nil
			},
		}
	}

	p := NewPipeline()
	disposeA := p.Register(record("a", 1))
	disposeB := p.Register(record("b", 2))
	_ = p.Register(record("c", 3))

	if err := p.BeforeToolCall(context.Background(), &sdk.ToolCall{Name: "fs_read"}); err != nil {
		t.Fatalf("BeforeToolCall failed: %v", err)
	}
	if strings.Join(order, ",") != "a,b,c" {
		t.Fatalf("expected a,b,c got %v", order)
	}

	// Dispose B twice (idempotent check).
	if err := disposeB(); err != nil {
		t.Fatalf("disposeB failed: %v", err)
	}
	if err := disposeB(); err != nil {
		t.Fatalf("second disposeB failed: %v", err)
	}

	order = nil
	if err := p.BeforeToolCall(context.Background(), &sdk.ToolCall{Name: "fs_read"}); err != nil {
		t.Fatalf("BeforeToolCall after disposeB failed: %v", err)
	}
	if strings.Join(order, ",") != "a,c" {
		t.Fatalf("expected a,c got %v", order)
	}

	if err := disposeA(); err != nil {
		t.Fatalf("disposeA failed: %v", err)
	}
	order = nil
	if err := p.BeforeToolCall(context.Background(), &sdk.ToolCall{Name: "fs_read"}); err != nil {
		t.Fatalf("BeforeToolCall after disposeA failed: %v", err)
	}
	if strings.Join(order, ",") != "c" {
		t.Fatalf("expected c got %v", order)
	}

	// Registering nil returns safe no-op dispose.
	if err := p.Register(nil)(); err != nil {
		t.Fatalf("nil hook dispose failed: %v", err)
	}
}

func TestPipelineShortCircuitOnBlockedByHook(t *testing.T) {
	p := NewPipeline()
	downstreamCalled := false

	p.Register(&stubHook{
		name:     "dlp-guard",
		priority: 10,
		onBeforeLLM: func(_ context.Context, _ *sdk.ChatRequest) error {
			return fmt.Errorf("secret detected in prompt: %w", sdk.ErrBlockedByHook)
		},
		onAfterLLM: func(_ context.Context, _ *sdk.ChatResponse) error {
			return sdk.ErrBlockedByHook
		},
		onBeforeTool: func(_ context.Context, _ *sdk.ToolCall) error {
			return fmt.Errorf("forbidden command: %w", sdk.ErrBlockedByHook)
		},
		onAfterTool: func(_ context.Context, _ *sdk.ToolResult) error {
			return sdk.ErrBlockedByHook
		},
	})

	p.Register(&stubHook{
		name:     "downstream",
		priority: 100,
		onBeforeLLM: func(_ context.Context, _ *sdk.ChatRequest) error {
			downstreamCalled = true
			return nil
		},
		onAfterLLM: func(_ context.Context, _ *sdk.ChatResponse) error {
			downstreamCalled = true
			return nil
		},
		onBeforeTool: func(_ context.Context, _ *sdk.ToolCall) error {
			downstreamCalled = true
			return nil
		},
		onAfterTool: func(_ context.Context, _ *sdk.ToolResult) error {
			downstreamCalled = true
			return nil
		},
	})

	ctx := context.Background()

	if err := p.BeforeLLMCall(ctx, &sdk.ChatRequest{}); !errors.Is(err, sdk.ErrBlockedByHook) {
		t.Fatalf("BeforeLLMCall expected ErrBlockedByHook, got %v", err)
	}
	if err := p.AfterLLMCall(ctx, &sdk.ChatResponse{}); !errors.Is(err, sdk.ErrBlockedByHook) {
		t.Fatalf("AfterLLMCall expected ErrBlockedByHook, got %v", err)
	}
	if err := p.BeforeToolCall(ctx, &sdk.ToolCall{}); !errors.Is(err, sdk.ErrBlockedByHook) {
		t.Fatalf("BeforeToolCall expected ErrBlockedByHook, got %v", err)
	}
	if err := p.AfterToolCall(ctx, &sdk.ToolResult{}); !errors.Is(err, sdk.ErrBlockedByHook) {
		t.Fatalf("AfterToolCall expected ErrBlockedByHook, got %v", err)
	}

	if downstreamCalled {
		t.Fatalf("expected downstream hook to be skipped when earlier hook returns error")
	}
}

func TestPipelineConcurrentRegisterDisposeAndExecute(t *testing.T) {
	p := NewPipeline()
	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)
		go func(id int) {
			defer wg.Done()
			for j := 0; j < 25; j++ {
				dispose := p.Register(&stubHook{
					name:     fmt.Sprintf("worker-%d-%d", id, j),
					priority: j % 5,
				})
				_ = p.BeforeLLMCall(context.Background(), &sdk.ChatRequest{})
				_ = dispose()
			}
		}(i)
	}
	wg.Wait()

	if got := len(p.Hooks()); got != 0 {
		t.Fatalf("expected all temporary hooks disposed, got %d remaining", got)
	}
}

func TestAuditLifecycleHookRecordsSanitizedEvents(t *testing.T) {
	sink := &mockAuditSink{}
	auditHook := NewAuditLifecycleHook(sink, WithMaxPreviewRunes(64))

	if auditHook.Priority() != 1000 {
		t.Fatalf("expected AuditLifecycleHook priority 1000, got %d", auditHook.Priority())
	}

	p := NewPipeline(auditHook)

	ctx := logging.WithTrace(context.Background(), logging.TraceFields{
		SessionID: "sess-123",
		RunID:     "run-456",
	})
	ctx = WithAuditMeta(ctx, AuditMeta{
		ProviderID: "openai",
		Model:      "gpt-4o",
	})

	// 1. BeforeLLMCall — must record model & counts and NOT leak ExtraHeader secrets.
	req := &sdk.ChatRequest{
		SessionID:  "sess-123",
		RunID:      "run-456",
		ProviderID: "openai",
		Model:      "gpt-4o",
		Messages:   []sdk.ChatMessage{{Role: "user", Content: "my key is sk-supersecret1234567890"}},
		Tools:      []sdk.ToolSchema{{Name: "fs_read"}},
		MaxTokens:  2048,
		ExtraHeader: map[string]string{
			"Authorization": "Bearer top-secret-bearer-token-9999",
		},
	}
	if err := p.BeforeLLMCall(ctx, req); err != nil {
		t.Fatalf("BeforeLLMCall failed: %v", err)
	}

	// 2. AfterLLMCall — must record token counts, redact secrets, and truncate long output safely.
	longCJK := strings.Repeat("中文日志测试", 40)
	resp := &sdk.ChatResponse{
		Content:      "Here is token sk-abcdef1234567890 and " + longCJK,
		FinishReason: "stop",
		PromptTokens: 150,
		OutputTokens: 75,
	}
	if err := p.AfterLLMCall(ctx, resp); err != nil {
		t.Fatalf("AfterLLMCall failed: %v", err)
	}

	// 3. BeforeToolCall — must record tool name, redact JSON secret keys, and truncate large args.
	call := &sdk.ToolCall{
		ID:   "call-1",
		Name: "http_fetch",
		Arguments: json.RawMessage(fmt.Sprintf(
			`{"url":"https://example.com","api_key":"sk-live-secret-987654321","password":"hunter2","body":"%s"}`,
			strings.Repeat("A", 500),
		)),
	}
	if err := p.BeforeToolCall(ctx, call); err != nil {
		t.Fatalf("BeforeToolCall failed: %v", err)
	}

	// 4. AfterToolCall (error status) — must set decision="error", redact Bearer token, truncate.
	res := &sdk.ToolResult{
		ToolCallID: "call-1",
		ToolName:   "http_fetch",
		IsError:    true,
		Content:    "upstream failed with Authorization: Bearer verysecretbearertoken12345 " + strings.Repeat("Z", 400),
	}
	if err := p.AfterToolCall(ctx, res); err != nil {
		t.Fatalf("AfterToolCall failed: %v", err)
	}

	// 5. AfterToolCall (success status) — must set decision="allow".
	okRes := &sdk.ToolResult{
		ToolCallID: "call-2",
		ToolName:   "fs_read",
		IsError:    false,
		Content:    "file contents ok",
	}
	if err := p.AfterToolCall(ctx, okRes); err != nil {
		t.Fatalf("AfterToolCall (ok) failed: %v", err)
	}

	events := sink.Events()
	if len(events) != 5 {
		t.Fatalf("expected 5 audit events, got %d", len(events))
	}

	// Verify event 0: llm.chat before
	e0 := events[0]
	if e0.Action != "llm.chat" || e0.Decision != "allow" || e0.SessionID != "sess-123" || e0.Source != "agent" {
		t.Fatalf("unexpected llm before event: %+v", e0)
	}
	if strings.Contains(string(e0.PayloadSummary), "top-secret-bearer-token") || strings.Contains(string(e0.PayloadSummary), "sk-supersecret") {
		t.Fatalf("secret leaked in llm before summary: %s", string(e0.PayloadSummary))
	}
	var s0 map[string]any
	if err := json.Unmarshal(e0.PayloadSummary, &s0); err != nil {
		t.Fatalf("unmarshal s0: %v", err)
	}
	if s0["phase"] != "before" || s0["model"] != "gpt-4o" || int(s0["message_count"].(float64)) != 1 {
		t.Fatalf("unexpected llm before summary: %+v", s0)
	}

	// Verify event 1: llm.chat after
	e1 := events[1]
	if e1.Action != "llm.chat" || e1.Decision != "allow" {
		t.Fatalf("unexpected llm after event: %+v", e1)
	}
	if strings.Contains(string(e1.PayloadSummary), "sk-abcdef1234567890") {
		t.Fatalf("secret leaked in llm after summary: %s", string(e1.PayloadSummary))
	}
	var s1 map[string]any
	if err := json.Unmarshal(e1.PayloadSummary, &s1); err != nil {
		t.Fatalf("unmarshal s1: %v", err)
	}
	if int(s1["prompt_tokens"].(float64)) != 150 || int(s1["output_tokens"].(float64)) != 75 || s1["model"] != "gpt-4o" {
		t.Fatalf("unexpected llm after summary: %+v", s1)
	}
	preview1 := s1["content_preview"].(string)
	if !utf8.ValidString(preview1) || utf8.RuneCountInString(preview1) > 64 || !strings.HasSuffix(preview1, "...") {
		t.Fatalf("expected valid truncated preview <= 64 runes, got %q (runes=%d)", preview1, utf8.RuneCountInString(preview1))
	}

	// Verify event 2: tool.exec before
	e2 := events[2]
	if e2.Action != "tool.exec" || e2.Decision != "allow" {
		t.Fatalf("unexpected tool before event: %+v", e2)
	}
	raw2 := string(e2.PayloadSummary)
	if strings.Contains(raw2, "sk-live-secret") || strings.Contains(raw2, "hunter2") {
		t.Fatalf("secret leaked in tool before summary: %s", raw2)
	}
	var s2 map[string]any
	if err := json.Unmarshal(e2.PayloadSummary, &s2); err != nil {
		t.Fatalf("unmarshal s2: %v", err)
	}
	if s2["tool_name"] != "http_fetch" || s2["phase"] != "before" {
		t.Fatalf("unexpected tool before summary: %+v", s2)
	}
	if utf8.RuneCountInString(s2["args_preview"].(string)) > 64 {
		t.Fatalf("expected args_preview truncated to <= 64 runes, got %q", s2["args_preview"])
	}

	// Verify event 3: tool.exec after (error)
	e3 := events[3]
	if e3.Action != "tool.exec" || e3.Decision != "error" {
		t.Fatalf("expected tool.exec error decision, got action=%q decision=%q", e3.Action, e3.Decision)
	}
	if strings.Contains(string(e3.PayloadSummary), "verysecretbearertoken") {
		t.Fatalf("bearer token leaked in tool after summary: %s", string(e3.PayloadSummary))
	}
	var s3 map[string]any
	if err := json.Unmarshal(e3.PayloadSummary, &s3); err != nil {
		t.Fatalf("unmarshal s3: %v", err)
	}
	if s3["tool_name"] != "http_fetch" || s3["is_error"] != true {
		t.Fatalf("unexpected tool after error summary: %+v", s3)
	}
	if utf8.RuneCountInString(s3["content_preview"].(string)) > 64 {
		t.Fatalf("expected content_preview truncated to <= 64 runes, got %q", s3["content_preview"])
	}

	// Verify event 4: tool.exec after (allow)
	e4 := events[4]
	if e4.Action != "tool.exec" || e4.Decision != "allow" {
		t.Fatalf("expected tool.exec allow decision, got action=%q decision=%q", e4.Action, e4.Decision)
	}
}
