package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
	"syscall"
	"time"
)

const (
	defaultStdioTimeout  = 30 * time.Second
	stderrRingCapacity   = 16 * 1024
	stdioGracefulWait    = 150 * time.Millisecond
)

// StdioOptions configures a pure-Go subprocess MCP client speaking newline-delimited JSON-RPC 2.0.
type StdioOptions struct {
	Command string
	Args    []string
	Env     map[string]string
	WorkDir string
	Timeout time.Duration
}

type rpcCallResult struct {
	resp RPCResponse
	err  error
}

// StdioClient implements Client over stdin/stdout pipes of a child MCP server process.
type StdioClient struct {
	cmd     *exec.Cmd
	pgid    int
	stdin   io.WriteCloser
	stdout  io.ReadCloser
	stderr  *ringBuffer
	timeout time.Duration

	nextID  atomic.Int64
	writeMu sync.Mutex

	mu         sync.Mutex
	pending    map[int64]chan rpcCallResult
	closed     bool
	closeErr   error
	serverInfo *MCPServerInfo

	closeOnce sync.Once
	done      chan struct{}
}

var _ Client = (*StdioClient)(nil)

// NewStdioClient launches the configured MCP server subprocess and starts the JSON-RPC reader loop.
func NewStdioClient(opts StdioOptions) (*StdioClient, error) {
	command := strings.TrimSpace(opts.Command)
	if command == "" {
		return nil, errors.New("mcp stdio: command must not be empty")
	}

	timeout := opts.Timeout
	if timeout <= 0 {
		timeout = defaultStdioTimeout
	}

	cmd := exec.Command(command, opts.Args...)
	cmd.Env = mergeEnv(os.Environ(), opts.Env)
	if dir := strings.TrimSpace(opts.WorkDir); dir != "" {
		cmd.Dir = dir
	}
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("mcp stdio: stdin pipe: %w", err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("mcp stdio: stdout pipe: %w", err)
	}

	stderrBuf := newRingBuffer(stderrRingCapacity)
	cmd.Stderr = stderrBuf

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("mcp stdio: start %q: %w", command, err)
	}

	c := &StdioClient{
		cmd:     cmd,
		pgid:    cmd.Process.Pid,
		stdin:   stdin,
		stdout:  stdout,
		stderr:  stderrBuf,
		timeout: timeout,
		pending: make(map[int64]chan rpcCallResult),
		done:    make(chan struct{}),
	}

	go c.readLoop()
	return c, nil
}

// Stderr returns the bounded tail of stderr captured from the subprocess for diagnostics.
func (c *StdioClient) Stderr() string {
	if c == nil || c.stderr == nil {
		return ""
	}
	return strings.TrimSpace(c.stderr.String())
}

// Initialize performs the MCP initialize handshake and sends notifications/initialized.
func (c *StdioClient) Initialize(ctx context.Context) error {
	raw, err := c.call(ctx, "initialize", defaultInitializeParams())
	if err != nil {
		return fmt.Errorf("mcp stdio initialize: %w", err)
	}

	var initRes MCPInitializeResult
	if len(bytes.TrimSpace(raw)) > 0 {
		if err := json.Unmarshal(raw, &initRes); err != nil {
			return fmt.Errorf("mcp stdio initialize: decode result: %w", err)
		}
	}

	c.mu.Lock()
	c.serverInfo = initRes.ServerInfo
	c.mu.Unlock()

	if err := c.notify("notifications/initialized", nil); err != nil {
		return fmt.Errorf("mcp stdio notifications/initialized: %w", err)
	}
	return nil
}

// ListTools fetches all tools exposed by the MCP server, following pagination cursors if present.
func (c *StdioClient) ListTools(ctx context.Context) ([]MCPToolDef, error) {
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
			return nil, fmt.Errorf("mcp stdio tools/list: %w", err)
		}

		var res MCPListToolsResult
		if err := json.Unmarshal(raw, &res); err != nil {
			return nil, fmt.Errorf("mcp stdio tools/list: decode result: %w", err)
		}
		all = append(all, res.Tools...)
		if strings.TrimSpace(res.NextCursor) == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

