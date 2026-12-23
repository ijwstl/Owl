package acp

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	rpcMaxLineBytes = 8 * 1024 * 1024
)

// InboundRequestHandler handles JSON-RPC 2.0 requests (with ID) sent by the ACP agent to Owl.
type InboundRequestHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// InboundNotificationHandler handles JSON-RPC 2.0 notifications (without ID) sent by the ACP agent.
type InboundNotificationHandler func(method string, params json.RawMessage)

// StdioClient manages a single live bidirectional JSON-RPC 2.0 stdio ACP subprocess.
type StdioClient struct {
	runtimeID string
	cmd       *exec.Cmd
	pid       int
	stdin     io.WriteCloser
	stdout    io.ReadCloser
	stderr    io.ReadCloser
	logger    *slog.Logger

	baseCtx    context.Context
	cancelBase context.CancelFunc

	handlerMu           sync.RWMutex
	requestHandler      InboundRequestHandler
	notificationHandler InboundNotificationHandler

	writeMu sync.Mutex
	pendMu  sync.Mutex
	nextID  atomic.Int64
	pending map[string]chan rpcEnvelope

	done      chan struct{}
	closeOnce sync.Once
	stopping  atomic.Bool

	errMu    sync.RWMutex
	exitErr  error
	stderrLn []string
}

// StartOptions configures spawning an ACP subprocess.
type StartOptions struct {
	RuntimeID           string
	Command             string
	Args                []string
	Env                 map[string]string
	Dir                 string
	Logger              *slog.Logger
	RequestHandler      InboundRequestHandler
	NotificationHandler InboundNotificationHandler
}

