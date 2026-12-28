package agent

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"sort"
	"strings"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultAnthropicBaseURL   = "https://api.anthropic.com"
	defaultAnthropicVersion   = "2023-06-01"
	defaultAnthropicMaxTokens = 8192
)

// ErrAnthropicEmbedUnsupported is returned when Embed is invoked on an Anthropic provider.
var ErrAnthropicEmbedUnsupported = errors.New("anthropic protocol does not provide embeddings API")

// AnthropicProvider implements sdk.ModelProvider against the Anthropic Messages API.
type AnthropicProvider struct {
	providerID          string
	cfgMgr              *config.Manager
	credResolver        sdk.CredentialResolver
	logMgr              *logging.Manager
	userSessionProvider UserSessionProvider
	fallbackCfg         *config.ModelProviderConfig

	transports transportCache
}

var _ sdk.ModelProvider = (*AnthropicProvider)(nil)

// NewAnthropicProvider creates an Anthropic Messages API sdk.ModelProvider.
func NewAnthropicProvider(
	providerID string,
	cfgMgr *config.Manager,
	credResolver sdk.CredentialResolver,
	logMgr *logging.Manager,
	userSessionProvider UserSessionProvider,
) *AnthropicProvider {
	return &AnthropicProvider{
		providerID:          strings.TrimSpace(providerID),
		cfgMgr:              cfgMgr,
		credResolver:        credResolver,
		logMgr:              logMgr,
		userSessionProvider: userSessionProvider,
	}
}

// ID returns the configured provider identifier.
func (p *AnthropicProvider) ID() string {
	return p.providerID
}

func normalizeAnthropicBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return defaultAnthropicBaseURL
	}
	u = strings.TrimRight(u, "/")
	if strings.HasSuffix(strings.ToLower(u), "/v1") {
		u = strings.TrimRight(u[:len(u)-3], "/")
	}
	if u == "" {
		return defaultAnthropicBaseURL
	}
	return u
}

func (p *AnthropicProvider) resolveCallConfig() (resolvedCallConfig, error) {
	return resolveProtocolCallConfig(p.providerID, p.cfgMgr, p.fallbackCfg, normalizeAnthropicBaseURL)
}

func (p *AnthropicProvider) logger(ctx context.Context) *slog.Logger {
	if p.logMgr != nil {
		return p.logMgr.ForContext(ctx, "agent.anthropic")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (p *AnthropicProvider) buildHeaders(ctx context.Context, callCfg resolvedCallConfig, reqExtra map[string]string) (http.Header, error) {
	hdr := make(http.Header)
	hdr.Set("anthropic-version", defaultAnthropicVersion)

	// 1. Live provider-level ExtraHeaders from EffectiveConfig.
	applyAPIKeyHeaders(hdr, "x-api-key", callCfg.extraHeaders)

	// 2. CredentialResolver headers (converting Bearer <key> -> x-api-key).
	if p.credResolver != nil {
		var userSession *sdk.UserSession
		if p.userSessionProvider != nil {
			userSession = p.userSessionProvider()
		}
		creds, err := p.credResolver.Resolve(ctx, p.providerID, userSession)
		if err != nil {
			return nil, fmt.Errorf("resolve credentials for provider %q: %w", p.providerID, err)
		}
		if creds != nil {
			applyAPIKeyHeaders(hdr, "x-api-key", creds.Headers)
		}
	}

	// 3. Per-request ExtraHeader overrides.
	applyAPIKeyHeaders(hdr, "x-api-key", reqExtra)

	if strings.TrimSpace(hdr.Get("anthropic-version")) == "" {
		hdr.Set("anthropic-version", defaultAnthropicVersion)
	}
	return hdr, nil
}

// ListModels queries GET /v1/models on the Anthropic API and falls back to a curated
// Claude model catalog if the endpoint is unavailable (e.g., proxy/gateway without /v1/models).
func (p *AnthropicProvider) ListModels(ctx context.Context) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}
	return p.listModels(ctx, callCfg)
}

