package tools

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	defaultReadMaxBytes    = 64 * 1024
	defaultListMaxDepth    = 3
	maxListDepthLimit      = 10
	maxListEntries         = 2000
	defaultSearchMaxResult    = 50
	maxSearchResultLimit      = 500
	maxSearchFileBytes        = 5 * 1024 * 1024
	maxSearchLinePreviewRunes = 400
	maxSummaryDiffBytes       = 64 * 1024
)

var ignoredFSNames = map[string]struct{}{
	".git":         {},
	"node_modules": {},
	".DS_Store":    {},
}

func isIgnoredFSName(name string) bool {
	_, ok := ignoredFSNames[name]
	return ok
}

func mustMarshalJSON(v any) json.RawMessage {
	raw, err := json.Marshal(v)
	if err != nil {
		return json.RawMessage(`{}`)
	}
	return raw
}

func toolErrResult(toolName string, err error) (sdk.ToolResult, error) {
	return sdk.ToolResult{
		ToolName: toolName,
		Content:  err.Error(),
		IsError:  true,
	}, err
}

func resolveRawPathForCheck(ws *sdk.Workspace, rawPath string) string {
	p := strings.TrimSpace(rawPath)
	if p == "" {
		return ""
	}
	if !filepath.IsAbs(p) && ws != nil && len(ws.Paths) > 0 && strings.TrimSpace(ws.Paths[0].Path) != "" {
		p = filepath.Join(ws.Paths[0].Path, p)
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func checkProtectedFile(ws *sdk.Workspace, rawPath, canonicalPath, owlDataDir string) error {
	if workspace.IsProtectedMemoryPath(canonicalPath, owlDataDir) {
		return fmt.Errorf("%w: %s", sdk.ErrProtectedMemoryFile, canonicalPath)
	}
	unresolved := resolveRawPathForCheck(ws, rawPath)
	if unresolved != "" && workspace.IsProtectedMemoryPath(unresolved, owlDataDir) {
		return fmt.Errorf("%w: %s", sdk.ErrProtectedMemoryFile, unresolved)
	}
	return nil
}

func isProtectedMemoryDir(canonicalPath, owlDataDir string) bool {
	if strings.TrimSpace(owlDataDir) == "" {
		return false
	}
	canonData, err := workspace.CanonicalizePath(owlDataDir)
	if err != nil {
		canonData = filepath.Clean(owlDataDir)
	}
	memDir := filepath.Join(canonData, "memory")
	// Prevent deleting <owlDataDir>/memory or an ancestor containing it (like <owlDataDir> itself).
	if canonicalPath == memDir || workspace.IsWithinDir(memDir, canonicalPath) {
		return true
	}
	wsMemDir := filepath.Join(memDir, "workspaces")
	if canonicalPath == wsMemDir {
		return true
	}
	return false
}

func writeFileAtomic(canonicalPath string, data []byte, perm os.FileMode) error {
	dir := filepath.Dir(canonicalPath)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return fmt.Errorf("create parent directory: %w", err)
	}
	tmp, err := os.CreateTemp(dir, ".owl-tmp-*")
	if err != nil {
		return fmt.Errorf("create temp file: %w", err)
	}
	tmpName := tmp.Name()
	cleanup := true
	defer func() {
		if cleanup {
			_ = os.Remove(tmpName)
		}
	}()

	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("write temp file: %w", err)
	}
	if err := tmp.Chmod(perm); err != nil {
		_ = tmp.Close()
		return fmt.Errorf("chmod temp file: %w", err)
	}
	if err := tmp.Close(); err != nil {
		return fmt.Errorf("close temp file: %w", err)
	}
	if err := os.Rename(tmpName, canonicalPath); err != nil {
		return fmt.Errorf("rename temp file to %s: %w", canonicalPath, err)
	}
	cleanup = false
	return nil
}

func riskFromScope(scope workspace.PathScope) sdk.RiskLevel {
	if scope == workspace.ScopeInsideWritable {
		return sdk.RiskL2Session
	}
	return sdk.RiskL3Always
}

func capDiffForSummary(diff string) string {
	if len(diff) <= maxSummaryDiffBytes {
		return diff
	}
	return diff[:maxSummaryDiffBytes] + fmt.Sprintf("\n... [diff truncated at %d bytes]", maxSummaryDiffBytes)
}