// CallTool invokes a named MCP tool with JSON object arguments and returns flattened output text.
func (c *StdioClient) CallTool(ctx context.Context, name string, args json.RawMessage) (string, bool, error) {
	parsedArgs, err := parseToolArguments(args)
	if err != nil {
		return "", true, err
	}

	raw, err := c.call(ctx, "tools/call", MCPCallToolParams{
		Name:      name,
		Arguments: parsedArgs,
	})
	if err != nil {
		return "", true, fmt.Errorf("mcp stdio tools/call %q: %w", name, err)
	}

	var res MCPCallResult
	if err := json.Unmarshal(raw, &res); err != nil {
		return "", true, fmt.Errorf("mcp stdio tools/call %q: decode result: %w", name, err)
	}
	text, isErr := formatCallResult(res)
	return text, isErr, nil
}

// Close shuts down the MCP subprocess cleanly, killing the process group if it does not exit promptly.
func (c *StdioClient) Close() error {
	if c == nil {
		return nil
	}
	c.closeOnce.Do(func() {
		c.failAllPending(errors.New("mcp stdio: client closed"))

		c.writeMu.Lock()
		_ = c.stdin.Close()
		c.writeMu.Unlock()

		// Allow brief graceful shutdown after stdin EOF before force-killing.
		timer := time.NewTimer(stdioGracefulWait)
		defer timer.Stop()

		select {
		case <-c.done:
			return
		case <-timer.C:
		}

		if c.pgid > 0 {
			_ = syscall.Kill(-c.pgid, syscall.SIGKILL)
		}
		if c.cmd != nil && c.cmd.Process != nil {
			_ = c.cmd.Process.Kill()
		}

		select {
		case <-c.done:
		case <-time.After(2 * time.Second):
			_ = c.stdout.Close()
			<-c.done
		}
	})
	return nil
}

func (c *StdioClient) call(ctx context.Context, method string, params any) (json.RawMessage, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	callCtx := ctx
	var cancel context.CancelFunc
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		callCtx, cancel = context.WithTimeout(ctx, c.timeout)
		defer cancel()
	}

	id := c.nextID.Add(1)
	ch := make(chan rpcCallResult, 1)

	c.mu.Lock()
	if c.closed {
		err := c.closeErr
		if err == nil {
			err = errors.New("mcp stdio: client is closed")
		}
		c.mu.Unlock()
		return nil, err
	}
	c.pending[id] = ch
	c.mu.Unlock()

	req := RPCRequest{
		JSONRPC: JSONRPCVersion,
		ID:      id,
		Method:  method,
		Params:  params,
	}
	if err := c.writeFrame(req); err != nil {
		c.removePending(id)
		return nil, c.decorateError(fmt.Errorf("write %s request: %w", method, err))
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
	case <-callCtx.Done():
		c.removePending(id)
		return nil, c.decorateError(fmt.Errorf("%s: %w", method, callCtx.Err()))
	}
}

func (c *StdioClient) notify(method string, params any) error {
	notif := RPCNotification{
		JSONRPC: JSONRPCVersion,
		Method:  method,
		Params:  params,
	}
	return c.writeFrame(notif)
}

func (c *StdioClient) writeFrame(v any) error {
	payload, err := json.Marshal(v)
	if err != nil {
		return fmt.Errorf("marshal frame: %w", err)
	}
	payload = append(payload, '\n')

	c.writeMu.Lock()
	defer c.writeMu.Unlock()

	if _, err := c.stdin.Write(payload); err != nil {
		return err
	}
	return nil
}

func (c *StdioClient) removePending(id int64) {
	c.mu.Lock()
	delete(c.pending, id)
	c.mu.Unlock()
}

func (c *StdioClient) readLoop() {
	defer close(c.done)

	reader := bufio.NewReaderSize(c.stdout, 64*1024)
	var readErr error

	for {
		line, err := reader.ReadBytes('\n')
		trimmed := bytes.TrimSpace(line)
		if len(trimmed) > 0 {
			c.handleLine(trimmed)
		}
		if err != nil {
			if !errors.Is(err, io.EOF) {
				readErr = err
			}
			break
		}
	}

	// Safe per os/exec contract: all reads from StdoutPipe have finished before calling Wait.
	waitErr := c.cmd.Wait()

	var finalErr error
	switch {
	case readErr != nil:
		finalErr = c.decorateError(fmt.Errorf("mcp stdio: stdout read error: %w", readErr))
	case waitErr != nil:
		finalErr = c.decorateError(fmt.Errorf("mcp stdio: subprocess exited: %w", waitErr))
	default:
		finalErr = c.decorateError(errors.New("mcp stdio: subprocess closed stdout"))
	}
	c.failAllPending(finalErr)
}

