package plugin

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

const (
	rpcMaxLineBytes   = 4 * 1024 * 1024
	defaultRPCTimeout = 30 * time.Second
)

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
}

func (e *rpcError) Error() string {
	if e == nil {
		return ""
	}
	return fmt.Sprintf("rpc error (%d): %s", e.Code, e.Message)
}

type rpcEnvelope struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method,omitempty"`
	Params  json.RawMessage `json:"params,omitempty"`
	Result  json.RawMessage `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

// HostCallHandler handles inbound JSON-RPC 2.0 requests sent by a plugin subprocess to the Owl host.
type HostCallHandler func(ctx context.Context, method string, params json.RawMessage) (any, error)

// SubprocessClient manages a live bidirectional stdio JSON-RPC 2.0 plugin child process.
type SubprocessClient struct {
	pluginID    string
	cmd         *exec.Cmd
	pid         int
	stdin       io.WriteCloser
	stdout      io.ReadCloser
	stderr      io.ReadCloser
	hostHandler HostCallHandler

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

func resolveEntryCommand(installDir string, entry *EntrySpec) (string, []string, error) {
	if entry == nil || strings.TrimSpace(entry.Command) == "" {
		return "", nil, errors.New("plugin: entry.command is empty")
	}
	cmdStr := strings.TrimSpace(entry.Command)
	if cmdStr == "$OWL_SELF" {
		exe, err := os.Executable()
		if err != nil {
			return "", nil, fmt.Errorf("plugin: resolve owl executable: %w", err)
		}
		return exe, append([]string(nil), entry.Args...), nil
	}
	if strings.HasPrefix(cmdStr, "./") || strings.HasPrefix(cmdStr, ".\\") {
		joined := filepath.Join(installDir, cmdStr)
		return joined, append([]string(nil), entry.Args...), nil
	}
	return cmdStr, append([]string(nil), entry.Args...), nil
}

// StartSubprocess launches a plugin child process and attaches bidirectional JSON-RPC 2.0 stdio streams.
func StartSubprocess(
	pluginID, installDir string,
	entry *EntrySpec,
	hostHandler HostCallHandler,
) (*SubprocessClient, error) {
	bin, args, err := resolveEntryCommand(installDir, entry)
	if err != nil {
		return nil, err
	}

	cmd := exec.Command(bin, args...)
	if installDir != "" {
		cmd.Dir = installDir
	}
	env := append(os.Environ(),
		"OWL_PLUGIN_ID="+pluginID,
		"OWL_PLUGIN_DIR="+installDir,
		"PYTHONIOENCODING=utf-8",
	)
	for k, v := range entry.Env {
		env = append(env, k+"="+v)
	}
	cmd.Env = env
	configurePluginProcAttr(cmd)

	stdin, err := cmd.StdinPipe()
	if err != nil {
		return nil, fmt.Errorf("plugin %s: stdin pipe: %w", pluginID, err)
	}
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = stdin.Close()
		return nil, fmt.Errorf("plugin %s: stdout pipe: %w", pluginID, err)
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		return nil, fmt.Errorf("plugin %s: stderr pipe: %w", pluginID, err)
	}

	if err := cmd.Start(); err != nil {
		_ = stdin.Close()
		_ = stdout.Close()
		_ = stderr.Close()
		return nil, fmt.Errorf("plugin %s: start subprocess %q: %w", pluginID, bin, err)
	}

	client := &SubprocessClient{
		pluginID:    pluginID,
		cmd:         cmd,
		pid:         cmd.Process.Pid,
		stdin:       stdin,
		stdout:      stdout,
		stderr:      stderr,
		hostHandler: hostHandler,
		pending:     make(map[string]chan rpcEnvelope),
		done:        make(chan struct{}),
	}

	go client.readStderr()
	go client.readLoop()

	return client, nil
}

func (c *SubprocessClient) PID() int { return c.pid }

func (c *SubprocessClient) Done() <-chan struct{} { return c.done }

func (c *SubprocessClient) Stopping() bool { return c.stopping.Load() }

func (c *SubprocessClient) ExitError() error {
	c.errMu.RLock()
	defer c.errMu.RUnlock()
	return c.exitErr
}

func (c *SubprocessClient) RecentStderr() string {
	c.errMu.RLock()
	defer c.errMu.RUnlock()
	return strings.Join(c.stderrLn, "\n")
}

func (c *SubprocessClient) readStderr() {
	scanner := bufio.NewScanner(c.stderr)
	scanner.Buffer(make([]byte, 4096), 64*1024)
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if line == "" {
			continue
		}
		c.errMu.Lock()
		c.stderrLn = append(c.stderrLn, line)
		if len(c.stderrLn) > 20 {
			c.stderrLn = c.stderrLn[len(c.stderrLn)-20:]
		}
		c.errMu.Unlock()
	}
}

func (c *SubprocessClient) readLoop() {
	defer func() {
		waitErr := c.cmd.Wait()
		c.errMu.Lock()
		c.exitErr = waitErr
		c.errMu.Unlock()

		// Fail all in-flight RPC calls cleanly.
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
		// Inbound request/notification from plugin -> host
		if env.Method != "" {
			go c.handleInbound(env)
			continue
		}
		// Inbound response to a host -> plugin call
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

func (c *SubprocessClient) handleInbound(env rpcEnvelope) {
	hasID := len(env.ID) > 0 && string(env.ID) != "null"
	if c.hostHandler == nil {
		if hasID {
			_ = c.writeEnvelope(rpcEnvelope{
				JSONRPC: "2.0",
				ID:      env.ID,
				Error:   &rpcError{Code: -32601, Message: "host handler unavailable"},
			})
		}
		return
	}

	callCtx, cancel := context.WithTimeout(context.Background(), defaultRPCTimeout)
	defer cancel()

	res, err := c.hostHandler(callCtx, env.Method, env.Params)
	if !hasID {
		return
	}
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

func (c *SubprocessClient) writeEnvelope(env rpcEnvelope) error {
	raw, err := json.Marshal(env)
	if err != nil {
		return err
	}
	raw = append(raw, '\n')
	c.writeMu.Lock()
	defer c.writeMu.Unlock()
	if c.stdin == nil {
		return errors.New("plugin: stdin closed")
	}
	_, err = c.stdin.Write(raw)
	return err
}

// Call invokes a JSON-RPC 2.0 method on the plugin subprocess and decodes the result into out.
func (c *SubprocessClient) Call(ctx context.Context, method string, params any, out any) error {
	if ctx == nil {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(context.Background(), defaultRPCTimeout)
		defer cancel()
	}
	if _, hasDeadline := ctx.Deadline(); !hasDeadline {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, defaultRPCTimeout)
		defer cancel()
	}

	idNum := c.nextID.Add(1)
	idKey := strconv.FormatInt(idNum, 10)
	rawID := json.RawMessage(idKey)

	var rawParams json.RawMessage
	if params != nil {
		b, err := json.Marshal(params)
		if err != nil {
			return fmt.Errorf("plugin %s: marshal rpc params: %w", c.pluginID, err)
		}
		rawParams = b
	}

	respCh := make(chan rpcEnvelope, 1)
	c.pendMu.Lock()
	select {
	case <-c.done:
		c.pendMu.Unlock()
		return fmt.Errorf("plugin %s: subprocess is not running", c.pluginID)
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
		return fmt.Errorf("plugin %s: send rpc %s: %w", c.pluginID, method, err)
	}

	select {
	case resp, ok := <-respCh:
		if !ok {
			return fmt.Errorf("plugin %s: subprocess exited during %s", c.pluginID, method)
		}
		if resp.Error != nil {
			return resp.Error
		}
		if out != nil && len(resp.Result) > 0 {
			if err := json.Unmarshal(resp.Result, out); err != nil {
				return fmt.Errorf("plugin %s: decode rpc %s result: %w", c.pluginID, method, err)
			}
		}
		return nil
	case <-ctx.Done():
		c.pendMu.Lock()
		delete(c.pending, idKey)
		c.pendMu.Unlock()
		return fmt.Errorf("plugin %s: rpc %s timed out: %w", c.pluginID, method, ctx.Err())
	case <-c.done:
		return fmt.Errorf("plugin %s: subprocess exited during %s", c.pluginID, method)
	}
}

// Stop sends a graceful plugin.shutdown RPC and kills the process tree if it does not exit promptly.
func (c *SubprocessClient) Stop() {
	c.closeOnce.Do(func() {
		c.stopping.Store(true)
		shutCtx, cancel := context.WithTimeout(context.Background(), 1200*time.Millisecond)
		_ = c.Call(shutCtx, "plugin.shutdown", map[string]any{}, nil)
		cancel()

		c.writeMu.Lock()
		if c.stdin != nil {
			_ = c.stdin.Close()
		}
		c.writeMu.Unlock()

		select {
		case <-c.done:
		case <-time.After(1500 * time.Millisecond):
			killPluginProcessTree(c.pid)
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
