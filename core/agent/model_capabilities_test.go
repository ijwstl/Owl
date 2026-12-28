package agent

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/pkg/sdk"
)

func TestResolveModelMaxContextAndCapabilities(t *testing.T) {
	cfg := config.DefaultEffectiveConfig()
	cfg.Runtime.DefaultMaxContextTokens = 128000
	cfg.Models.Providers = []config.ModelProviderConfig{
		{
			ID:       "prov-1",
			Name:     "Multi",
			Protocol: ProtocolOpenAICompatible,
			BaseURL:  "https://example.com/v1",
			Enabled:  true,
			Capabilities: sdk.ModelCapabilities{
				ToolCalling: true,
				MaxContext:  200000,
			},
			Models: []config.ModelConfig{
				{
					ID:      "gemini-2.5-pro",
					Enabled: true,
					Capabilities: sdk.ModelCapabilities{
						ToolCalling:    true,
						Vision:         true,
						Reasoning:      true,
						MaxContext:     1000000,
						ThinkingEffort: "high",
					},
				},
				{
					ID:      "gpt-4o-mini",
					Enabled: true,
					Capabilities: sdk.ModelCapabilities{
						ToolCalling: true,
						Vision:      true,
						MaxContext:  128000,
					},
				},
			},
		},
	}

	if got := cfg.ResolveModelMaxContext("prov-1", "gemini-2.5-pro"); got != 1000000 {
		t.Fatalf("expected 1000000 for gemini-2.5-pro, got %d", got)
	}
	if got := cfg.ResolveModelMaxContext("prov-1", "gpt-4o-mini"); got != 128000 {
		t.Fatalf("expected 128000 for gpt-4o-mini, got %d", got)
	}
	if got := cfg.ResolveModelMaxContext("prov-1", "unknown-model"); got != 200000 {
		t.Fatalf("expected provider fallback 200000, got %d", got)
	}
	if got := cfg.ResolveModelMaxContext("missing-provider", "unknown"); got != 128000 {
		t.Fatalf("expected runtime fallback 128000, got %d", got)
	}

	caps := cfg.ResolveModelCapabilities("prov-1", "gemini-2.5-pro")
	if !caps.Vision || !caps.Reasoning || caps.ThinkingEffort != "high" {
		t.Fatalf("unexpected resolved capabilities: %+v", caps)
	}
}

func TestThinkingEffortBuildersAcrossProtocols(t *testing.T) {
	temp := 0.7
	req := sdk.ChatRequest{
		Model:          "test-model",
		Messages:       []sdk.ChatMessage{{Role: "user", Content: "hi"}},
		Temperature:    &temp,
		ThinkingEffort: "high",
	}

	// OpenAI
	oai := buildOpenAIChatRequest("o3", req)
	if oai.ReasoningEffort != "high" {
		t.Fatalf("expected openai reasoning_effort=high, got %q", oai.ReasoningEffort)
	}

	// Anthropic: thinking enabled must raise max_tokens > budget_tokens and clear temperature
	ant := buildAnthropicRequest("claude-sonnet-4-6", req)
	if ant.Thinking == nil || ant.Thinking.Type != "enabled" || ant.Thinking.BudgetTokens != 16384 {
		t.Fatalf("unexpected anthropic thinking config: %+v", ant.Thinking)
	}
	if ant.MaxTokens <= ant.Thinking.BudgetTokens {
		t.Fatalf("expected anthropic max_tokens > budget_tokens, got max=%d budget=%d", ant.MaxTokens, ant.Thinking.BudgetTokens)
	}
	if ant.Temperature != nil {
		t.Fatalf("expected anthropic temperature nil when thinking is enabled")
	}

	// Gemini
	gem := buildGeminiGenerateRequest(req)
	if gem.GenerationConfig == nil || gem.GenerationConfig.ThinkingConfig == nil ||
		gem.GenerationConfig.ThinkingConfig.ThinkingBudget == nil ||
		*gem.GenerationConfig.ThinkingConfig.ThinkingBudget != 24576 {
		t.Fatalf("unexpected gemini thinkingConfig: %+v", gem.GenerationConfig)
	}

	// Ollama
	oll := buildOllamaChatRequest("qwen3:8b", req)
	if v, ok := oll.Think.(bool); !ok || !v {
		t.Fatalf("expected ollama think=true, got %#v", oll.Think)
	}

	reqOff := req
	reqOff.ThinkingEffort = "off"
	ollOff := buildOllamaChatRequest("qwen3:8b", reqOff)
	if v, ok := ollOff.Think.(bool); !ok || v {
		t.Fatalf("expected ollama think=false, got %#v", ollOff.Think)
	}
}

