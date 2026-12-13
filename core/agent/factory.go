package agent

import (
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
	ProtocolOpenAICompatible = "openai_compatible"
	ProtocolAnthropic        = "anthropic"
	ProtocolGemini           = "gemini"
	ProtocolOllama           = "ollama"

	defaultFetchModelsTimeout = 15 * time.Second
)

// NormalizeProtocol normalizes a provider protocol string to one of Owl's canonical identifiers.
func NormalizeProtocol(protocol string) string {
	switch strings.ToLower(strings.TrimSpace(protocol)) {
	case "", ProtocolOpenAICompatible, "openai":
		return ProtocolOpenAICompatible
	case ProtocolAnthropic, "claude":
		return ProtocolAnthropic
	case ProtocolGemini, "google":
		return ProtocolGemini
	case ProtocolOllama:
		return ProtocolOllama
	default:
		return strings.ToLower(strings.TrimSpace(protocol))
	}
}

// NewModelProvider constructs a protocol-appropriate sdk.ModelProvider for cfg.
// Supported protocols: "" / "openai_compatible", "anthropic", "gemini", "ollama".
func NewModelProvider(
	cfg config.ModelProviderConfig,
	cfgMgr *config.Manager,
	creds sdk.CredentialResolver,
) (sdk.ModelProvider, error) {
	return NewModelProviderWithOptions(cfg, cfgMgr, creds, nil, nil)
}

// NewModelProviderWithOptions constructs a protocol-appropriate sdk.ModelProvider with
// optional logging and desktop user session providers.
func NewModelProviderWithOptions(
	cfg config.ModelProviderConfig,
	cfgMgr *config.Manager,
	creds sdk.CredentialResolver,
	logMgr *logging.Manager,
	userSessionProvider UserSessionProvider,
) (sdk.ModelProvider, error) {
	cfgCopy := cfg
	proto := NormalizeProtocol(cfgCopy.Protocol)
	providerID := strings.TrimSpace(cfgCopy.ID)
	if providerID == "" {
		providerID = proto
		cfgCopy.ID = providerID
	}

	switch proto {
	case ProtocolOpenAICompatible:
		p := NewOpenAIProvider(providerID, cfgMgr, creds, logMgr, userSessionProvider)
		p.fallbackCfg = &cfgCopy
		return p, nil
	case ProtocolAnthropic:
		p := NewAnthropicProvider(providerID, cfgMgr, creds, logMgr, userSessionProvider)
		p.fallbackCfg = &cfgCopy
		return p, nil
	case ProtocolGemini:
		p := NewGeminiProvider(providerID, cfgMgr, creds, logMgr, userSessionProvider)
		p.fallbackCfg = &cfgCopy
		return p, nil
	case ProtocolOllama:
		p := NewOllamaProvider(providerID, cfgMgr, creds, logMgr, userSessionProvider)
		p.fallbackCfg = &cfgCopy
		return p, nil
	default:
		return nil, fmt.Errorf("unsupported model provider protocol %q", cfg.Protocol)
	}
}

// FetchModelsForProtocol queries the remote model catalog for any of Owl's supported protocols
// using directly supplied (possibly unsaved) connection parameters.
func FetchModelsForProtocol(
	ctx context.Context,
	protocol string,
	baseURL string,
	apiKey string,
	proxyURL string,
	extraHeaders map[string]string,
) ([]sdk.ModelMeta, error) {
	if ctx == nil {
		ctx = context.Background()
	}

	proto := NormalizeProtocol(protocol)
	timeout := defaultFetchModelsTimeout
	if deadline, ok := ctx.Deadline(); ok {
		if rem := time.Until(deadline); rem > 0 && rem < timeout {
			timeout = rem
		}
	}

	switch proto {
	case ProtocolOpenAICompatible:
		return FetchModelsDirect(ctx, proto, baseURL, apiKey, proxyURL, extraHeaders, timeout)

	case ProtocolAnthropic:
		p := NewAnthropicProvider(proto, nil, staticCredentialResolver{apiKey: apiKey}, nil, nil)
		defer p.transports.closeIdle()
		callCfg := buildDirectFetchCallConfig(
			normalizeAnthropicBaseURL(baseURL),
			proxyURL,
			extraHeaders,
			timeout,
		)
		return p.listModels(ctx, callCfg)

	case ProtocolGemini:
		p := NewGeminiProvider(proto, nil, staticCredentialResolver{apiKey: apiKey}, nil, nil)
		defer p.transports.closeIdle()
		callCfg := buildDirectFetchCallConfig(
			normalizeGeminiBaseURL(baseURL),
			proxyURL,
			extraHeaders,
			timeout,
		)
		return p.listModels(ctx, callCfg)

	case ProtocolOllama:
		p := NewOllamaProvider(proto, nil, staticCredentialResolver{apiKey: apiKey}, nil, nil)
		defer p.transports.closeIdle()
		callCfg := buildDirectFetchCallConfig(
			normalizeOllamaBaseURL(baseURL),
			proxyURL,
			extraHeaders,
			timeout,
		)
		return p.listModels(ctx, callCfg)

	default:
		return nil, fmt.Errorf("unsupported model provider protocol %q", protocol)
	}
}

