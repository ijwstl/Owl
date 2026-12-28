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
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultLLMTimeoutSec          = 120
	defaultLLMFirstByteTimeoutSec = 30
	defaultEmbeddingModel         = "text-embedding-3-small"
	maxErrorBodyBytes             = 8 * 1024
	maxBackoffShift               = 10
	maxBackoffDuration            = 60 * time.Second
)

// ErrFirstByteTimeout indicates the model endpoint failed to deliver the first SSE event
// within RuntimeConfig.LLMFirstByteTimeoutSec.
var ErrFirstByteTimeout = errors.New("owl: llm first-byte timeout")

// APIError represents a non-2xx HTTP response returned by a model provider endpoint.
type APIError struct {
	Protocol   string
	StatusCode int
	Message    string
	Type       string
	Code       string
}

func (e *APIError) Error() string {
	proto := e.Protocol
	if proto == "" {
		proto = "openai"
	}
	if e.Message != "" {
		if e.Type != "" {
			return fmt.Sprintf("%s api error (status %d, type %s): %s", proto, e.StatusCode, e.Type, e.Message)
		}
		return fmt.Sprintf("%s api error (status %d): %s", proto, e.StatusCode, e.Message)
	}
	return fmt.Sprintf("%s api error (status %d)", proto, e.StatusCode)
}

// UserSessionProvider supplies the active desktop/user session for credential resolution.
type UserSessionProvider func() *sdk.UserSession

// OpenAIProvider implements sdk.ModelProvider against any OpenAI-compatible HTTP API.
// Every call reads the latest immutable EffectiveConfig snapshot from cfgMgr so
// timeout, retry, proxy, BaseURL, and header updates apply immediately without restart.
type OpenAIProvider struct {
	providerID          string
	cfgMgr              *config.Manager
	credResolver        sdk.CredentialResolver
	logMgr              *logging.Manager
	userSessionProvider UserSessionProvider
	fallbackCfg         *config.ModelProviderConfig

	transportMu     sync.Mutex
	cachedProxyURL  string
	cachedTransport *http.Transport
}

var _ sdk.ModelProvider = (*OpenAIProvider)(nil)

// NewOpenAIProvider creates an OpenAI-compatible sdk.ModelProvider.
func NewOpenAIProvider(
	providerID string,
	cfgMgr *config.Manager,
	credResolver sdk.CredentialResolver,
	logMgr *logging.Manager,
	userSessionProvider UserSessionProvider,
) *OpenAIProvider {
	return &OpenAIProvider{
		providerID:          strings.TrimSpace(providerID),
		cfgMgr:              cfgMgr,
		credResolver:        credResolver,
		logMgr:              logMgr,
		userSessionProvider: userSessionProvider,
	}
}

// ID returns the configured provider identifier.
func (p *OpenAIProvider) ID() string {
	return p.providerID
}

type resolvedCallConfig struct {
	baseURL          string
	proxyURL         string
	extraHeaders     map[string]string
	providerCfg      config.ModelProviderConfig
	hasProviderCfg   bool
	runtime          config.RuntimeConfig
	roles            config.ModelRoles
	overallTimeout   time.Duration
	firstByteTimeout time.Duration
	maxRetries       int
	retryBackoff     time.Duration
}

func (p *OpenAIProvider) resolveCallConfig() (resolvedCallConfig, error) {
	var cfg *config.EffectiveConfig
	if p.cfgMgr != nil {
		cfg = p.cfgMgr.Current()
	}
	if cfg == nil {
		cfg = config.DefaultEffectiveConfig()
	}

	providerCfg, ok := findProviderConfig(cfg, p.providerID)
	if !ok && p.fallbackCfg != nil {
		providerCfg = *p.fallbackCfg
		ok = true
	}

	baseURL := strings.TrimSpace(providerCfg.BaseURL)
	if baseURL == "" {
		baseURL = strings.TrimSpace(cfg.Models.DefaultBaseURL)
	}
	baseURL = strings.TrimRight(baseURL, "/")
	if baseURL == "" {
		return resolvedCallConfig{}, fmt.Errorf("provider %q has no base_url configured", p.providerID)
	}

	proxyURL := strings.TrimSpace(providerCfg.ProxyURL)
	if proxyURL == "" {
		proxyURL = strings.TrimSpace(cfg.Models.ProxyURL)
	}

	timeoutSec := cfg.Runtime.LLMTimeoutSec
	if timeoutSec <= 0 {
		timeoutSec = defaultLLMTimeoutSec
	}
	ttftSec := cfg.Runtime.LLMFirstByteTimeoutSec
	if ttftSec <= 0 {
		ttftSec = defaultLLMFirstByteTimeoutSec
	}
	maxRetries := cfg.Runtime.MaxRetries
	if maxRetries < 0 {
		maxRetries = 0
	}
	backoffMs := cfg.Runtime.RetryBackoffMs
	if backoffMs < 0 {
		backoffMs = 0
	}

	extra := make(map[string]string, len(providerCfg.ExtraHeaders))
	for k, v := range providerCfg.ExtraHeaders {
		extra[k] = v
	}

	return resolvedCallConfig{
		baseURL:          baseURL,
		proxyURL:         proxyURL,
		extraHeaders:     extra,
		providerCfg:      providerCfg,
		hasProviderCfg:   ok,
		runtime:          cfg.Runtime,
		roles:            cfg.Models.Roles,
		overallTimeout:   time.Duration(timeoutSec) * time.Second,
		firstByteTimeout: time.Duration(ttftSec) * time.Second,
		maxRetries:       maxRetries,
		retryBackoff:     time.Duration(backoffMs) * time.Millisecond,
	}, nil
}