func TestInferModelCapabilities(t *testing.T) {
	gem := InferModelCapabilities(ProtocolGemini, "gemini-2.5-pro", sdk.ModelCapabilities{})
	if !gem.Vision || !gem.Reasoning || gem.MaxContext != 1000000 || gem.ThinkingEffort != "medium" {
		t.Fatalf("unexpected gemini inferred caps: %+v", gem)
	}

	vl := InferModelCapabilities(ProtocolOpenAICompatible, "qwen2.5-vl-72b", sdk.ModelCapabilities{})
	if !vl.Vision || vl.MaxContext != 128000 {
		t.Fatalf("unexpected qwen-vl inferred caps: %+v", vl)
	}

	ds := InferModelCapabilities(ProtocolOpenAICompatible, "deepseek-reasoner", sdk.ModelCapabilities{})
	if !ds.Reasoning || ds.ThinkingEffort != "high" {
		t.Fatalf("unexpected deepseek-reasoner caps: %+v", ds)
	}

	glm := InferModelCapabilities(ProtocolOpenAICompatible, "glm-4.6", sdk.ModelCapabilities{})
	if !glm.Reasoning || glm.MaxContext != 200000 || glm.ThinkingEffort != "medium" {
		t.Fatalf("unexpected glm-4.6 caps: %+v", glm)
	}
}

func TestOpenAIVendorThinkingBuilders(t *testing.T) {
	req := sdk.ChatRequest{
		Messages:       []sdk.ChatMessage{{Role: "user", Content: "hi"}},
		ThinkingEffort: "medium",
	}

	// DashScope uses enable_thinking + thinking_budget
	qwen := buildOpenAIChatRequestForBaseURL("https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3-max", req)
	if qwen.EnableThinking == nil || !*qwen.EnableThinking || qwen.ThinkingBudget != 8192 || qwen.ReasoningEffort != "" {
		t.Fatalf("unexpected dashscope thinking payload: %+v", qwen)
	}

	// Zhipu uses thinking.type = enabled/disabled
	zhipu := buildOpenAIChatRequestForBaseURL("https://open.bigmodel.cn/api/paas/v4", "glm-4.6", req)
	if zhipu.Thinking == nil || zhipu.Thinking.Type != "enabled" || zhipu.ReasoningEffort != "" {
		t.Fatalf("unexpected zhipu thinking payload: %+v", zhipu)
	}

	// Volcengine Ark uses thinking.type + reasoning_effort
	ark := buildOpenAIChatRequestForBaseURL("https://ark.cn-beijing.volces.com/api/v3", "doubao-seed-1-6", req)
	if ark.Thinking == nil || ark.Thinking.Type != "enabled" || ark.ReasoningEffort != "medium" {
		t.Fatalf("unexpected volcengine thinking payload: %+v", ark)
	}

	reqOff := req
	reqOff.ThinkingEffort = "off"
	qwenOff := buildOpenAIChatRequestForBaseURL("https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen3-max", reqOff)
	if qwenOff.EnableThinking == nil || *qwenOff.EnableThinking {
		t.Fatalf("expected dashscope enable_thinking=false, got %+v", qwenOff)
	}
}