// ---------------------------------------------------------------------------
// 1. fs_read
// ---------------------------------------------------------------------------

// FSReadTool reads file contents by optional 1-based line range with size capping.
type FSReadTool struct{}

// NewFSReadTool constructs the built-in fs_read tool.
func NewFSReadTool() *FSReadTool { return &FSReadTool{} }

type fsReadArgs struct {
	Path      string `json:"path"`
	StartLine int    `json:"start_line,omitempty"`
	EndLine   int    `json:"end_line,omitempty"`
}

func (t *FSReadTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_read",
		Description: "Read a file from disk with optional 1-based inclusive start_line and end_line. Large outputs are cleanly capped at 64KB.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "File path (relative to workspace primary root or absolute)."},
				"start_line": {"type": "integer", "description": "1-based inclusive starting line number."},
				"end_line": {"type": "integer", "description": "1-based inclusive ending line number."}
			},
			"required": ["path"]
		}`),
	}
}

func (t *FSReadTool) AllowedInChat() bool { return false }

func (t *FSReadTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsReadArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("fs_read: invalid arguments: %w", err)
	}
	scope, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return "", nil, fmt.Errorf("fs_read: %w", err)
	}
	summary := mustMarshalJSON(map[string]any{
		"path":       canon,
		"scope":      scope,
		"start_line": args.StartLine,
		"end_line":   args.EndLine,
	})
	return sdk.RiskL1Auto, summary, nil
}

func (t *FSReadTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsReadArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: invalid arguments: %w", err))
	}
	_, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: %w", err))
	}

	startLine := args.StartLine
	if startLine <= 0 {
		startLine = 1
	}
	endLine := args.EndLine
	if endLine > 0 && endLine < startLine {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: end_line (%d) must be >= start_line (%d)", endLine, startLine))
	}

	info, err := os.Stat(canon)
	if err != nil {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: stat %s: %w", canon, err))
	}
	if info.IsDir() {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: %s is a directory; use fs_list instead", canon))
	}

	f, err := os.Open(canon)
	if err != nil {
		return toolErrResult("fs_read", fmt.Errorf("fs_read: open %s: %w", canon, err))
	}
	defer func() { _ = f.Close() }()

	reader := bufio.NewReaderSize(f, 32*1024)
	var out strings.Builder
	lineNum := 0
	truncated := false

	for {
		if err := ctx.Err(); err != nil {
			return toolErrResult("fs_read", err)
		}
		line, rerr := reader.ReadString('\n')
		if rerr != nil && !errors.Is(rerr, io.EOF) {
			return toolErrResult("fs_read", fmt.Errorf("fs_read: read %s: %w", canon, rerr))
		}
		if line == "" && errors.Is(rerr, io.EOF) {
			break
		}

		lineNum++
		if lineNum >= startLine && (endLine <= 0 || lineNum <= endLine) {
			cleanLine := strings.TrimSuffix(line, "\n")
			formatted := fmt.Sprintf("%d: %s\n", lineNum, cleanLine)
			if out.Len()+len(formatted) > defaultReadMaxBytes {
				remaining := defaultReadMaxBytes - out.Len()
				if remaining > 0 {
					out.WriteString(formatted[:remaining])
				}
				truncated = true
				break
			}
			out.WriteString(formatted)
		}

		if endLine > 0 && lineNum >= endLine {
			break
		}
		if errors.Is(rerr, io.EOF) {
			break
		}
	}

	if truncated {
		fmt.Fprintf(&out, "\n... [truncated at %d bytes; use start_line/end_line to read further]", defaultReadMaxBytes)
	}

	return sdk.ToolResult{
		ToolName: "fs_read",
		Content:  out.String(),
	}, nil
}

// ---------------------------------------------------------------------------
// 2. fs_list
// ---------------------------------------------------------------------------

// FSListTool lists directory entries up to a bounded depth while ignoring noisy directories.
type FSListTool struct{}

// NewFSListTool constructs the built-in fs_list tool.
func NewFSListTool() *FSListTool { return &FSListTool{} }

type fsListArgs struct {
	Path     string `json:"path,omitempty"`
	MaxDepth int    `json:"max_depth,omitempty"`
}

func (t *FSListTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_list",
		Description: "List directory tree entries up to max_depth (default 3), automatically ignoring .git, node_modules, and .DS_Store.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Directory path (defaults to workspace primary root if omitted)."},
				"max_depth": {"type": "integer", "description": "Maximum traversal depth (default 3, max 10)."}
			}
		}`),
	}
}