func (c *StdioClient) handleLine(line []byte) {
	if line[0] != '{' {
		// Record non-JSON stray lines to stderr diagnostics without crashing the transport.
		_, _ = c.stderr.Write(append(append([]byte("[stdout] "), line...), '\n'))
		return
	}

	var resp RPCResponse
	if err := json.Unmarshal(line, &resp); err != nil {
		_, _ = c.stderr.Write(append(append([]byte("[malformed-json] "), line...), '\n'))
		return
	}

	// Server-initiated request or notification.
	if resp.Method != "" {
		if resp.Method == "ping" && len(bytes.TrimSpace(resp.ID)) > 0 {
			go c.replyPing(resp.ID)
		}
		return
	}

	id, ok := parseRPCID(resp.ID)
	if !ok {
		return
	}

	c.mu.Lock()
	ch, exists := c.pending[id]
	if exists {
		delete(c.pending, id)
	}
	c.mu.Unlock()

	if exists {
		ch <- rpcCallResult{resp: resp}
	}
}

func (c *StdioClient) replyPing(rawID json.RawMessage) {
	type pong struct {
		JSONRPC string          `json:"jsonrpc"`
		ID      json.RawMessage `json:"id"`
		Result  map[string]any  `json:"result"`
	}
	_ = c.writeFrame(pong{
		JSONRPC: JSONRPCVersion,
		ID:      rawID,
		Result:  map[string]any{},
	})
}

func (c *StdioClient) failAllPending(err error) {
	c.mu.Lock()
	if !c.closed {
		c.closed = true
		c.closeErr = err
	}
	pending := c.pending
	c.pending = make(map[int64]chan rpcCallResult)
	c.mu.Unlock()

	for _, ch := range pending {
		ch <- rpcCallResult{err: err}
	}
}

func (c *StdioClient) decorateError(err error) error {
	if err == nil {
		return nil
	}
	stderrTail := c.Stderr()
	if stderrTail == "" {
		return err
	}
	const maxDiag = 1024
	if len(stderrTail) > maxDiag {
		stderrTail = "..." + stderrTail[len(stderrTail)-maxDiag:]
	}
	return fmt.Errorf("%w (stderr: %s)", err, stderrTail)
}

func mergeEnv(base []string, overrides map[string]string) []string {
	if len(overrides) == 0 {
		out := make([]string, len(base))
		copy(out, base)
		return out
	}

	envMap := make(map[string]string, len(base)+len(overrides))
	order := make([]string, 0, len(base)+len(overrides))
	for _, entry := range base {
		k, v, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}
		if _, exists := envMap[k]; !exists {
			order = append(order, k)
		}
		envMap[k] = v
	}

	extraKeys := make([]string, 0, len(overrides))
	for k, v := range overrides {
		k = strings.TrimSpace(k)
		if k == "" {
			continue
		}
		if _, exists := envMap[k]; !exists {
			extraKeys = append(extraKeys, k)
		}
		envMap[k] = v
	}
	sort.Strings(extraKeys)
	order = append(order, extraKeys...)

	out := make([]string, 0, len(order))
	for _, k := range order {
		out = append(out, k+"="+envMap[k])
	}
	return out
}

// ringBuffer is a thread-safe bounded circular byte buffer used to capture child stderr.
type ringBuffer struct {
	mu    sync.Mutex
	buf   []byte
	pos   int
	full  bool
}

func newRingBuffer(capacity int) *ringBuffer {
	if capacity <= 0 {
		capacity = 4096
	}
	return &ringBuffer{
		buf: make([]byte, capacity),
	}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	origLen := len(p)
	capLen := len(r.buf)
	if origLen == 0 || capLen == 0 {
		return origLen, nil
	}

	if origLen >= capLen {
		copy(r.buf, p[origLen-capLen:])
		r.pos = 0
		r.full = true
		return origLen, nil
	}

	first := capLen - r.pos
	if origLen <= first {
		copy(r.buf[r.pos:], p)
		r.pos += origLen
		if r.pos == capLen {
			r.pos = 0
			r.full = true
		}
		return origLen, nil
	}

	copy(r.buf[r.pos:], p[:first])
	rest := p[first:]
	copy(r.buf, rest)
	r.pos = len(rest)
	r.full = true
	return origLen, nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()

	if !r.full {
		return string(r.buf[:r.pos])
	}
	out := make([]byte, 0, len(r.buf))
	out = append(out, r.buf[r.pos:]...)
	out = append(out, r.buf[:r.pos]...)
	return string(out)
}