// StartStdioClient spawns an ACP subprocess and begins reading JSON-RPC frames over stdio.
func StartStdioClient(opts StartOptions) (*StdioClient, error) {
	bin := strings.TrimSpace(opts.Command)
	if bin == "" {
		return nil, errors.New("acp: command must not be empty")
	}

	cmd := exec.Command(bin, opts.Args...)
	if strings.TrimSpace(opts.Dir) != "" {
		cmd.Dir = opts.Dir
	}
	env := os.Environ()
	for k, v := range opts.Env {
		if strings.TrimSpace(k) != "" {
			env = append(env, k+"="+v)
		}
	}
	cmd.Env = env
	configureACPProcAttr(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("acp %s: stdin pipe: %w", opts.RuntimeID, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("acp %s: stdout pipe: %w", opts.RuntimeID, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("acp %s: stderr pipe: %w", opts.RuntimeID, err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("acp %s: start %q: %w", opts.RuntimeID, bin, err)
	}

	baseCtx, cancelBase := context.WithCancel(context.Background())
	c := &StdioClient{
		runtimeID:           opts.RuntimeID,
		cmd:                 cmd,
		pid:                 cmd.Process.Pid,
		stdin:               stdin,
		stdout:              stdout,
		stderr:              stderr,
		logger:              opts.Logger,
		baseCtx:             baseCtx,
		cancelBase:          cancelBase,
		requestHandler:      opts.RequestHandler,
		notificationHandler: opts.NotificationHandler,
		pending:             make(map[string]chan rpcEnvelope),
		done:                make(chan struct{}),
	}

	go c.readStderr()
	go c.readLoop()

	return c, nil
}

// SetHandlers updates the inbound request/notification handlers safely.
func (c *StdioClient) SetHandlers(req InboundRequestHandler, notif InboundNotificationHandler) {
	c.handlerMu.Lock()
	c.requestHandler = req
	c.notificationHandler = notif
	c.handlerMu.Unlock()
}

// PID returns the OS process ID of the ACP subprocess.
func (c *StdioClient) PID() int { return c.pid }

// Done is closed when the subprocess exits and all pending calls have been unwound.
func (c *StdioClient) Done() <-chan struct{} { return c.done }

// Alive reports whether the subprocess is still running.
func (c *StdioClient) Alive() bool {
	select {
	case <-c.done:
		return false
	default:
		return true
	}
}

// RecentStderr returns the trailing stderr lines captured from the subprocess.
func (c *StdioClient) RecentStderr() string {
	c.errMu.RLock()
	defer c.errMu.RUnlock()
	return strings.Join(c.stderrLn, "\n")
}

func (c *StdioClient) readStderr() {
	scanner := bufio.NewScanner(c.stderr)
	scanner.Buffer(make([]byte, 4096), 128*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		if c.logger != nil {
			c.logger.Debug("acp subprocess stderr",
				slog.String("runtime_id", c.runtimeID),
				slog.Int("pid", c.pid),
				slog.String("line", line),
			)
		}
		c.errMu.Lock()
		c.stderrLn = append(c.stderrLn, line)
		if len(c.stderrLn) > 30 {
			c.stderrLn = c.stderrLn[len(c.stderrLn)-30:]
		}
		c.errMu.Unlock()
	}
}

func (c *StdioClient) readLoop() {
	defer func() {
		waitErr := c.cmd.Wait()
		c.errMu.Lock()
		c.exitErr = waitErr
		c.errMu.Unlock()

		c.cancelBase()

		c.pendMu.Lock()
		for id, ch := range c.pending {
			delete(c.pending, id)
			close(ch)
		}
		c.pendMu.Unlock()

		close(c.done)
	}()

	scanner := bufio.NewScanner(c.stdout)
	scanner.Buffer(make([]byte, 16*1024), rpcMaxLineBytes)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" || !strings.HasPrefix(line, "{") {
			continue
		}
		var env rpcEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}

		// Inbound request or notification from ACP agent -> Owl.
		if env.Method != "" {
			hasID := len(env.ID) > 0 && strings.TrimSpace(string(env.ID)) != "null"
			if !hasID {
				// Deliver notifications synchronously in read order so streaming chunks stay ordered!
				c.handlerMu.RLock()
				notifFn := c.notificationHandler
				c.handlerMu.RUnlock()
				if notifFn != nil {
					notifFn(env.Method, env.Params)
				}
				continue
			}
			// Inbound requests (like session/request_permission) run asynchronously so the read loop
			// can keep processing session/update notifications and prompt completion concurrently.
			go c.handleInboundRequest(env)
			continue
		}

		// Inbound response to an Owl -> ACP agent request.
		if len(env.ID) > 0 {
			key := normalizeRPCID(env.ID)
			c.pendMu.Lock()
			ch, ok := c.pending[key]
			if ok {
				delete(c.pending, key)
			}
			c.pendMu.Unlock()
			if ok && ch != nil {
				ch <- env
			}
		}
	}
}

func (c *StdioClient) handleInboundRequest(env rpcEnvelope) {
	c.handlerMu.RLock()
	reqFn := c.requestHandler
	c.handlerMu.RUnlock()

	if reqFn == nil {
		_ = c.writeEnvelope(rpcEnvelope{
			JSONRPC: "2.0",
			ID:      env.ID,
			Error:   &rpcError{Code: -32601, Message: "method not supported by client"},
		})
		return
	}

	res, err := reqFn(c.baseCtx, env.Method, env.Params)
	if err != nil {
		_ = c.writeEnvelope(rpcEnvelope{
			JSONRPC: "2.0",
			ID:      env.ID,
			Error:   &rpcError{Code: -32000, Message: err.Error()},
		})
		return
	}
	rawRes, merr := json.Marshal(res)
	if merr != nil {
		_ = c.writeEnvelope(rpcEnvelope{
			JSONRPC: "2.0",
			ID:      env.ID,
			Error:   &rpcError{Code: -32603, Message: merr.Error()},
		})
		return
	}
	_ = c.writeEnvelope(rpcEnvelope{
		JSONRPC: "2.0",
		ID:      env.ID,
		Result:  rawRes,
	})
}

func (c *StdioClient) writeEnvelope(env rpcEnvelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return errors.New("acp: stdin closed")
	}
	_, err = c.stdin.Write(raw)
	return err
}