func (t *FSListTool) AllowedInChat() bool { return false }

func (t *FSListTool) resolveListTarget(execCtx sdk.ToolExecContext, rawPath string) (workspace.PathScope, string, error) {
	target := strings.TrimSpace(rawPath)
	if target == "" {
		if execCtx.Workspace != nil && len(execCtx.Workspace.Paths) > 0 && strings.TrimSpace(execCtx.Workspace.Paths[0].Path) != "" {
			target = execCtx.Workspace.Paths[0].Path
		} else {
			return workspace.ScopeOutside, "", errors.New("path is required when no workspace root is configured")
		}
	}
	return workspace.ResolveWorkspaceScope(execCtx.Workspace, target)
}

func (t *FSListTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsListArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return "", nil, fmt.Errorf("fs_list: invalid arguments: %w", err)
		}
	}
	scope, canon, err := t.resolveListTarget(execCtx, args.Path)
	if err != nil {
		return "", nil, fmt.Errorf("fs_list: %w", err)
	}
	depth := args.MaxDepth
	if depth <= 0 {
		depth = defaultListMaxDepth
	}
	if depth > maxListDepthLimit {
		depth = maxListDepthLimit
	}
	summary := mustMarshalJSON(map[string]any{
		"path":      canon,
		"scope":     scope,
		"max_depth": depth,
	})
	return sdk.RiskL1Auto, summary, nil
}

func (t *FSListTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsListArgs
	if len(rawArgs) > 0 {
		if err := json.Unmarshal(rawArgs, &args); err != nil {
			return toolErrResult("fs_list", fmt.Errorf("fs_list: invalid arguments: %w", err))
		}
	}
	_, canon, err := t.resolveListTarget(execCtx, args.Path)
	if err != nil {
		return toolErrResult("fs_list", fmt.Errorf("fs_list: %w", err))
	}

	depth := args.MaxDepth
	if depth <= 0 {
		depth = defaultListMaxDepth
	}
	if depth > maxListDepthLimit {
		depth = maxListDepthLimit
	}

	info, err := os.Stat(canon)
	if err != nil {
		return toolErrResult("fs_list", fmt.Errorf("fs_list: stat %s: %w", canon, err))
	}
	if !info.IsDir() {
		return toolErrResult("fs_list", fmt.Errorf("fs_list: %s is not a directory", canon))
	}

	var lines []string
	truncated := false

	var walk func(dir, relPrefix string, curDepth int) error
	walk = func(dir, relPrefix string, curDepth int) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if curDepth > depth {
			return nil
		}
		entries, rerr := os.ReadDir(dir)
		if rerr != nil {
			return rerr
		}
		for _, e := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			name := e.Name()
			if isIgnoredFSName(name) {
				continue
			}
			if len(lines) >= maxListEntries {
				truncated = true
				return nil
			}
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			if e.IsDir() {
				lines = append(lines, rel+"/")
				if curDepth < depth {
					if err := walk(filepath.Join(dir, name), rel, curDepth+1); err != nil {
						if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
							return err
						}
						// Ignore unreadable subdirectories so listing remains resilient.
					}
					if truncated {
						return nil
					}
				}
			} else {
				lines = append(lines, rel)
			}
		}
		return nil
	}

	if err := walk(canon, "", 1); err != nil {
		return toolErrResult("fs_list", fmt.Errorf("fs_list: %w", err))
	}

	var b strings.Builder
	for _, l := range lines {
		b.WriteString(l)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "... [truncated at %d entries]\n", maxListEntries)
	}
	if len(lines) == 0 {
		b.WriteString("(empty directory)\n")
	}

	return sdk.ToolResult{
		ToolName: "fs_list",
		Content:  b.String(),
	}, nil
}

// ---------------------------------------------------------------------------
// 3. fs_search
// ---------------------------------------------------------------------------

// FSSearchTool performs regular expression content search across files in a workspace or path.
type FSSearchTool struct{}