func TestMultiLevelThinkingEffortAndQwenPawCatalogInference(t *testing.T) {
	// Verify all 8 canonical levels normalize cleanly
	for _, lvl := range CanonicalThinkingEffortLevels {
		if got := NormalizeThinkingEffort(lvl); got != lvl {
			t.Fatalf("NormalizeThinkingEffort(%q) = %q, want %q", lvl, got, lvl)
		}
	}
	if got := NormalizeThinkingEffort("off"); got != "none" {
		t.Fatalf("expected legacy 'off' to normalize to 'none', got %q", got)
	}

	// Verify extended tiers across OpenAI / Anthropic / Gemini / DashScope / DeepSeek
	reqXHigh := sdk.ChatRequest{
		Messages:       []sdk.ChatMessage{{Role: "user", Content: "solve"}},
		ThinkingEffort: "xhigh",
	}
	if got := buildOpenAIChatRequest("gpt-6.2-sol", reqXHigh); got.ReasoningEffort != "xhigh" {
		t.Fatalf("expected openai reasoning_effort=xhigh, got %q", got.ReasoningEffort)
	}
	if got := buildAnthropicRequest("claude-opus-5", reqXHigh); got.Thinking == nil || got.Thinking.BudgetTokens != 24576 {
		t.Fatalf("expected anthropic xhigh budget=24576, got %+v", got.Thinking)
	}
	if got := buildGeminiGenerateRequest(reqXHigh); got.GenerationConfig == nil || got.GenerationConfig.ThinkingConfig == nil || *got.GenerationConfig.ThinkingConfig.ThinkingBudget != 32768 {
		t.Fatalf("expected gemini xhigh budget=32768, got %+v", got.GenerationConfig)
	}
	if got := buildOpenAIChatRequestForBaseURL("https://dashscope.aliyuncs.com/compatible-mode/v1", "qwen4-max", reqXHigh); got.ThinkingBudget != 32768 {
		t.Fatalf("expected dashscope xhigh budget=32768, got %+v", got)
	}
	reqMax := reqXHigh
	reqMax.ThinkingEffort = "max"
	if got := buildOpenAIChatRequestForBaseURL("https://api.deepseek.com/v1", "deepseek-v4-pro", reqMax); got.Thinking == nil || got.Thinking.Type != "enabled" || got.ReasoningEffort != "max" {
		t.Fatalf("expected deepseek max thinking payload, got %+v", got)
	}
	reqNone := reqXHigh
	reqNone.ThinkingEffort = "none"
	if got := buildOpenAIChatRequestForBaseURL("https://api.deepseek.com/v1", "deepseek-v4-pro", reqNone); got.Thinking == nil || got.Thinking.Type != "disabled" {
		t.Fatalf("expected deepseek disabled thinking for none, got %+v", got)
	}

	// Verify QwenPaw catalog model inference
	qwen4 := InferModelCapabilities(ProtocolOpenAICompatible, "qwen4-max", sdk.ModelCapabilities{})
	if !qwen4.Vision || !qwen4.Reasoning || qwen4.MaxContext != 1000000 || qwen4.MaxOutputTokens != 262144 || qwen4.ThinkingEffortOptions == nil || len(*qwen4.ThinkingEffortOptions) != 4 {
		t.Fatalf("unexpected qwen4-max inferred caps: %+v", qwen4)
	}
	dsFlash := InferModelCapabilities(ProtocolOpenAICompatible, "deepseek-flash", sdk.ModelCapabilities{})
	if !dsFlash.Vision || !dsFlash.Reasoning || dsFlash.MaxContext != 1048576 || dsFlash.MaxOutputTokens != 393216 || dsFlash.ThinkingEffortOptions == nil {
		t.Fatalf("unexpected deepseek-flash inferred caps: %+v", dsFlash)
	}
	gem4 := InferModelCapabilities(ProtocolGemini, "gemini-4-neon", sdk.ModelCapabilities{})
	if !gem4.Vision || !gem4.Reasoning || gem4.MaxContext != 1048576 || gem4.ThinkingEffortOptions == nil || len(*gem4.ThinkingEffortOptions) != 4 {
		t.Fatalf("unexpected gemini-4-neon inferred caps: %+v", gem4)
	}

	// Verify nil vs empty ThinkingEffortOptions JSON semantics
	unsetCaps := sdk.ModelCapabilities{ToolCalling: true}
	unsetJSON, _ := json.Marshal(unsetCaps)
	if strings.Contains(string(unsetJSON), "thinking_effort_options") {
		t.Fatalf("expected nil ThinkingEffortOptions to be omitted, got %s", string(unsetJSON))
	}
	disabledCaps := sdk.ModelCapabilities{
		ToolCalling:           true,
		ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr(),
	}
	disabledJSON, _ := json.Marshal(disabledCaps)
	if !strings.Contains(string(disabledJSON), `"thinking_effort_options":[]`) {
		t.Fatalf("expected empty slice ThinkingEffortOptions to serialize as [], got %s", string(disabledJSON))
	}
}
