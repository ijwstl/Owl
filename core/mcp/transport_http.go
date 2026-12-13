package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	defaultHTTPTimeout    = 30 * time.Second
	maxHTTPResponseBytes  = 32 * 1024 * 1024 // 32 MiB safety cap
	httpDeleteCloseGrace  = 2 * time.Second
)

// HTTPOptions configures a pure-Go Streamable HTTP / SSE MCP client.
type HTTPOptions struct {
	URL        string
	Transport  string // "http" (Streamable HTTP, default) | "sse"
	Headers    map[string]string
	Timeout    time.Duration
	HTTPClient *http.Client
}

type httpStatusError struct {
	StatusCode int
	Body       string
}

func (e *httpStatusError) Error() string {
	if e.Body != "" {
		return fmt.Sprintf("http %d: %s", e.StatusCode, e.Body)
	}
	return fmt.Sprintf("http %d", e.StatusCode)
}

// HTTPClient implements Client for MCP Streamable HTTP (application/json and
// text/event-stream responses with Mcp-Session-Id) as well as legacy SSE endpoints.
type HTTPClient struct {
	endpointURL string
	transport   string
	headers     map[string]string
	timeout     time.Duration
	httpClient  *http.Client

	nextID atomic.Int64

	mu         sync.RWMutex
	sessionID  string
	serverInfo *MCPServerInfo
	closed     bool

	// Optional legacy SSE (2024-11-05) channel state, activated automatically when
	// Transport == "sse" and the server exposes GET /sse -> event: endpoint.
	legacySSE   bool
	postURL     string
	sseCancel   context.CancelFunc
	sseDone     chan struct{}
	pendingMu   sync.Mutex
	pending     map[int64]chan rpcCallResult
	sseCloseErr error

	closeOnce sync.Once
}

var _ Client = (*HTTPClient)(nil)

// NewHTTPClient creates a pure-Go HTTP/SSE MCP client.
func NewHTTPClient(opts HTTPOptions) (*HTTPClient, error) {
	rawURL := strings.TrimSpace(opts.URL)
	if rawURL == "" {
		return nil, errors.New("mcp http: url must not be empty")
	}
	parsed, err := url.Parse(rawURL)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" {
		return nil, fmt.Errorf("mcp http: invalid endpoint url %q", rawURL)
	}

	transport := strings.ToLower(strings.TrimSpace(opts.Transport))
	if transport == "" {
		transport = TransportHTTP
	}
	if transport != TransportHTTP && transport != TransportSSE {
		return nil, fmt.Errorf("mcp http: unsupported transport %q", transport)
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultHTTPTimeout
	}

	client := opts.HTTPClient
	if client == nil {
		// Per-request timeouts are controlled via context so long-lived SSE GET streams
		// are not prematurely aborted by http.Client.Timeout.
		client = &http.Client{}
	}

	headersCopy := make(map[string]string, len(opts.Headers))
	for k, v := range opts.Headers {
		k = strings.TrimSpace(k)
		if k != "" {
			headersCopy[k] = v
		}
	}

	return &HTTPClient{
		endpointURL: rawURL,
		transport:   transport,
		headers:     headersCopy,
		timeout:     timeout,
		httpClient:  client,
		pending:     make(map[int64]chan rpcCallResult),
	}, nil
}

// SessionID returns the latest Mcp-Session-Id negotiated with the server, if any.
func (c *HTTPClient) SessionID() string {
	c.mu.RLock()
	id := c.sessionID
	c.mu.RUnlock()
	return id
}

// Initialize performs the MCP initialize handshake and sends notifications/initialized.
// For transport == "sse", it supports both Streamable HTTP SSE responses and legacy GET /sse endpoints.
func (c *HTTPClient) Initialize(ctx context.Context) error {
	raw, err := c.call(ctx, "initialize", defaultInitializeParams())
	if err != nil {
		var statusErr *httpStatusError
		if c.transport == TransportSSE && errors.As(err, &statusErr) &&
			(statusErr.StatusCode == http.StatusMethodNotAllowed ||
				statusErr.StatusCode == http.StatusNotFound ||
				statusErr.StatusCode == http.StatusNotImplemented) {
			if sseErr := c.connectLegacySSE(ctx); sseErr != nil {
				return fmt.Errorf("mcp sse initialize fallback: %w", sseErr)
			}
			raw, err = c.call(ctx, "initialize", defaultInitializeParams())
		}
	}
	if err != nil {
		return fmt.Errorf("mcp http initialize: %w", err)
	}

	var initRes MCPInitializeResult
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &initRes); err != nil {
			return fmt.Errorf("mcp http initialize: decode result: %w", err)
		}
	}

	c.mu.Lock()
	c.serverInfo = initRes.ServerInfo
	c.mu.Unlock()

	if err := c.notify(ctx, "notifications/initialized", nil); err != nil {
		return fmt.Errorf("mcp http notifications/initialized: %w", err)
	}
	return nil
}