// NewFSSearchTool constructs the built-in fs_search tool.
func NewFSSearchTool() *FSSearchTool { return &FSSearchTool{} }

type fsSearchArgs struct {
	Pattern    string `json:"pattern"`
	Path       string `json:"path,omitempty"`
	Glob       string `json:"glob,omitempty"`
	MaxResults int    `json:"max_results,omitempty"`
}

func (t *FSSearchTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_search",
		Description: "Search files using a regular expression pattern across workspace roots or a specific path, with optional filename glob filtering.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"pattern": {"type": "string", "description": "Go regular expression pattern to match file contents."},
				"path": {"type": "string", "description": "Optional file or directory to search; defaults to all workspace roots."},
				"glob": {"type": "string", "description": "Optional filename glob filter (e.g. '*.go', '*.md')."},
				"max_results": {"type": "integer", "description": "Maximum number of matching lines to return (default 50, max 500)."}
			},
			"required": ["pattern"]
		}`),
	}
}

func (t *FSSearchTool) AllowedInChat() bool { return false }

func (t *FSSearchTool) EvaluateRisk(_ context.Context, _ sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsSearchArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("fs_search: invalid arguments: %w", err)
	}
	if args.Pattern == "" {
		return "", nil, errors.New("fs_search: pattern must not be empty")
	}
	if _, err := regexp.Compile(args.Pattern); err != nil {
		return "", nil, fmt.Errorf("fs_search: invalid regex %q: %w", args.Pattern, err)
	}
	summary := mustMarshalJSON(map[string]any{
		"pattern": args.Pattern,
		"path":    args.Path,
		"glob":    args.Glob,
	})
	return sdk.RiskL1Auto, summary, nil
}

func (t *FSSearchTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsSearchArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("fs_search", fmt.Errorf("fs_search: invalid arguments: %w", err))
	}
	if args.Pattern == "" {
		return toolErrResult("fs_search", errors.New("fs_search: pattern must not be empty"))
	}
	re, err := regexp.Compile(args.Pattern)
	if err != nil {
		return toolErrResult("fs_search", fmt.Errorf("fs_search: invalid regex %q: %w", args.Pattern, err))
	}

	maxResults := args.MaxResults
	if maxResults <= 0 {
		maxResults = defaultSearchMaxResult
	}
	if maxResults > maxSearchResultLimit {
		maxResults = maxSearchResultLimit
	}

	var roots []string
	if strings.TrimSpace(args.Path) != "" {
		_, canon, rerr := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
		if rerr != nil {
			return toolErrResult("fs_search", fmt.Errorf("fs_search: %w", rerr))
		}
		roots = []string{canon}
	} else if execCtx.Workspace != nil && len(execCtx.Workspace.Paths) > 0 {
		seen := make(map[string]struct{}, len(execCtx.Workspace.Paths))
		for _, wp := range execCtx.Workspace.Paths {
			canon, cerr := workspace.CanonicalizePath(wp.Path)
			if cerr != nil {
				continue
			}
			if _, ok := seen[canon]; ok {
				continue
			}
			seen[canon] = struct{}{}
			roots = append(roots, canon)
		}
	}
	if len(roots) == 0 {
		return toolErrResult("fs_search", errors.New("fs_search: path is required when no workspace root is configured"))
	}

	var matches []string
	truncated := false
	errStop := errors.New("stop search")

	for _, root := range roots {
		if truncated {
			break
		}
		walkErr := filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if werr != nil {
				return nil
			}
			name := d.Name()
			if d.IsDir() {
				if p != root && isIgnoredFSName(name) {
					return filepath.SkipDir
				}
				return nil
			}
			if isIgnoredFSName(name) {
				return nil
			}
			// Skip non-regular files (symlinks, sockets, devices).
			if !d.Type().IsRegular() {
				return nil
			}

			if args.Glob != "" {
				matched, merr := matchSearchGlob(args.Glob, root, p)
				if merr != nil {
					return merr
				}
				if !matched {
					return nil
				}
			}

			info, ierr := d.Info()
			if ierr != nil || info.Size() > maxSearchFileBytes {
				return nil
			}

			found, more, serr := searchFile(ctx, p, re, maxResults-len(matches))
			if serr != nil {
				if errors.Is(serr, context.Canceled) || errors.Is(serr, context.DeadlineExceeded) {
					return serr
				}
				return nil
			}
			matches = append(matches, found...)
			if len(matches) >= maxResults && more {
				truncated = true
				return errStop
			}
			return nil
		})
		if walkErr != nil && !errors.Is(walkErr, errStop) {
			return toolErrResult("fs_search", fmt.Errorf("fs_search: %w", walkErr))
		}
	}

	if len(matches) == 0 {
		return sdk.ToolResult{
			ToolName: "fs_search",
			Content:  "No matches found.",
		}, nil
	}

	var b strings.Builder
	for _, m := range matches {
		b.WriteString(m)
		b.WriteByte('\n')
	}
	if truncated {
		fmt.Fprintf(&b, "... [truncated at max_results=%d]\n", maxResults)
	}

	return sdk.ToolResult{
		ToolName: "fs_search",
		Content:  b.String(),
	}, nil
}

func matchSearchGlob(pattern, root, fullPath string) (bool, error) {
	if strings.Contains(pattern, "/") {
		rel, err := filepath.Rel(root, fullPath)
		if err == nil {
			matched, merr := filepath.Match(pattern, filepath.ToSlash(rel))
			if merr != nil || matched {
				return matched, merr
			}
		}
	}
	return filepath.Match(pattern, filepath.Base(fullPath))
}

func searchFile(ctx context.Context, path string, re *regexp.Regexp, limit int) (results []string, hasMore bool, err error) {
	if limit <= 0 {
		return nil, true, nil
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, false, err
	}
	defer func() { _ = f.Close() }()

	// Quick binary check on the first 512 bytes.
	var probe [512]byte
	n, rerr := f.Read(probe[:])
	if rerr != nil && !errors.Is(rerr, io.EOF) {
		return nil, false, rerr
	}
	if bytes.IndexByte(probe[:n], 0) >= 0 {
		return nil, false, nil
	}

	reader := bufio.NewReaderSize(io.MultiReader(bytes.NewReader(probe[:n]), f), 32*1024)
	lineNum := 0
	for {
		if err := ctx.Err(); err != nil {
			return results, false, err
		}
		line, lerr := reader.ReadString('\n')
		if lerr != nil && !errors.Is(lerr, io.EOF) {
			return results, false, lerr
		}
		if line == "" && errors.Is(lerr, io.EOF) {
			break
		}
		lineNum++
		trimmed := strings.TrimRight(line, "\r\n")
		if re.MatchString(trimmed) {
			if len(results) >= limit {
				return results, true, nil
			}
			preview := trimmed
			if runes := []rune(preview); len(runes) > maxSearchLinePreviewRunes {
				preview = string(runes[:maxSearchLinePreviewRunes]) + "… [line truncated]"
			}
			results = append(results, fmt.Sprintf("%s:%d: %s", path, lineNum, preview))
		}
		if errors.Is(lerr, io.EOF) {
			break
		}
	}
	return results, false, nil
}

// ---------------------------------------------------------------------------
// 4. fs_write
// ---------------------------------------------------------------------------

// FSWriteTool creates or overwrites files with workspace scope risk escalation,
// Unified Diff preview generation, and hard protection for AGENTS.md/MEMORY.md.
type FSWriteTool struct {
	owlDataDir string
}

// NewFSWriteTool constructs the built-in fs_write tool.
func NewFSWriteTool(owlDataDir string) *FSWriteTool {
	return &FSWriteTool{owlDataDir: owlDataDir}
}

type fsWriteArgs struct {
	Path    string `json:"path"`
	Content string `json:"content"`
}

// FSWriteSummary is serialized into approval summary_json for fs_write calls.
type FSWriteSummary struct {
	Path         string              `json:"path"`
	Scope        workspace.PathScope `json:"scope"`
	IsNewFile    bool                `json:"is_new_file"`
	AddedLines   int                 `json:"added_lines"`
	RemovedLines int                 `json:"removed_lines"`
	Diff         string              `json:"diff"`
}

func (t *FSWriteTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_write",
		Description: "Create or overwrite a file with full content. Automatically previews Unified Diff for approval. Protected memory files (AGENTS.md / MEMORY.md) cannot be written directly.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Target file path (relative to workspace primary root or absolute)."},
				"content": {"type": "string", "description": "Complete text content to write to the file."}
			},
			"required": ["path", "content"]
		}`),
	}
}

