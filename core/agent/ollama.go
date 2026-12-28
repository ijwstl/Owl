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
	"strings"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultOllamaBaseURL        = "http://127.0.0.1:11434"
	defaultOllamaEmbeddingModel = "nomic-embed-text"
)

// OllamaProvider implements sdk.ModelProvider against the native Ollama HTTP API.
// Credentials are optional so local keyless Ollama instances work out of the box.
type OllamaProvider struct {
	providerID          string
	cfgMgr              *config.Manager
	credResolver        sdk.CredentialResolver
	logMgr              *logging.Manager
	userSessionProvider UserSessionProvider
	fallbackCfg         *config.ModelProviderConfig

	transports transportCache
}

var _ sdk.ModelProvider = (*OllamaProvider)(nil)

// NewOllamaProvider creates an Ollama native HTTP API sdk.ModelProvider.
func NewOllamaProvider(
	providerID string,
	cfgMgr *config.Manager,
	credResolver sdk.CredentialResolver,
	logMgr *logging.Manager,
	userSessionProvider UserSessionProvider,
) *OllamaProvider {
	return &OllamaProvider{
		providerID:          strings.TrimSpace(providerID),
		cfgMgr:              cfgMgr,
		credResolver:        credResolver,
		logMgr:              logMgr,
		userSessionProvider: userSessionProvider,
	}
}

// ID returns the configured provider identifier.
func (p *OllamaProvider) ID() string {
	return p.providerID
}

func normalizeOllamaBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return defaultOllamaBaseURL
	}
	u = strings.TrimRight(u, "/")
	lower := strings.ToLower(u)
	switch {
	case strings.HasSuffix(lower, "/api"):
		u = strings.TrimRight(u[:len(u)-4], "/")
	case strings.HasSuffix(lower, "/v1"):
		u = strings.TrimRight(u[:len(u)-3], "/")
	}
	if u == "" {
		return defaultOllamaBaseURL
	}
	return u
}

func (p *OllamaProvider) resolveCallConfig() (resolvedCallConfig, error) {
	return resolveProtocolCallConfig(p.providerID, p.cfgMgr, p.fallbackCfg, normalizeOllamaBaseURL)
}

func (p *OllamaProvider) logger(ctx context.Context) *slog.Logger {
	if p.logMgr != nil {
		return p.logMgr.ForContext(ctx, "agent.ollama")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// buildHeaders resolves optional credentials and custom headers.
// Missing secrets (sdk.ErrSecretNotFound) are ignored so local keyless Ollama works cleanly.
func (p *OllamaProvider) buildHeaders(ctx context.Context, callCfg resolvedCallConfig, reqExtra map[string]string) (http.Header, error) {
	hdr := make(http.Header)

	// 1. Live provider-level ExtraHeaders from EffectiveConfig.
	for rawKey, val := range callCfg.extraHeaders {
		key := strings.TrimSpace(rawKey)
		if key == "" || val == "" {
			continue
		}
		hdr.Set(key, val)
	}

	// 2. Optional CredentialResolver headers (for authenticated/proxied Ollama deployments).
	if p.credResolver != nil {
		var userSession *sdk.UserSession
		if p.userSessionProvider != nil {
			userSession = p.userSessionProvider()
		}
		creds, err := p.credResolver.Resolve(ctx, p.providerID, userSession)
		if err != nil {
			if !errors.Is(err, sdk.ErrSecretNotFound) {
				return nil, fmt.Errorf("resolve credentials for provider %q: %w", p.providerID, err)
			}
		} else if creds != nil {
			for rawKey, val := range creds.Headers {
				key := strings.TrimSpace(rawKey)
				if key == "" || strings.TrimSpace(val) == "" {
					continue
				}
				hdr.Set(key, val)
			}
		}
	}

	// 3. Per-request ExtraHeader overrides.
	for rawKey, val := range reqExtra {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		hdr.Set(key, val)
	}

	return hdr, nil
}

// ListModels queries GET /api/tags on the Ollama server and maps models to sdk.ModelMeta.
func (p *OllamaProvider) ListModels(ctx context.Context) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}
	return p.listModels(ctx, callCfg)
}