// ListTools fetches all tools exposed by the remote MCP server, following pagination cursors.
func (c *HTTPClient) ListTools(ctx context.Context) ([]MCPToolDef, error) {
	all := make([]MCPToolDef, 0)
	cursor := ""

	for page := 0; page < maxListToolsPages; page++ {
		var params any
		if cursor != "" {
			params = MCPListToolsParams{Cursor: cursor}
		} else {
			params = map[string]any{}
		}
		raw, err := c.call(ctx, "tools/list", params)
		if err != nil {
			return nil, fmt.Errorf("mcp http tools/list: %w", err)
		}

		var res MCPListToolsResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp http tools/list: decode result: %w", err)
		}
		all = append(all, res.Tools...)
		if strings.TrimSpace(res.NextCursor) == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool invokes a named MCP tool over HTTP/SSE and returns flattened output text.
func (c *HTTPClient) CallTool(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	parsedArgs, err := parseToolArguments(args)
	if err != nil {
		return "", true, err
	}

	raw, err := c.call(ctx, "tools/call", MCPCallToolParams{
		Name:      name,
		Arguments: parsedArgs,
	})
	if err != nil {
		return "", true, fmt.Errorf("mcp http tools/call %q: %w", name, err)
	}

	var res MCPCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", true, fmt.Errorf("mcp http tools/call %q: decode result: %w", name, err)
	}
	text, isErr := formatCallResult(res)
	return text, isErr, nil
}

// Close terminates any active legacy SSE stream or sends a best-effort Streamable HTTP DELETE
// when a server-assigned Mcp-Session-Id is active.
func (c *HTTPClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.mu.Lock()
		c.closed = true
		sid := c.sessionID
		legacy := c.legacySSE
		cancel := c.sseCancel
		sseDone := c.sseDone
		c.mu.Unlock()

		c.failAllPending(errors.New("mcp http: client closed"))

		if cancel != nil {
			cancel()
		}
		if sseDone != nil {
			select {
			case <-sseDone:
			case <-time.After(2 * time.Second):
			}
		}

		// Per MCP Streamable HTTP spec, politely notify the server to terminate the session.
		if !legacy && sid != "" {
			delCtx, delCancel := context.WithTimeout(context.Background(), httpDeleteCloseGrace)
			defer delCancel()
			req, err := http.NewRequestWithContext(delCtx, http.MethodDelete, c.endpointURL, nil)
			if err == nil {
				c.applyHeaders(req, sid)
				if resp, err := c.httpClient.Do(req); err == nil {
					_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
					_ = resp.Body.Close()
				}
			}
		}
	})
	return nil
}

func (c *HTTPClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	c.mu.RLock()
	closed := c.closed
	legacy := c.legacySSE
	postURL := c.postURL
	sid := c.sessionID
	c.mu.RUnlock()

	if closed {
		return nil, errors.New("mcp http: client is closed")
	}

	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	id := c.nextID.Add(1)
	reqFrame := RPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  method,
		Params:  params,
	}

	if legacy {
		return c.callLegacySSE(callCtx, postURL, sid, reqFrame)
	}
	return c.callStreamableHTTP(callCtx, c.endpointURL, sid, reqFrame)
}

func (c *HTTPClient) notify(ctx context.Context, method string, params any) error {
	c.mu.RLock()
	closed := c.closed
	legacy := c.legacySSE
	targetURL := c.endpointURL
	if legacy && c.postURL != "" {
		targetURL = c.postURL
	}
	sid := c.sessionID
	c.mu.RUnlock()

	if closed {
		return errors.New("mcp http: client is closed")
	}

	callCtx, cancel := c.withTimeout(ctx)
	defer cancel()

	payload, err := json.Marshal(RPCNotification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
		Params:  params,
	})
	if err != nil {
		return fmt.Errorf("marshal notification: %w", err)
	}

	req, err := http.NewRequestWithContext(callCtx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return fmt.Errorf("build notification request: %w", err)
	}
	c.applyHeaders(req, sid)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	c.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return &httpStatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(snippet))}
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 64*1024))
	return nil
}