type staticCredentialResolver struct {
	apiKey string
}

func (s staticCredentialResolver) Resolve(ctx context.Context, _ string, _ *sdk.UserSession) (*sdk.Credentials, error) {
	if ctx != nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
	}
	headers := make(map[string]string)
	if key := strings.TrimSpace(s.apiKey); key != "" {
		if hasBearerPrefix(key) {
			headers["Authorization"] = key
		} else {
			headers["Authorization"] = "Bearer " + key
		}
	}
	return &sdk.Credentials{Headers: headers}, nil
}

func buildDirectFetchCallConfig(
	baseURL string,
	proxyURL string,
	extraHeaders map[string]string,
	timeout time.Duration,
) resolvedCallConfig {
	extra := make(map[string]string, len(extraHeaders))
	for k, v := range extraHeaders {
		extra[k] = v
	}
	if timeout <= 0 {
		timeout = defaultFetchModelsTimeout
	}
	return resolvedCallConfig{
		baseURL:          baseURL,
		proxyURL:         strings.TrimSpace(proxyURL),
		extraHeaders:     extra,
		overallTimeout:   timeout,
		firstByteTimeout: timeout,
		maxRetries:       0,
		retryBackoff:     0,
	}
}

// --- Shared multi-protocol HTTP, config, header, and streaming helpers ---

type transportCache struct {
	mu        sync.Mutex
	proxyURL  string
	transport *http.Transport
}