func (p *OpenAIProvider) getTransport(proxyURL string) (*http.Transport, error) {
	trimmed := strings.TrimSpace(proxyURL)

	p.transportMu.Lock()
	defer p.transportMu.Unlock()

	if p.cachedTransport != nil && p.cachedProxyURL == trimmed {
		return p.cachedTransport, nil
	}

	base, ok := http.DefaultTransport.(*http.Transport)
	var tr *http.Transport
	if ok {
		tr = base.Clone()
	} else {
		tr = &http.Transport{}
	}

	if trimmed != "" {
		u, err := url.Parse(trimmed)
		if err != nil {
			return nil, fmt.Errorf("invalid proxy_url %q: %w", trimmed, err)
		}
		if u.Host == "" {
			return nil, fmt.Errorf("invalid proxy_url %q: missing host", trimmed)
		}
		switch strings.ToLower(u.Scheme) {
		case "http", "https", "socks5", "socks5h":
		default:
			return nil, fmt.Errorf("unsupported proxy_url scheme %q (supported: http, https, socks5, socks5h)", u.Scheme)
		}
		tr.Proxy = http.ProxyURL(u)
	} else {
		tr.Proxy = http.ProxyFromEnvironment
	}

	if p.cachedTransport != nil {
		p.cachedTransport.CloseIdleConnections()
	}
	p.cachedProxyURL = trimmed
	p.cachedTransport = tr
	return tr, nil
}

func (p *OpenAIProvider) buildHeaders(ctx context.Context, callCfg resolvedCallConfig, reqExtra map[string]string) (http.Header, error) {
	hdr := make(http.Header)

	// 1. Live provider-level ExtraHeaders from EffectiveConfig.
	for rawKey, val := range callCfg.extraHeaders {
		key := strings.TrimSpace(rawKey)
		if key == "" || val == "" {
			continue
		}
		hdr.Set(key, val)
	}

	// 2. CredentialResolver headers (Keychain API key or enterprise token broker).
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
			for rawKey, val := range creds.Headers {
				key := strings.TrimSpace(rawKey)
				if key == "" {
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

func (p *OpenAIProvider) logger(ctx context.Context) *slog.Logger {
	if p.logMgr != nil {
		return p.logMgr.ForContext(ctx, "agent.openai")
	}
	return slog.New(slog.NewTextHandler(io.Discard, nil))
}

// ChatStream sends a streaming POST /chat/completions request and returns a channel
// emitting incremental content, reasoning, assembled tool calls, and usage telemetry.
func (p *OpenAIProvider) ChatStream(ctx context.Context, req sdk.ChatRequest) (<-chan sdk.ChatChunk, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}

	model := strings.TrimSpace(req.Model)
	if model == "" {
		model = strings.TrimSpace(callCfg.providerCfg.DefaultModel)
	}
	if model == "" {
		model = strings.TrimSpace(callCfg.roles.PrimaryModel)
	}
	if model == "" {
		return nil, fmt.Errorf("model must not be empty for provider %q", p.providerID)
	}

	transport, err := p.getTransport(callCfg.proxyURL)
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

	payload := buildOpenAIChatRequestForBaseURL(callCfg.baseURL, model, req)
	bodyBytes, err := json.Marshal(payload)
	if err != nil {
		return nil, fmt.Errorf("marshal chat completions request: %w", err)
	}

	endpoint := callCfg.baseURL + "/chat/completions"
	log := p.logger(ctx)
	if callCfg.runtime.DebugDumpLLMIO {
		log.Debug("openai chat_stream request",
			slog.String("provider_id", p.providerID),
			slog.String("model", model),
			slog.String("endpoint", endpoint),
			slog.Int("messages", len(req.Messages)),
			slog.Int("tools", len(req.Tools)),
			slog.Int("timeout_sec", int(callCfg.overallTimeout.Seconds())),
			slog.Int("ttft_sec", int(callCfg.firstByteTimeout.Seconds())),
			slog.Int("max_retries", callCfg.maxRetries),
		)
	}

	overallCtx, overallCancel := context.WithTimeout(ctx, callCfg.overallTimeout)
	client := &http.Client{Transport: transport}

	for attempt := 0; attempt <= callCfg.maxRetries; attempt++ {
		attemptCtx, attemptCancel := context.WithCancel(overallCtx)

		var firstEventReceived atomic.Bool
		var ttftFired atomic.Bool
		ttftTimer := time.AfterFunc(callCfg.firstByteTimeout, func() {
			if firstEventReceived.CompareAndSwap(false, true) {
				ttftFired.Store(true)
				attemptCancel()
			}
		})

		httpReq, err := http.NewRequestWithContext(attemptCtx, http.MethodPost, endpoint, bytes.NewReader(bodyBytes))
		if err != nil {
			ttftTimer.Stop()
			attemptCancel()
			overallCancel()
			return nil, fmt.Errorf("build chat completions request: %w", err)
		}
		httpReq.Header = headers.Clone()

		resp, err := client.Do(httpReq)
		if err != nil {
			ttftTimer.Stop()
			attemptCancel()

			if ttftFired.Load() {
				overallCancel()
				return nil, fmt.Errorf("%w after %s: %w", ErrFirstByteTimeout, callCfg.firstByteTimeout, context.DeadlineExceeded)
			}
			if overallCtx.Err() != nil {
				overallCancel()
				return nil, fmt.Errorf("openai chat completions request failed: %w", overallCtx.Err())
			}
			if attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn("openai chat_stream transient error, retrying",
					slog.String("provider_id", p.providerID),
					slog.Int("attempt", attempt+1),
					slog.Int("max_retries", callCfg.maxRetries),
					slog.Duration("backoff", backoff),
					slog.String("error", err.Error()),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					overallCancel()
					return nil, fmt.Errorf("openai chat completions retry aborted: %w", waitErr)
				}
				continue
			}
			overallCancel()
			return nil, fmt.Errorf("openai chat completions request failed: %w", err)
		}

		if resp.StatusCode != http.StatusOK {
			ttftTimer.Stop()
			apiErr := readAPIError(resp)
			_ = resp.Body.Close()
			attemptCancel()

			if isRetryableStatus(resp.StatusCode) && attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn("openai chat_stream retryable HTTP status, retrying",
					slog.String("provider_id", p.providerID),
					slog.Int("status_code", resp.StatusCode),
					slog.Int("attempt", attempt+1),
					slog.Int("max_retries", callCfg.maxRetries),
					slog.Duration("backoff", backoff),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					overallCancel()
					return nil, fmt.Errorf("openai chat completions retry aborted: %w", waitErr)
				}
				continue
			}
			overallCancel()
			return nil, apiErr
		}

		// HTTP 200 streaming response started: hand ownership of body, contexts, and TTFT
		// watchdog to the reader goroutine. No further retries occur after stream start.
		ch := make(chan sdk.ChatChunk, 16)
		go p.consumeSSEStream(
			ctx,
			overallCtx,
			overallCancel,
			attemptCancel,
			resp.Body,
			ttftTimer,
			&firstEventReceived,
			&ttftFired,
			callCfg,
			model,
			ch,
		)
		return ch, nil
	}

	overallCancel()
	return nil, fmt.Errorf("openai chat completions exhausted retries")
}