func (c *HTTPClient) callStreamableHTTP(ctx context.Context, targetURL, sid string, reqFrame RPCRequest) (json.RawMessage, error) {
	payload, err := json.Marshal(reqFrame)
	if err != nil {
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, targetURL, bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("build request: %w", err)
	}
	c.applyHeaders(req, sid)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	c.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &httpStatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(snippet))}
	}

	contentType := strings.ToLower(resp.Header.Get("Content-Type"))
	var rpcResp RPCResponse
	if strings.Contains(contentType, "text/event-stream") {
		rpcResp, err = readSSERPCResponse(resp.Body, reqFrame.ID)
		if err != nil {
			return nil, fmt.Errorf("parse SSE response: %w", err)
		}
	} else {
		body, err := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
		if err != nil {
			return nil, fmt.Errorf("read response body: %w", err)
		}
		rpcResp, err = decodeJSONRPCResponse(body, reqFrame.ID)
		if err != nil {
			return nil, fmt.Errorf("decode JSON-RPC response: %w", err)
		}
	}

	if rpcResp.Error != nil {
		return nil, rpcResp.Error
	}
	return rpcResp.Result, nil
}

func (c *HTTPClient) connectLegacySSE(ctx context.Context) error {
	sseCtx, cancel := context.WithCancel(context.Background())

	req, err := http.NewRequestWithContext(sseCtx, http.MethodGet, c.endpointURL, nil)
	if err != nil {
		cancel()
		return fmt.Errorf("build SSE GET request: %w", err)
	}
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	req.Header.Set("Accept", "text/event-stream")

	resp, err := c.httpClient.Do(req)
	if err != nil {
		cancel()
		return fmt.Errorf("open SSE stream: %w", err)
	}
	c.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		_ = resp.Body.Close()
		cancel()
		return &httpStatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(snippet))}
	}

	endpointCh := make(chan string, 1)
	errCh := make(chan error, 1)
	sseDone := make(chan struct{})

	c.mu.Lock()
	c.legacySSE = true
	c.sseCancel = cancel
	c.sseDone = sseDone
	c.mu.Unlock()

	go c.legacySSEReadLoop(resp.Body, endpointCh, errCh, sseDone)

	waitCtx, waitCancel := c.withTimeout(ctx)
	defer waitCancel()

	select {
	case rawEndpoint := <-endpointCh:
		resolved, err := resolveEndpointURL(c.endpointURL, rawEndpoint)
		if err != nil {
			cancel()
			return err
		}
		c.mu.Lock()
		c.postURL = resolved
		c.mu.Unlock()
		return nil
	case err := <-errCh:
		cancel()
		return err
	case <-waitCtx.Done():
		cancel()
		return fmt.Errorf("waiting for SSE endpoint event: %w", waitCtx.Err())
	}
}

func (c *HTTPClient) legacySSEReadLoop(body io.ReadCloser, endpointCh chan<- string, errCh chan<- error, sseDone chan<- struct{}) {
	defer close(sseDone)
	defer func() { _ = body.Close() }()

	endpointSent := false
	err := readSSEEvents(body, func(eventName, data string) bool {
		switch strings.ToLower(strings.TrimSpace(eventName)) {
		case "endpoint":
			if !endpointSent && strings.TrimSpace(data) != "" {
				endpointSent = true
				endpointCh <- strings.TrimSpace(data)
			}
		case "", "message":
			trimmed := strings.TrimSpace(data)
			if trimmed == "" || (trimmed[0] != '{' && trimmed[0] != '[') {
				return true
			}
			c.dispatchSSEPayload([]byte(trimmed))
		}
		return true
	})

	if !endpointSent {
		if err == nil {
			err = errors.New("SSE stream closed before emitting endpoint event")
		}
		select {
		case errCh <- err:
		default:
		}
	}

	finalErr := err
	if finalErr == nil {
		finalErr = errors.New("mcp sse: stream closed")
	}
	c.failAllPending(finalErr)
}