func (tc *transportCache) get(proxyURL string) (*http.Transport, error) {
	trimmed := strings.TrimSpace(proxyURL)

	tc.mu.Lock()
	defer tc.mu.Unlock()

	if tc.transport != nil && tc.proxyURL == trimmed {
		return tc.transport, nil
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

	if tc.transport != nil {
		tc.transport.CloseIdleConnections()
	}
	tc.proxyURL = trimmed
	tc.transport = tr
	return tr, nil
}

func (tc *transportCache) closeIdle() {
	tc.mu.Lock()
	defer tc.mu.Unlock()
	if tc.transport != nil {
		tc.transport.CloseIdleConnections()
	}
}

func resolveProtocolCallConfig(
	providerID string,
	cfgMgr *config.Manager,
	fallbackCfg *config.ModelProviderConfig,
	normalizeBase func(string) string,
) (resolvedCallConfig, error) {
	var cfg *config.EffectiveConfig
	if cfgMgr != nil {
		cfg = cfgMgr.Current()
	}
	if cfg == nil {
		cfg = config.DefaultEffectiveConfig()
	}

	providerCfg, ok := findProviderConfig(cfg, providerID)
	if !ok && fallbackCfg != nil {
		providerCfg = *fallbackCfg
		ok = true
	}

	baseURL := normalizeBase(providerCfg.BaseURL)
	if baseURL == "" {
		return resolvedCallConfig{}, fmt.Errorf("provider %q has no base_url configured", providerID)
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

func resolveChatModel(providerID, reqModel string, callCfg resolvedCallConfig) (string, error) {
	model := strings.TrimSpace(reqModel)
	if model == "" {
		model = strings.TrimSpace(callCfg.providerCfg.DefaultModel)
	}
	if model == "" {
		model = strings.TrimSpace(callCfg.roles.PrimaryModel)
	}
	if model == "" {
		return "", fmt.Errorf("model must not be empty for provider %q", providerID)
	}
	return model, nil
}

func resolveProtocolEmbeddingModel(providerID string, callCfg resolvedCallConfig, defaultModel string) string {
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
	return defaultModel
}

func hasBearerPrefix(raw string) bool {
	trimmed := strings.TrimSpace(raw)
	return len(trimmed) >= 7 && strings.EqualFold(trimmed[:7], "Bearer ")
}

func stripBearerPrefix(raw string) string {
	trimmed := strings.TrimSpace(raw)
	if hasBearerPrefix(trimmed) {
		return strings.TrimSpace(trimmed[7:])
	}
	return trimmed
}

// applyAPIKeyHeaders merges headers from src into hdr, deterministically converting an
// Authorization ("Bearer <key>" or raw key) into keyHeader (e.g. "x-api-key" or "x-goog-api-key")
// unless src already provides keyHeader explicitly. Authorization is never forwarded directly.
func applyAPIKeyHeaders(hdr http.Header, keyHeader string, src map[string]string) {
	if len(src) == 0 {
		return
	}
	var explicitKey string
	var authVal string

	for rawKey, val := range src {
		key := strings.TrimSpace(rawKey)
		if key == "" {
			continue
		}
		if strings.EqualFold(key, keyHeader) {
			if strings.TrimSpace(val) != "" {
				explicitKey = strings.TrimSpace(val)
			}
			continue
		}
		if strings.EqualFold(key, "Authorization") {
			if strings.TrimSpace(val) != "" {
				authVal = val
			}
			continue
		}
		if val == "" {
			continue
		}
		hdr.Set(key, val)
	}

	if explicitKey != "" {
		hdr.Set(keyHeader, explicitKey)
	} else if authVal != "" {
		if rawKey := stripBearerPrefix(authVal); rawKey != "" {
			hdr.Set(keyHeader, rawKey)
		}
	}
}

func normalizeJSONObject(raw json.RawMessage) json.RawMessage {
	trimmed := bytes.TrimSpace(raw)
	if len(trimmed) == 0 {
		return json.RawMessage(`{}`)
	}
	var obj map[string]any
	if err := json.Unmarshal(trimmed, &obj); err == nil && obj != nil {
		return trimmed
	}
	var str string
	if err := json.Unmarshal(trimmed, &str); err == nil {
		inner := bytes.TrimSpace([]byte(str))
		if err2 := json.Unmarshal(inner, &obj); err2 == nil && obj != nil {
			return json.RawMessage(inner)
		}
	}
	return json.RawMessage(`{}`)
}

func readProtocolAPIError(protocol string, resp *http.Response) *APIError {
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, maxErrorBodyBytes))
	apiErr := &APIError{
		Protocol:   protocol,
		StatusCode: resp.StatusCode,
	}

	if len(raw) > 0 {
		var env struct {
			Error json.RawMessage `json:"error"`
		}
		if json.Unmarshal(raw, &env) == nil && len(bytes.TrimSpace(env.Error)) > 0 {
			var errStr string
			if json.Unmarshal(env.Error, &errStr) == nil && strings.TrimSpace(errStr) != "" {
				apiErr.Message = strings.TrimSpace(errStr)
				return apiErr
			}
			var detail struct {
				Message string `json:"message"`
				Type    string `json:"type,omitempty"`
				Status  string `json:"status,omitempty"`
				Code    any    `json:"code,omitempty"`
			}
			if json.Unmarshal(env.Error, &detail) == nil && strings.TrimSpace(detail.Message) != "" {
				apiErr.Message = strings.TrimSpace(detail.Message)
				apiErr.Type = detail.Type
				if apiErr.Type == "" {
					apiErr.Type = detail.Status
				}
				if detail.Code != nil {
					apiErr.Code = fmt.Sprint(detail.Code)
				}
				return apiErr
			}
		}
	}

	if msg := strings.TrimSpace(string(raw)); msg != "" {
		apiErr.Message = msg
	} else {
		apiErr.Message = http.StatusText(resp.StatusCode)
	}
	return apiErr
}

type streamSession struct {
	body               io.ReadCloser
	overallCtx         context.Context
	overallCancel      context.CancelFunc
	attemptCancel      context.CancelFunc
	ttftTimer          *time.Timer
	firstEventReceived *atomic.Bool
	ttftFired          *atomic.Bool
}

func doProtocolStreamRequestWithRetry(
	ctx context.Context,
	protocol string,
	providerID string,
	log *slog.Logger,
	transport *http.Transport,
	headers http.Header,
	endpoint string,
	bodyBytes []byte,
	callCfg resolvedCallConfig,
) (*streamSession, error) {
	overallCtx, overallCancel := context.WithTimeout(ctx, callCfg.overallTimeout)
	client := &http.Client{Transport: transport}

	for attempt := 0; attempt <= callCfg.maxRetries; attempt++ {
		attemptCtx, attemptCancel := context.WithCancel(overallCtx)

		firstEventReceived := &atomic.Bool{}
		ttftFired := &atomic.Bool{}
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
			return nil, fmt.Errorf("build %s stream request: %w", protocol, err)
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
				return nil, fmt.Errorf("%s chat stream request failed: %w", protocol, overallCtx.Err())
			}
			if attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn(protocol+" chat_stream transient error, retrying",
					slog.String("provider_id", providerID),
					slog.Int("attempt", attempt+1),
					slog.Int("max_retries", callCfg.maxRetries),
					slog.Duration("backoff", backoff),
					slog.String("error", err.Error()),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					overallCancel()
					return nil, fmt.Errorf("%s chat stream retry aborted: %w", protocol, waitErr)
				}
				continue
			}
			overallCancel()
			return nil, fmt.Errorf("%s chat stream request failed: %w", protocol, err)
		}

		if resp.StatusCode != http.StatusOK {
			ttftTimer.Stop()
			apiErr := readProtocolAPIError(protocol, resp)
			_ = resp.Body.Close()
			attemptCancel()

			if isRetryableStatus(resp.StatusCode) && attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn(protocol+" chat_stream retryable HTTP status, retrying",
					slog.String("provider_id", providerID),
					slog.Int("status_code", resp.StatusCode),
					slog.Int("attempt", attempt+1),
					slog.Int("max_retries", callCfg.maxRetries),
					slog.Duration("backoff", backoff),
				)
				if waitErr := sleepWithContext(overallCtx, backoff); waitErr != nil {
					overallCancel()
					return nil, fmt.Errorf("%s chat stream retry aborted: %w", protocol, waitErr)
				}
				continue
			}
			overallCancel()
			return nil, apiErr
		}

		return &streamSession{
			body:               resp.Body,
			overallCtx:         overallCtx,
			overallCancel:      overallCancel,
			attemptCancel:      attemptCancel,
			ttftTimer:          ttftTimer,
			firstEventReceived: firstEventReceived,
			ttftFired:          ttftFired,
		}, nil
	}

	overallCancel()
	return nil, fmt.Errorf("%s chat stream exhausted retries", protocol)
}