func (p *OpenAIProvider) consumeSSEStream(
	parentCtx context.Context,
	overallCtx context.Context,
	overallCancel context.CancelFunc,
	attemptCancel context.CancelFunc,
	body io.ReadCloser,
	ttftTimer *time.Timer,
	firstEventReceived *atomic.Bool,
	ttftFired *atomic.Bool,
	callCfg resolvedCallConfig,
	model string,
	ch chan<- sdk.ChatChunk,
) {
	defer close(ch)
	defer func() { _ = body.Close() }()
	defer ttftTimer.Stop()
	defer attemptCancel()
	defer overallCancel()

	reader := bufio.NewReaderSize(body, 64*1024)
	toolCalls := make(map[int]*toolCallAccumulator)
	lastToolIdx := -1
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

	flushPendingTools := func() bool {
		if len(toolCalls) == 0 {
			return true
		}
		assembled := drainToolCalls(toolCalls)
		return sendChunk(sdk.ChatChunk{ToolCalls: assembled})
	}

	var totalPromptTokens, totalOutputTokens int
	var lastFinishReason string

	for {
		line, readErr := reader.ReadString('\n')
		if len(line) > 0 {
			trimmed := strings.TrimRight(line, "\r\n")
			if strings.HasPrefix(trimmed, "data:") {
				payload := strings.TrimSpace(strings.TrimPrefix(trimmed, "data:"))
				if payload != "" {
					if firstEventReceived.CompareAndSwap(false, true) {
						ttftTimer.Stop()
					}

					if payload == "[DONE]" {
						flushPendingTools()
						if callCfg.runtime.DebugDumpLLMIO {
							log.Debug("openai chat_stream completed",
								slog.String("provider_id", p.providerID),
								slog.String("model", model),
								slog.String("finish_reason", lastFinishReason),
								slog.Int("prompt_tokens", totalPromptTokens),
								slog.Int("output_tokens", totalOutputTokens),
							)
						}
						return
					}

					var frame openAIStreamChunk
					if err := json.Unmarshal([]byte(payload), &frame); err != nil {
						sendErr(fmt.Errorf("decode openai sse chunk: %w", err))
						return
					}
					if frame.Error != nil && frame.Error.Message != "" {
						codeStr := ""
						if frame.Error.Code != nil {
							codeStr = fmt.Sprint(frame.Error.Code)
						}
						sendErr(&APIError{
							StatusCode: http.StatusOK,
							Message:    frame.Error.Message,
							Type:       frame.Error.Type,
							Code:       codeStr,
						})
						return
					}

					var out sdk.ChatChunk
					hasData := false

					if frame.Usage != nil {
						if frame.Usage.PromptTokens > 0 {
							out.PromptTokens = frame.Usage.PromptTokens
							totalPromptTokens = frame.Usage.PromptTokens
							hasData = true
						}
						if cached := frame.Usage.cachedTokens(); cached > 0 {
							out.CachedPromptTokens = cached
							hasData = true
						}
						if frame.Usage.CompletionTokens > 0 {
							out.OutputTokens = frame.Usage.CompletionTokens
							totalOutputTokens = frame.Usage.CompletionTokens
							hasData = true
						}
					}

					if len(frame.Choices) > 0 {
						choice := frame.Choices[0]
						if choice.Delta.Content != "" {
							out.ContentDelta = choice.Delta.Content
							hasData = true
						}

						reasoning := choice.Delta.ReasoningContent
						if reasoning == "" {
							reasoning = choice.Delta.Reasoning
						}
						if reasoning != "" {
							out.ReasoningDelta = reasoning
							hasData = true
						}

						for _, tc := range choice.Delta.ToolCalls {
							idx := resolveToolCallIndex(toolCalls, tc, lastToolIdx)
							lastToolIdx = idx
							acc := toolCalls[idx]
							if acc == nil {
								acc = &toolCallAccumulator{}
								toolCalls[idx] = acc
							}
							if tc.ID != "" {
								acc.id = tc.ID
							}
							if tc.Function.Name != "" {
								if acc.name == "" {
									acc.name = tc.Function.Name
								} else if tc.ID == "" || tc.Function.Name != acc.name {
									acc.name += tc.Function.Name
								}
							}
							if tc.Function.Arguments != "" {
								acc.args.WriteString(tc.Function.Arguments)
							}
						}

						if choice.FinishReason != nil && *choice.FinishReason != "" {
							out.FinishReason = *choice.FinishReason
							lastFinishReason = out.FinishReason
							hasData = true
							if len(toolCalls) > 0 {
								out.ToolCalls = drainToolCalls(toolCalls)
							}
						}
					}

					if hasData {
						if !sendChunk(out) {
							return
						}
					}
				}
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				flushPendingTools()
				return
			}
			if ttftFired.Load() {
				sendErr(fmt.Errorf("%w after %s: %w", ErrFirstByteTimeout, callCfg.firstByteTimeout, context.DeadlineExceeded))
				return
			}
			if overallCtx.Err() != nil {
				sendErr(fmt.Errorf("openai chat stream interrupted: %w", overallCtx.Err()))
				return
			}
			sendErr(fmt.Errorf("read openai sse stream: %w", readErr))
			return
		}
	}
}