func (c *HTTPClient) dispatchSSEPayload(payload []byte) {
	if payload[0] == '[' {
		var batch []RPCResponse
		if err := json.Unmarshal(payload, &batch); err != nil {
			return
		}
		for _, item := range batch {
			c.deliverPending(item)
		}
		return
	}
	var resp RPCResponse
	if err := json.Unmarshal(payload, &resp); err != nil {
		return
	}
	c.deliverPending(resp)
}

func (c *HTTPClient) deliverPending(resp RPCResponse) {
	if resp.Method != "" {
		return
	}
	id, ok := parseRPCID(resp.ID)
	if !ok {
		return
	}
	c.pendingMu.Lock()
	ch, exists := c.pending[id]
	if exists {
		delete(c.pending, id)
	}
	c.pendingMu.Unlock()

	if exists {
		ch <- rpcCallResult{resp: resp}
	}
}

func (c *HTTPClient) callLegacySSE(ctx context.Context, postURL, sid string, reqFrame RPCRequest) (json.RawMessage, error) {
	if postURL == "" {
		return nil, errors.New("mcp sse: message endpoint not initialized")
	}

	ch := make(chan rpcCallResult, 1)
	c.pendingMu.Lock()
	if c.sseCloseErr != nil {
		err := c.sseCloseErr
		c.pendingMu.Unlock()
		return nil, err
	}
	c.pending[reqFrame.ID] = ch
	c.pendingMu.Unlock()

	payload, err := json.Marshal(reqFrame)
	if err != nil {
		c.removePending(reqFrame.ID)
		return nil, fmt.Errorf("marshal request: %w", err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, postURL, bytes.NewReader(payload))
	if err != nil {
		c.removePending(reqFrame.ID)
		return nil, fmt.Errorf("build SSE message POST: %w", err)
	}
	c.applyHeaders(req, sid)

	resp, err := c.httpClient.Do(req)
	if err != nil {
		c.removePending(reqFrame.ID)
		return nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	c.captureSessionID(resp)

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		c.removePending(reqFrame.ID)
		snippet, _ := io.ReadAll(io.LimitReader(resp.Body, 2048))
		return nil, &httpStatusError{StatusCode: resp.StatusCode, Body: strings.TrimSpace(string(snippet))}
	}

	// Some servers respond inline on 200 OK with application/json instead of pushing on GET /sse.
	body, _ := io.ReadAll(io.LimitReader(resp.Body, maxHTTPResponseBytes))
	if len(bytes.TrimSpace(body)) > 0 && strings.Contains(strings.ToLower(resp.Header.Get("Content-Type")), "application/json") {
		if inlineResp, err := decodeJSONRPCResponse(body, reqFrame.ID); err == nil {
			c.removePending(reqFrame.ID)
			if inlineResp.Error != nil {
				return nil, inlineResp.Error
			}
			return inlineResp.Result, nil
		}
	}

	select {
	case res := <-ch:
		if res.err != nil {
			return nil, res.err
		}
		if res.resp.Error != nil {
			return nil, res.resp.Error
		}
		return res.resp.Result, nil
	case <-ctx.Done():
		c.removePending(reqFrame.ID)
		return nil, ctx.Err()
	}
}

func (c *HTTPClient) removePending(id int64) {
	c.pendingMu.Lock()
	delete(c.pending, id)
	c.pendingMu.Unlock()
}

func (c *HTTPClient) failAllPending(err error) {
	c.pendingMu.Lock()
	if c.sseCloseErr == nil {
		c.sseCloseErr = err
	}
	pending := c.pending
	c.pending = make(map[int64]chan rpcCallResult)
	c.pendingMu.Unlock()

	for _, ch := range pending {
		ch <- rpcCallResult{err: err}
	}
}

func (c *HTTPClient) applyHeaders(req *http.Request, sessionID string) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range c.headers {
		req.Header.Set(k, v)
	}
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
}

func (c *HTTPClient) captureSessionID(resp *http.Response) {
	if resp == nil {
		return
	}
	if sid := strings.TrimSpace(resp.Header.Get("Mcp-Session-Id")); sid != "" {
		c.mu.Lock()
		c.sessionID = sid
		c.mu.Unlock()
	}
}

