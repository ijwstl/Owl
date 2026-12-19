package terminal

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/storage"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	StatusRunning = "running"
	StatusExited  = "exited"

	maxTerminalBufferBytes = 128 * 1024
	maxConcurrentTerminals = 24
)

// CreateInput configures a new interactive terminal tab.
type CreateInput struct {
	WorkspaceID string `json:"workspace_id,omitempty"`
	Title       string `json:"title,omitempty"`
	Cwd         string `json:"cwd,omitempty"`
	Cols        int    `json:"cols,omitempty"`
	Rows        int    `json:"rows,omitempty"`
}

// SessionMeta describes a live or exited embedded terminal tab.
type SessionMeta struct {
	ID          string `json:"id"`
	WorkspaceID string `json:"workspace_id,omitempty"`
	Title       string `json:"title"`
	Cwd         string `json:"cwd"`
	Shell       string `json:"shell"`
	IsPTY       bool   `json:"is_pty"`
	Status      string `json:"status"`
	ExitCode    *int   `json:"exit_code,omitempty"`
	StartedAt   int64  `json:"started_at"`
	ExitedAt    *int64 `json:"exited_at,omitempty"`
	Output      string `json:"output,omitempty"`
}

// OutputPayload carries a real-time UTF-8 output chunk from a terminal tab.
type OutputPayload struct {
	TerminalID string `json:"terminal_id"`
	Chunk      string `json:"chunk"`
}

// OutputHandler receives decoded UTF-8 terminal output chunks in real time.
type OutputHandler func(payload OutputPayload)

// StatusHandler receives terminal lifecycle transitions (created / exited / closed).
type StatusHandler func(meta SessionMeta)

type termSession struct {
	mu          sync.Mutex
	id          string
	workspaceID string
	title       string
	cwd         string
	proc        *shellProcess
	status      string
	exitCode    *int
	startedAt   int64
	exitedAt    *int64
	buf         []byte
	closed      bool
}

func (s *termSession) appendOutput(chunk string) {
	if chunk == "" {
		return
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	s.buf = append(s.buf, chunk...)
	if len(s.buf) > maxTerminalBufferBytes {
		trim := len(s.buf) - maxTerminalBufferBytes
		for trim < len(s.buf) && !utf8.RuneStart(s.buf[trim]) {
			trim++
		}
		s.buf = append([]byte(nil), s.buf[trim:]...)
	}
}

func (s *termSession) snapshot(includeOutput bool) SessionMeta {
	s.mu.Lock()
	defer s.mu.Unlock()
	meta := SessionMeta{
		ID:          s.id,
		WorkspaceID: s.workspaceID,
		Title:       s.title,
		Cwd:         s.cwd,
		Shell:       filepath.Base(s.proc.shellName),
		IsPTY:       s.proc.isPTY,
		Status:      s.status,
		StartedAt:   s.startedAt,
	}
	if s.exitCode != nil {
		code := *s.exitCode
		meta.ExitCode = &code
	}
	if s.exitedAt != nil {
		ts := *s.exitedAt
		meta.ExitedAt = &ts
	}
	if includeOutput && len(s.buf) > 0 {
		meta.Output = string(s.buf)
	}
	return meta
}

// Manager coordinates multiple embedded interactive terminal tabs inside Owl's right sidebar.
type Manager struct {
	cbMu          sync.RWMutex
	outputHandler OutputHandler
	statusHandler StatusHandler

	mu       sync.RWMutex
	sessions map[string]*termSession
	seq      int
}

// NewManager creates a new embedded terminal Manager.
func NewManager() *Manager {
	return &Manager{
		sessions: make(map[string]*termSession),
	}
}

// SetOutputHandler registers a real-time output stream subscriber.
func (m *Manager) SetOutputHandler(fn OutputHandler) {
	m.cbMu.Lock()
	m.outputHandler = fn
	m.cbMu.Unlock()
}

// SetStatusHandler registers a terminal lifecycle status subscriber.
func (m *Manager) SetStatusHandler(fn StatusHandler) {
	m.cbMu.Lock()
	m.statusHandler = fn
	m.cbMu.Unlock()
}

func (m *Manager) emitOutput(termID, chunk string) {
	if chunk == "" {
		return
	}
	m.cbMu.RLock()
	fn := m.outputHandler
	m.cbMu.RUnlock()
	if fn != nil {
		fn(OutputPayload{TerminalID: termID, Chunk: chunk})
	}
}

func (m *Manager) emitStatus(meta SessionMeta) {
	m.cbMu.RLock()
	fn := m.statusHandler
	m.cbMu.RUnlock()
	if fn != nil {
		fn(meta)
	}
}

// Create spawns a new interactive terminal session rooted at in.Cwd (or home dir if empty).
func (m *Manager) Create(in CreateInput) (*SessionMeta, error) {
	cwd := strings.TrimSpace(in.Cwd)
	if cwd == "" {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			cwd = home
		} else if wd, err := os.Getwd(); err == nil {
			cwd = wd
		}
	}
	info, err := os.Stat(cwd)
	if err != nil {
		return nil, fmt.Errorf("terminal: invalid cwd %s: %w", cwd, err)
	}
	if !info.IsDir() {
		cwd = filepath.Dir(cwd)
	}

	m.mu.Lock()
	if len(m.sessions) >= maxConcurrentTerminals {
		m.mu.Unlock()
		return nil, fmt.Errorf("terminal: maximum concurrent terminal limit (%d) reached", maxConcurrentTerminals)
	}
	m.seq++
	seqNum := m.seq
	m.mu.Unlock()

	cols := in.Cols
	if cols <= 0 {
		cols = 90
	}
	rows := in.Rows
	if rows <= 0 {
		rows = 24
	}

	proc, err := startShellProcess(cwd, cols, rows)
	if err != nil {
		return nil, err
	}

	title := strings.TrimSpace(in.Title)
	if title == "" {
		base := filepath.Base(cwd)
		if base == "" || base == string(filepath.Separator) || base == "." {
			title = fmt.Sprintf("Terminal %d", seqNum)
		} else {
			title = base
		}
	}

	id := storage.NewID()
	sess := &termSession{
		id:          id,
		workspaceID: strings.TrimSpace(in.WorkspaceID),
		title:       title,
		cwd:         cwd,
		proc:        proc,
		status:      StatusRunning,
		startedAt:   time.Now().UnixMilli(),
	}

	if !proc.isPTY {
		banner := fmt.Sprintf("[%s] %s\n", filepath.Base(proc.shellName), cwd)
		sess.appendOutput(banner)
	}

	m.mu.Lock()
	m.sessions[id] = sess
	m.mu.Unlock()

	meta := sess.snapshot(true)
	m.emitStatus(meta)

	go m.pumpSession(sess)

	return &meta, nil
}

