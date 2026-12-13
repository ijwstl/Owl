package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

type failingSecretStore struct {
	err error
}

func (f *failingSecretStore) Get(string) (string, error) { return "", f.err }
func (f *failingSecretStore) Set(string, string) error   { return f.err }
func (f *failingSecretStore) Delete(string) error        { return f.err }

func newTestConfigManager(t *testing.T, baseURL string, providerID string, extraHeaders map[string]string, runtimePatch map[string]any) *config.Manager {
	t.Helper()
	mgr := config.NewManager(config.Options{})
	if _, err := mgr.Load(context.Background()); err != nil {
		t.Fatalf("load default config: %v", err)
	}

	provider := map[string]any{
		"id":            providerID,
		"name":          "Test OpenAI",
		"protocol":      "openai_compatible",
		"base_url":      baseURL,
		"default_model": "gpt-4o-mini",
		"enabled":       true,
		"capabilities": map[string]any{
			"tool_calling": true,
			"vision":       true,
			"reasoning":    true,
			"max_context":  128000,
		},
	}
	if len(extraHeaders) > 0 {
		provider["extra_headers"] = extraHeaders
	}

	patch := map[string]any{
		"models": map[string]any{
			"default_base_url": baseURL,
			"providers":        []any{provider},
			"roles": map[string]any{
				"primary_provider_id":   providerID,
				"primary_model":         "gpt-4o-mini",
				"embedding_provider_id": providerID,
				"embedding_model":       "text-embedding-3-small",
			},
		},
	}
	if len(runtimePatch) > 0 {
		patch["runtime"] = runtimePatch
	}

	if _, err := mgr.Update(context.Background(), patch); err != nil {
		t.Fatalf("update test config: %v", err)
	}
	return mgr
}

func TestKeychainCredentialResolver(t *testing.T) {
	ctx := context.Background()

	// 1. Key found + ExtraHeaders merge (without clobbering Authorization).
	store := storage.NewMemorySecretStore()
	if err := store.Set(storage.ProviderAPIKeyName("openai"), "sk-test-123456"); err != nil {
		t.Fatalf("set secret: %v", err)
	}
	cfgMgr := newTestConfigManager(t, "http://127.0.0.1:9999/v1", "openai", map[string]string{
		"X-Org":         "owl-corp",
		"Authorization": "", // empty value must NOT clobber Bearer key
	}, nil)

	resolver := NewKeychainCredentialResolver(store, cfgMgr)
	creds, err := resolver.Resolve(ctx, "openai", nil)
	if err != nil {
		t.Fatalf("Resolve failed: %v", err)
	}
	if creds.Headers["Authorization"] != "Bearer sk-test-123456" {
		t.Fatalf("expected Bearer auth header, got %q", creds.Headers["Authorization"])
	}
	if creds.Headers["X-Org"] != "owl-corp" {
		t.Fatalf("expected X-Org header, got %q", creds.Headers["X-Org"])
	}

	// 2. Explicit non-empty Authorization in ExtraHeaders overrides stored key.
	_, err = cfgMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": []any{
				map[string]any{
					"id":       "openai",
					"base_url": "http://127.0.0.1:9999/v1",
					"extra_headers": map[string]string{
						"Authorization": "CustomToken xyz",
						"X-Trace":       "yes",
					},
				},
			},
		},
	})
	if err != nil {
		t.Fatalf("update extra_headers: %v", err)
	}
	creds, err = resolver.Resolve(ctx, "openai", nil)
	if err != nil {
		t.Fatalf("Resolve override failed: %v", err)
	}
	if creds.Headers["Authorization"] != "CustomToken xyz" {
		t.Fatalf("expected overridden Authorization header, got %q", creds.Headers["Authorization"])
	}
	if creds.Headers["X-Trace"] != "yes" {
		t.Fatalf("expected X-Trace header, got %q", creds.Headers["X-Trace"])
	}

	// 3. Keyless local provider (ErrSecretNotFound -> empty headers map, no error).
	localCreds, err := resolver.Resolve(ctx, "ollama-local", nil)
	if err != nil {
		t.Fatalf("expected keyless provider to succeed without error, got %v", err)
	}
	if localCreds == nil || localCreds.Headers == nil || len(localCreds.Headers) != 0 {
		t.Fatalf("expected empty non-nil headers map for keyless provider, got %+v", localCreds)
	}

	// 4. Unexpected SecretStore error must be returned.
	boom := errors.New("keyring daemon offline")
	failResolver := NewKeychainCredentialResolver(&failingSecretStore{err: boom}, cfgMgr)
	if _, err := failResolver.Resolve(ctx, "openai", nil); !errors.Is(err, boom) {
		t.Fatalf("expected keyring error %v, got %v", boom, err)
	}
}

