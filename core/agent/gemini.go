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
	"net/url"
	"strings"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultGeminiBaseURL        = "https://generativelanguage.googleapis.com"
	defaultGeminiEmbeddingModel = "text-embedding-004"
)

// GeminiProvider implements sdk.ModelProvider against the Google Gemini Generative Language API (v1beta).
type GeminiProvider struct {
	providerID          string
	cfgMgr              *config.Manager
	credResolver        sdk.CredentialResolver
	logMgr              *logging.Manager
	userSessionProvider UserSessionProvider
	fallbackCfg         *config.ModelProviderConfig

	transports transportCache
}

var _ sdk.ModelProvider = (*GeminiProvider)(nil)

// NewGeminiProvider creates a Gemini v1beta sdk.ModelProvider.
func NewGeminiProvider(
	providerID string,
	cfgMgr *config.Manager,
	credResolver sdk.CredentialResolver,
	logMgr *logging.Manager,
	userSessionProvider UserSessionProvider,
) *GeminiProvider {
	return &GeminiProvider{
		providerID:          strings.TrimSpace(providerID),
		cfgMgr:              cfgMgr,
		credResolver:        credResolver,
		logMgr:              logMgr,
		userSessionProvider: userSessionProvider,
	}
}

// ID returns the configured provider identifier.
func (p *GeminiProvider) ID() string {
	return p.providerID
}

func normalizeGeminiBaseURL(raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		return defaultGeminiBaseURL
	}
	u = strings.TrimRight(u, "/")
	if strings.HasSuffix(strings.ToLower(u), "/v1beta") {
		u = strings.TrimRight(u[:len(u)-len("/v1beta")], "/")
	}
	if u == "" {
		return defaultGeminiBaseURL
	}
	return u
}

func stripGeminiModelPrefix(model string) string {
	m := strings.TrimSpace(model)
	m = strings.TrimPrefix(m, "models/")
	return strings.TrimSpace(m)
}

func (p *GeminiProvider) resolveCallConfig() (resolvedCallConfig, error) {
	return resolveProtocolCallConfig(p.providerID, p.cfgMgr, p.fallbackCfg, normalizeGeminiBaseURL)
}

func (p *GeminiProvider) logger(ctx context.Context) *slog.Logger {
	if p.logMgr != nil {
		return p.logMgr.ForContext(ctx, "agent.gemini")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

func (p *GeminiProvider) buildHeaders(ctx context.Context, callCfg resolvedCallConfig, reqExtra map[string]string) (http.Header, error) {
	hdr := make(http.Header)

	// 1. Live provider-level ExtraHeaders from EffectiveConfig.
	applyAPIKeyHeaders(hdr, "x-goog-api-key", callCfg.extraHeaders)

	// 2. CredentialResolver headers (converting Bearer <key> -> x-goog-api-key).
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
			applyAPIKeyHeaders(hdr, "x-goog-api-key", creds.Headers)
		}
	}

	// 3. Per-request ExtraHeader overrides.
	applyAPIKeyHeaders(hdr, "x-goog-api-key", reqExtra)

	return hdr, nil
}

// ListModels queries GET /v1beta/models and normalizes model IDs by stripping the "models/" prefix.
func (p *GeminiProvider) ListModels(ctx context.Context) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}
	return p.listModels(ctx, callCfg)
}

