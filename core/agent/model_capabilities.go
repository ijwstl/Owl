package agent

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/owl-agent/owl/pkg/sdk"
)

// probePixelPNGBase64 is a minimal valid 1x1 transparent PNG used to probe multimodal vision support.
const probePixelPNGBase64 = "iVBORw0KGgoAAAANSUhEUgAAAAEAAAABCAQAAAC1HAwCAAAAC0lEQVR42mNkYAAAAAYAAjCB0C8AAAAASUVORK5CYII="

// ModelProbeResult reports live capability detection results for a single model.
type ModelProbeResult struct {
	ProviderID    string `json:"provider_id,omitempty"`
	ModelID       string `json:"model_id"`
	Vision        bool   `json:"vision"`
	ToolCalling   bool   `json:"tool_calling"`
	Reasoning     bool   `json:"reasoning"`
	MaxContext    int    `json:"max_context,omitempty"`
	LatencyMs     int64  `json:"latency_ms"`
	DetectedBy    string `json:"detected_by"` // "active_probe" | "ollama_show" | "heuristic"
	Message       string `json:"message,omitempty"`
	VisionError   string `json:"vision_error,omitempty"`
}

// CanonicalThinkingEffortLevels lists all supported thinking intensity levels in ascending order.
var CanonicalThinkingEffortLevels = []string{
	"none",
	"minimal",
	"low",
	"medium",
	"high",
	"xhigh",
	"max",
	"ultra",
}

// NormalizeThinkingEffort normalizes thinking effort strings to canonical values:
// "", "none", "minimal", "low", "medium", "high", "xhigh", "max", "ultra".
// Legacy aliases such as "off" / "disabled" map to "none"; "auto" / "default" map to "".
func NormalizeThinkingEffort(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "auto", "default":
		return ""
	case "none", "off", "disabled", "disable":
		return "none"
	case "minimal", "min":
		return "minimal"
	case "low":
		return "low"
	case "medium", "mid", "moderate", "balanced":
		return "medium"
	case "high":
		return "high"
	case "xhigh", "extra_high", "extra-high", "extra high", "deep":
		return "xhigh"
	case "max", "maximum":
		return "max"
	case "ultra":
		return "ultra"
	default:
		return ""
	}
}