func (p *OllamaProvider) listModels(ctx context.Context, callCfg resolvedCallConfig) ([]sdk.ModelMeta, error) {
	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}

	endpoint := callCfg.baseURL + "/api/tags"
	body, err := doProtocolJSONRequestWithRetry(
		ctx,
		ProtocolOllama,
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
		return nil, err
	}

	var parsed struct {
		Models []struct {
			Name  string `json:"name"`
			Model string `json:"model,omitempty"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode ollama tags response: %w", err)
	}

	models := make([]sdk.ModelMeta, 0, len(parsed.Models))
	for _, item := range parsed.Models {
		id := strings.TrimSpace(item.Name)
		if id == "" {
			id = strings.TrimSpace(item.Model)
		}
		if id == "" {
			continue
		}
		caps := InferModelCapabilities(ProtocolOllama, id, sdk.ModelCapabilities{})
		if existing, ok := callCfg.providerCfg.FindModel(id); ok {
			caps = existing.Capabilities
		}
		models = append(models, sdk.ModelMeta{
			ID:           id,
			ProviderID:   p.providerID,
			Name:         id,
			Capabilities: caps,
		})
	}
	sortModelMetas(models)
	return models, nil
}

// ChatStream sends a streaming POST /api/chat request and parses Ollama NDJSON frames.
func (p *OllamaProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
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
	headers.Set("Accept", "application/x-ndjson, application/json")

	modelCaps := callCfg.providerCfg.ResolveModelCapabilities(model)
	if req.MaxTokens <= 0 && modelCaps.MaxOutputTokens > 0 {
		req.MaxTokens = modelCaps.MaxOutputTokens
	}
	if strings.TrimSpace(req.ThinkingEffort) == "" && strings.TrimSpace(modelCaps.ThinkingEffort) != "" {
		req.ThinkingEffort = modelCaps.ThinkingEffort
	}

	payload := buildOllamaChatRequest(model, req)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal ollama chat request: %w", err)
	}

	endpoint := callCfg.baseURL + "/api/chat"
	log := p.logger(ctx)
	if callCfg.runtime.DebugDumpLLMIO {
		log.Debug("ollama chat_stream request",
			slog.String("provider_id", p.providerID),
			slog.String("model", model),
			slog.String("endpoint", endpoint),
			slog.Int("messages", len(req.Messages)),
			slog.Int("tools", len(req.Tools)),
		)
	}

	sess, err := doProtocolStreamRequestWithRetry(
		ctx,
		ProtocolOllama,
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
	go p.consumeNDJSONStream(ctx, sess, callCfg, model, ch)
	return ch, nil
}

func (p *OllamaProvider) consumeNDJSONStream(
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

	var totalPromptTokens, totalOutputTokens int
	var lastFinishReason string
	var callSeq int
	var sawToolCalls bool

	for {
		line, readErr := reader.ReadString('\n')
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			if sess.firstEventReceived.CompareAndSwap(false, true) {
				sess.ttftTimer.Stop()
			}

			var frame ollamaChatStreamChunk
			if err := json.Unmarshal([]byte(trimmed), &frame); err != nil {
				sendErr(fmt.Errorf("decode ollama ndjson chunk: %w", err))
				return
			}
			if frame.Error != "" {
				sendErr(&APIError{
					Protocol:   ProtocolOllama,
					StatusCode: http.StatusOK,
					Message:    frame.Error,
				})
				return
			}

			var out sdk.ChatChunk
			hasData := false

			if frame.Message != nil {
				if frame.Message.Content != "" {
					out.ContentDelta = frame.Message.Content
					hasData = true
				}
				if frame.Message.Thinking != "" {
					out.ReasoningDelta = frame.Message.Thinking
					hasData = true
				}
				for _, tc := range frame.Message.ToolCalls {
					if strings.TrimSpace(tc.Function.Name) == "" {
						continue
					}
					callSeq++
					sawToolCalls = true
					callID := strings.TrimSpace(tc.ID)
					if callID == "" {
						callID = fmt.Sprintf("ollama_call_%d", callSeq)
					}
					out.ToolCalls = append(out.ToolCalls, sdk.ToolCall{
						ID:        callID,
						Name:      tc.Function.Name,
						Arguments: normalizeJSONObject(tc.Function.Arguments),
					})
					hasData = true
				}
			}

			if frame.PromptEvalCount > 0 {
				out.PromptTokens = frame.PromptEvalCount
				totalPromptTokens = frame.PromptEvalCount
				hasData = true
			}
			if frame.EvalCount > 0 {
				out.OutputTokens = frame.EvalCount
				totalOutputTokens = frame.EvalCount
				hasData = true
			}

			if frame.Done {
				reason := strings.TrimSpace(frame.DoneReason)
				if sawToolCalls && (reason == "" || reason == "stop") {
					reason = "tool_calls"
				} else if reason == "" {
					reason = "stop"
				}
				out.FinishReason = reason
				lastFinishReason = reason
				hasData = true
			}

			if hasData && !sendChunk(out) {
				return
			}

			if frame.Done {
				if callCfg.runtime.DebugDumpLLMIO {
					log.Debug("ollama chat_stream completed",
						slog.String("provider_id", p.providerID),
						slog.String("model", model),
						slog.String("finish_reason", lastFinishReason),
						slog.Int("prompt_tokens", totalPromptTokens),
						slog.Int("output_tokens", totalOutputTokens),
					)
				}
				return
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				return
			}
			if sess.ttftFired.Load() {
				sendErr(fmt.Errorf("%w after %s: %w", ErrFirstByteTimeout, callCfg.firstByteTimeout, context.DeadlineExceeded))
				return
			}
			if sess.overallCtx.Err() != nil {
				sendErr(fmt.Errorf("ollama chat stream interrupted: %w", sess.overallCtx.Err()))
				return
			}
			sendErr(fmt.Errorf("read ollama ndjson stream: %w", readErr))
			return
		}
	}
}

// Embed computes vector embeddings via POST /api/embed, falling back to legacy POST /api/embeddings
// if the Ollama server does not expose /api/embed.
func (p *OllamaProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if len(texts) == 0 {
		return [][]float32{}, nil
	}

	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}

	embedModel := resolveProtocolEmbeddingModel(p.providerID, callCfg, defaultOllamaEmbeddingModel)
	if embedModel == "" {
		embedModel = defaultOllamaEmbeddingModel
	}

	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}

	reqBody, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{
		Model: embedModel,
		Input: texts,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal ollama embed request: %w", err)
	}

	raw, err := doProtocolJSONRequestWithRetry(
		ctx,
		ProtocolOllama,
		p.providerID,
		p.logger(ctx),
		transport,
		headers,
		http.MethodPost,
		callCfg.baseURL+"/api/embed",
		reqBody,
		callCfg,
	)
	if err != nil {
		if isEndpointUnavailableError(err) {
			return p.embedLegacy(ctx, callCfg, transport, headers, embedModel, texts)
		}
		return nil, err
	}

	var parsed struct {
		Embeddings [][]float32 `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode ollama embed response: %w", err)
	}
	if len(parsed.Embeddings) != len(texts) {
		return nil, fmt.Errorf("ollama embeddings count mismatch: got %d, want %d", len(parsed.Embeddings), len(texts))
	}
	return parsed.Embeddings, nil
}