func (p *GeminiProvider) listModels(ctx context.Context, callCfg resolvedCallConfig) ([]sdk.ModelMeta, error) {
	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}

	endpoint := callCfg.baseURL + "/v1beta/models"
	body, err := doProtocolJSONRequestWithRetry(
		ctx,
		ProtocolGemini,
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
			Name                       string   `json:"name"`
			DisplayName                string   `json:"displayName,omitempty"`
			InputTokenLimit            int      `json:"inputTokenLimit,omitempty"`
			SupportedGenerationMethods []string `json:"supportedGenerationMethods,omitempty"`
		} `json:"models"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode gemini models response: %w", err)
	}

	models := make([]sdk.ModelMeta, 0, len(parsed.Models))
	for _, item := range parsed.Models {
		id := stripGeminiModelPrefix(item.Name)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.DisplayName)
		if name == "" {
			name = id
		}
		caps := InferModelCapabilities(ProtocolGemini, id, sdk.ModelCapabilities{
			MaxContext: item.InputTokenLimit,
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
	sortModelMetas(models)
	return models, nil
}

// ChatStream sends a streaming POST /v1beta/models/{model}:streamGenerateContent?alt=sse request.
func (p *GeminiProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}

	rawModel, err := resolveChatModel(p.providerID, req.Model, callCfg)
	if err != nil {
		return nil, err
	}
	model := stripGeminiModelPrefix(rawModel)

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

	payload := buildGeminiGenerateRequest(req)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal gemini generateContent request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:streamGenerateContent?alt=sse", callCfg.baseURL, url.PathEscape(model))
	log := p.logger(ctx)
	if callCfg.runtime.DebugDumpLLMIO {
		log.Debug("gemini chat_stream request",
			slog.String("provider_id", p.providerID),
			slog.String("model", model),
			slog.String("endpoint", endpoint),
			slog.Int("messages", len(req.Messages)),
			slog.Int("tools", len(req.Tools)),
		)
	}

	sess, err := doProtocolStreamRequestWithRetry(
		ctx,
		ProtocolGemini,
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

func (p *GeminiProvider) consumeSSEStream(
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
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if payload != "" {
					if sess.firstEventReceived.CompareAndSwap(false, true) {
						sess.ttftTimer.Stop()
					}
					if payload == "[DONE]" {
						return
					}

					var frame geminiStreamChunk
					if err := json.Unmarshal([]byte(payload), &frame); err != nil {
						sendErr(fmt.Errorf("decode gemini sse chunk: %w", err))
						return
					}
					if frame.Error != nil && frame.Error.Message != "" {
						code := frame.Error.Code
						if code == 0 {
							code = http.StatusOK
						}
						sendErr(&APIError{
							Protocol:   ProtocolGemini,
							StatusCode: code,
							Message:    frame.Error.Message,
							Type:       frame.Error.Status,
						})
						return
					}

					var out sdk.ChatChunk
					hasData := false

					if frame.UsageMetadata != nil {
						u := frame.UsageMetadata
						if u.PromptTokenCount > 0 {
							out.PromptTokens = u.PromptTokenCount
							totalPromptTokens = u.PromptTokenCount
							hasData = true
						}
						if u.CachedContentTokenCount > 0 {
							out.CachedPromptTokens = u.CachedContentTokenCount
							hasData = true
						}
						if u.CandidatesTokenCount > 0 {
							out.OutputTokens = u.CandidatesTokenCount
							totalOutputTokens = u.CandidatesTokenCount
							hasData = true
						}
					}

					if len(frame.Candidates) > 0 {
						cand := frame.Candidates[0]
						if cand.Content != nil {
							var contentBuf, reasoningBuf strings.Builder
							for _, part := range cand.Content.Parts {
								if part.Text != "" {
									if part.Thought {
										reasoningBuf.WriteString(part.Text)
									} else {
										contentBuf.WriteString(part.Text)
									}
								}
								if part.FunctionCall != nil && part.FunctionCall.Name != "" {
									callSeq++
									sawToolCalls = true
									callID := strings.TrimSpace(part.FunctionCall.ID)
									if callID == "" {
										callID = fmt.Sprintf("gemini_call_%d", callSeq)
									}
									out.ToolCalls = append(out.ToolCalls, sdk.ToolCall{
										ID:        callID,
										Name:      part.FunctionCall.Name,
										Arguments: normalizeJSONObject(part.FunctionCall.Args),
									})
									hasData = true
								}
							}
							if contentBuf.Len() > 0 {
								out.ContentDelta = contentBuf.String()
								hasData = true
							}
							if reasoningBuf.Len() > 0 {
								out.ReasoningDelta = reasoningBuf.String()
								hasData = true
							}
						}

						if cand.FinishReason != "" {
							out.FinishReason = mapGeminiFinishReason(cand.FinishReason, sawToolCalls)
							lastFinishReason = out.FinishReason
							hasData = true
						}
					}

					if hasData && !sendChunk(out) {
						return
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				if callCfg.runtime.DebugDumpLLMIO {
					log.Debug("gemini chat_stream completed",
						slog.String("provider_id", p.providerID),
						slog.String("model", model),
						slog.String("finish_reason", lastFinishReason),
						slog.Int("prompt_tokens", totalPromptTokens),
						slog.Int("output_tokens", totalOutputTokens),
					)
				}
				return
			}
			if sess.ttftFired.Load() {
				sendErr(fmt.Errorf("%w after %s: %w", ErrFirstByteTimeout, callCfg.firstByteTimeout, context.DeadlineExceeded))
				return
			}
			if sess.overallCtx.Err() != nil {
				sendErr(fmt.Errorf("gemini chat stream interrupted: %w", sess.overallCtx.Err()))
				return
			}
			sendErr(fmt.Errorf("read gemini sse stream: %w", readErr))
			return
		}
	}
}

func mapGeminiFinishReason(reason string, sawToolCalls bool) string {
	switch strings.ToUpper(strings.TrimSpace(reason)) {
	case "STOP":
		if sawToolCalls {
			return "tool_calls"
		}
		return "stop"
	case "MAX_TOKENS":
		return "length"
	case "SAFETY", "RECITATION", "BLOCKLIST", "PROHIBITED_CONTENT", "SPII":
		return "content_filter"
	default:
		return strings.ToLower(strings.TrimSpace(reason))
	}
}

// Embed computes dense vector embeddings via POST /v1beta/models/{model}:embedContent
// (for a single text) or POST /v1beta/models/{model}:batchEmbedContents (for multiple texts).
func (p *GeminiProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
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

	embedModel := stripGeminiModelPrefix(resolveProtocolEmbeddingModel(p.providerID, callCfg, defaultGeminiEmbeddingModel))
	if embedModel == "" {
		embedModel = defaultGeminiEmbeddingModel
	}
	fullModelName := "models/" + embedModel

	transport, err := p.transports.get(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}
	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}

	if len(texts) == 1 {
		reqPayload := geminiEmbedContentRequest{
			Model: fullModelName,
			Content: geminiContent{
				Parts: []geminiPart{{Text: texts[0]}},
			},
		}
		reqBody, err := json.Marshal(reqPayload)
		if err != nil {
			return nil, fmt.Errorf("marshal gemini embedContent request: %w", err)
		}

		endpoint := fmt.Sprintf("%s/v1beta/models/%s:embedContent", callCfg.baseURL, url.PathEscape(embedModel))
		raw, err := doProtocolJSONRequestWithRetry(
			ctx,
			ProtocolGemini,
			p.providerID,
			p.logger(ctx),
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
			Embedding struct {
				Values []float32 `json:"values"`
			} `json:"embedding"`
		}
		if err := json.Unmarshal(raw, &parsed); err != nil {
			return nil, fmt.Errorf("decode gemini embedContent response: %w", err)
		}
		if len(parsed.Embedding.Values) == 0 {
			return nil, errors.New("gemini embedContent returned empty vector")
		}
		return [][]float32{parsed.Embedding.Values}, nil
	}

	reqs := make([]geminiEmbedContentRequest, len(texts))
	for i, text := range texts {
		reqs[i] = geminiEmbedContentRequest{
			Model: fullModelName,
			Content: geminiContent{
				Parts: []geminiPart{{Text: text}},
			},
		}
	}
	reqBody, err := json.Marshal(struct {
		Requests []geminiEmbedContentRequest `json:"requests"`
	}{Requests: reqs})
	if err != nil {
		return nil, fmt.Errorf("marshal gemini batchEmbedContents request: %w", err)
	}

	endpoint := fmt.Sprintf("%s/v1beta/models/%s:batchEmbedContents", callCfg.baseURL, url.PathEscape(embedModel))
	raw, err := doProtocolJSONRequestWithRetry(
		ctx,
		ProtocolGemini,
		p.providerID,
		p.logger(ctx),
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
		Embeddings []struct {
			Values []float32 `json:"values"`
		} `json:"embeddings"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode gemini batchEmbedContents response: %w", err)
	}
	if len(parsed.Embeddings) != len(texts) {
		return nil, fmt.Errorf("gemini embeddings count mismatch: got %d, want %d", len(parsed.Embeddings), len(texts))
	}

	out := make([][]float32, len(texts))
	for i, item := range parsed.Embeddings {
		out[i] = item.Values
	}
	return out, nil
}