func (t *FSWriteTool) AllowedInChat() bool { return false }

func (t *FSWriteTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsWriteArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("fs_write: invalid arguments: %w", err)
	}
	scope, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return "", nil, fmt.Errorf("fs_write: %w", err)
	}
	if err := checkProtectedFile(execCtx.Workspace, args.Path, canon, t.owlDataDir); err != nil {
		return "", nil, err
	}

	var before string
	isNew := true
	if info, serr := os.Stat(canon); serr == nil {
		if info.IsDir() {
			return "", nil, fmt.Errorf("fs_write: target %s is a directory", canon)
		}
		isNew = false
		data, rerr := os.ReadFile(canon)
		if rerr != nil {
			return "", nil, fmt.Errorf("fs_write: read existing file %s: %w", canon, rerr)
		}
		before = string(data)
	} else if !errors.Is(serr, os.ErrNotExist) {
		return "", nil, fmt.Errorf("fs_write: stat %s: %w", canon, serr)
	}

	diffText, added, removed := UnifiedDiff(canon, before, args.Content)
	summary := FSWriteSummary{
		Path:         canon,
		Scope:        scope,
		IsNewFile:    isNew,
		AddedLines:   added,
		RemovedLines: removed,
		Diff:         capDiffForSummary(diffText),
	}
	return riskFromScope(scope), mustMarshalJSON(summary), nil
}