// Notify sends a JSON-RPC 2.0 notification (no ID, no response awaited).
func (c *StdioClient) Notify(method string, params any) error {
	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("acp %s: marshal notification %s: %w", c.runtimeID, method, err)
		}
		rawParams = b
	}
	return c.writeEnvelope(rpcEnvelope{
		JSONRPC: "2.0",
		Method:  method,
		Params:  rawParams,
	})
}

// Call sends a JSON-RPC 2.0 request and waits until the response arrives or ctx is cancelled.
func (c *StdioClient) Call(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		ctx = context.Background()
	}

	idNum := c.nextID.Add(1)
	idKey := strconv.FormatInt(idNum, 10)
	rawID := json.RawMessage(idKey)

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("acp %s: marshal rpc %s params: %w", c.runtimeID, method, err)
		}
		rawParams = b
	}

	respCh := make(chan rpcEnvelope, 1)
	c.pendMu.Lock()
	select {
	case <-c.done:
		c.pendMu.Unlock()
		return fmt.Errorf("acp %s: subprocess is not running", c.runtimeID)
	default:
	}
	c.pending[idKey] = respCh
	c.pendMu.Unlock()

	if err := c.writeEnvelope(rpcEnvelope{
		JSONRPC: "2.0",
		ID:      rawID,
		Method:  method,
		Params:  rawParams,
	}); err != nil {
		c.pendMu.Lock()
		delete(c.pending, idKey)
		c.pendMu.Unlock()
		return fmt.Errorf("acp %s: send rpc %s: %w", c.runtimeID, method, err)
	}

	select {
	case resp, ok := <-respCh:
		if !ok {
			if stderr := c.RecentStderr(); stderr != "" {
				return fmt.Errorf("acp %s: subprocess exited during %s (%s)", c.runtimeID, method, stderr)
			}
			return fmt.Errorf("acp %s: subprocess exited during %s", c.runtimeID, method)
		}
		if resp.Error != nil {
			if detail := compactErrorData(resp.Error.Data, 400); detail != "" {
				return fmt.Errorf("acp %s: %s rpc error (%d): %s [%s]", c.runtimeID, method, resp.Error.Code, resp.Error.Message, detail)
			}
			return fmt.Errorf("acp %s: %s rpc error (%d): %s", c.runtimeID, method, resp.Error.Code, resp.Error.Message)
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("acp %s: decode %s result: %w", c.runtimeID, method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, idKey)
		c.pendMu.Unlock()
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			if stderr := c.RecentStderr(); stderr != "" {
				return fmt.Errorf("%w (stderr: %s)", ctx.Err(), stderr)
			}
		}
		return ctx.Err()
	case <-c.done:
		if stderr := c.RecentStderr(); stderr != "" {
			return fmt.Errorf("acp %s: subprocess exited during %s (%s)", c.runtimeID, method, stderr)
		}
		return fmt.Errorf("acp %s: subprocess exited during %s", c.runtimeID, method)
	}
}

// Stop closes stdin and terminates the entire subprocess tree if it does not exit promptly.
func (c *StdioClient) Stop() {
	c.closeOnce.Do(func() {
		c.stopping.Store(true)
		c.cancelBase()

		c.writeMu.Lock()
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		c.writeMu.Unlock()

		select {
		case <-c.done:
		case <-time.After(1200 * time.Millisecond):
			killACPProcessTree(c.pid)
			select {
			case <-c.done:
			case <-time.After(1 * time.Second):
			}
		}
	})
}

func normalizeRPCID(raw json.RawMessage) string {
	s := strings.TrimSpace(string(raw))
	return strings.Trim(s, `"`)
}