func TestOpenAIProviderChatStreamContentReasoningToolCallsUsage(t *testing.T) {
	var capturedAuth string
	var capturedOrg string
	var capturedReqHeader string
	var capturedBody map[string]any

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		capturedAuth = r.Header.Get("Authorization")
		capturedOrg = r.Header.Get("X-Org")
		capturedReqHeader = r.Header.Get("X-Req-ID")

		if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}

		w.Header().Set("Content-Type", "text/event-stream")
		w.WriteHeader(http.StatusOK)
		flusher, _ := w.(http.Flusher)

		events := []string{
			`: keep-alive`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"role":"assistant","reasoning_content":"Step 1: "},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"reasoning":"check files."},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":"Let me "},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"content":"inspect."},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"id":"call_a","type":"function","function":{"name":"fs_read","arguments":"{\"path\":"}}]},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"id":"call_b","type":"function","function":{"name":"fs_list","arguments":"{\"dir\":"}}]},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":0,"function":{"arguments":"\"go.mod\"}"}}]},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{"tool_calls":[{"index":1,"function":{"arguments":"\".\"}"}}]},"finish_reason":null}]}`,
			`data: {"id":"cmpl-1","choices":[{"index":0,"delta":{},"finish_reason":"tool_calls"}]}`,
			`data: {"id":"cmpl-1","choices":[],"usage":{"prompt_tokens":128,"completion_tokens":42,"total_tokens":170}}`,
			`data: [DONE]`,
		}
		for _, ev := range events {
			_, _ = fmt.Fprintln(w, ev)
			_, _ = fmt.Fprintln(w)
			if flusher != nil {
				flusher.Flush()
			}
		}
	}))
	defer srv.Close()

	store := storage.NewMemorySecretStore()
	_ = store.Set(storage.ProviderAPIKeyName("openai"), "sk-stream-key")
	cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", map[string]string{
		"X-Org": "owl-dev",
	}, map[string]any{
		"max_retries":      1,
		"retry_backoff_ms": 5,
	})
	resolver := NewKeychainCredentialResolver(store, cfgMgr)
	provider := NewOpenAIProvider("openai", cfgMgr, resolver, nil, nil)

	ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model: "deepseek-reasoner",
		Messages: []sdk.ChatMessage{
			{Role: "system", Content: "You are Owl."},
			{Role: "user", Content: "Read go.mod and list current dir"},
		},
		Tools: []sdk.ToolSchema{
			{
				Name:        "fs_read",
				Description: "Read a file",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
		},
		ExtraHeader: map[string]string{"X-Req-ID": "req-777"},
	})
	if err != nil {
		t.Fatalf("ChatStream failed: %v", err)
	}

	var deltas []sdk.ChatChunk
	resp, err := AggregateStream(ch, func(c sdk.ChatChunk) {
		deltas = append(deltas, c)
	})
	if err != nil {
		t.Fatalf("AggregateStream failed: %v", err)
	}

	if capturedAuth != "Bearer sk-stream-key" {
		t.Fatalf("unexpected Authorization header: %q", capturedAuth)
	}
	if capturedOrg != "owl-dev" || capturedReqHeader != "req-777" {
		t.Fatalf("unexpected custom headers: X-Org=%q X-Req-ID=%q", capturedOrg, capturedReqHeader)
	}
	if capturedBody["stream"] != true {
		t.Fatalf("expected stream=true in request payload, got %+v", capturedBody["stream"])
	}
	streamOpts, _ := capturedBody["stream_options"].(map[string]any)
	if streamOpts["include_usage"] != true {
		t.Fatalf("expected stream_options.include_usage=true, got %+v", capturedBody["stream_options"])
	}

	if resp.Content != "Let me inspect." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if resp.Reasoning != "Step 1: check files." {
		t.Fatalf("unexpected reasoning: %q", resp.Reasoning)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("unexpected finish_reason: %q", resp.FinishReason)
	}
	if resp.PromptTokens != 128 || resp.OutputTokens != 42 {
		t.Fatalf("unexpected usage tokens: prompt=%d output=%d", resp.PromptTokens, resp.OutputTokens)
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("expected 2 assembled tool calls, got %d: %+v", len(resp.ToolCalls), resp.ToolCalls)
	}
	if resp.ToolCalls[0].ID != "call_a" || resp.ToolCalls[0].Name != "fs_read" || string(resp.ToolCalls[0].Arguments) != `{"path":"go.mod"}` {
		t.Fatalf("unexpected tool_call[0]: %+v (args=%s)", resp.ToolCalls[0], string(resp.ToolCalls[0].Arguments))
	}
	if resp.ToolCalls[1].ID != "call_b" || resp.ToolCalls[1].Name != "fs_list" || string(resp.ToolCalls[1].Arguments) != `{"dir":"."}` {
		t.Fatalf("unexpected tool_call[1]: %+v (args=%s)", resp.ToolCalls[1], string(resp.ToolCalls[1].Arguments))
	}
	if len(deltas) == 0 {
		t.Fatalf("expected non-zero delta callbacks")
	}
}

func TestOpenAIProviderRetryOn429And500(t *testing.T) {
	var attempts atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := attempts.Add(1)
		switch n {
		case 1:
			w.WriteHeader(http.StatusTooManyRequests)
			_, _ = w.Write([]byte(`{"error":{"message":"rate limited","type":"rate_limit_error"}}`))
			return
		case 2:
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write([]byte(`{"error":{"message":"backend failure"}}`))
			return
		default:
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			_, _ = fmt.Fprintln(w, `data: {"choices":[{"index":0,"delta":{"content":"recovered!"},"finish_reason":"stop"}]}`)
			_, _ = fmt.Fprintln(w, `data: [DONE]`)
		}
	}))
	defer srv.Close()

	cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", nil, map[string]any{
		"max_retries":      3,
		"retry_backoff_ms": 5,
	})
	provider := NewOpenAIProvider("openai", cfgMgr, NewKeychainCredentialResolver(storage.NewMemorySecretStore(), cfgMgr), nil, nil)

	ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err != nil {
		t.Fatalf("ChatStream expected retry recovery, got error: %v", err)
	}
	resp, err := AggregateStream(ch, nil)
	if err != nil {
		t.Fatalf("AggregateStream failed: %v", err)
	}
	if resp.Content != "recovered!" {
		t.Fatalf("expected content 'recovered!', got %q", resp.Content)
	}
	if got := attempts.Load(); got != 3 {
		t.Fatalf("expected 3 attempts (429 -> 500 -> 200), got %d", got)
	}

	// Non-retryable 400 should fail immediately without retry.
	var badAttempts atomic.Int32
	badSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		badAttempts.Add(1)
		w.WriteHeader(http.StatusBadRequest)
		_, _ = w.Write([]byte(`{"error":{"message":"invalid model"}}`))
	}))
	defer badSrv.Close()

	_, _ = cfgMgr.Update(context.Background(), map[string]any{
		"models": map[string]any{
			"providers": []any{
				map[string]any{"id": "openai", "base_url": badSrv.URL + "/v1"},
			},
		},
	})
	_, err = provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model:    "bad-model",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "hi"}},
	})
	if err == nil {
		t.Fatalf("expected 400 error, got nil")
	}
	var apiErr *APIError
	if !errors.As(err, &apiErr) || apiErr.StatusCode != http.StatusBadRequest {
		t.Fatalf("expected APIError 400, got %v", err)
	}
	if badAttempts.Load() != 1 {
		t.Fatalf("expected 400 not to retry, got %d attempts", badAttempts.Load())
	}
}

func TestOpenAIProviderLiveConfigHotReload(t *testing.T) {
	ctx := context.Background()

	// Server 1 fails first two calls with 503, succeeds on 3rd.
	var srv1Attempts atomic.Int32
	srv1 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := srv1Attempts.Add(1)
		if n <= 2 {
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"error":{"message":"busy"}}`))
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"index":0,"delta":{"content":"from-srv1"},"finish_reason":"stop"}]}`)
		_, _ = fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer srv1.Close()

	// Server 2 inspects hot-reloaded ExtraHeaders and hangs if requested.
	var srv2Header string
	var srv2Mu sync.Mutex
	var hangSrv2 atomic.Bool
	srv2Done := make(chan struct{})
	srv2 := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		srv2Mu.Lock()
		srv2Header = r.Header.Get("X-Hot-Reload")
		srv2Mu.Unlock()
		if hangSrv2.Load() {
			select {
			case <-r.Context().Done():
			case <-srv2Done:
			}
			return
		}
		w.Header().Set("Content-Type", "text/event-stream")
		_, _ = fmt.Fprintln(w, `data: {"choices":[{"index":0,"delta":{"content":"from-srv2"},"finish_reason":"stop"}]}`)
		_, _ = fmt.Fprintln(w, `data: [DONE]`)
	}))
	defer srv2.Close()
	defer close(srv2Done)

	// Start with MaxRetries=0: first request must fail immediately after 1 attempt.
	cfgMgr := newTestConfigManager(t, srv1.URL+"/v1", "openai", nil, map[string]any{
		"max_retries":                0,
		"retry_backoff_ms":           5,
		"llm_timeout_sec":            10,
		"llm_first_byte_timeout_sec": 5,
	})
	provider := NewOpenAIProvider("openai", cfgMgr, NewKeychainCredentialResolver(storage.NewMemorySecretStore(), cfgMgr), nil, nil)

	if _, err := provider.ChatStream(ctx, sdk.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "ping"}},
	}); err == nil {
		t.Fatalf("expected failure when max_retries=0")
	}
	if srv1Attempts.Load() != 1 {
		t.Fatalf("expected 1 attempt with max_retries=0, got %d", srv1Attempts.Load())
	}

	// Hot-reload MaxRetries=2 without recreating OpenAIProvider.
	if _, err := cfgMgr.Update(ctx, map[string]any{
		"runtime": map[string]any{
			"max_retries": 2,
		},
	}); err != nil {
		t.Fatalf("hot-reload max_retries: %v", err)
	}

	// Next call hits attempt #2 (503) and #3 (200) -> succeeds!
	ch, err := provider.ChatStream(ctx, sdk.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "ping"}},
	})
	if err != nil {
		t.Fatalf("expected success after hot-reloading max_retries=2, got %v", err)
	}
	resp, err := AggregateStream(ch, nil)
	if err != nil || resp.Content != "from-srv1" {
		t.Fatalf("expected 'from-srv1', got resp=%+v err=%v", resp, err)
	}

	// Hot-reload BaseURL, ExtraHeaders, and LLMFirstByteTimeoutSec=1 mid-lifecycle.
	if _, err := cfgMgr.Update(ctx, map[string]any{
		"models": map[string]any{
			"providers": []any{
				map[string]any{
					"id":       "openai",
					"base_url": srv2.URL + "/v1",
					"extra_headers": map[string]string{
						"X-Hot-Reload": "live-v2",
					},
				},
			},
		},
		"runtime": map[string]any{
			"llm_first_byte_timeout_sec": 1,
		},
	}); err != nil {
		t.Fatalf("hot-reload provider & ttft: %v", err)
	}

	ch, err = provider.ChatStream(ctx, sdk.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "ping2"}},
	})
	if err != nil {
		t.Fatalf("ChatStream against hot-reloaded srv2 failed: %v", err)
	}
	resp, err = AggregateStream(ch, nil)
	if err != nil || resp.Content != "from-srv2" {
		t.Fatalf("expected 'from-srv2', got resp=%+v err=%v", resp, err)
	}
	srv2Mu.Lock()
	gotHdr := srv2Header
	srv2Mu.Unlock()
	if gotHdr != "live-v2" {
		t.Fatalf("expected hot-reloaded header 'live-v2', got %q", gotHdr)
	}

	// Verify hot-reloaded LLMFirstByteTimeoutSec=1 fires quickly on hung server.
	hangSrv2.Store(true)
	start := time.Now()
	_, err = provider.ChatStream(ctx, sdk.ChatRequest{
		Model:    "gpt-4o-mini",
		Messages: []sdk.ChatMessage{{Role: "user", Content: "hang"}},
	})
	elapsed := time.Since(start)
	if !errors.Is(err, ErrFirstByteTimeout) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected ErrFirstByteTimeout wrapping DeadlineExceeded, got %v", err)
	}
	if elapsed > 3*time.Second {
		t.Fatalf("expected hot-reloaded 1s TTFT to fail fast, took %s", elapsed)
	}
}

func TestOpenAIProviderFirstByteTimeout(t *testing.T) {
	t.Run("hung before response headers", func(t *testing.T) {
		var hits atomic.Int32
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			select {
			case <-r.Context().Done():
			case <-done:
			}
		}))
		defer srv.Close()
		defer close(done)

		cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", nil, map[string]any{
			"llm_timeout_sec":            10,
			"llm_first_byte_timeout_sec": 1,
			"max_retries":                3,
			"retry_backoff_ms":           10,
		})
		provider := NewOpenAIProvider("openai", cfgMgr, nil, nil, nil)

		start := time.Now()
		_, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []sdk.ChatMessage{{Role: "user", Content: "stalled"}},
		})
		elapsed := time.Since(start)

		if !errors.Is(err, ErrFirstByteTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected ErrFirstByteTimeout/DeadlineExceeded, got %v", err)
		}
		if hits.Load() != 1 {
			t.Fatalf("expected TTFT timeout to fail fast without retrying, got %d hits", hits.Load())
		}
		if elapsed > 3*time.Second {
			t.Fatalf("TTFT timeout took too long: %s", elapsed)
		}
	})

	t.Run("hung after 200 headers before first SSE event", func(t *testing.T) {
		done := make(chan struct{})
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			if flusher, ok := w.(http.Flusher); ok {
				flusher.Flush()
			}
			select {
			case <-r.Context().Done():
			case <-done:
			}
		}))
		defer srv.Close()
		defer close(done)

		cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", nil, map[string]any{
			"llm_timeout_sec":            10,
			"llm_first_byte_timeout_sec": 1,
			"max_retries":                2,
		})
		provider := NewOpenAIProvider("openai", cfgMgr, nil, nil, nil)

		start := time.Now()
		ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
			Model:    "gpt-4o-mini",
			Messages: []sdk.ChatMessage{{Role: "user", Content: "stalled sse"}},
		})
		if err != nil {
			t.Fatalf("expected channel after 200 headers, got immediate error: %v", err)
		}
		_, err = AggregateStream(ch, nil)
		elapsed := time.Since(start)

		if !errors.Is(err, ErrFirstByteTimeout) || !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("expected stream ErrFirstByteTimeout/DeadlineExceeded, got %v", err)
		}
		if elapsed > 3*time.Second {
			t.Fatalf("TTFT stream timeout took too long: %s", elapsed)
		}
	})
}

func TestOpenAIProviderListModels(t *testing.T) {
	var authHeader string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.URL.Path != "/v1/models" {
			http.NotFound(w, r)
			return
		}
		authHeader = r.Header.Get("Authorization")
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"id": "gpt-4o", "object": "model"},
				{"id": "deepseek-r1", "name": "DeepSeek R1"}
			]
		}`))
	}))
	defer srv.Close()

	store := storage.NewMemorySecretStore()
	_ = store.Set(storage.ProviderAPIKeyName("openai"), "sk-models-key")
	cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", nil, nil)
	provider := NewOpenAIProvider("openai", cfgMgr, NewKeychainCredentialResolver(store, cfgMgr), nil, nil)

	models, err := provider.ListModels(context.Background())
	if err != nil {
		t.Fatalf("ListModels failed: %v", err)
	}
	if authHeader != "Bearer sk-models-key" {
		t.Fatalf("unexpected auth header: %q", authHeader)
	}
	if len(models) != 2 {
		t.Fatalf("expected 2 models, got %d", len(models))
	}
	if models[0].ID != "gpt-4o" || models[0].Name != "gpt-4o" || models[0].ProviderID != "openai" {
		t.Fatalf("unexpected model[0]: %+v", models[0])
	}
	if models[1].ID != "deepseek-r1" || models[1].Name != "DeepSeek R1" || !models[1].Capabilities.ToolCalling {
		t.Fatalf("unexpected model[1]: %+v", models[1])
	}
}

