package session

import (
	"context"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestSanitizeAndFallbackTitle(t *testing.T) {
	if got := sanitizeGeneratedTitle("  \"《排查工作区报错》\"。\n第二行说明"); got != "排查工作区报错" {
		t.Fatalf("sanitizeGeneratedTitle = %q, want %q", got, "排查工作区报错")
	}

	// Strips <think> blocks and enforces concise CJK cap (~10-12 chars).
	if got := sanitizeGeneratedTitle("<think>先分析一下用户的诉求</think>\n标题：优化对话输入框命令补全功能并修复标题长度"); len([]rune(got)) > maxCJKTitleRunes {
		t.Fatalf("expected CJK title <= %d runes, got %q (%d runes)", maxCJKTitleRunes, got, len([]rune(got)))
	}

	// Fallback skips [Attached File:], [Attached Folder:], [Skill:] and stays <= 10 CJK chars.
	if got := fallbackTitleFromPrompt("[Skill: code-review]\n[Attached File: /Users/test/main.go]\n\n帮我解释一下这个文件的路由结构"); got != "帮我解释一下这个文件" {
		t.Fatalf("fallbackTitleFromPrompt = %q, want %q", got, "帮我解释一下这个文件")
	}

	if !isDefaultSessionTitle("新对话") || !isDefaultSessionTitle("New Conversation") || !isDefaultSessionTitle("") {
		t.Fatalf("expected default titles to match")
	}
	if isDefaultSessionTitle("重构登录模块") {
		t.Fatalf("custom title should not match default title")
	}
}

type titleTestProvider struct {
	mu       sync.Mutex
	requests []sdk.ChatRequest
}

func (p *titleTestProvider) ID() string   { return "test-provider" }
func (p *titleTestProvider) Name() string { return "Test Provider" }
func (p *titleTestProvider) ListModels(context.Context) ([]sdk.ModelMeta, error) {
	return nil, nil
}
func (p *titleTestProvider) Embed(context.Context, []string) ([][]float32, error) {
	return nil, nil
}
func (p *titleTestProvider) ChatStream(_ context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	p.mu.Lock()
	p.requests = append(p.requests, req)
	p.mu.Unlock()

	ch := make(chan sdk.ChatChunk, 2)
	if len(req.Messages) > 0 && req.ThinkingEffort == "off" {
		ch <- sdk.ChatChunk{ContentDelta: "修复MCP导入"}
		ch <- sdk.ChatChunk{FinishReason: "stop"}
	} else {
		ch <- sdk.ChatChunk{ContentDelta: "好的，我来帮你处理。"}
		ch <- sdk.ChatChunk{FinishReason: "stop"}
	}
	close(ch)
	return ch, nil
}

func TestAutoTitleTriggersImmediatelyFromFirstUserInput(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	db, err := storage.Open(ctx, filepath.Join(t.TempDir(), "owl.db"))
	if err != nil {
		t.Fatalf("storage.Open: %v", err)
	}
	defer func() { _ = db.Close() }()

	bus := NewEventBus()
	store := NewStore(db, nil, bus)
	prov := &titleTestProvider{}

	sched := NewScheduler(SchedulerDeps{
		DB:     db,
		Store:  store,
		Bus:    bus,
		AppCtx: ctx,
		ModelResolver: func(_ context.Context, _ *config.EffectiveConfig, _ *sdk.Session) (sdk.ModelProvider, string, error) {
			return prov, "test-model", nil
		},
	})

	sess, err := store.CreateSession(ctx, CreateSessionInput{Mode: sdk.SessionModeChat})
	if err != nil {
		t.Fatalf("CreateSession: %v", err)
	}
	if sess.Title != DefaultSessionTitle {
		t.Fatalf("expected default title %q, got %q", DefaultSessionTitle, sess.Title)
	}

	if _, err := sched.RunSync(ctx, SendMessageInput{
		SessionID: sess.ID,
		Content:   "[Attached File: /tmp/mcp.json]\n\n帮我给 MCP 页面增加标准 JSON 导入功能",
	}); err != nil {
		t.Fatalf("RunSync: %v", err)
	}

	// Wait briefly for the async auto-title goroutine to persist the generated title.
	deadline := time.Now().Add(3 * time.Second)
	for time.Now().Before(deadline) {
		updated, err := store.GetSession(ctx, sess.ID)
		if err == nil && updated != nil && updated.Title == "修复MCP导入" {
			return
		}
		time.Sleep(25 * time.Millisecond)
	}

	finalSess, _ := store.GetSession(ctx, sess.ID)
	t.Fatalf("expected session title to be auto-generated as %q, got %q", "修复MCP导入", finalSess.Title)
}