// --- Gemini Generative Language API wire types & request builder ---

type geminiGenerateRequest struct {
	SystemInstruction *geminiContent          `json:"systemInstruction,omitempty"`
	Contents          []geminiContent         `json:"contents"`
	Tools             []geminiToolDeclaration `json:"tools,omitempty"`
	GenerationConfig  *geminiGenerationConfig `json:"generationConfig,omitempty"`
}

type geminiContent struct {
	Role  string       `json:"role,omitempty"`
	Parts []geminiPart `json:"parts"`
}

type geminiInlineData struct {
	MIMEType string `json:"mimeType"`
	Data     string `json:"data"`
}

type geminiPart struct {
	Text             string                  `json:"text,omitempty"`
	Thought          bool                    `json:"thought,omitempty"`
	InlineData       *geminiInlineData       `json:"inlineData,omitempty"`
	FunctionCall     *geminiFunctionCall     `json:"functionCall,omitempty"`
	FunctionResponse *geminiFunctionResponse `json:"functionResponse,omitempty"`
}

type geminiFunctionCall struct {
	ID   string          `json:"id,omitempty"`
	Name string          `json:"name"`
	Args json.RawMessage `json:"args,omitempty"`
}

type geminiFunctionResponse struct {
	Name     string          `json:"name"`
	Response json.RawMessage `json:"response"`
}