func TestOpenAIProviderEmbed(t *testing.T) {
	var receivedModel string
	var receivedInput []string

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/embeddings" {
			http.NotFound(w, r)
			return
		}
		var body struct {
			Model string   `json:"model"`
			Input []string `json:"input"`
		}
		if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		receivedModel = body.Model
		receivedInput = body.Input

		// Deliberately return indices out-of-order to verify index reordering.
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{
			"object": "list",
			"data": [
				{"object": "embedding", "index": 1, "embedding": [0.4, 0.5, 0.6]},
				{"object": "embedding", "index": 0, "embedding": [0.1, 0.2, 0.3]}
			]
		}`))
	}))
	defer srv.Close()

	cfgMgr := newTestConfigManager(t, srv.URL+"/v1", "openai", nil, nil)
	provider := NewOpenAIProvider("openai", cfgMgr, NewKeychainCredentialResolver(storage.NewMemorySecretStore(), cfgMgr), nil, nil)

	// Empty input should short-circuit cleanly.
	empty, err := provider.Embed(context.Background(), nil)
	if err != nil || len(empty) != 0 {
		t.Fatalf("expected empty embeddings without error, got %v, %v", empty, err)
	}

	vecs, err := provider.Embed(context.Background(), []string{"hello", "world"})
	if err != nil {
		t.Fatalf("Embed failed: %v", err)
	}
	if receivedModel != "text-embedding-3-small" {
		t.Fatalf("unexpected embedding model: %q", receivedModel)
	}
	if strings.Join(receivedInput, ",") != "hello,world" {
		t.Fatalf("unexpected embedding inputs: %v", receivedInput)
	}
	if len(vecs) != 2 || len(vecs[0]) != 3 || vecs[0][0] != 0.1 || vecs[1][0] != 0.4 {
		t.Fatalf("unexpected embedding vectors: %+v", vecs)
	}
}

func TestOpenAIProviderProxyConfigValidation(t *testing.T) {
	provider := NewOpenAIProvider("openai", nil, nil, nil, nil)

	trHTTP, err := provider.getTransport("http://127.0.0.1:8080")
	if err != nil || trHTTP == nil {
		t.Fatalf("expected http proxy transport, got err=%v", err)
	}
	trHTTPS, err := provider.getTransport("https://proxy.example.com:8443")
	if err != nil || trHTTPS == nil || trHTTPS == trHTTP {
		t.Fatalf("expected new https proxy transport on change, got err=%v", err)
	}
	trSOCKS5, err := provider.getTransport("socks5://127.0.0.1:1080")
	if err != nil || trSOCKS5 == nil {
		t.Fatalf("expected socks5 proxy transport, got err=%v", err)
	}
	// Cached hit for identical proxy URL.
	trSOCKS5Again, err := provider.getTransport("socks5://127.0.0.1:1080")
	if err != nil || trSOCKS5Again != trSOCKS5 {
		t.Fatalf("expected cached transport for unchanged proxy URL")
	}
	// Unsupported scheme rejected.
	if _, err := provider.getTransport("ftp://127.0.0.1:21"); err == nil {
		t.Fatalf("expected error for unsupported proxy scheme")
	}
}