func (p *AnthropicProvider) listModels(ctx context.Context, callCfg resolvedCallConfig) ([]sdk.ModelMeta, error) {
	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}

	endpoint := callCfg.baseURL + "/v1/models"
	body, err := doProtocolJSONRequestWithRetry(
		ctx,
		ProtocolAnthropic,
		p.providerID,
		p.logger(ctx),
		transport,
		headers,
		http.MethodGet,
		endpoint,
		nil,
		callCfg,
	)
	if err != nil {
		if ctx.Err() != nil {
			return nil, err
		}
		var apiErr *APIError
		if errors.As(err, &apiErr) {
			if isAuthStatus(apiErr.StatusCode) {
				return nil, apiErr
			}
			// Fallback to curated models when /v1/models is unavailable or unsupported.
			return curatedAnthropicModels(p.providerID), nil
		}
		return nil, err
	}

	var parsed struct {
		Data []struct {
			ID          string `json:"id"`
			DisplayName string `json:"display_name,omitempty"`
			Name        string `json:"name,omitempty"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil || len(parsed.Data) == 0 {
		return curatedAnthropicModels(p.providerID), nil
	}

	models := make([]sdk.ModelMeta, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = strings.TrimSpace(item.Name)
		}
		if name == "" {
			name = id
		}
		caps := InferModelCapabilities(ProtocolAnthropic, id, sdk.ModelCapabilities{
			ToolCalling: true,
			Vision:      true,
			MaxContext:  200000,
		})
		if existing, ok := callCfg.providerCfg.FindModel(id); ok {
			caps = existing.Capabilities
		}
		models = append(models, sdk.ModelMeta{
			ID:           id,
			ProviderID:   p.providerID,
			Name:         name,
			Capabilities: caps,
		})
	}
	if len(models) == 0 {
		return curatedAnthropicModels(p.providerID), nil
	}
	return models, nil
}

func curatedAnthropicModels(providerID string) []sdk.ModelMeta {
	return []sdk.ModelMeta{
		{
			ID:         "claude-opus-5",
			ProviderID: providerID,
			Name:       "Claude Opus 5",
			Capabilities: sdk.ModelCapabilities{
				ToolCalling:           true,
				Vision:                true,
				Reasoning:             true,
				MaxContext:            1000000,
				MaxOutputTokens:       128000,
				ThinkingEffort:        "high",
				ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "xhigh", "max"),
			},
		},
		{
			ID:         "claude-sonnet-5",
			ProviderID: providerID,
			Name:       "Claude Sonnet 5",
			Capabilities: sdk.ModelCapabilities{
				ToolCalling:           true,
				Vision:                true,
				Reasoning:             true,
				MaxContext:            1000000,
				MaxOutputTokens:       128000,
				ThinkingEffort:        "medium",
				ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "xhigh", "max"),
			},
		},
		{
			ID:         "claude-opus-4-6",
			ProviderID: providerID,
			Name:       "Claude Opus 4.6",
			Capabilities: sdk.ModelCapabilities{
				ToolCalling:           true,
				Vision:                true,
				Reasoning:             true,
				MaxContext:            1000000,
				MaxOutputTokens:       128000,
				ThinkingEffort:        "high",
				ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high", "max"),
			},
		},
		{
			ID:         "claude-sonnet-4-6",
			ProviderID: providerID,
			Name:       "Claude Sonnet 4.6",
			Capabilities: sdk.ModelCapabilities{
				ToolCalling:           true,
				Vision:                true,
				Reasoning:             true,
				MaxContext:            1000000,
				MaxOutputTokens:       128000,
				ThinkingEffort:        "medium",
				ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high"),
			},
		},
		{
			ID:         "claude-haiku-4-5-20251001",
			ProviderID: providerID,
			Name:       "Claude Haiku 4.5",
			Capabilities: sdk.ModelCapabilities{
				ToolCalling:           true,
				Vision:                true,
				Reasoning:             true,
				MaxContext:            200000,
				MaxOutputTokens:       64000,
				ThinkingEffort:        "low",
				ThinkingEffortOptions: sdk.ThinkingEffortOptionsPtr("none", "low", "medium", "high"),
			},
		},
	}
}

// Embed returns ErrAnthropicEmbedUnsupported since Anthropic does not expose an embeddings API.
func (p *AnthropicProvider) Embed(_ context.Context, _ []string) ([][]float32, error) {
	return nil, ErrAnthropicEmbedUnsupported
}

// ChatStream sends a streaming POST /v1/messages request to the Anthropic API.
func (p *AnthropicProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}

	model, err := resolveChatModel(p.providerID, req.Model, callCfg)
	if err != nil {
		return nil, err
	}

	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}

	headers, err := p.buildHeaders(ctx, callCfg, req.ExtraHeader)
	if err != nil {
		return nil, err
	}
	headers.Set("Content-Type", "application/json")
	headers.Set("Accept", "text/event-stream")

	modelCaps := callCfg.providerCfg.ResolveModelCapabilities(model)
	if req.MaxTokens <= 0 && modelCaps.MaxOutputTokens > 0 {
		req.MaxTokens = modelCaps.MaxOutputTokens
	}
	if strings.TrimSpace(req.ThinkingEffort) == "" && strings.TrimSpace(modelCaps.ThinkingEffort) != "" {
		req.ThinkingEffort = modelCaps.ThinkingEffort
	}

	payload := buildAnthropicRequest(model, req)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal anthropic messages request: %w", err)
	}

	endpoint := callCfg.baseURL + "/v1/messages"
	log := p.logger(ctx)
	if callCfg.runtime.DebugDumpLLMIO {
		log.Debug("anthropic chat_stream request",
			slog.String("provider_id", p.providerID),
			slog.String("model", model),
			slog.String("endpoint", endpoint),
			slog.Int("messages", len(req.Messages)),
			slog.Int("tools", len(req.Tools)),
		)
	}

	sess, err := doProtocolStreamRequestWithRetry(
		ctx,
		ProtocolAnthropic,
		p.providerID,
		log,
		transport,
		headers,
		endpoint,
		bodyBytes,
		callCfg,
	)
	if err != nil {
		return nil, err
	}

	ch := make(chan sdk.ChatChunk, 16)
	go p.consumeSSEStream(ctx, sess, callCfg, model, ch)
	return ch, nil
}

type anthropicToolAccumulator struct {
	id           string
	name         string
	initialInput json.RawMessage
	args         strings.Builder
}

func (p *AnthropicProvider) consumeSSEStream(
	parentCtx context.Context,
	sess *streamSession,
	callCfg resolvedCallConfig,
	model string,
	ch chan<- sdk.ChatChunk,
) {
	defer close(ch)
	defer func() { _ = sess.body.Close() }()
	defer sess.ttftTimer.Stop()
	defer sess.attemptCancel()
	defer sess.overallCancel()

	reader := bufio.NewReaderSize(sess.body, 64*1024)
	toolCalls := make(map[int]*anthropicToolAccumulator)
	log := p.logger(parentCtx)

	sendChunk := func(chunk sdk.ChatChunk) bool {
		select {
		case ch <- chunk:
			return true
		case <-parentCtx.Done():
			return false
		}
	}

	sendErr := func(err error) {
		if err == nil {
			return
		}
		select {
		case ch <- sdk.ChatChunk{Err: err}:
		case <-parentCtx.Done():
			select {
			case ch <- sdk.ChatChunk{Err: err}:
			default:
			}
		}
	}

	drainAnthropicTools := func() []sdk.ToolCall {
		if len(toolCalls) == 0 {
			return nil
		}
		indices := make([]int, 0, len(toolCalls))
		for idx := range toolCalls {
			indices = append(indices, idx)
		}
		sort.Ints(indices)

		out := make([]sdk.ToolCall, 0, len(indices))
		for _, idx := range indices {
			item := toolCalls[idx]
			rawArgs := strings.TrimSpace(item.args.String())
			if rawArgs == "" {
				if trimmedInit := bytes.TrimSpace(item.initialInput); len(trimmedInit) > 0 {
					rawArgs = string(trimmedInit)
				} else {
					rawArgs = "{}"
				}
			}
			out = append(out, sdk.ToolCall{
				ID:        item.id,
				Name:      item.name,
				Arguments: json.RawMessage(rawArgs),
			})
		}
		clear(toolCalls)
		return out
	}

	flushPendingTools := func() bool {
		if len(toolCalls) == 0 {
			return true
		}
		return sendChunk(sdk.ChatChunk{ToolCalls: drainAnthropicTools()})
	}

	var currentEvent string
	var totalPromptTokens, totalOutputTokens int
	var lastFinishReason string

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			switch {
			case trimmed == "":
				currentEvent = ""
			case strings.HasPrefix(trimmed, "event:"):
				currentEvent = strings.TrimSpace(strings.TrimPrefix(trimmed, "event:"))
			case strings.HasPrefix(trimmed, "data:"):
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if payload != "" {
					if sess.firstEventReceived.CompareAndSwap(false, true) {
						sess.ttftTimer.Stop()
					}

					var frame anthropicSSEEvent
					if err := json.Unmarshal([]byte(payload), &frame); err != nil {
						sendErr(fmt.Errorf("decode anthropic sse chunk: %w", err))
						return
					}

					evtType := frame.Type
					if evtType == "" {
						evtType = currentEvent
					}

					switch evtType {
					case "message_start":
						if frame.Message != nil && frame.Message.Usage != nil {
							u := frame.Message.Usage
							var out sdk.ChatChunk
							hasData := false
							if totalIn := u.totalPromptTokens(); totalIn > 0 {
								out.PromptTokens = totalIn
								totalPromptTokens = totalIn
								hasData = true
							}
							if u.CacheReadInputTokens > 0 {
								out.CachedPromptTokens = u.CacheReadInputTokens
								hasData = true
							}
							if u.OutputTokens > 0 {
								out.OutputTokens = u.OutputTokens
								totalOutputTokens = u.OutputTokens
								hasData = true
							}
							if hasData && !sendChunk(out) {
								return
							}
						}

					case "content_block_start":
						if frame.ContentBlock != nil {
							cb := frame.ContentBlock
							switch cb.Type {
							case "tool_use":
								toolCalls[frame.Index] = &anthropicToolAccumulator{
									id:           cb.ID,
									name:         cb.Name,
									initialInput: cb.Input,
								}
							case "text":
								if cb.Text != "" && !sendChunk(sdk.ChatChunk{ContentDelta: cb.Text}) {
									return
								}
							case "thinking":
								if cb.Thinking != "" && !sendChunk(sdk.ChatChunk{ReasoningDelta: cb.Thinking}) {
									return
								}
							}
						}

					case "content_block_delta":
						if frame.Delta != nil {
							switch frame.Delta.Type {
							case "text_delta":
								if frame.Delta.Text != "" && !sendChunk(sdk.ChatChunk{ContentDelta: frame.Delta.Text}) {
									return
								}
							case "thinking_delta":
								if frame.Delta.Thinking != "" && !sendChunk(sdk.ChatChunk{ReasoningDelta: frame.Delta.Thinking}) {
									return
								}
							case "input_json_delta":
								if frame.Delta.PartialJSON != "" {
									acc := toolCalls[frame.Index]
									if acc == nil {
										acc = &anthropicToolAccumulator{}
										toolCalls[frame.Index] = acc
									}
									acc.args.WriteString(frame.Delta.PartialJSON)
								}
							}
						}

					case "message_delta":
						var out sdk.ChatChunk
						hasData := false
						if frame.Usage != nil {
							if totalIn := frame.Usage.totalPromptTokens(); totalIn > 0 {
								out.PromptTokens = totalIn
								totalPromptTokens = totalIn
								hasData = true
							}
							if frame.Usage.CacheReadInputTokens > 0 {
								out.CachedPromptTokens = frame.Usage.CacheReadInputTokens
								hasData = true
							}
							if frame.Usage.OutputTokens > 0 {
								out.OutputTokens = frame.Usage.OutputTokens
								totalOutputTokens = frame.Usage.OutputTokens
								hasData = true
							}
						}
						if frame.Delta != nil && frame.Delta.StopReason != "" {
							out.FinishReason = mapAnthropicStopReason(frame.Delta.StopReason)
							lastFinishReason = out.FinishReason
							hasData = true
							if len(toolCalls) > 0 {
								out.ToolCalls = drainAnthropicTools()
							}
						}
						if hasData && !sendChunk(out) {
							return
						}

					case "message_stop":
						flushPendingTools()
						if callCfg.runtime.DebugDumpLLMIO {
							log.Debug("anthropic chat_stream completed",
								slog.String("provider_id", p.providerID),
								slog.String("model", model),
								slog.String("finish_reason", lastFinishReason),
								slog.Int("prompt_tokens", totalPromptTokens),
								slog.Int("output_tokens", totalOutputTokens),
							)
						}
						return

					case "error":
						msg := "anthropic stream error"
						errType := ""
						if frame.Error != nil {
							if frame.Error.Message != "" {
								msg = frame.Error.Message
							}
							errType = frame.Error.Type
						}
						sendErr(&APIError{
							Protocol:   ProtocolAnthropic,
							StatusCode: http.StatusOK,
							Message:    msg,
							Type:       errType,
						})
						return
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				flushPendingTools()
				return
			}
			if sess.ttftFired.Load() {
				sendErr(fmt.Errorf("%w after %s: %w", ErrFirstByteTimeout, callCfg.firstByteTimeout, context.DeadlineExceeded))
				return
			}
			if sess.overallCtx.Err() != nil {
				sendErr(fmt.Errorf("anthropic chat stream interrupted: %w", sess.overallCtx.Err()))
				return
			}
			sendErr(fmt.Errorf("read anthropic sse stream: %w", readErr))
			return
		}
	}
}

func mapAnthropicStopReason(stopReason string) string {
	switch stopReason {
	case "end_turn", "stop_sequence":
		return "stop"
	case "tool_use":
		return "tool_calls"
	case "max_tokens":
		return "length"
	default:
		return stopReason
	}
}

// --- Anthropic Messages API wire types & request builder ---

type anthropicThinking struct {
	Type         string `json:"type"`
	BudgetTokens int    `json:"budget_tokens,omitempty"`
}

type anthropicMessagesRequest struct {
	Model       string             `json:"model"`
	MaxTokens   int                `json:"max_tokens"`
	System      string             `json:"system,omitempty"`
	Messages    []anthropicMessage `json:"messages"`
	Tools       []anthropicTool    `json:"tools,omitempty"`
	Temperature *float64           `json:"temperature,omitempty"`
	Thinking    *anthropicThinking `json:"thinking,omitempty"`
	Stream      bool               `json:"stream"`
}

type anthropicMessage struct {
	Role    string                  `json:"role"`
	Content []anthropicContentBlock `json:"content"`
}

type anthropicImageSource struct {
	Type      string `json:"type"`
	MediaType string `json:"media_type"`
	Data      string `json:"data"`
}

type anthropicContentBlock struct {
	Type      string                `json:"type"`
	Text      string                `json:"text,omitempty"`
	Source    *anthropicImageSource `json:"source,omitempty"`
	ID        string                `json:"id,omitempty"`
	Name      string                `json:"name,omitempty"`
	Input     json.RawMessage       `json:"input,omitempty"`
	ToolUseID string                `json:"tool_use_id,omitempty"`
	Content   string                `json:"content,omitempty"`
}

type anthropicTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	InputSchema json.RawMessage `json:"input_schema"`
}

type anthropicUsage struct {
	InputTokens              int `json:"input_tokens"`
	CacheCreationInputTokens int `json:"cache_creation_input_tokens,omitempty"`
	CacheReadInputTokens     int `json:"cache_read_input_tokens,omitempty"`
	OutputTokens             int `json:"output_tokens"`
}

func (u *anthropicUsage) totalPromptTokens() int {
	if u == nil {
		return 0
	}
	return u.InputTokens + u.CacheCreationInputTokens + u.CacheReadInputTokens
}

type anthropicSSEEvent struct {
	Type    string `json:"type"`
	Index   int    `json:"index"`
	Message *struct {
		ID    string          `json:"id,omitempty"`
		Usage *anthropicUsage `json:"usage,omitempty"`
	} `json:"message,omitempty"`
	ContentBlock *struct {
		Type     string          `json:"type"`
		Text     string          `json:"text,omitempty"`
		Thinking string          `json:"thinking,omitempty"`
		ID       string          `json:"id,omitempty"`
		Name     string          `json:"name,omitempty"`
		Input    json.RawMessage `json:"input,omitempty"`
	} `json:"content_block,omitempty"`
	Delta *struct {
		Type        string `json:"type,omitempty"`
		Text        string `json:"text,omitempty"`
		Thinking    string `json:"thinking,omitempty"`
		PartialJSON string `json:"partial_json,omitempty"`
		StopReason  string `json:"stop_reason,omitempty"`
	} `json:"delta,omitempty"`
	Usage *anthropicUsage `json:"usage,omitempty"`
	Error *struct {
		Type    string `json:"type,omitempty"`
		Message string `json:"message,omitempty"`
	} `json:"error,omitempty"`
}

func buildAnthropicRequest(model string, req sdk.ChatRequest) anthropicMessagesRequest {
	var systemParts []string
	messages := make([]anthropicMessage, 0, len(req.Messages))

	appendBlocks := func(role string, blocks []anthropicContentBlock) {
		if len(blocks) == 0 {
			return
		}
		if len(messages) > 0 && messages[len(messages)-1].Role == role {
			messages[len(messages)-1].Content = append(messages[len(messages)-1].Content, blocks...)
			return
		}
		messages = append(messages, anthropicMessage{
			Role:    role,
			Content: blocks,
		})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if trimmed := strings.TrimSpace(m.Content); trimmed != "" {
				systemParts = append(systemParts, trimmed)
			}

		case "user":
			blocks := make([]anthropicContentBlock, 0, 1+len(m.Images))
			for _, img := range m.Images {
				if strings.TrimSpace(img.Base64) == "" {
					continue
				}
				mime := strings.TrimSpace(img.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				blocks = append(blocks, anthropicContentBlock{
					Type: "image",
					Source: &anthropicImageSource{
						Type:      "base64",
						MediaType: mime,
						Data:      img.Base64,
					},
				})
			}
			if m.Content != "" || len(blocks) == 0 {
				blocks = append(blocks, anthropicContentBlock{
					Type: "text",
					Text: m.Content,
				})
			}
			appendBlocks("user", blocks)

		case "assistant":
			blocks := make([]anthropicContentBlock, 0, 1+len(m.ToolCalls))
			if m.Content != "" {
				blocks = append(blocks, anthropicContentBlock{
					Type: "text",
					Text: m.Content,
				})
			}
			for _, tc := range m.ToolCalls {
				blocks = append(blocks, anthropicContentBlock{
					Type:  "tool_use",
					ID:    tc.ID,
					Name:  tc.Name,
					Input: normalizeJSONObject(tc.Arguments),
				})
			}
			appendBlocks("assistant", blocks)

		case "tool":
			appendBlocks("user", []anthropicContentBlock{
				{
					Type:      "tool_result",
					ToolUseID: m.ToolCallID,
					Content:   m.Content,
				},
			})

		default:
			if m.Content != "" {
				appendBlocks("user", []anthropicContentBlock{
					{Type: "text", Text: m.Content},
				})
			}
		}
	}

	var tools []anthropicTool
	if len(req.Tools) > 0 {
		tools = make([]anthropicTool, 0, len(req.Tools))
		for _, t := range req.Tools {
			schema := bytes.TrimSpace(t.Parameters)
			if len(schema) == 0 {
				schema = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, anthropicTool{
				Name:        t.Name,
				Description: t.Description,
				InputSchema: schema,
			})
		}
	}

	maxTokens := req.MaxTokens
	if maxTokens <= 0 {
		maxTokens = defaultAnthropicMaxTokens
	}

	temp := req.Temperature
	var thinking *anthropicThinking
	switch NormalizeThinkingEffort(req.ThinkingEffort) {
	case "none":
		thinking = &anthropicThinking{Type: "disabled"}
	case "minimal":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 1024}
	case "low":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 2048}
	case "medium":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 8192}
	case "high":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 16384}
	case "xhigh":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 24576}
	case "max":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 32768}
	case "ultra":
		thinking = &anthropicThinking{Type: "enabled", BudgetTokens: 49152}
	}
	if thinking != nil && thinking.Type == "enabled" {
		if maxTokens <= thinking.BudgetTokens {
			maxTokens = thinking.BudgetTokens + 4096
		}
		// Anthropic rejects temperature overrides when extended thinking is enabled.
		temp = nil
	}

	return anthropicMessagesRequest{
		Model:       model,
		MaxTokens:   maxTokens,
		System:      strings.Join(systemParts, "\n\n"),
		Messages:    messages,
		Tools:       tools,
		Temperature: temp,
		Thinking:    thinking,
		Stream:      true,
	}
}