func doProtocolJSONRequestWithRetry(
	ctx context.Context,
	protocol string,
	providerID string,
	log *slog.Logger,
	transport *http.Transport,
	headers http.Header,
	method string,
	endpoint string,
	reqBody []byte,
	callCfg resolvedCallConfig,
) ([]byte, error) {
	reqHeaders := headers.Clone()
	reqHeaders.Set("Accept", "application/json")
	if reqBody != nil {
		reqHeaders.Set("Content-Type", "application/json")
	}

	overallCtx, overallCancel := context.WithTimeout(ctx, callCfg.overallTimeout)
	defer overallCancel()

	client := &http.Client{Transport: transport}

	for attempt := 0; attempt <= callCfg.maxRetries; attempt++ {
		var bodyReader io.Reader
		if reqBody != nil {
			bodyReader = bytes.NewReader(reqBody)
		}

		httpReq, err := http.NewRequestWithContext(overallCtx, method, endpoint, bodyReader)
		if err != nil {
			return nil, fmt.Errorf("build %s %s request: %w", method, endpoint, err)
		}
		httpReq.Header = reqHeaders.Clone()

		resp, err := client.Do(httpReq)
		if err != nil {
			if overallCtx.Err() != nil {
				return nil, fmt.Errorf("%s %s %s failed: %w", protocol, method, endpoint, overallCtx.Err())
			}
			if attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn(protocol+" request transient error, retrying",
					slog.String("provider_id", providerID),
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
			return nil, fmt.Errorf("%s %s %s failed: %w", protocol, method, endpoint, err)
		}

		if resp.StatusCode != http.StatusOK {
			apiErr := readProtocolAPIError(protocol, resp)
			_ = resp.Body.Close()

			if isRetryableStatus(resp.StatusCode) && attempt < callCfg.maxRetries {
				backoff := calcBackoff(callCfg.retryBackoff, attempt)
				log.Warn(protocol+" request retryable status, retrying",
					slog.String("provider_id", providerID),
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

	return nil, fmt.Errorf("%s %s %s exhausted retries", protocol, method, endpoint)
}

func sortModelMetas(models []sdk.ModelMeta) {
	sort.Slice(models, func(i, j int) bool { return models[i].ID < models[j].ID })
}

func isAuthStatus(statusCode int) bool {
	return statusCode == http.StatusUnauthorized || statusCode == http.StatusForbidden
}

func isEndpointUnavailableError(err error) bool {
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.StatusCode == http.StatusNotFound ||
			apiErr.StatusCode == http.StatusMethodNotAllowed ||
			apiErr.StatusCode == http.StatusNotImplemented
	}
	return false
}
