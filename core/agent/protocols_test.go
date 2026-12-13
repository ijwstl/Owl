package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

func newProtocolTestConfigManager(
	t *testing.T,
	providerCfg config.ModelProviderConfig,
	roles config.ModelRoles,
	runtimePatch map[string]any,
) *config.Manager {
	t.Helper()
	mgr := config.NewManager(config.Options{})
	if _, err := mgr.Load(context.Background()); err != nil {
		t.Fatalf("load default config: %v", err)
	}
	patch := map[string]any{
		"models": map[string]any{
			"providers": []config.ModelProviderConfig{providerCfg},
			"roles":     roles,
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

type errNotFoundCredResolver struct{}

func (errNotFoundCredResolver) Resolve(context.Context, string, *sdk.UserSession) (*sdk.Credentials, error) {
	return nil, sdk.ErrSecretNotFound
}

func TestAnthropicProviderChatStreamListModelsAndEmbed(t *testing.T) {
	var (
		capturedAPIKey     string
		capturedAuth       string
		capturedVersion    string
		capturedBeta       string
		capturedReqHeader  string
		capturedBody       map[string]any
		modelsStatusCode   atomic.Int32
		modelsRequestCount atomic.Int32
	)
	modelsStatusCode.Store(http.StatusOK)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1/models":
			modelsRequestCount.Add(1)
			code := int(modelsStatusCode.Load())
			if code != http.StatusOK {
				w.WriteHeader(code)
				_, _ = fmt.Fprintf(w, `{"type":"error","error":{"type":"not_found_error","message":"status %d"}}`, code)
				return
			}
			if r.Header.Get("x-api-key") != "sk-ant-test-key" || r.Header.Get("anthropic-version") != "2023-06-01" {
				w.WriteHeader(http.StatusUnauthorized)
				_, _ = w.Write([]byte(`{"type":"error","error":{"type":"authentication_error","message":"bad headers"}}`))
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"data": [
					{"id": "claude-sonnet-4-6", "display_name": "Claude Sonnet 4.6", "type": "model"},
					{"id": "claude-haiku-4-5-20251001", "display_name": "Claude Haiku 4.5", "type": "model"}
				],
				"has_more": false
			}`))

		case r.Method == http.MethodPost && r.URL.Path == "/v1/messages":
			capturedAPIKey = r.Header.Get("x-api-key")
			capturedAuth = r.Header.Get("Authorization")
			capturedVersion = r.Header.Get("anthropic-version")
			capturedBeta = r.Header.Get("anthropic-beta")
			capturedReqHeader = r.Header.Get("X-Trace-ID")

			if err := json.NewDecoder(r.Body).Decode(&capturedBody); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			events := []string{
				"event: message_start\ndata: {\"type\":\"message_start\",\"message\":{\"id\":\"msg_01\",\"usage\":{\"input_tokens\":100,\"cache_creation_input_tokens\":25,\"cache_read_input_tokens\":75,\"output_tokens\":1}}}",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":0,\"content_block\":{\"type\":\"thinking\",\"thinking\":\"\"}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"Inspecting \"}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":0,\"delta\":{\"type\":\"thinking_delta\",\"thinking\":\"workspace.\"}}",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":0}",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":1,\"content_block\":{\"type\":\"text\",\"text\":\"\"}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"Checking \"}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":1,\"delta\":{\"type\":\"text_delta\",\"text\":\"files now.\"}}",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":1}",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":2,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_1\",\"name\":\"fs_read\",\"input\":{}}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"path\\\":\"}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":2,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"\\\"go.mod\\\"}\"}}",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":2}",
				"event: content_block_start\ndata: {\"type\":\"content_block_start\",\"index\":3,\"content_block\":{\"type\":\"tool_use\",\"id\":\"toolu_2\",\"name\":\"fs_list\",\"input\":{}}}",
				"event: content_block_delta\ndata: {\"type\":\"content_block_delta\",\"index\":3,\"delta\":{\"type\":\"input_json_delta\",\"partial_json\":\"{\\\"dir\\\":\\\".\\\"}\"}}",
				"event: content_block_stop\ndata: {\"type\":\"content_block_stop\",\"index\":3}",
				"event: message_delta\ndata: {\"type\":\"message_delta\",\"delta\":{\"stop_reason\":\"tool_use\"},\"usage\":{\"output_tokens\":64}}",
				"event: message_stop\ndata: {\"type\":\"message_stop\"}",
			}
			for _, ev := range events {
				_, _ = fmt.Fprintln(w, ev)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	// Verify URL normalization strips /v1 and trailing slash cleanly.
	if got := normalizeAnthropicBaseURL(""); got != defaultAnthropicBaseURL {
		t.Fatalf("expected default anthropic URL, got %q", got)
	}
	if got := normalizeAnthropicBaseURL("https://api.anthropic.com/v1/"); got != "https://api.anthropic.com" {
		t.Fatalf("unexpected normalized anthropic URL: %q", got)
	}

	store := storage.NewMemorySecretStore()
	_ = store.Set(storage.ProviderAPIKeyName("anthropic"), "sk-ant-test-key")
	cfgMgr := newProtocolTestConfigManager(t, config.ModelProviderConfig{
		ID:           "anthropic",
		Name:         "Anthropic",
		Protocol:     ProtocolAnthropic,
		BaseURL:      srv.URL + "/v1/",
		DefaultModel: "claude-sonnet-4-6",
		ExtraHeaders: map[string]string{"anthropic-beta": "prompt-caching-2024-07-31"},
		Enabled:      true,
	}, config.ModelRoles{
		PrimaryProviderID: "anthropic",
		PrimaryModel:      "claude-sonnet-4-6",
	}, map[string]any{
		"max_retries":      0,
		"retry_backoff_ms": 5,
	})

	creds := NewKeychainCredentialResolver(store, cfgMgr)
	provider := NewAnthropicProvider("anthropic", cfgMgr, creds, nil, nil)

	// 1. ChatStream with system, assistant tool_use, consecutive tool results, and tools schema.
	temp := 0.2
	ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model:       "claude-sonnet-4-6",
		Temperature: &temp,
		Messages: []sdk.ChatMessage{
			{Role: "system", Content: "You are Owl."},
			{Role: "user", Content: "Read go.mod"},
			{
				Role:    "assistant",
				Content: "Reading earlier file.",
				ToolCalls: []sdk.ToolCall{
					{ID: "prev_1", Name: "fs_read", Arguments: json.RawMessage(`{"path":"README.md"}`)},
					{ID: "prev_2", Name: "fs_list", Arguments: json.RawMessage(`{"dir":"."}`)},
				},
			},
			{Role: "tool", ToolCallID: "prev_1", ToolName: "fs_read", Content: "readme body"},
			{Role: "tool", ToolCallID: "prev_2", ToolName: "fs_list", Content: "go.mod"},
		},
		Tools: []sdk.ToolSchema{
			{
				Name:        "fs_read",
				Description: "Read a file",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
		},
		ExtraHeader: map[string]string{"X-Trace-ID": "trace-ant-1"},
	})
	if err != nil {
		t.Fatalf("Anthropic ChatStream failed: %v", err)
	}

	resp, err := AggregateStream(ch, nil)
	if err != nil {
		t.Fatalf("Anthropic AggregateStream failed: %v", err)
	}

	if capturedAPIKey != "sk-ant-test-key" {
		t.Fatalf("expected x-api-key='sk-ant-test-key', got %q", capturedAPIKey)
	}
	if capturedAuth != "" {
		t.Fatalf("expected Authorization header not to be sent to Anthropic, got %q", capturedAuth)
	}
	if capturedVersion != "2023-06-01" {
		t.Fatalf("expected anthropic-version='2023-06-01', got %q", capturedVersion)
	}
	if capturedBeta != "prompt-caching-2024-07-31" || capturedReqHeader != "trace-ant-1" {
		t.Fatalf("unexpected custom headers: beta=%q trace=%q", capturedBeta, capturedReqHeader)
	}
	if capturedBody["system"] != "You are Owl." {
		t.Fatalf("expected top-level system prompt, got %+v", capturedBody["system"])
	}
	if capturedBody["stream"] != true {
		t.Fatalf("expected stream=true, got %+v", capturedBody["stream"])
	}
	msgs, _ := capturedBody["messages"].([]any)
	if len(msgs) != 3 {
		t.Fatalf("expected 3 coalesced messages (user, assistant, merged user tool_results), got %d: %+v", len(msgs), msgs)
	}
	lastMsg, _ := msgs[2].(map[string]any)
	lastBlocks, _ := lastMsg["content"].([]any)
	if lastMsg["role"] != "user" || len(lastBlocks) != 2 {
		t.Fatalf("expected 2 merged tool_result blocks in final user message, got %+v", lastMsg)
	}
	toolsPayload, _ := capturedBody["tools"].([]any)
	if len(toolsPayload) != 1 {
		t.Fatalf("expected 1 tool declaration, got %+v", toolsPayload)
	}
	tool0, _ := toolsPayload[0].(map[string]any)
	if tool0["name"] != "fs_read" || tool0["input_schema"] == nil {
		t.Fatalf("expected Anthropic tool with input_schema, got %+v", tool0)
	}

	if resp.Content != "Checking files now." {
		t.Fatalf("unexpected content: %q", resp.Content)
	}
	if resp.Reasoning != "Inspecting workspace." {
		t.Fatalf("unexpected reasoning: %q", resp.Reasoning)
	}
	if resp.PromptTokens != 200 || resp.CachedPromptTokens != 75 || resp.OutputTokens != 64 {
		t.Fatalf("unexpected usage: prompt=%d cached=%d output=%d", resp.PromptTokens, resp.CachedPromptTokens, resp.OutputTokens)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason='tool_calls', got %q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 2 {
		t.Fatalf("expected 2 tool calls, got %d: %+v", len(resp.ToolCalls), resp.ToolCalls)
	}
	if resp.ToolCalls[0].ID != "toolu_1" || resp.ToolCalls[0].Name != "fs_read" || string(resp.ToolCalls[0].Arguments) != `{"path":"go.mod"}` {
		t.Fatalf("unexpected tool_calls[0]: %+v (%s)", resp.ToolCalls[0], string(resp.ToolCalls[0].Arguments))
	}
	if resp.ToolCalls[1].ID != "toolu_2" || resp.ToolCalls[1].Name != "fs_list" || string(resp.ToolCalls[1].Arguments) != `{"dir":"."}` {
		t.Fatalf("unexpected tool_calls[1]: %+v (%s)", resp.ToolCalls[1], string(resp.ToolCalls[1].Arguments))
	}

	// 2. ListModels success path.
	models, err := provider.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Anthropic ListModels failed: %v", err)
	}
	if len(models) != 2 || models[0].ID != "claude-sonnet-4-6" || models[0].Name != "Claude Sonnet 4.6" {
		t.Fatalf("unexpected Anthropic models: %+v", models)
	}

	// 3. ListModels fallback to curated list when /v1/models returns 404.
	modelsStatusCode.Store(http.StatusNotFound)
	fallbackModels, err := provider.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Anthropic ListModels fallback failed: %v", err)
	}
	if len(fallbackModels) < 3 {
		t.Fatalf("expected curated fallback Claude models, got %+v", fallbackModels)
	}
	if fallbackModels[0].ProviderID != "anthropic" || !strings.HasPrefix(fallbackModels[0].ID, "claude-") {
		t.Fatalf("unexpected fallback model[0]: %+v", fallbackModels[0])
	}

	// 4. ListModels returns error on 401 auth failure instead of masking it.
	modelsStatusCode.Store(http.StatusUnauthorized)
	if _, err := provider.ListModels(context.Background()); err == nil {
		t.Fatalf("expected 401 error on unauthorized ListModels")
	}

	// 5. Embed returns descriptive unsupported error.
	_, err = provider.Embed(context.Background(), []string{"hello"})
	if err == nil || !strings.Contains(err.Error(), "anthropic protocol does not provide embeddings API") {
		t.Fatalf("expected descriptive unsupported embed error, got %v", err)
	}
}

func TestGeminiProviderChatStreamEmbedAndListModels(t *testing.T) {
	var (
		capturedKey       string
		capturedAuth      string
		capturedChatPath  string
		capturedChatQuery string
		capturedChatBody  map[string]any
		capturedEmbedPath string
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedKey = r.Header.Get("x-goog-api-key")
		capturedAuth = r.Header.Get("Authorization")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/v1beta/models":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"models": [
					{"name": "models/gemini-2.5-pro", "displayName": "Gemini 2.5 Pro", "inputTokenLimit": 1048576},
					{"name": "models/text-embedding-004", "displayName": "Text Embedding 004"}
				]
			}`))

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":streamGenerateContent"):
			capturedChatPath = r.URL.Path
			capturedChatQuery = r.URL.RawQuery
			if err := json.NewDecoder(r.Body).Decode(&capturedChatBody); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}

			w.Header().Set("Content-Type", "text/event-stream")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			events := []string{
				`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Thinking through steps...","thought":true}]}}]}`,
				`data: {"candidates":[{"content":{"role":"model","parts":[{"text":"Calling tool now."}]}}]}`,
				`data: {"candidates":[{"content":{"role":"model","parts":[{"functionCall":{"name":"fs_read","args":{"path":"go.mod"}}}]},"finishReason":"STOP"}],"usageMetadata":{"promptTokenCount":180,"cachedContentTokenCount":120,"candidatesTokenCount":35,"totalTokenCount":215}}`,
			}
			for _, ev := range events {
				_, _ = fmt.Fprintln(w, ev)
				_, _ = fmt.Fprintln(w)
				if flusher != nil {
					flusher.Flush()
				}
			}

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":embedContent"):
			capturedEmbedPath = r.URL.Path
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"embedding":{"values":[0.25,0.5,0.75]}}`))

		case r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, ":batchEmbedContents"):
			capturedEmbedPath = r.URL.Path
			var body struct {
				Requests []struct {
					Model   string `json:"model"`
					Content struct {
						Parts []struct {
							Text string `json:"text"`
						} `json:"parts"`
					} `json:"content"`
				} `json:"requests"`
			}
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			if len(body.Requests) != 2 || body.Requests[0].Model != "models/text-embedding-004" {
				http.Error(w, "invalid batchEmbedContents payload", http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"embeddings": [
					{"values": [0.1, 0.2, 0.3]},
					{"values": [0.4, 0.5, 0.6]}
				]
			}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if got := normalizeGeminiBaseURL(""); got != defaultGeminiBaseURL {
		t.Fatalf("expected default gemini URL, got %q", got)
	}
	if got := normalizeGeminiBaseURL("https://generativelanguage.googleapis.com/v1beta/"); got != "https://generativelanguage.googleapis.com" {
		t.Fatalf("unexpected normalized gemini URL: %q", got)
	}

	store := storage.NewMemorySecretStore()
	_ = store.Set(storage.ProviderAPIKeyName("gemini"), "AIza-test-secret")
	cfgMgr := newProtocolTestConfigManager(t, config.ModelProviderConfig{
		ID:           "gemini",
		Name:         "Google Gemini",
		Protocol:     ProtocolGemini,
		BaseURL:      srv.URL + "/v1beta",
		DefaultModel: "gemini-2.5-pro",
		Enabled:      true,
	}, config.ModelRoles{
		PrimaryProviderID:   "gemini",
		PrimaryModel:        "gemini-2.5-pro",
		EmbeddingProviderID: "gemini",
		EmbeddingModel:      "text-embedding-004",
	}, map[string]any{
		"max_retries": 0,
	})

	provider := NewGeminiProvider("gemini", cfgMgr, NewKeychainCredentialResolver(store, cfgMgr), nil, nil)

	// 1. ListModels strips "models/" prefix.
	models, err := provider.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Gemini ListModels failed: %v", err)
	}
	if capturedKey != "AIza-test-secret" || capturedAuth != "" {
		t.Fatalf("expected x-goog-api-key without Authorization, got key=%q auth=%q", capturedKey, capturedAuth)
	}
	if len(models) != 2 || models[0].ID != "gemini-2.5-pro" || models[0].Capabilities.MaxContext != 1048576 || models[1].ID != "text-embedding-004" {
		t.Fatalf("unexpected Gemini models: %+v", models)
	}

	// 2. ChatStream with systemInstruction, tool history, functionDeclarations, thought + functionCall response.
	ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model: "models/gemini-2.5-pro",
		Messages: []sdk.ChatMessage{
			{Role: "system", Content: "Be concise."},
			{Role: "user", Content: "Inspect go.mod"},
			{
				Role: "assistant",
				ToolCalls: []sdk.ToolCall{
					{ID: "call_1", Name: "fs_list", Arguments: json.RawMessage(`{"dir":"."}`)},
				},
			},
			{Role: "tool", ToolCallID: "call_1", Content: "go.mod\nREADME.md"},
		},
		Tools: []sdk.ToolSchema{
			{
				Name:        "fs_read",
				Description: "Read file",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
		},
		MaxTokens: 2048,
	})
	if err != nil {
		t.Fatalf("Gemini ChatStream failed: %v", err)
	}

	resp, err := AggregateStream(ch, nil)
	if err != nil {
		t.Fatalf("Gemini AggregateStream failed: %v", err)
	}
	if capturedChatPath != "/v1beta/models/gemini-2.5-pro:streamGenerateContent" || capturedChatQuery != "alt=sse" {
		t.Fatalf("unexpected Gemini endpoint: path=%q query=%q", capturedChatPath, capturedChatQuery)
	}
	if capturedChatBody["systemInstruction"] == nil || capturedChatBody["tools"] == nil {
		t.Fatalf("expected systemInstruction and tools in Gemini request, got %+v", capturedChatBody)
	}
	if resp.Reasoning != "Thinking through steps..." {
		t.Fatalf("unexpected Gemini reasoning: %q", resp.Reasoning)
	}
	if resp.Content != "Calling tool now." {
		t.Fatalf("unexpected Gemini content: %q", resp.Content)
	}
	if resp.PromptTokens != 180 || resp.CachedPromptTokens != 120 || resp.OutputTokens != 35 {
		t.Fatalf("unexpected Gemini usage: prompt=%d cached=%d output=%d", resp.PromptTokens, resp.CachedPromptTokens, resp.OutputTokens)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason='tool_calls', got %q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "fs_read" || string(resp.ToolCalls[0].Arguments) != `{"path":"go.mod"}` || resp.ToolCalls[0].ID == "" {
		t.Fatalf("unexpected Gemini tool calls: %+v", resp.ToolCalls)
	}

	// 3. Embed single text -> :embedContent.
	singleVecs, err := provider.Embed(context.Background(), []string{"hello"})
	if err != nil {
		t.Fatalf("Gemini single Embed failed: %v", err)
	}
	if !strings.HasSuffix(capturedEmbedPath, "/v1beta/models/text-embedding-004:embedContent") {
		t.Fatalf("expected :embedContent path, got %q", capturedEmbedPath)
	}
	if len(singleVecs) != 1 || len(singleVecs[0]) != 3 || singleVecs[0][0] != 0.25 {
		t.Fatalf("unexpected single embedding: %+v", singleVecs)
	}

	// 4. Embed multiple texts -> :batchEmbedContents.
	batchVecs, err := provider.Embed(context.Background(), []string{"alpha", "beta"})
	if err != nil {
		t.Fatalf("Gemini batch Embed failed: %v", err)
	}
	if !strings.HasSuffix(capturedEmbedPath, "/v1beta/models/text-embedding-004:batchEmbedContents") {
		t.Fatalf("expected :batchEmbedContents path, got %q", capturedEmbedPath)
	}
	if len(batchVecs) != 2 || batchVecs[0][0] != 0.1 || batchVecs[1][2] != 0.6 {
		t.Fatalf("unexpected batch embeddings: %+v", batchVecs)
	}
}

func TestOllamaProviderKeylessChatToolsEmbedAndListModels(t *testing.T) {
	var (
		capturedAuth      string
		capturedChatBody  map[string]any
		useLegacyEmbed    atomic.Bool
		legacyEmbedCalls  atomic.Int32
	)

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		capturedAuth = r.Header.Get("Authorization")

		switch {
		case r.Method == http.MethodGet && r.URL.Path == "/api/tags":
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{
				"models": [
					{"name": "qwen3:8b", "model": "qwen3:8b"},
					{"name": "nomic-embed-text:latest", "model": "nomic-embed-text:latest"}
				]
			}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/chat":
			if err := json.NewDecoder(r.Body).Decode(&capturedChatBody); err != nil {
				http.Error(w, err.Error(), http.StatusBadRequest)
				return
			}
			w.Header().Set("Content-Type", "application/x-ndjson")
			w.WriteHeader(http.StatusOK)
			flusher, _ := w.(http.Flusher)

			lines := []string{
				`{"model":"qwen3:8b","message":{"role":"assistant","content":"","thinking":"Analyzing request..."},"done":false}`,
				`{"model":"qwen3:8b","message":{"role":"assistant","content":"Sure, "},"done":false}`,
				`{"model":"qwen3:8b","message":{"role":"assistant","content":"reading file."},"done":false}`,
				`{"model":"qwen3:8b","message":{"role":"assistant","content":"","tool_calls":[{"function":{"name":"fs_read","arguments":{"path":"go.mod"}}}]},"done":false}`,
				`{"model":"qwen3:8b","message":{"role":"assistant","content":""},"done":true,"done_reason":"stop","prompt_eval_count":92,"eval_count":27}`,
			}
			for _, line := range lines {
				_, _ = fmt.Fprintln(w, line)
				if flusher != nil {
					flusher.Flush()
				}
			}

		case r.Method == http.MethodPost && r.URL.Path == "/api/embed":
			if useLegacyEmbed.Load() {
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"model":"nomic-embed-text","embeddings":[[0.1,0.2],[0.3,0.4]]}`))

		case r.Method == http.MethodPost && r.URL.Path == "/api/embeddings":
			legacyEmbedCalls.Add(1)
			var body struct {
				Prompt string `json:"prompt"`
			}
			_ = json.NewDecoder(r.Body).Decode(&body)
			w.Header().Set("Content-Type", "application/json")
			if body.Prompt == "one" {
				_, _ = w.Write([]byte(`{"embedding":[0.9,0.1]}`))
			} else {
				_, _ = w.Write([]byte(`{"embedding":[0.1,0.9]}`))
			}

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	if got := normalizeOllamaBaseURL(""); got != defaultOllamaBaseURL {
		t.Fatalf("expected default ollama URL, got %q", got)
	}
	if got := normalizeOllamaBaseURL("http://127.0.0.1:11434/api/"); got != "http://127.0.0.1:11434" {
		t.Fatalf("unexpected normalized ollama URL: %q", got)
	}

	// Keyless setup: SecretStore is completely empty AND also verify ErrSecretNotFound resolver works.
	cfgMgr := newProtocolTestConfigManager(t, config.ModelProviderConfig{
		ID:           "ollama-local",
		Name:         "Local Ollama",
		Protocol:     ProtocolOllama,
		BaseURL:      srv.URL,
		DefaultModel: "qwen3:8b",
		Enabled:      true,
	}, config.ModelRoles{
		PrimaryProviderID:   "ollama-local",
		PrimaryModel:        "qwen3:8b",
		EmbeddingProviderID: "ollama-local",
		EmbeddingModel:      "nomic-embed-text",
	}, map[string]any{
		"max_retries": 0,
	})

	provider := NewOllamaProvider("ollama-local", cfgMgr, errNotFoundCredResolver{}, nil, nil)

	// 1. ListModels works with no API key.
	models, err := provider.ListModels(context.Background())
	if err != nil {
		t.Fatalf("Ollama ListModels failed without API key: %v", err)
	}
	if capturedAuth != "" {
		t.Fatalf("expected empty Authorization header for keyless Ollama, got %q", capturedAuth)
	}
	if len(models) != 2 || models[0].ID != "nomic-embed-text:latest" || models[1].ID != "qwen3:8b" {
		t.Fatalf("unexpected Ollama models: %+v", models)
	}

	// 2. ChatStream parses NDJSON thinking + content + tool_calls + eval counts.
	ch, err := provider.ChatStream(context.Background(), sdk.ChatRequest{
		Model: "qwen3:8b",
		Messages: []sdk.ChatMessage{
			{Role: "system", Content: "Helpful local assistant."},
			{Role: "user", Content: "Read go.mod"},
		},
		Tools: []sdk.ToolSchema{
			{
				Name:        "fs_read",
				Description: "Read a file",
				Parameters:  json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"}}}`),
			},
		},
	})
	if err != nil {
		t.Fatalf("Ollama ChatStream failed: %v", err)
	}

	resp, err := AggregateStream(ch, nil)
	if err != nil {
		t.Fatalf("Ollama AggregateStream failed: %v", err)
	}
	if capturedChatBody["stream"] != true || capturedChatBody["tools"] == nil {
		t.Fatalf("expected stream=true and tools in Ollama request, got %+v", capturedChatBody)
	}
	if resp.Reasoning != "Analyzing request..." {
		t.Fatalf("unexpected Ollama reasoning: %q", resp.Reasoning)
	}
	if resp.Content != "Sure, reading file." {
		t.Fatalf("unexpected Ollama content: %q", resp.Content)
	}
	if resp.PromptTokens != 92 || resp.OutputTokens != 27 {
		t.Fatalf("unexpected Ollama usage: prompt=%d output=%d", resp.PromptTokens, resp.OutputTokens)
	}
	if resp.FinishReason != "tool_calls" {
		t.Fatalf("expected finish_reason='tool_calls', got %q", resp.FinishReason)
	}
	if len(resp.ToolCalls) != 1 || resp.ToolCalls[0].Name != "fs_read" || string(resp.ToolCalls[0].Arguments) != `{"path":"go.mod"}` || resp.ToolCalls[0].ID == "" {
		t.Fatalf("unexpected Ollama tool calls: %+v", resp.ToolCalls)
	}

	// 3. Embed via /api/embed.
	vecs, err := provider.Embed(context.Background(), []string{"one", "two"})
	if err != nil {
		t.Fatalf("Ollama Embed failed: %v", err)
	}
	if len(vecs) != 2 || vecs[0][0] != 0.1 || vecs[1][1] != 0.4 {
		t.Fatalf("unexpected Ollama embeddings: %+v", vecs)
	}

	// 4. Embed fallback to /api/embeddings when /api/embed returns 404.
	useLegacyEmbed.Store(true)
	legacyVecs, err := provider.Embed(context.Background(), []string{"one", "two"})
	if err != nil {
		t.Fatalf("Ollama legacy Embed fallback failed: %v", err)
	}
	if legacyEmbedCalls.Load() != 2 {
		t.Fatalf("expected 2 legacy /api/embeddings calls, got %d", legacyEmbedCalls.Load())
	}
	if len(legacyVecs) != 2 || legacyVecs[0][0] != 0.9 || legacyVecs[1][1] != 0.9 {
		t.Fatalf("unexpected legacy Ollama embeddings: %+v", legacyVecs)
	}
}