func (m *Manager) pumpSession(sess *termSession) {
	decoder := &StreamDecoder{}
	buf := make([]byte, 4096)

	for {
		n, rerr := sess.proc.reader.Read(buf)
		if n > 0 {
			text := decoder.Decode(buf[:n])
			if text != "" {
				sess.appendOutput(text)
				m.emitOutput(sess.id, text)
			}
		}
		if rerr != nil {
			break
		}
	}

	if tail := decoder.Flush(); tail != "" {
		sess.appendOutput(tail)
		m.emitOutput(sess.id, tail)
	}

	waitErr := sess.proc.cmd.Wait()
	exitCode := 0
	if waitErr != nil {
		var ee *exec.ExitError
		if errors.As(waitErr, &ee) {
			exitCode = ee.ExitCode()
		} else {
			exitCode = -1
		}
	}

	now := time.Now().UnixMilli()
	sess.mu.Lock()
	sess.status = StatusExited
	sess.exitCode = &exitCode
	sess.exitedAt = &now
	alreadyClosed := sess.closed
	sess.mu.Unlock()

	if !alreadyClosed {
		m.emitStatus(sess.snapshot(false))
	}
}

// List returns all open terminal tabs sorted by creation order.
func (m *Manager) List(includeOutput bool) []SessionMeta {
	m.mu.RLock()
	list := make([]SessionMeta, 0, len(m.sessions))
	for _, s := range m.sessions {
		list = append(list, s.snapshot(includeOutput))
	}
	m.mu.RUnlock()

	sort.Slice(list, func(i, j int) bool {
		if list[i].StartedAt != list[j].StartedAt {
			return list[i].StartedAt < list[j].StartedAt
		}
		return list[i].ID < list[j].ID
	})
	return list
}

// Get returns metadata and buffered output for a single terminal tab.
func (m *Manager) Get(id string) (*SessionMeta, error) {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}
	meta := sess.snapshot(true)
	return &meta, nil
}

// Write sends UTF-8 input bytes to a running terminal session.
func (m *Manager) Write(id, data string) error {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}

	sess.mu.Lock()
	running := sess.status == StatusRunning && !sess.closed
	echoInput := sess.proc.echoInput
	writer := sess.proc.writer
	sess.mu.Unlock()

	if !running || writer == nil {
		return errors.New("terminal: session is no longer running")
	}

	if echoInput && data != "" {
		echoText := data
		if !strings.HasSuffix(echoText, "\n") {
			echoText += "\n"
		}
		echoLine := "$ " + echoText
		sess.appendOutput(echoLine)
		m.emitOutput(sess.id, echoLine)
	}

	payload := data
	if runtime.GOOS == "windows" {
		payload = strings.ReplaceAll(payload, "\r\n", "\n")
		payload = strings.ReplaceAll(payload, "\n", "\r\n")
	}
	_, err := writer.Write([]byte(payload))
	return err
}