// ListModels queries GET /models on the OpenAI-compatible provider.
func (p *OpenAIProvider) ListModels(ctx context.Context) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	callCfg, err := p.resolveCallConfig()
	if err != nil {
		return nil, err
	}

	body, err := p.doJSONRequestWithRetry(ctx, callCfg, http.MethodGet, callCfg.baseURL+"/models", nil)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name,omitempty"`
			ContextLength int    `json:"context_length,omitempty"`
			MaxModelLen   int    `json:"max_model_len,omitempty"`
			ContextWindow int    `json:"context_window,omitempty"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}

	models := make([]sdk.ModelMeta, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = item.ID
		}
		remoteCtx := item.ContextLength
		if remoteCtx <= 0 {
			remoteCtx = item.MaxModelLen
		}
		if remoteCtx <= 0 {
			remoteCtx = item.ContextWindow
		}
		caps := InferModelCapabilities(ProtocolOpenAICompatible, item.ID, sdk.ModelCapabilities{MaxContext: remoteCtx})
		if existing, ok := callCfg.providerCfg.FindModel(item.ID); ok {
			caps = existing.Capabilities
		}
		models = append(models, sdk.ModelMeta{
			ID:           item.ID,
			ProviderID:   p.providerID,
			Name:         name,
			Capabilities: caps,
		})
	}
	return models, nil
}

// Embed requests vector embeddings for texts via POST /embeddings.
func (p *OpenAIProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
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

	embedModel := resolveEmbeddingModel(p.providerID, callCfg)
	reqBody, err := json.Marshal(struct {
		Model string   `json:"model"`
		Input []string `json:"input"`
	}{
		Model: embedModel,
		Input: texts,
	})
	if err != nil {
		return nil, fmt.Errorf("marshal embeddings request: %w", err)
	}

	body, err := p.doJSONRequestWithRetry(ctx, callCfg, http.MethodPost, callCfg.baseURL+"/embeddings", reqBody)
	if err != nil {
		return nil, err
	}

	var parsed struct {
		Data []struct {
			Index     int       `json:"index"`
			Embedding []float32 `json:"embedding"`
		} `json:"data"`
	}
	if err := json.Unmarshal(body, &parsed); err != nil {
		return nil, fmt.Errorf("decode embeddings response: %w", err)
	}
	if len(parsed.Data) != len(texts) {
		return nil, fmt.Errorf("embeddings count mismatch: got %d, want %d", len(parsed.Data), len(texts))
	}

	out := make([][]float32, len(texts))
	seen := make([]bool, len(texts))
	allZeroIdx := true
	for _, item := range parsed.Data {
		if item.Index != 0 {
			allZeroIdx = false
			break
		}
	}

	if allZeroIdx && len(parsed.Data) > 1 {
		for i, item := range parsed.Data {
			out[i] = item.Embedding
		}
		return out, nil
	}

	for _, item := range parsed.Data {
		if item.Index < 0 || item.Index >= len(texts) || seen[item.Index] {
			return nil, fmt.Errorf("invalid or duplicate embedding index %d", item.Index)
		}
		seen[item.Index] = true
		out[item.Index] = item.Embedding
	}
	return out, nil
}

func (p *OpenAIProvider) doJSONRequestWithRetry(
	ctx context.Context,
	callCfg resolvedCallConfig,
	method string,
	endpoint string,
	reqBody []byte,
) ([]byte, error) {
	transport, err := p.getTransport(callCfg.proxyURL)
	if err != nil {
		return nil, err
	}

	headers, err := p.buildHeaders(ctx, callCfg, nil)
	if err != nil {
		return nil, err
	}
	headers.Set("Accept", "application/json")
	if reqBody != nil {
		headers.Set("Content-Type", "application/json")
	}

	overallCtx, overallCancel := context.WithTimeout(ctx, callCfg.overallTimeout)
	defer overallCancel()

	client := &http.Client{Transport: transport}
	log := p.logger(ctx)

	for attempt := 0; attempt <= callCfg.maxRetries; attempt++ {
		var bodyReader io.Reader
		if reqBody != nil {
			bodyReader = bytes.NewReader(reqBody)
		}

		httpReq, err := http.NewRequestWithContext(overallCtx, method, endpoint, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("build %s %s request: %w", method, endpoint, err)
		}
		httpReq.Header = headers.Clone()

		resp, err := client.Do(httpReq)
		if err != nil {
			if overallCtx.Err() != nil {
				return nil, fmt.Errorf("openai %s %s failed: %w", method, endpoint, overallCtx.Err())
			}
			if attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn("openai request transient error, retrying",
					slog.String("provider_id", p.providerID),
					slog.String("method", method),
					slog.String("endpoint", endpoint),
					slog.Int("attempt", attempt+1),
					slog.Duration("backoff", backoff),
					slog.String("error", err.Error()),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, fmt.Errorf("openai %s %s failed: %w", method, endpoint, err)
		}

		if resp.StatusCode != http.StatusOK {
			apiErr := readAPIError(resp)
			_ = resp.Body.Close()

			if isRetryableStatus(resp.StatusCode) && attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn("openai request retryable status, retrying",
					slog.String("provider_id", p.providerID),
					slog.String("method", method),
					slog.Int("status_code", resp.StatusCode),
					slog.Int("attempt", attempt+1),
					slog.Duration("backoff", backoff),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, apiErr
		}

		raw, readErr := io.ReadAll(resp.Body)
		_ = resp.Body.Close()
		if readErr != nil {
			if overallCtx.Err() != nil {
				return nil, fmt.Errorf("read response body: %w", overallCtx.Err())
			}
			if attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					return nil, waitErr
				}
				continue
			}
			return nil, fmt.Errorf("read response body: %w", readErr)
		}
		return raw, nil
	}

	return nil, fmt.Errorf("openai %s %s exhausted retries", method, endpoint)
}

// AggregateStream drains a ChatStream channel, invoking onDelta (if non-nil) for each
// non-error chunk, and returns the assembled sdk.ChatResponse.
func AggregateStream(ch <-chan sdk.ChatChunk, onDelta func(sdk.ChatChunk)) (*sdk.ChatResponse, error) {
	if ch == nil {
		return nil, fmt.Errorf("chat stream channel is nil")
	}

	resp := &sdk.ChatResponse{}
	var contentBuf strings.Builder
	var reasoningBuf strings.Builder

	for chunk := range ch {
		if chunk.Err != nil {
			resp.Content = contentBuf.String()
			resp.Reasoning = reasoningBuf.String()
			return resp, chunk.Err
		}
		if chunk.ContentDelta != "" {
			contentBuf.WriteString(chunk.ContentDelta)
		}
		if chunk.ReasoningDelta != "" {
			reasoningBuf.WriteString(chunk.ReasoningDelta)
		}
		if len(chunk.ToolCalls) > 0 {
			resp.ToolCalls = append(resp.ToolCalls, chunk.ToolCalls...)
		}
		if chunk.FinishReason != "" {
			resp.FinishReason = chunk.FinishReason
		}
		if chunk.PromptTokens > 0 {
			resp.PromptTokens = chunk.PromptTokens
		}
		if chunk.CachedPromptTokens > 0 {
			resp.CachedPromptTokens = chunk.CachedPromptTokens
		}
		if chunk.OutputTokens > 0 {
			resp.OutputTokens = chunk.OutputTokens
		}
		if onDelta != nil {
			onDelta(chunk)
		}
	}

	resp.Content = contentBuf.String()
	resp.Reasoning = reasoningBuf.String()
	return resp, nil
}

// --- OpenAI wire protocol types & helpers ---

type openAIChatRequest struct {
	Model           string                `json:"model"`
	Messages        []openAIMessage       `json:"messages"`
	Tools           []openAITool          `json:"tools,omitempty"`
	Temperature     *float64              `json:"temperature,omitempty"`
	MaxTokens       int                   `json:"max_tokens,omitempty"`
	ReasoningEffort string                `json:"reasoning_effort,omitempty"`
	EnableThinking  *bool                 `json:"enable_thinking,omitempty"`
	ThinkingBudget  int                   `json:"thinking_budget,omitempty"`
	Thinking        *openAIThinkingToggle `json:"thinking,omitempty"`
	Stream          bool                  `json:"stream"`
	StreamOptions   *openAIStreamOption   `json:"stream_options,omitempty"`
}

type openAIThinkingToggle struct {
	Type string `json:"type"` // "enabled" | "disabled"
}

type openAIStreamOption struct {
	IncludeUsage bool `json:"include_usage"`
}

type openAIMessage struct {
	Role       string           `json:"role"`
	Content    any              `json:"content,omitempty"`
	Name       string           `json:"name,omitempty"`
	ToolCallID string           `json:"tool_call_id,omitempty"`
	ToolCalls  []openAIToolCall `json:"tool_calls,omitempty"`
}

type openAIContentPart struct {
	Type     string          `json:"type"`
	Text     string          `json:"text,omitempty"`
	ImageURL *openAIImageURL `json:"image_url,omitempty"`
}

type openAIImageURL struct {
	URL string `json:"url"`
}

type openAIToolCall struct {
	ID       string             `json:"id"`
	Type     string             `json:"type"`
	Function openAIToolFunction `json:"function"`
}

type openAIToolFunction struct {
	Name      string `json:"name"`
	Arguments string `json:"arguments"`
}

type openAITool struct {
	Type     string               `json:"type"`
	Function openAIToolDefinition `json:"function"`
}

type openAIToolDefinition struct {
	Name        string          `json:"name"`
	Description string          `json:"description,omitempty"`
	Parameters  json.RawMessage `json:"parameters,omitempty"`
}

type openAIStreamChunk struct {
	Choices []openAIStreamChoice `json:"choices"`
	Usage   *openAIUsage         `json:"usage,omitempty"`
	Error   *openAIErrorDetail   `json:"error,omitempty"`
}

type openAIStreamChoice struct {
	Index        int               `json:"index"`
	Delta        openAIStreamDelta `json:"delta"`
	FinishReason *string           `json:"finish_reason"`
}

type openAIStreamDelta struct {
	Role             string                `json:"role,omitempty"`
	Content          string                `json:"content,omitempty"`
	ReasoningContent string                `json:"reasoning_content,omitempty"`
	Reasoning        string                `json:"reasoning,omitempty"`
	ToolCalls        []openAIDeltaToolCall `json:"tool_calls,omitempty"`
}

type openAIDeltaToolCall struct {
	Index    *int   `json:"index,omitempty"`
	ID       string `json:"id,omitempty"`
	Type     string `json:"type,omitempty"`
	Function struct {
		Name      string `json:"name,omitempty"`
		Arguments string `json:"arguments,omitempty"`
	} `json:"function,omitempty"`
}

type openAIUsage struct {
	PromptTokens         int `json:"prompt_tokens"`
	CompletionTokens     int `json:"completion_tokens"`
	TotalTokens          int `json:"total_tokens"`
	PromptCacheHitTokens int `json:"prompt_cache_hit_tokens,omitempty"`
	CacheReadInputTokens int `json:"cache_read_input_tokens,omitempty"`
	PromptTokensDetails  *struct {
		CachedTokens int `json:"cached_tokens,omitempty"`
	} `json:"prompt_tokens_details,omitempty"`
}

func (u *openAIUsage) cachedTokens() int {
	if u == nil {
		return 0
	}
	if u.PromptTokensDetails != nil && u.PromptTokensDetails.CachedTokens > 0 {
		return u.PromptTokensDetails.CachedTokens
	}
	if u.PromptCacheHitTokens > 0 {
		return u.PromptCacheHitTokens
	}
	if u.CacheReadInputTokens > 0 {
		return u.CacheReadInputTokens
	}
	return 0
}

// FetchModelsDirect queries GET {baseURL}/models directly with supplied credentials,
// enabling the UI to auto-populate available models as soon as an API key is entered
// (even before saving the provider).
func FetchModelsDirect(
	ctx context.Context,
	providerID, baseURL, apiKey, proxyURL string,
	extraHeaders map[string]string,
	timeout time.Duration,
) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	baseURL = strings.TrimRight(strings.TrimSpace(baseURL), "/")
	if baseURL == "" {
		return nil, errors.New("base_url must not be empty")
	}
	if timeout <= 0 {
		timeout = 15 * time.Second
	}

	reqCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	p := &OpenAIProvider{providerID: providerID}
	transport, err := p.getTransport(proxyURL)
	if err != nil {
		return nil, err
	}
	defer transport.CloseIdleConnections()

	httpReq, err := http.NewRequestWithContext(reqCtx, http.MethodGet, baseURL+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("build models request: %w", err)
	}
	httpReq.Header.Set("Accept", "application/json")
	for k, v := range extraHeaders {
		if tk := strings.TrimSpace(k); tk != "" && v != "" {
			httpReq.Header.Set(tk, v)
		}
	}
	if trimmedKey := strings.TrimSpace(apiKey); trimmedKey != "" {
		httpReq.Header.Set("Authorization", "Bearer "+trimmedKey)
	}

	client := &http.Client{Transport: transport}
	resp, err := client.Do(httpReq)
	if err != nil {
		return nil, fmt.Errorf("fetch models from %s: %w", baseURL, err)
	}
	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		return nil, readAPIError(resp)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, fmt.Errorf("read models response: %w", err)
	}

	var parsed struct {
		Data []struct {
			ID            string `json:"id"`
			Name          string `json:"name,omitempty"`
			ContextLength int    `json:"context_length,omitempty"`
			MaxModelLen   int    `json:"max_model_len,omitempty"`
			ContextWindow int    `json:"context_window,omitempty"`
		} `json:"data"`
	}
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return nil, fmt.Errorf("decode models response: %w", err)
	}

	models := make([]sdk.ModelMeta, 0, len(parsed.Data))
	for _, item := range parsed.Data {
		id := strings.TrimSpace(item.ID)
		if id == "" {
			continue
		}
		name := strings.TrimSpace(item.Name)
		if name == "" {
			name = id
		}
		remoteCtx := item.ContextLength
		if remoteCtx <= 0 {
			remoteCtx = item.MaxModelLen
		}
		if remoteCtx <= 0 {
			remoteCtx = item.ContextWindow
		}
		models = append(models, sdk.ModelMeta{
			ID:           id,
			ProviderID:   providerID,
			Name:         name,
			Capabilities: InferModelCapabilities(ProtocolOpenAICompatible, id, sdk.ModelCapabilities{MaxContext: remoteCtx}),
		})
	}
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
	return models, nil
}

type openAIErrorEnvelope struct {
	Error *openAIErrorDetail `json:"error,omitempty"`
}

type openAIErrorDetail struct {
	Message string `json:"message"`
	Type    string `json:"type,omitempty"`
	Code    any    `json:"code,omitempty"`
}

type toolCallAccumulator struct {
	id   string
	name string
	args strings.Builder
}

func buildOpenAIChatRequest(model string, req sdk.ChatRequest) openAIChatRequest {
	return buildOpenAIChatRequestForBaseURL("", model, req)
}

func buildOpenAIChatRequestForBaseURL(baseURL, model string, req sdk.ChatRequest) openAIChatRequest {
	msgs := make([]openAIMessage, 0, len(req.Messages))
	for _, m := range req.Messages {
		om := openAIMessage{
			Role:       m.Role,
			Name:       m.ToolName,
			ToolCallID: m.ToolCallID,
		}
		if len(m.ToolCalls) > 0 {
			om.ToolCalls = make([]openAIToolCall, 0, len(m.ToolCalls))
			for _, tc := range m.ToolCalls {
				args := strings.TrimSpace(string(tc.Arguments))
				if args == "" {
					args = "{}"
				}
				om.ToolCalls = append(om.ToolCalls, openAIToolCall{
					ID:   tc.ID,
					Type: "function",
					Function: openAIToolFunction{
						Name:      tc.Name,
						Arguments: args,
					},
				})
			}
		}
		if m.Role == "user" && len(m.Images) > 0 {
			parts := make([]openAIContentPart, 0, 1+len(m.Images))
			if m.Content != "" {
				parts = append(parts, openAIContentPart{
					Type: "text",
					Text: m.Content,
				})
			}
			for _, img := range m.Images {
				if strings.TrimSpace(img.Base64) == "" {
					continue
				}
				mime := strings.TrimSpace(img.MIMEType)
				if mime == "" {
					mime = "image/png"
				}
				parts = append(parts, openAIContentPart{
					Type: "image_url",
					ImageURL: &openAIImageURL{
						URL: "data:" + mime + ";base64," + img.Base64,
					},
				})
			}
			om.Content = parts
		} else if m.Content != "" || len(m.ToolCalls) == 0 {
			c := m.Content
			om.Content = &c
		}
		msgs = append(msgs, om)
	}

	var tools []openAITool
	if len(req.Tools) > 0 {
		tools = make([]openAITool, 0, len(req.Tools))
		for _, t := range req.Tools {
			params := t.Parameters
			if len(bytes.TrimSpace(params)) == 0 {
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

	var (
		reasoningEffort string
		enableThinking  *bool
		thinkingBudget  int
		thinkingToggle  *openAIThinkingToggle
	)
	rawEffort := strings.ToLower(strings.TrimSpace(req.ThinkingEffort))
	effort := NormalizeThinkingEffort(req.ThinkingEffort)
	lowerBase := strings.ToLower(strings.TrimSpace(baseURL))
	lowerModel := strings.ToLower(strings.TrimSpace(model))
	isDashScope := strings.Contains(lowerBase, "dashscope") ||
		strings.Contains(lowerBase, "maas.aliyuncs.com") ||
		strings.Contains(lowerBase, "modelscope.cn")
	isZhipu := strings.Contains(lowerBase, "bigmodel.cn") || strings.Contains(lowerBase, "api.z.ai")
	isVolcengine := strings.Contains(lowerBase, "volces.com")
	isDeepSeek := strings.Contains(lowerBase, "api.deepseek.com")

	switch {
	case isDashScope && effort != "":
		if effort == "none" {
			f := false
			enableThinking = &f
		} else {
			t := true
			enableThinking = &t
			switch effort {
			case "minimal":
				thinkingBudget = 1024
			case "low":
				thinkingBudget = 2048
			case "medium":
				thinkingBudget = 8192
			case "high":
				thinkingBudget = 24576
			case "xhigh":
				thinkingBudget = 32768
			case "max":
				thinkingBudget = 49152
			case "ultra":
				thinkingBudget = 65536
			}
		}
	case isZhipu && effort != "":
		if effort == "none" {
			thinkingToggle = &openAIThinkingToggle{Type: "disabled"}
		} else {
			thinkingToggle = &openAIThinkingToggle{Type: "enabled"}
			if strings.Contains(lowerModel, "glm-5.3") || strings.Contains(lowerModel, "glm-5.4") {
				reasoningEffort = effort
			}
		}
	case isVolcengine && effort != "":
		if effort == "none" {
			thinkingToggle = &openAIThinkingToggle{Type: "disabled"}
		} else {
			thinkingToggle = &openAIThinkingToggle{Type: "enabled"}
			switch effort {
			case "minimal", "low", "medium", "high":
				reasoningEffort = effort
			default:
				reasoningEffort = "high"
			}
		}
	case isDeepSeek && effort != "":
		if effort == "none" {
			thinkingToggle = &openAIThinkingToggle{Type: "disabled"}
		} else {
			thinkingToggle = &openAIThinkingToggle{Type: "enabled"}
			reasoningEffort = effort
		}
	default:
		switch effort {
		case "none":
			if rawEffort == "none" || strings.Contains(lowerModel, "gpt-5") || strings.Contains(lowerModel, "gpt-6") {
				reasoningEffort = "none"
			}
		case "minimal", "low", "medium", "high", "xhigh", "max", "ultra":
			reasoningEffort = effort
		}
	}

	return openAIChatRequest{
		Model:           model,
		Messages:        msgs,
		Tools:           tools,
		Temperature:     req.Temperature,
		MaxTokens:       req.MaxTokens,
		ReasoningEffort: reasoningEffort,
		EnableThinking:  enableThinking,
		ThinkingBudget:  thinkingBudget,
		Thinking:        thinkingToggle,
		Stream:          true,
		StreamOptions:   &openAIStreamOption{IncludeUsage: true},
	}
}

func resolveToolCallIndex(acc map[int]*toolCallAccumulator, tc openAIDeltaToolCall, lastIdx int) int {
	if tc.Index != nil {
		return *tc.Index
	}
	if tc.ID != "" {
		for idx, existing := range acc {
			if existing.id == tc.ID {
				return idx
			}
		}
		return len(acc)
	}
	if lastIdx >= 0 {
		return lastIdx
	}
	return 0
}

func drainToolCalls(acc map[int]*toolCallAccumulator) []sdk.ToolCall {
	if len(acc) == 0 {
		return nil
	}
	indices := make([]int, 0, len(acc))
	for idx := range acc {
		indices = append(indices, idx)
	}
	sort.Ints(indices)

	out := make([]sdk.ToolCall, 0, len(indices))
	for _, idx := range indices {
		item := acc[idx]
		rawArgs := strings.TrimSpace(item.args.String())
		if rawArgs == "" {
			rawArgs = "{}"
		}
		out = append(out, sdk.ToolCall{
			ID:        item.id,
			Name:      item.name,
			Arguments: json.RawMessage(rawArgs),
		})
	}
	clear(acc)
	return out
}

func resolveEmbeddingModel(providerID string, callCfg resolvedCallConfig) string {
	if callCfg.roles.EmbeddingModel != "" &&
		(callCfg.roles.EmbeddingProviderID == "" || callCfg.roles.EmbeddingProviderID == providerID) {
		return strings.TrimSpace(callCfg.roles.EmbeddingModel)
	}
	if m := strings.TrimSpace(callCfg.providerCfg.DefaultModel); m != "" {
		return m
	}
	if m := strings.TrimSpace(callCfg.roles.EmbeddingModel); m != "" {
		return m
	}
	return defaultEmbeddingModel
}

func isRetryableStatus(status int) bool {
	return status == http.StatusTooManyRequests || (status >= 500 && status <= 599)
}

func calcBackoff(base time.Duration, attempt int) time.Duration {
	if base <= 0 {
		return 0
	}
	shift := attempt
	if shift < 0 {
		shift = 0
	}
	if shift > maxBackoffShift {
		shift = maxBackoffShift
	}
	d := base * time.Duration(1<<shift)
	if d > maxBackoffDuration || d < 0 {
		return maxBackoffDuration
	}
	return d
}

func sleepWithContext(ctx context.Context, d time.Duration) error {
	if d <= 0 {
		return ctx.Err()
	}
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-timer.C:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

func readAPIError(resp *http.Response) *APIError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	apiErr := &APIError{StatusCode: resp.StatusCode}

	var env openAIErrorEnvelope
	if len(raw) > 0 && json.Unmarshal(raw, &env) == nil && env.Error != nil && env.Error.Message != "" {
		apiErr.Message = env.Error.Message
		apiErr.Type = env.Error.Type
		if env.Error.Code != nil {
			apiErr.Code = fmt.Sprint(env.Error.Code)
		}
		return apiErr
	}

	if msg := strings.TrimSpace(string(raw)); msg != "" {
		apiErr.Message = msg
	} else {
		apiErr.Message = http.StatusText(resp.StatusCode)
	}
	return apiErr
}