func TestNewModelProviderAndFetchModelsForProtocol(t *testing.T) {
	// Dispatch tests for NewModelProvider.
	cases := []struct {
		protocol string
		wantType string
	}{
		{"", "*agent.OpenAIProvider"},
		{ProtocolOpenAICompatible, "*agent.OpenAIProvider"},
		{ProtocolAnthropic, "*agent.AnthropicProvider"},
		{ProtocolGemini, "*agent.GeminiProvider"},
		{ProtocolOllama, "*agent.OllamaProvider"},
	}
	for _, tc := range cases {
		p, err := NewModelProvider(config.ModelProviderConfig{
			ID:       "p-" + tc.protocol,
			Protocol: tc.protocol,
			BaseURL:  "http://127.0.0.1:9999",
		}, nil, nil)
		if err != nil {
			t.Fatalf("NewModelProvider(%q) error: %v", tc.protocol, err)
		}
		if got := fmt.Sprintf("%T", p); got != tc.wantType {
			t.Fatalf("NewModelProvider(%q) = %s, want %s", tc.protocol, got, tc.wantType)
		}
	}

	if _, err := NewModelProvider(config.ModelProviderConfig{
		ID:       "bad",
		Protocol: "unsupported_proto",
	}, nil, nil); err == nil {
		t.Fatalf("expected error for unsupported protocol")
	}

	// Unified mock server handling all 4 protocols' model listing endpoints.
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v1/models":
			if r.Header.Get("anthropic-version") != "" {
				if r.Header.Get("x-api-key") != "ant-key" {
					w.WriteHeader(http.StatusUnauthorized)
					return
				}
				_, _ = w.Write([]byte(`{"data":[{"id":"claude-opus-4-6","display_name":"Claude Opus 4.6"}]}`))
				return
			}
			if r.Header.Get("Authorization") != "Bearer oai-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"data":[{"id":"gpt-4o","name":"GPT-4o"}]}`))

		case "/v1beta/models":
			if r.Header.Get("x-goog-api-key") != "gem-key" {
				w.WriteHeader(http.StatusUnauthorized)
				return
			}
			_, _ = w.Write([]byte(`{"models":[{"name":"models/gemini-2.5-flash","displayName":"Gemini 2.5 Flash"}]}`))

		case "/api/tags":
			_, _ = w.Write([]byte(`{"models":[{"name":"llama3.2:latest"}]}`))

		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	ctx := context.Background()

	oaiModels, err := FetchModelsForProtocol(ctx, ProtocolOpenAICompatible, srv.URL+"/v1", "oai-key", "", nil)
	if err != nil || len(oaiModels) != 1 || oaiModels[0].ID != "gpt-4o" {
		t.Fatalf("FetchModelsForProtocol(openai_compatible) = %+v, err=%v", oaiModels, err)
	}

	antModels, err := FetchModelsForProtocol(ctx, ProtocolAnthropic, srv.URL, "ant-key", "", nil)
	if err != nil || len(antModels) != 1 || antModels[0].ID != "claude-opus-4-6" {
		t.Fatalf("FetchModelsForProtocol(anthropic) = %+v, err=%v", antModels, err)
	}

	gemModels, err := FetchModelsForProtocol(ctx, ProtocolGemini, srv.URL, "gem-key", "", nil)
	if err != nil || len(gemModels) != 1 || gemModels[0].ID != "gemini-2.5-flash" {
		t.Fatalf("FetchModelsForProtocol(gemini) = %+v, err=%v", gemModels, err)
	}

	ollamaModels, err := FetchModelsForProtocol(ctx, ProtocolOllama, srv.URL, "", "", nil)
	if err != nil || len(ollamaModels) != 1 || ollamaModels[0].ID != "llama3.2:latest" {
		t.Fatalf("FetchModelsForProtocol(ollama) = %+v, err=%v", ollamaModels, err)
	}

	// Verify Anthropic fallback works via FetchModelsForProtocol when server lacks /v1/models.
	noModelsSrv := httptest.NewServer(http.NotFoundHandler())
	defer noModelsSrv.Close()
	antFallback, err := FetchModelsForProtocol(ctx, ProtocolAnthropic, noModelsSrv.URL, "ant-key", "", nil)
	if err != nil || len(antFallback) == 0 {
		t.Fatalf("FetchModelsForProtocol(anthropic fallback) = %+v, err=%v", antFallback, err)
	}

	if _, err := FetchModelsForProtocol(ctx, "bogus", srv.URL, "", "", nil); err == nil {
		t.Fatalf("expected error for unsupported protocol in FetchModelsForProtocol")
	}

	// Verify NewModelProvider fallbackCfg allows calling an OpenAI provider without cfgMgr.
	oaiDirect, err := NewModelProvider(config.ModelProviderConfig{
		ID:       "direct-oai",
		Protocol: ProtocolOpenAICompatible,
		BaseURL:  srv.URL + "/v1",
	}, nil, staticCredentialResolver{apiKey: "oai-key"})
	if err != nil {
		t.Fatalf("NewModelProvider direct-oai failed: %v", err)
	}
	directList, err := oaiDirect.ListModels(ctx)
	if err != nil || len(directList) != 1 || directList[0].ID != "gpt-4o" {
		t.Fatalf("direct-oai ListModels failed: %+v, err=%v", directList, err)
	}
	if !errors.Is(ErrAnthropicEmbedUnsupported, ErrAnthropicEmbedUnsupported) {
		t.Fatalf("sentinel error check failed")
	}
}