func (t *FSWriteTool) Execute(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsWriteArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("fs_write", fmt.Errorf("fs_write: invalid arguments: %w", err))
	}
	_, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return toolErrResult("fs_write", fmt.Errorf("fs_write: %w", err))
	}
	if err := checkProtectedFile(execCtx.Workspace, args.Path, canon, t.owlDataDir); err != nil {
		return toolErrResult("fs_write", err)
	}

	perm := os.FileMode(0o644)
	if info, serr := os.Stat(canon); serr == nil {
		if info.IsDir() {
			return toolErrResult("fs_write", fmt.Errorf("fs_write: target %s is a directory", canon))
		}
		perm = info.Mode().Perm()
	} else if !errors.Is(serr, os.ErrNotExist) {
		return toolErrResult("fs_write", fmt.Errorf("fs_write: stat %s: %w", canon, serr))
	}

	if err := writeFileAtomic(canon, []byte(args.Content), perm); err != nil {
		return toolErrResult("fs_write", fmt.Errorf("fs_write: %w", err))
	}

	return sdk.ToolResult{
		ToolName: "fs_write",
		Content:  fmt.Sprintf("Wrote %d bytes to %s", len(args.Content), canon),
	}, nil
}

// ---------------------------------------------------------------------------
// 5. fs_edit
// ---------------------------------------------------------------------------

// FSEditTool applies exact text replacements with Unified Diff preview and protected memory guards.
type FSEditTool struct {
	owlDataDir string
}

// NewFSEditTool constructs the built-in fs_edit tool.
func NewFSEditTool(owlDataDir string) *FSEditTool {
	return &FSEditTool{owlDataDir: owlDataDir}
}

type fsEditArgs struct {
	Path       string `json:"path"`
	OldText    string `json:"old_text"`
	NewText    string `json:"new_text"`
	ReplaceAll bool   `json:"replace_all,omitempty"`
}

// FSEditSummary is serialized into approval summary_json for fs_edit calls.
type FSEditSummary struct {
	Path         string              `json:"path"`
	Scope        workspace.PathScope `json:"scope"`
	Replacements int                 `json:"replacements"`
	AddedLines   int                 `json:"added_lines"`
	RemovedLines int                 `json:"removed_lines"`
	Diff         string              `json:"diff"`
}