// InferModelCapabilities fills unset capability fields from well-known model naming conventions
// (aligned with QwenPaw's provider catalog) while always preserving explicit remote-reported values.
func InferModelCapabilities(protocol, modelID string, remote sdk.ModelCapabilities) sdk.ModelCapabilities {
	id := strings.ToLower(strings.TrimSpace(modelID))
	proto := NormalizeProtocol(protocol)

	out := remote
	if id == "" {
		return out
	}

	isEmbed := strings.Contains(id, "embed") ||
		strings.Contains(id, "bge-") ||
		strings.Contains(id, "rerank") ||
		strings.Contains(id, "text-embedding")

	if isEmbed {
		out.ToolCalling = false
		out.Vision = false
		out.Reasoning = false
		if out.MaxContext <= 0 {
			out.MaxContext = 8192
		}
		return out
	}

	// Default tool calling to true for modern chat models unless clearly legacy.
	if !out.ToolCalling {
		out.ToolCalling = true
	}

	// Vision inference
	if !out.Vision {
		switch {
		case proto == ProtocolAnthropic && (strings.Contains(id, "claude-") || strings.Contains(id, "minimax-m3") || strings.Contains(id, "minimax-m4") || strings.Contains(id, "deepseek-flash")):
			out.Vision = true
		case proto == ProtocolGemini && strings.Contains(id, "gemini"):
			out.Vision = true
		case strings.Contains(id, "gpt-4o"),
			strings.Contains(id, "gpt-4.1"),
			strings.Contains(id, "gpt-4.5"),
			strings.Contains(id, "gpt-5"),
			strings.Contains(id, "gpt-6"),
			strings.Contains(id, "o3"),
			strings.Contains(id, "o4"),
			strings.Contains(id, "gemini-"),
			strings.Contains(id, "claude-3"),
			strings.Contains(id, "claude-4"),
			strings.Contains(id, "claude-5"),
			strings.Contains(id, "claude-sonnet"),
			strings.Contains(id, "claude-opus"),
			strings.Contains(id, "claude-haiku"),
			strings.Contains(id, "claude-fable"),
			strings.Contains(id, "-vl"),
			strings.Contains(id, "_vl"),
			strings.Contains(id, "vision"),
			strings.Contains(id, "llava"),
			strings.Contains(id, "pixtral"),
			strings.Contains(id, "minicpm-v"),
			strings.Contains(id, "qwen4"),
			strings.Contains(id, "qwen3.8"),
			strings.Contains(id, "qwen3.7-plus"),
			strings.Contains(id, "qwen3.6"),
			strings.Contains(id, "qwen3.5"),
			strings.Contains(id, "qwen-omni"),
			strings.Contains(id, "qwen2.5-omni"),
			strings.Contains(id, "qwen3-omni"),
			strings.Contains(id, "deepseek-v4.1-flash"),
			strings.Contains(id, "deepseek-v4-1-flash"),
			strings.Contains(id, "deepseek-flash"),
			strings.Contains(id, "glm-4v"),
			strings.Contains(id, "glm-4.5v"),
			strings.Contains(id, "glm-4.6v"),
			strings.Contains(id, "glm-5v"),
			strings.Contains(id, "glm-5.3-flash"),
			strings.Contains(id, "glm-5-3-flash"),
			strings.Contains(id, "glm-5.4"),
			strings.Contains(id, "glm-5-4"),
			strings.Contains(id, "kimi-vl"),
			strings.Contains(id, "kimi-k2.5"),
			strings.Contains(id, "kimi-k3"),
			strings.Contains(id, "kimi-for-coding"),
			strings.HasPrefix(id, "k3.1"),
			strings.Contains(id, "doubao-seed"),
			strings.Contains(id, "minimax-m3"),
			strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "mimo-v2.6"),
			strings.Contains(id, "step-5"),
			strings.Contains(id, "step-1v"),
			strings.Contains(id, "step-1o"),
			strings.Contains(id, "step-r1-v"),
			strings.Contains(id, "grok-3"),
			strings.Contains(id, "grok-4"),
			strings.Contains(id, "llama-4"):
			out.Vision = true
		}
	}

	// Reasoning / thinking inference
	if !out.Reasoning {
		switch {
		case strings.HasPrefix(id, "o1"),
			strings.HasPrefix(id, "o3"),
			strings.HasPrefix(id, "o4"),
			strings.Contains(id, "/o1"),
			strings.Contains(id, "/o3"),
			strings.Contains(id, "/o4"),
			strings.Contains(id, "gpt-5"),
			strings.Contains(id, "gpt-6"),
			strings.Contains(id, "reasoner"),
			strings.Contains(id, "thinking"),
			strings.Contains(id, "deepseek-r1"),
			strings.Contains(id, "deepseek-v3.1"),
			strings.Contains(id, "deepseek-v4"),
			strings.Contains(id, "deepseek-flash"),
			strings.Contains(id, "qwq"),
			strings.Contains(id, "qwen3"),
			strings.Contains(id, "qwen4"),
			strings.Contains(id, "claude-3-7"),
			strings.Contains(id, "claude-3.7"),
			strings.Contains(id, "claude-sonnet-4"),
			strings.Contains(id, "claude-opus-4"),
			strings.Contains(id, "claude-haiku-4"),
			strings.Contains(id, "claude-sonnet-5"),
			strings.Contains(id, "claude-opus-5"),
			strings.Contains(id, "claude-haiku-5"),
			strings.Contains(id, "claude-fable-5"),
			strings.Contains(id, "gemini-2.5"),
			strings.Contains(id, "gemini-3"),
			strings.Contains(id, "gemini-4"),
			strings.Contains(id, "gemini-helium"),
			strings.Contains(id, "kimi-k2"),
			strings.Contains(id, "kimi-k3"),
			strings.Contains(id, "kimi-for-coding"),
			strings.HasPrefix(id, "k3.1"),
			strings.Contains(id, "glm-z1"),
			strings.Contains(id, "glm-4.5"),
			strings.Contains(id, "glm-4.6"),
			strings.Contains(id, "glm-4.7"),
			strings.Contains(id, "glm-5"),
			strings.Contains(id, "doubao-seed"),
			strings.Contains(id, "minimax-m1"),
			strings.Contains(id, "minimax-m2"),
			strings.Contains(id, "minimax-m3"),
			strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "mimo-v2.6"),
			strings.Contains(id, "hunyuan-t1"),
			strings.Contains(id, "step-r1"),
			strings.Contains(id, "grok-3-mini"),
			strings.Contains(id, "grok-4"),
			strings.Contains(id, "magistral"):
			out.Reasoning = true
		}
	}

	// Built-in selectable thinking effort tiers (matched from QwenPaw catalog)
	if out.ThinkingEffortOptions == nil && out.Reasoning {
		switch {
		case strings.Contains(id, "qwen4-max"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "high", "xhigh")
		case strings.Contains(id, "qwen3.8"),
			strings.Contains(id, "qwen3.7"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high")
		case strings.Contains(id, "deepseek-v4.1-flash"),
			strings.Contains(id, "deepseek-v4-1-flash"),
			strings.Contains(id, "deepseek-flash"),
			strings.Contains(id, "deepseek-v4-pro"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "high", "max")
		case strings.Contains(id, "glm-5.4"),
			strings.Contains(id, "glm-5-4"),
			strings.Contains(id, "glm-5.3"),
			strings.Contains(id, "glm-5-3"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "high", "max")
		case strings.Contains(id, "kimi-k3.1"),
			strings.Contains(id, "kimi-k3-1"),
			strings.HasPrefix(id, "k3.1"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "high", "max")
		case strings.Contains(id, "kimi-for-coding"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "high", "max")
		case strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "minimax-m3.1"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high", "xhigh", "max")
		case strings.Contains(id, "gpt-6.3"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high", "xhigh")
		case strings.Contains(id, "gpt-6.1-terra"),
			strings.Contains(id, "gpt-6-luna"),
			strings.Contains(id, "gpt-6-sol"),
			strings.Contains(id, "gpt-5.6"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "xhigh", "max")
		case strings.Contains(id, "gpt-6"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high", "xhigh", "max")
		case strings.Contains(id, "gpt-5.2"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "xhigh")
		case strings.Contains(id, "gpt-5"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high")
		case strings.Contains(id, "claude-opus-5-5"),
			strings.Contains(id, "claude-sonnet-5-5"),
			strings.Contains(id, "claude-fable-5-2"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high", "xhigh", "max")
		case strings.Contains(id, "claude-opus-5"),
			strings.Contains(id, "claude-sonnet-5"),
			strings.Contains(id, "claude-haiku-5"),
			strings.Contains(id, "claude-fable-5"),
			strings.Contains(id, "claude-opus-4-8"),
			strings.Contains(id, "claude-opus-4-7"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "xhigh", "max")
		case strings.Contains(id, "claude-opus-4-6"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "max")
		case strings.Contains(id, "claude-sonnet-4-6"),
			strings.Contains(id, "claude-opus-4-5"),
			strings.Contains(id, "claude-haiku-4-5"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high")
		case strings.Contains(id, "gemini-helium"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("minimal", "low", "medium", "high", "xhigh")
		case strings.Contains(id, "gemini-4-neon"),
			strings.Contains(id, "gemini-4-hydrogen"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high", "xhigh")
		case strings.Contains(id, "gemini-4-carbon"),
			strings.Contains(id, "gemini-3.1-pro"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high")
		case strings.Contains(id, "gemini-3-flash"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("minimal", "low", "medium", "high")
		case strings.Contains(id, "gemini-2.5"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high")
		case strings.HasPrefix(id, "o3"),
			strings.Contains(id, "/o3"),
			strings.HasPrefix(id, "o4"),
			strings.Contains(id, "/o4"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("low", "medium", "high")
		case strings.Contains(id, "doubao-seed"):
			out.ThinkingEffortOptions = sdk.ThinkingEffortOptionsPtr("none", "minimal", "low", "medium", "high")
		}
	}

	// Built-in default thinking effort recommendation for known reasoning models.
	if strings.TrimSpace(out.ThinkingEffort) == "" && out.Reasoning {
		switch {
		case strings.Contains(id, "deepseek-r1"),
			strings.Contains(id, "deepseek-v4"),
			strings.Contains(id, "deepseek-flash"),
			strings.Contains(id, "reasoner"),
			strings.Contains(id, "qwq"),
			strings.Contains(id, "thinking"),
			strings.Contains(id, "qwen4-max"),
			strings.Contains(id, "glm-5.4"),
			strings.Contains(id, "glm-5-4"),
			strings.Contains(id, "kimi-k3"),
			strings.HasPrefix(id, "k3.1"),
			strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "gpt-6"),
			strings.Contains(id, "opus-4"),
			strings.Contains(id, "opus-5"),
			strings.Contains(id, "fable-5"),
			strings.Contains(id, "gemini-4-neon"),
			strings.Contains(id, "gemini-4-hydrogen"),
			strings.Contains(id, "gemini-helium"),
			strings.Contains(id, "hunyuan-t1"),
			strings.Contains(id, "minimax-m1"),
			strings.HasPrefix(id, "o3"),
			strings.Contains(id, "/o3"):
			out.ThinkingEffort = "high"
		case strings.Contains(id, "flash-lite"),
			strings.Contains(id, "haiku-4"),
			strings.Contains(id, "haiku-5"),
			strings.Contains(id, "glm-4.5-air"):
			out.ThinkingEffort = "low"
		case strings.Contains(id, "gpt-5"),
			strings.HasPrefix(id, "o4"),
			strings.Contains(id, "/o4"),
			strings.Contains(id, "sonnet-4"),
			strings.Contains(id, "sonnet-5"),
			strings.Contains(id, "claude-3-7"),
			strings.Contains(id, "claude-3.7"),
			strings.Contains(id, "gemini-2.5"),
			strings.Contains(id, "gemini-3"),
			strings.Contains(id, "gemini-4"),
			strings.Contains(id, "qwen3"),
			strings.Contains(id, "qwen4"),
			strings.Contains(id, "glm-4.5"),
			strings.Contains(id, "glm-4.6"),
			strings.Contains(id, "glm-4.7"),
			strings.Contains(id, "glm-5"),
			strings.Contains(id, "doubao-seed"),
			strings.Contains(id, "minimax-m2"),
			strings.Contains(id, "minimax-m3"),
			strings.Contains(id, "grok-3-mini"),
			strings.Contains(id, "grok-4"),
			strings.Contains(id, "magistral"):
			out.ThinkingEffort = "medium"
		}
	}

	// Context window inference (exact decimal & binary sizes aligned with QwenPaw catalog)
	if out.MaxContext <= 0 {
		switch {
		case strings.Contains(id, "gemini-1.5-pro"):
			out.MaxContext = 2000000
		case strings.Contains(id, "gpt-6"),
			strings.Contains(id, "gpt-5.6"),
			strings.Contains(id, "gpt-5.4") && !strings.Contains(id, "mini") && !strings.Contains(id, "nano"):
			out.MaxContext = 1050000
		case strings.Contains(id, "gemini-4"),
			strings.Contains(id, "gemini-helium"),
			strings.Contains(id, "gemini-3"),
			strings.Contains(id, "deepseek-v4"),
			strings.Contains(id, "deepseek-flash"),
			strings.Contains(id, "glm-5.4"),
			strings.Contains(id, "glm-5-4"),
			strings.Contains(id, "glm-5.3"),
			strings.Contains(id, "glm-5-3"),
			strings.Contains(id, "glm-5.2"),
			strings.Contains(id, "glm-5-2"),
			strings.Contains(id, "kimi-k3"),
			strings.HasPrefix(id, "k3.1"),
			strings.Contains(id, "kimi-for-coding") && !strings.Contains(id, "highspeed"),
			strings.Contains(id, "doubao-seed-2.2"),
			strings.Contains(id, "doubao-seed-2-2"),
			strings.Contains(id, "doubao-seed-2.1"),
			strings.Contains(id, "doubao-seed-2-1"),
			strings.Contains(id, "doubao-seed-evolving"),
			strings.Contains(id, "mimo-v2.6"),
			strings.Contains(id, "step-5"):
			out.MaxContext = 1048576
		case strings.Contains(id, "gpt-4.1"):
			out.MaxContext = 1047576
		case strings.Contains(id, "gemini-"),
			strings.Contains(id, "qwen4"),
			strings.Contains(id, "qwen3.8"),
			strings.Contains(id, "qwen3.7"),
			strings.Contains(id, "qwen3.6"),
			strings.Contains(id, "qwen3.5"),
			strings.Contains(id, "qwen-long"),
			strings.Contains(id, "qwen3-coder"),
			strings.Contains(id, "qwen3-max"),
			strings.Contains(id, "claude-opus-5"),
			strings.Contains(id, "claude-sonnet-5"),
			strings.Contains(id, "claude-haiku-5"),
			strings.Contains(id, "claude-fable-5"),
			strings.Contains(id, "claude-opus-4-8"),
			strings.Contains(id, "claude-opus-4-7"),
			strings.Contains(id, "claude-opus-4-6"),
			strings.Contains(id, "claude-sonnet-4-6"),
			strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "minimax-m3"),
			strings.Contains(id, "minimax-m1"),
			strings.Contains(id, "minimax-text-01"):
			out.MaxContext = 1000000
		case strings.Contains(id, "gpt-5"):
			out.MaxContext = 400000
		case strings.Contains(id, "doubao-seed-2.0"),
			strings.Contains(id, "doubao-seed-2-0"),
			strings.Contains(id, "kimi-k2.5"),
			strings.Contains(id, "kimi-for-coding-highspeed"):
			out.MaxContext = 262144
		case strings.Contains(id, "doubao-seed"),
			strings.Contains(id, "kimi-k2"),
			strings.Contains(id, "grok-4"),
			strings.Contains(id, "codestral"):
			out.MaxContext = 256000
		case strings.Contains(id, "glm-5"):
			out.MaxContext = 204800
		case strings.Contains(id, "claude-"),
			strings.Contains(id, "glm-4.6"),
			strings.Contains(id, "glm-4.7"),
			strings.Contains(id, "minimax-m2"),
			strings.HasPrefix(id, "o3"),
			strings.HasPrefix(id, "o4"),
			strings.Contains(id, "/o3"),
			strings.Contains(id, "/o4"):
			out.MaxContext = 200000
		case strings.Contains(id, "qwen3"),
			strings.Contains(id, "qwen2.5"),
			strings.Contains(id, "qwen-plus"),
			strings.Contains(id, "qwen-max"),
			strings.Contains(id, "qwen-turbo"),
			strings.Contains(id, "gpt-4o"),
			strings.Contains(id, "deepseek"),
			strings.Contains(id, "glm-4"),
			strings.Contains(id, "hunyuan"),
			strings.Contains(id, "grok-3"),
			strings.Contains(id, "mistral"),
			strings.Contains(id, "llama-3"):
			out.MaxContext = 128000
		default:
			out.MaxContext = 128000
		}
	}

	// Max output tokens inference where known
	if out.MaxOutputTokens <= 0 {
		switch {
		case strings.Contains(id, "kimi-k3"):
			out.MaxOutputTokens = 1048576
		case strings.Contains(id, "minimax-m3"):
			out.MaxOutputTokens = 524288
		case strings.Contains(id, "deepseek-v4"),
			strings.Contains(id, "deepseek-flash"):
			out.MaxOutputTokens = 393216
		case strings.Contains(id, "qwen4-max"),
			strings.Contains(id, "minimax-m4"),
			strings.Contains(id, "doubao-seed-2.2"),
			strings.Contains(id, "doubao-seed-2-2"),
			strings.Contains(id, "doubao-seed-2.1"),
			strings.Contains(id, "doubao-seed-2-1"),
			strings.Contains(id, "doubao-seed-evolving"):
			out.MaxOutputTokens = 262144
		case strings.Contains(id, "qwen3.8"),
			strings.Contains(id, "qwen3.7"),
			strings.Contains(id, "glm-5"),
			strings.Contains(id, "mimo-v2.6"),
			strings.Contains(id, "doubao-seed-2.0"),
			strings.Contains(id, "doubao-seed-2-0"):
			out.MaxOutputTokens = 131072
		case strings.Contains(id, "gpt-6"),
			strings.Contains(id, "gpt-5"),
			strings.Contains(id, "claude-opus-5"),
			strings.Contains(id, "claude-sonnet-5"),
			strings.Contains(id, "claude-haiku-5"),
			strings.Contains(id, "claude-fable-5"),
			strings.Contains(id, "claude-opus-4-8"),
			strings.Contains(id, "claude-opus-4-7"),
			strings.Contains(id, "claude-opus-4-6"),
			strings.Contains(id, "claude-sonnet-4-6"):
			out.MaxOutputTokens = 128000
		case strings.Contains(id, "gemini-4"),
			strings.Contains(id, "gemini-helium"),
			strings.Contains(id, "gemini-3"),
			strings.Contains(id, "qwen3.6"),
			strings.Contains(id, "qwen3.5"),
			strings.Contains(id, "step-5"):
			out.MaxOutputTokens = 65536
		case strings.Contains(id, "claude-opus-4-5"),
			strings.Contains(id, "claude-haiku-4-5"):
			out.MaxOutputTokens = 64000
		}
	}

	return out
}

// ProbeModelCapabilities actively probes whether a remote model accepts multimodal image inputs
// (and for Ollama, inspects /api/show for exact context_length and capabilities).
func ProbeModelCapabilities(
	ctx context.Context,
	protocol string,
	baseURL string,
	apiKey string,
	proxyURL string,
	extraHeaders map[string]string,
	modelID string,
) (*ModelProbeResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	modelID = strings.TrimSpace(modelID)
	if modelID == "" {
		return nil, fmt.Errorf("model_id must not be empty")
	}

	proto := NormalizeProtocol(protocol)
	inferred := InferModelCapabilities(proto, modelID, sdk.ModelCapabilities{})

	probeCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()

	var tc transportCache
	defer tc.closeIdle()
	transport, err := tc.get(proxyURL)
	if err != nil {
		return nil, err
	}
	client := &http.Client{Transport: transport}
	started := time.Now()

	res := &ModelProbeResult{
		ModelID:     modelID,
		Vision:      inferred.Vision,
		ToolCalling: inferred.ToolCalling,
		Reasoning:   inferred.Reasoning,
		MaxContext:  inferred.MaxContext,
		DetectedBy:  "active_probe",
	}

	switch proto {
	case ProtocolOllama:
		base := normalizeOllamaBaseURL(baseURL)
		if err := probeOllamaShow(probeCtx, client, base, apiKey, extraHeaders, modelID, res); err == nil {
			res.LatencyMs = time.Since(started).Milliseconds()
			return res, nil
		}
		visionOK, visionErr := probeOllamaVision(probeCtx, client, base, apiKey, extraHeaders, modelID)
		res.Vision = visionOK
		res.VisionError = visionErr
		res.LatencyMs = time.Since(started).Milliseconds()
		return res, nil

	case ProtocolAnthropic:
		base := normalizeAnthropicBaseURL(baseURL)
		visionOK, visionErr := probeAnthropicVision(probeCtx, client, base, apiKey, extraHeaders, modelID)
		res.Vision = visionOK
		res.VisionError = visionErr
		res.LatencyMs = time.Since(started).Milliseconds()
		return res, nil

	case ProtocolGemini:
		base := normalizeGeminiBaseURL(baseURL)
		visionOK, visionErr := probeGeminiVision(probeCtx, client, base, apiKey, extraHeaders, modelID)
		res.Vision = visionOK
		res.VisionError = visionErr
		res.LatencyMs = time.Since(started).Milliseconds()
		return res, nil

	case ProtocolOpenAICompatible:
		base := strings.TrimRight(strings.TrimSpace(baseURL), "/")
		if base == "" {
			return nil, fmt.Errorf("base_url must not be empty")
		}
		visionOK, visionErr := probeOpenAIVision(probeCtx, client, base, apiKey, extraHeaders, modelID)
		res.Vision = visionOK
		res.VisionError = visionErr
		res.LatencyMs = time.Since(started).Milliseconds()
		return res, nil

	default:
		return nil, fmt.Errorf("unsupported protocol %q", protocol)
	}
}

func probeOpenAIVision(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey string,
	extraHeaders map[string]string,
	modelID string,
) (bool, string) {
	body := map[string]any{
		"model":      modelID,
		"max_tokens": 8,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{"type": "text", "text": "Reply OK"},
					{
						"type": "image_url",
						"image_url": map[string]string{
							"url": "data:image/png;base64," + probePixelPNGBase64,
						},
					},
				},
			},
		},
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/chat/completions", bytes.NewReader(raw))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range extraHeaders {
		if tk := strings.TrimSpace(k); tk != "" && v != "" {
			req.Header.Set(tk, v)
		}
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		if hasBearerPrefix(key) {
			req.Header.Set("Authorization", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, ""
	}
	return false, compactProbeError(resp.StatusCode, respBody)
}

func probeAnthropicVision(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey string,
	extraHeaders map[string]string,
	modelID string,
) (bool, string) {
	body := map[string]any{
		"model":      modelID,
		"max_tokens": 8,
		"messages": []map[string]any{
			{
				"role": "user",
				"content": []map[string]any{
					{
						"type": "image",
						"source": map[string]string{
							"type":       "base64",
							"media_type": "image/png",
							"data":       probePixelPNGBase64,
						},
					},
					{"type": "text", "text": "Reply OK"},
				},
			},
		},
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/v1/messages", bytes.NewReader(raw))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("anthropic-version", defaultAnthropicVersion)
	applyAPIKeyHeaders(req.Header, "x-api-key", extraHeaders)
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("x-api-key", stripBearerPrefix(key))
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, ""
	}
	return false, compactProbeError(resp.StatusCode, respBody)
}

func probeGeminiVision(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey string,
	extraHeaders map[string]string,
	modelID string,
) (bool, string) {
	body := map[string]any{
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]any{
					{"text": "Reply OK"},
					{
						"inlineData": map[string]string{
							"mimeType": "image/png",
							"data":     probePixelPNGBase64,
						},
					},
				},
			},
		},
		"generationConfig": map[string]any{
			"maxOutputTokens": 8,
		},
	}
	raw, _ := json.Marshal(body)
	endpoint := fmt.Sprintf("%s/v1beta/models/%s:generateContent", baseURL, url.PathEscape(stripGeminiModelPrefix(modelID)))
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(raw))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	applyAPIKeyHeaders(req.Header, "x-goog-api-key", extraHeaders)
	if key := strings.TrimSpace(apiKey); key != "" {
		req.Header.Set("x-goog-api-key", stripBearerPrefix(key))
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, ""
	}
	return false, compactProbeError(resp.StatusCode, respBody)
}

func probeOllamaShow(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey string,
	extraHeaders map[string]string,
	modelID string,
	res *ModelProbeResult,
) error {
	raw, _ := json.Marshal(map[string]string{"model": modelID})
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/show", bytes.NewReader(raw))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range extraHeaders {
		if tk := strings.TrimSpace(k); tk != "" && v != "" {
			req.Header.Set(tk, v)
		}
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		if hasBearerPrefix(key) {
			req.Header.Set("Authorization", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("ollama /api/show status %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 2*1024*1024))
	if err != nil {
		return err
	}

	var parsed struct {
		Capabilities []string       `json:"capabilities"`
		ModelInfo    map[string]any `json:"model_info"`
	}
	if err := json.Unmarshal(data, &parsed); err != nil {
		return err
	}

	if len(parsed.Capabilities) > 0 {
		res.Vision = false
		res.ToolCalling = false
		res.Reasoning = false
		for _, capName := range parsed.Capabilities {
			switch strings.ToLower(strings.TrimSpace(capName)) {
			case "vision":
				res.Vision = true
			case "tools":
				res.ToolCalling = true
			case "thinking":
				res.Reasoning = true
			}
		}
		res.DetectedBy = "ollama_show"
	}

	for k, v := range parsed.ModelInfo {
		if strings.HasSuffix(strings.ToLower(k), ".context_length") {
			if num, ok := v.(float64); ok && int(num) > 0 {
				res.MaxContext = int(num)
				break
			}
		}
	}
	return nil
}

func probeOllamaVision(
	ctx context.Context,
	client *http.Client,
	baseURL, apiKey string,
	extraHeaders map[string]string,
	modelID string,
) (bool, string) {
	body := map[string]any{
		"model":  modelID,
		"stream": false,
		"messages": []map[string]any{
			{
				"role":    "user",
				"content": "Reply OK",
				"images":  []string{probePixelPNGBase64},
			},
		},
		"options": map[string]any{
			"num_predict": 4,
		},
	}
	raw, _ := json.Marshal(body)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, baseURL+"/api/chat", bytes.NewReader(raw))
	if err != nil {
		return false, err.Error()
	}
	req.Header.Set("Content-Type", "application/json")
	for k, v := range extraHeaders {
		if tk := strings.TrimSpace(k); tk != "" && v != "" {
			req.Header.Set(tk, v)
		}
	}
	if key := strings.TrimSpace(apiKey); key != "" {
		if hasBearerPrefix(key) {
			req.Header.Set("Authorization", key)
		} else {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}

	resp, err := client.Do(req)
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = resp.Body.Close() }()
	respBody, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	if resp.StatusCode >= 200 && resp.StatusCode < 300 {
		return true, ""
	}
	return false, compactProbeError(resp.StatusCode, respBody)
}

func compactProbeError(status int, body []byte) string {
	trimmed := strings.TrimSpace(string(body))
	if len(trimmed) > 220 {
		trimmed = trimmed[:220] + "..."
	}
	if trimmed == "" {
		return fmt.Sprintf("HTTP %d", status)
	}
	return fmt.Sprintf("HTTP %d: %s", status, trimmed)
}