func (c *HTTPClient) withTimeout(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		ctx = context.Background()
	}
	if _, hasDeadline := ctx.Deadline(); hasDeadline {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, c.timeout)
}

func resolveEndpointURL(baseRaw, endpoint string) (string, error) {
	base, err := url.Parse(baseRaw)
	if err != nil {
		return "", fmt.Errorf("parse base url: %w", err)
	}
	rel, err := url.Parse(strings.TrimSpace(endpoint))
	if err != nil {
		return "", fmt.Errorf("parse SSE endpoint %q: %w", endpoint, err)
	}
	return base.ResolveReference(rel).String(), nil
}

func decodeJSONRPCResponse(body []byte, expectedID int64) (RPCResponse, error) {
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		return RPCResponse{}, errors.New("empty response body")
	}

	if trimmed[0] == '[' {
		var batch []RPCResponse
		if err := json.Unmarshal(trimmed, &batch); err != nil {
			return RPCResponse{}, err
		}
		for _, item := range batch {
			if item.Method != "" {
				continue
			}
			if id, ok := parseRPCID(item.ID); ok && id == expectedID {
				return item, nil
			}
		}
		return RPCResponse{}, fmt.Errorf("no matching JSON-RPC response id %d in batch", expectedID)
	}

	var resp RPCResponse
	if err := json.Unmarshal(trimmed, &resp); err != nil {
		return RPCResponse{}, err
	}
	return resp, nil
}

func readSSERPCResponse(r io.Reader, expectedID int64) (RPCResponse, error) {
	var matched RPCResponse
	found := false
	var fallback RPCResponse
	hasFallback := false

	err := readSSEEvents(r, func(_ string, data string) bool {
		trimmed := bytes.TrimSpace([]byte(data))
		if len(trimmed) == 0 || (trimmed[0] != '{' && trimmed[0] != '[') {
			return true
		}
		if trimmed[0] == '[' {
			var batch []RPCResponse
			if err := json.Unmarshal(trimmed, &batch); err != nil {
				return true
			}
			for _, item := range batch {
				if item.Method != "" {
					continue
				}
				if id, ok := parseRPCID(item.ID); ok && id == expectedID {
					matched = item
					found = true
					return false
				}
			}
			return true
		}

		var item RPCResponse
		if err := json.Unmarshal(trimmed, &item); err != nil {
			return true
		}
		if item.Method != "" {
			// Server-initiated notification inside SSE stream; continue reading.
			return true
		}
		if id, ok := parseRPCID(item.ID); ok && id == expectedID {
			matched = item
			found = true
			return false
		}
		if !hasFallback && (len(bytes.TrimSpace(item.Result)) > 0 || item.Error != nil) {
			fallback = item
			hasFallback = true
		}
		return true
	})

	if found {
		return matched, nil
	}
	if err != nil {
		return RPCResponse{}, err
	}
	if hasFallback {
		return fallback, nil
	}
	return RPCResponse{}, fmt.Errorf("SSE stream ended without JSON-RPC response for id %d", expectedID)
}

// readSSEEvents parses a text/event-stream body per the WHATWG SSE specification,
// invoking onEvent(eventName, data) for each completed event. Returning false stops reading.
func readSSEEvents(r io.Reader, onEvent func(eventName, data string) bool) error {
	reader := bufio.NewReaderSize(r, 64*1024)
	eventName := ""
	var dataLines []string

	flush := func() bool {
		if len(dataLines) == 0 {
			eventName = ""
			return true
		}
		ev := eventName
		data := strings.Join(dataLines, "\n")
		eventName = ""
		dataLines = dataLines[:0]
		return onEvent(ev, data)
	}

	for {
		line, err := reader.ReadString('\n')
		if len(line) > 0 {
			line = strings.TrimRight(line, "\r\n")
			if line == "" {
				if !flush() {
					return nil
				}
			} else if strings.HasPrefix(line, ":") {
				// SSE comment / keepalive; ignore.
			} else {
				field, value, hasColon := strings.Cut(line, ":")
				if hasColon && strings.HasPrefix(value, " ") {
					value = value[1:]
				}
				switch field {
				case "event":
					eventName = value
				case "data":
					dataLines = append(dataLines, value)
				}
			}
		}

		if err != nil {
			if errors.Is(err, io.EOF) {
				flush()
				return nil
			}
			return err
		}
	}
}