func (t *FSEditTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_edit",
		Description: "Edit an existing file by replacing old_text with new_text (requires a unique match unless replace_all is true). Protected memory files (AGENTS.md / MEMORY.md) cannot be edited directly.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Target file path."},
				"old_text": {"type": "string", "description": "Exact text substring to replace."},
				"new_text": {"type": "string", "description": "Replacement text."},
				"replace_all": {"type": "boolean", "description": "If true, replace all occurrences instead of requiring a single unique match."}
			},
			"required": ["path", "old_text", "new_text"]
		}`),
	}
}

func (t *FSEditTool) AllowedInChat() bool { return false }

func computeEdit(canon string, args fsEditArgs) (before, after string, replacements int, perm os.FileMode, err error) {
	if args.OldText == "" {
		return "", "", 0, 0, errors.New("fs_edit: old_text must not be empty")
	}
	info, err := os.Stat(canon)
	if err != nil {
		return "", "", 0, 0, fmt.Errorf("fs_edit: stat %s: %w", canon, err)
	}
	if info.IsDir() {
		return "", "", 0, 0, fmt.Errorf("fs_edit: %s is a directory", canon)
	}
	raw, err := os.ReadFile(canon)
	if err != nil {
		return "", "", 0, 0, fmt.Errorf("fs_edit: read %s: %w", canon, err)
	}
	before = string(raw)
	count := strings.Count(before, args.OldText)
	if count == 0 {
		return "", "", 0, 0, fmt.Errorf("fs_edit: old_text not found in %s", canon)
	}
	if !args.ReplaceAll && count > 1 {
		return "", "", 0, 0, fmt.Errorf("fs_edit: old_text matched %d times in %s; provide more surrounding context or set replace_all=true", count, canon)
	}
	if args.ReplaceAll {
		after = strings.ReplaceAll(before, args.OldText, args.NewText)
		replacements = count
	} else {
		after = strings.Replace(before, args.OldText, args.NewText, 1)
		replacements = 1
	}
	return before, after, replacements, info.Mode().Perm(), nil
}

func (t *FSEditTool) EvaluateRisk(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsEditArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("fs_edit: invalid arguments: %w", err)
	}
	scope, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return "", nil, fmt.Errorf("fs_edit: %w", err)
	}
	if err := checkProtectedFile(execCtx.Workspace, args.Path, canon, t.owlDataDir); err != nil {
		return "", nil, err
	}

	before, after, replacements, _, err := computeEdit(canon, args)
	if err != nil {
		return "", nil, err
	}

	diffText, added, removed := UnifiedDiff(canon, before, after)
	summary := FSEditSummary{
		Path:         canon,
		Scope:        scope,
		Replacements: replacements,
		AddedLines:   added,
		RemovedLines: removed,
		Diff:         capDiffForSummary(diffText),
	}
	return riskFromScope(scope), mustMarshalJSON(summary), nil
}

func (t *FSEditTool) Execute(_ context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsEditArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("fs_edit", fmt.Errorf("fs_edit: invalid arguments: %w", err))
	}
	_, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, args.Path)
	if err != nil {
		return toolErrResult("fs_edit", fmt.Errorf("fs_edit: %w", err))
	}
	if err := checkProtectedFile(execCtx.Workspace, args.Path, canon, t.owlDataDir); err != nil {
		return toolErrResult("fs_edit", err)
	}

	_, after, replacements, perm, err := computeEdit(canon, args)
	if err != nil {
		return toolErrResult("fs_edit", err)
	}

	if err := writeFileAtomic(canon, []byte(after), perm); err != nil {
		return toolErrResult("fs_edit", fmt.Errorf("fs_edit: %w", err))
	}

	return sdk.ToolResult{
		ToolName: "fs_edit",
		Content:  fmt.Sprintf("Applied %d replacement(s) in %s", replacements, canon),
	}, nil
}

// ---------------------------------------------------------------------------
// 6. fs_delete
// ---------------------------------------------------------------------------

// FSDeleteTool deletes a file or directory. Always classified as L3 (RiskL3Always)
// and strictly refuses to delete protected memory files or directories containing them.
type FSDeleteTool struct {
	owlDataDir string
}

// NewFSDeleteTool constructs the built-in fs_delete tool.
func NewFSDeleteTool(owlDataDir string) *FSDeleteTool {
	return &FSDeleteTool{owlDataDir: owlDataDir}
}

type fsDeleteArgs struct {
	Path string `json:"path"`
}

// FSDeleteSummary is serialized into approval summary_json for fs_delete calls.
type FSDeleteSummary struct {
	Path          string              `json:"path"`
	Scope         workspace.PathScope `json:"scope"`
	IsDir         bool                `json:"is_dir"`
	AffectedFiles int                 `json:"affected_files"`
}

func (t *FSDeleteTool) Schema() sdk.ToolSchema {
	return sdk.ToolSchema{
		Name:        "fs_delete",
		Description: "Delete a file or directory. Always requires explicit L3 approval. Protected memory files (AGENTS.md / MEMORY.md) cannot be deleted.",
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Path of the file or directory to delete."}
			},
			"required": ["path"]
		}`),
	}
}