func (p *OllamaProvider) embedLegacy(
	ctx context.Context,
	callCfg resolvedCallConfig,
	transport *http.Transport,
	headers http.Header,
	embedModel string,
	texts []string,
) ([][]float32, error) {
	out := make([][]float32, len(texts))
	endpoint := callCfg.baseURL + "/api/embeddings"
	log := p.logger(ctx)

	for i, text := range texts {
		reqBody, err := json.Marshal(struct {
			Model  string `json:"model"`
			Prompt string `json:"prompt"`
		}{
			Model:  embedModel,
			Prompt: text,
		})
		if err != nil {
			return nil, fmt.Errorf("marshal ollama legacy embeddings request: %w", err)
		}

		raw, err := doProtocolJSONRequestWithRetry(
			ctx,
			ProtocolOllama,
			p.providerID,
			log,
			transport,
			headers,
			http.MethodPost,
			endpoint,
			reqBody,
			callCfg,
		)
		if err != nil {
			return nil, err
		}

		var parsed struct {
			Embedding []float32 `json:"embedding"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("decode ollama legacy embeddings response: %w", err)
		}
		if len(parsed.Embedding) == 0 {
			return nil, fmt.Errorf("ollama legacy embeddings returned empty vector at index %d", i)
		}
		out[i] = parsed.Embedding
	}

	return out, nil
}

// --- Ollama wire protocol types & request builder ---

type ollamaChatRequest struct {
	Model    string          `json:"model"`
	Messages []ollamaMessage `json:"messages"`
	Tools    []openAITool    `json:"tools,omitempty"`
	Stream   bool            `json:"stream"`
	Think    any             `json:"think,omitempty"`
	Options  *ollamaOptions  `json:"options,omitempty"`
}

type ollamaOptions struct {
	Temperature *float64 `json:"temperature,omitempty"`
	NumPredict  int      `json:"num_predict,omitempty"`
}

type ollamaMessage struct {
	Role      string           `json:"role"`
	Content   string           `json:"content"`
	Images    []string         `json:"images,omitempty"`
	Thinking  string           `json:"thinking,omitempty"`
	ToolName  string           `json:"tool_name,omitempty"`
	ToolCalls []ollamaToolCall `json:"tool_calls,omitempty"`
}

type ollamaToolCall struct {
	ID       string             `json:"id,omitempty"`
	Type     string             `json:"type,omitempty"`
	Function ollamaToolFunction `json:"function"`
}

type ollamaToolFunction struct {
	Name      string          `json:"name"`
	Arguments json.RawMessage `json:"arguments"`
}

type ollamaChatStreamChunk struct {
	Model           string         `json:"model,omitempty"`
	Message         *ollamaMessage `json:"message,omitempty"`
	Done            bool           `json:"done"`
	DoneReason      string         `json:"done_reason,omitempty"`
	PromptEvalCount int            `json:"prompt_eval_count,omitempty"`
	EvalCount       int            `json:"eval_count,omitempty"`
	Error           string         `json:"error,omitempty"`
}

func buildOllamaChatRequest(model string, req sdk.ChatRequest) ollamaChatRequest {
	msgs := make([]ollamaMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := ollamaMessage{
			Role:     m.Role,
			Content:  m.Content,
			ToolName: m.ToolName,
		}
		if m.Role == "user" && len(m.Images) > 0 {
			om.Images = make([]string, 0, len(m.Images))
			for _, img := range m.Images {
				if strings.TrimSpace(img.Base64) != "" {
					om.Images = append(om.Images, img.Base64)
				}
			}
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]ollamaToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				om.ToolCalls = append(om.ToolCalls, ollamaToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: ollamaToolFunction{
						Name:      tc.Name,
						Arguments: normalizeJSONObject(tc.Arguments),
					},
				})
			}
		}
		msgs = append(msgs, om)
	}

	var tools []openAITool
	if len(req.Tools) > 0 {
		tools = make([]openAITool, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := bytes.TrimSpace(t.Parameters)
			if len(params) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			tools = append(tools, openAITool{
				Type: "function",
				Function: openAIToolDefinition{
					Name:        t.Name,
					Description: t.Description,
					Parameters:  params,
				},
			})
		}
	}

	var opts *ollamaOptions
	if req.Temperature != nil || req.MaxTokens > 0 {
		opts = &ollamaOptions{
			Temperature: req.Temperature,
			NumPredict:  req.MaxTokens,
		}
	}

	var think any
	switch NormalizeThinkingEffort(req.ThinkingEffort) {
	case "none":
		think = false
	case "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
		think = true
	}

	return ollamaChatRequest{
		Model:    model,
		Messages: msgs,
		Tools:    tools,
		Stream:   true,
		Think:    think,
		Options:  opts,
	}
}