type geminiToolDeclaration struct {
	FunctionDeclarations []geminiFunctionDeclaration `json:"functionDeclarations"`
}

type geminiFunctionDeclaration struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type geminiThinkingConfig struct {
	ThinkingBudget  *int `json:"thinkingBudget,omitempty"`
	IncludeThoughts bool `json:"includeThoughts,omitempty"`
}

type geminiGenerationConfig struct {
	Temperature     *float64              `json:"temperature,omitempty"`
	MaxOutputTokens int                   `json:"maxOutputTokens,omitempty"`
	ThinkingConfig  *geminiThinkingConfig `json:"thinkingConfig,omitempty"`
}

type geminiEmbedContentRequest struct {
	Model   string        `json:"model"`
	Content geminiContent `json:"content"`
}

type geminiStreamChunk struct {
	Candidates []struct {
		Content      *geminiContent `json:"content,omitempty"`
		FinishReason string         `json:"finishReason,omitempty"`
	} `json:"candidates,omitempty"`
	UsageMetadata *struct {
		PromptTokenCount        int `json:"promptTokenCount,omitempty"`
		CachedContentTokenCount int `json:"cachedContentTokenCount,omitempty"`
		CandidatesTokenCount    int `json:"candidatesTokenCount,omitempty"`
		TotalTokenCount         int `json:"totalTokenCount,omitempty"`
	} `json:"usageMetadata,omitempty"`
	Error *struct {
		Code    int    `json:"code,omitempty"`
		Message string `json:"message,omitempty"`
		Status  string `json:"status,omitempty"`
	} `json:"error,omitempty"`
}