func (t *FSDeleteTool) AllowedInChat() bool { return false }

func (t *FSDeleteTool) inspectDeleteTarget(ctx context.Context, execCtx sdk.ToolExecContext, rawPath string) (workspace.PathScope, string, bool, int, error) {
	scope, canon, err := workspace.ResolveWorkspaceScope(execCtx.Workspace, rawPath)
	if err != nil {
		return workspace.ScopeOutside, "", false, 0, fmt.Errorf("fs_delete: %w", err)
	}
	if canon == string(filepath.Separator) {
		return workspace.ScopeOutside, "", false, 0, errors.New("fs_delete: refusing to delete filesystem root")
	}
	if err := checkProtectedFile(execCtx.Workspace, rawPath, canon, t.owlDataDir); err != nil {
		return workspace.ScopeOutside, "", false, 0, err
	}
	if isProtectedMemoryDir(canon, t.owlDataDir) {
		return workspace.ScopeOutside, "", false, 0, fmt.Errorf("%w: %s", sdk.ErrProtectedMemoryFile, canon)
	}

	info, err := os.Lstat(canon)
	if err != nil {
		return workspace.ScopeOutside, "", false, 0, fmt.Errorf("fs_delete: stat %s: %w", canon, err)
	}
	if !info.IsDir() {
		return scope, canon, false, 1, nil
	}

	// Count affected files inside directory and ensure no descendant is a protected memory file.
	affected := 0
	walkErr := filepath.WalkDir(canon, func(p string, d fs.DirEntry, werr error) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if werr != nil {
			return werr
		}
		if workspace.IsProtectedMemoryPath(p, t.owlDataDir) || isProtectedMemoryDir(p, t.owlDataDir) {
			return fmt.Errorf("%w: %s", sdk.ErrProtectedMemoryFile, p)
		}
		if !d.IsDir() {
			affected++
		}
		return nil
	})
	if walkErr != nil {
		return workspace.ScopeOutside, "", true, 0, walkErr
	}
	return scope, canon, true, affected, nil
}

func (t *FSDeleteTool) EvaluateRisk(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.RiskLevel, json.RawMessage, error) {
	var args fsDeleteArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return "", nil, fmt.Errorf("fs_delete: invalid arguments: %w", err)
	}
	scope, canon, isDir, affected, err := t.inspectDeleteTarget(ctx, execCtx, args.Path)
	if err != nil {
		return "", nil, err
	}
	summary := FSDeleteSummary{
		Path:          canon,
		Scope:         scope,
		IsDir:         isDir,
		AffectedFiles: affected,
	}
	return sdk.RiskL3Always, mustMarshalJSON(summary), nil
}

func (t *FSDeleteTool) Execute(ctx context.Context, execCtx sdk.ToolExecContext, rawArgs json.RawMessage) (sdk.ToolResult, error) {
	var args fsDeleteArgs
	if err := json.Unmarshal(rawArgs, &args); err != nil {
		return toolErrResult("fs_delete", fmt.Errorf("fs_delete: invalid arguments: %w", err))
	}
	_, canon, isDir, affected, err := t.inspectDeleteTarget(ctx, execCtx, args.Path)
	if err != nil {
		return toolErrResult("fs_delete", err)
	}

	if err := os.RemoveAll(canon); err != nil {
		return toolErrResult("fs_delete", fmt.Errorf("fs_delete: remove %s: %w", canon, err))
	}

	if isDir {
		return sdk.ToolResult{
			ToolName: "fs_delete",
			Content:  fmt.Sprintf("Deleted directory %s (%d file(s))", canon, affected),
		}, nil
	}
	return sdk.ToolResult{
		ToolName: "fs_delete",
		Content:  fmt.Sprintf("Deleted file %s", canon),
	}, nil
}