// Resize updates PTY dimensions (no-op on non-PTY fallback).
func (m *Manager) Resize(id string, cols, rows int) error {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}
	return sess.proc.Resize(cols, rows)
}

// Interrupt sends Ctrl+C / SIGINT to the terminal foreground process.
func (m *Manager) Interrupt(id string) error {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}
	return sess.proc.Interrupt()
}

// CompletionResult returns path/file completion candidates for non-PTY fallback shells (e.g. Windows pipes).
type CompletionResult struct {
	Prefix     string   `json:"prefix"`
	Completed  string   `json:"completed"`
	Candidates []string `json:"candidates"`
}

// Complete resolves filename/directory completions relative to a terminal's working directory
// for the last whitespace-delimited token in line.
func (m *Manager) Complete(id, line string) (*CompletionResult, error) {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}

	sess.mu.Lock()
	cwd := sess.cwd
	sess.mu.Unlock()

	// Extract the trailing token to complete.
	tokenStart := strings.LastIndexAny(line, " \t") + 1
	token := line[tokenStart:]
	dirPart := ""
	basePrefix := token
	sepIdx := strings.LastIndexAny(token, `/\`)
	if sepIdx >= 0 {
		dirPart = token[:sepIdx+1]
		basePrefix = token[sepIdx+1:]
	}

	searchDir := cwd
	if dirPart != "" {
		expanded := dirPart
		if strings.HasPrefix(expanded, "~/") {
			if home, err := os.UserHomeDir(); err == nil && home != "" {
				expanded = filepath.Join(home, expanded[2:])
			}
		}
		if filepath.IsAbs(expanded) {
			searchDir = expanded
		} else {
			searchDir = filepath.Join(cwd, expanded)
		}
	}

	entries, err := os.ReadDir(searchDir)
	if err != nil {
		return &CompletionResult{Prefix: token, Completed: token, Candidates: []string{}}, nil
	}

	lowerPrefix := strings.ToLower(basePrefix)
	matches := make([]string, 0, 16)
	for _, de := range entries {
		name := de.Name()
		if basePrefix == "" && strings.HasPrefix(name, ".") {
			continue
		}
		if lowerPrefix != "" && !strings.HasPrefix(strings.ToLower(name), lowerPrefix) {
			continue
		}
		cand := dirPart + name
		if de.IsDir() {
			if runtime.GOOS == "windows" && strings.Contains(dirPart, `\`) {
				cand += `\`
			} else {
				cand += "/"
			}
		}
		matches = append(matches, cand)
	}
	sort.Strings(matches)
	if len(matches) > 64 {
		matches = matches[:64]
	}

	completed := token
	if len(matches) == 1 {
		completed = matches[0]
	} else if len(matches) > 1 {
		completed = longestCommonPrefix(matches)
	}
	return &CompletionResult{
		Prefix:     token,
		Completed:  completed,
		Candidates: matches,
	}, nil
}

func longestCommonPrefix(items []string) string {
	if len(items) == 0 {
		return ""
	}
	prefix := items[0]
	for _, s := range items[1:] {
		i := 0
		for i < len(prefix) && i < len(s) && prefix[i] == s[i] {
			i++
		}
		prefix = prefix[:i]
		if prefix == "" {
			return ""
		}
	}
	return prefix
}

// Clear empties the retained output ring buffer for a terminal tab.
func (m *Manager) Clear(id string) error {
	m.mu.RLock()
	sess, ok := m.sessions[strings.TrimSpace(id)]
	m.mu.RUnlock()
	if !ok {
		return fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}
	sess.mu.Lock()
	sess.buf = nil
	sess.mu.Unlock()
	return nil
}

// CloseSession kills and removes a single terminal tab.
func (m *Manager) CloseSession(id string) error {
	id = strings.TrimSpace(id)
	m.mu.Lock()
	sess, ok := m.sessions[id]
	if ok {
		delete(m.sessions, id)
	}
	m.mu.Unlock()
	if !ok {
		return fmt.Errorf("%w: terminal %s", sdk.ErrNotFound, id)
	}

	sess.mu.Lock()
	sess.closed = true
	sess.mu.Unlock()
	sess.proc.Kill()
	return nil
}

// Close terminates all active terminal tabs cleanly on application shutdown.
func (m *Manager) Close() error {
	m.mu.Lock()
	all := make([]*termSession, 0, len(m.sessions))
	for id, s := range m.sessions {
		all = append(all, s)
		delete(m.sessions, id)
	}
	m.mu.Unlock()

	for _, s := range all {
		s.mu.Lock()
		s.closed = true
		s.mu.Unlock()
		s.proc.Kill()
	}
	return nil
}