func buildGeminiGenerateRequest(req sdk.ChatRequest) geminiGenerateRequest {
	var systemParts []string
	contents := make([]geminiContent, 0, len(req.Messages))
	toolNamesByID := make(map[string]string)

	appendParts := func(role string, parts []geminiPart) {
		if len(parts) == 0 {
			return
		}
		if len(contents) > 0 && contents[len(contents)-1].Role == role {
			contents[len(contents)-1].Parts = append(contents[len(contents)-1].Parts, parts...)
			return
		}
		contents = append(contents, geminiContent{
			Role:  role,
			Parts: parts,
		})
	}

	for _, m := range req.Messages {
		switch m.Role {
		case "system":
			if trimmed := strings.TrimSpace(m.Content); trimmed != "" {
				systemParts = append(systemParts, trimmed)
			}

		case "user":
			parts := make([]geminiPart, 0, 1+len(m.Images))
			for _, img := range m.Images {
				if strings.TrimSpace(img.Base64) == "" {
					continue
				}
				mime := strings.TrimSpace(img.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, geminiPart{
					InlineData: &geminiInlineData{
						MIMEType: mime,
						Data:     img.Base64,
					},
				})
			}
			if m.Content != "" || len(parts) == 0 {
				parts = append(parts, geminiPart{Text: m.Content})
			}
			appendParts("user", parts)

		case "assistant":
			parts := make([]geminiPart, 0, 1+len(m.ToolCalls))
			if m.Content != "" {
				parts = append(parts, geminiPart{Text: m.Content})
			}
			for _, tc := range m.ToolCalls {
				if tc.ID != "" && tc.Name != "" {
					toolNamesByID[tc.ID] = tc.Name
				}
				parts = append(parts, geminiPart{
					FunctionCall: &geminiFunctionCall{
						Name: tc.Name,
						Args: normalizeJSONObject(tc.Arguments),
					},
				})
			}
			appendParts("model", parts)

		case "tool":
			funcName := strings.TrimSpace(m.ToolName)
			if funcName == "" && m.ToolCallID != "" {
				funcName = toolNamesByID[m.ToolCallID]
			}
			if funcName == "" {
				funcName = "tool"
			}
			appendParts("user", []geminiPart{
				{
					FunctionResponse: &geminiFunctionResponse{
						Name:     funcName,
						Response: wrapGeminiToolResponse(m.Content),
					},
				},
			})

		default:
			if m.Content != "" {
				appendParts("user", []geminiPart{{Text: m.Content}})
			}
		}
	}

	out := geminiGenerateRequest{
		Contents: contents,
	}

	if len(systemParts) > 0 {
		out.SystemInstruction = &geminiContent{
			Parts: []geminiPart{{Text: strings.Join(systemParts, "\n\n")}},
		}
	}

	if len(req.Tools) > 0 {
		decls := make([]geminiFunctionDeclaration, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := bytes.TrimSpace(t.Parameters)
			if len(params) == 0 {
				params = json.RawMessage(`{"type":"object","properties":{}}`)
			}
			decls = append(decls, geminiFunctionDeclaration{
				Name:        t.Name,
				Description: t.Description,
				Parameters:  params,
			})
		}
		out.Tools = []geminiToolDeclaration{{FunctionDeclarations: decls}}
	}

	var thinkingCfg *geminiThinkingConfig
	switch NormalizeThinkingEffort(req.ThinkingEffort) {
	case "none":
		zero := 0
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &zero, IncludeThoughts: false}
	case "minimal":
		budget := 512
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "low":
		budget := 2048
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "medium":
		budget := 8192
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "high":
		budget := 24576
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "xhigh":
		budget := 32768
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "max":
		budget := 49152
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	case "ultra":
		budget := 65536
		thinkingCfg = &geminiThinkingConfig{ThinkingBudget: &budget, IncludeThoughts: true}
	}

	if req.Temperature != nil || req.MaxTokens > 0 || thinkingCfg != nil {
		out.GenerationConfig = &geminiGenerationConfig{
			Temperature:     req.Temperature,
			MaxOutputTokens: req.MaxTokens,
			ThinkingConfig:  thinkingCfg,
		}
	}

	return out
}

func wrapGeminiToolResponse(content string) json.RawMessage {
	trimmed := bytes.TrimSpace([]byte(content))
	if len(trimmed) > 0 {
		var obj map[string]any
		if json.Unmarshal(trimmed, &obj) == nil && obj != nil {
			return json.RawMessage(trimmed)
		}
	}
	wrapped, err := json.Marshal(map[string]string{"result": content})
	if err != nil {
		return json.RawMessage(`{"result":""}`)
	}
	return json.RawMessage(wrapped)
}
