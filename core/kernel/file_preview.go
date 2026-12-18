package kernel

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	maxFilePreviewBytes = 256 * 1024
	maxPreviewWalkFiles = 4000
	maxPreviewWalkDepth = 7
)

var (
	reHashLineRange  = regexp.MustCompile(`#L(\d+)(?:-L?(\d+))?$`)
	reColonLineRange = regexp.MustCompile(`:(\d+)(?:-(\d+))?$`)
)

// ErrPreviewOutsideWorkspace is returned when a preview target falls outside configured workspaces.
var ErrPreviewOutsideWorkspace = errors.New("workspace: file is outside configured workspaces")

// FilePreviewResult returns syntax-ready metadata and text content for a workspace file preview.
type FilePreviewResult struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path,omitempty"`
	Name         string `json:"name"`
	Ext          string `json:"ext"`
	Language     string `json:"language"`
	Content      string `json:"content"`
	TotalLines   int    `json:"total_lines"`
	SizeBytes    int64  `json:"size_bytes"`
	Truncated    bool   `json:"truncated,omitempty"`
	IsBinary     bool   `json:"is_binary,omitempty"`
	StartLine    int    `json:"start_line,omitempty"`
	EndLine      int    `json:"end_line,omitempty"`
}

func parsePreviewPathAndLines(raw string) (cleanPath string, startLine, endLine int) {
	s := strings.TrimSpace(raw)
	if s == "" {
		return "", 0, 0
	}
	if m := reHashLineRange.FindStringSubmatch(s); len(m) >= 2 {
		if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
			startLine = n
		}
		if len(m) >= 3 && m[2] != "" {
			if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
				endLine = n
			}
		}
		s = strings.TrimSpace(s[:len(s)-len(m[0])])
	} else if m := reColonLineRange.FindStringSubmatch(s); len(m) >= 2 {
		// Avoid stripping Windows drive colon like C:\foo
		prefix := s[:len(s)-len(m[0])]
		if len(prefix) > 1 {
			if n, err := strconv.Atoi(m[1]); err == nil && n > 0 {
				startLine = n
			}
			if len(m) >= 3 && m[2] != "" {
				if n, err := strconv.Atoi(m[2]); err == nil && n > 0 {
					endLine = n
				}
			}
			s = strings.TrimSpace(prefix)
		}
	}
	if strings.HasPrefix(s, "file://") {
		if u, err := url.Parse(s); err == nil && u.Path != "" {
			if unescaped, uerr := url.PathUnescape(u.Path); uerr == nil {
				s = unescaped
			} else {
				s = u.Path
			}
			if len(s) >= 3 && s[0] == '/' && s[2] == ':' {
				s = s[1:]
			}
		}
	}
	return s, startLine, endLine
}

func (s *WorkspaceService) collectPreviewRoots(ctx context.Context, sessionID, workspaceID string) (primary []string, secondary []string) {
	seen := make(map[string]struct{})
	addRoot := func(dst *[]string, raw string) {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			return
		}
		canon, err := workspace.CanonicalizePath(trimmed)
		if err != nil {
			return
		}
		if _, ok := seen[canon]; ok {
			return
		}
		seen[canon] = struct{}{}
		*dst = append(*dst, canon)
	}

	activeWsID := strings.TrimSpace(workspaceID)
	if activeWsID == "" && strings.TrimSpace(sessionID) != "" && s.k.Sessions != nil {
		if sess, err := s.k.Sessions.GetSession(ctx, strings.TrimSpace(sessionID)); err == nil && sess != nil {
			activeWsID = strings.TrimSpace(sess.WorkspaceID)
		}
	}
	if activeWsID != "" && s.k.Workspaces != nil {
		if ws, err := s.k.Workspaces.Get(ctx, activeWsID); err == nil && ws != nil {
			for _, wp := range ws.Paths {
				addRoot(&primary, wp.Path)
			}
		}
	}
	if s.k.Workspaces != nil {
		if all, err := s.k.Workspaces.List(ctx); err == nil {
			for _, ws := range all {
				for _, wp := range ws.Paths {
					addRoot(&secondary, wp.Path)
				}
			}
		}
	}
	if strings.TrimSpace(s.k.DataDir) != "" {
		addRoot(&secondary, s.k.DataDir)
	}
	return primary, secondary
}

func shouldSkipPreviewWalkDir(name string) bool {
	switch name {
	case ".git", "node_modules", "dist", "build", "bin", ".next", ".turbo", "vendor", "__pycache__", ".venv", "target", ".cache":
		return true
	default:
		return false
	}
}

func findRelativeFileInRoots(roots []string, relQuery string) (resolved string, matchedRoot string) {
	cleaned := filepath.Clean(strings.TrimPrefix(relQuery, "./"))
	if cleaned == "" || cleaned == "." || strings.HasPrefix(cleaned, "..") {
		return "", ""
	}
	// Pass 1: direct join against each root
	for _, root := range roots {
		candidate := filepath.Join(root, cleaned)
		canon, err := workspace.CanonicalizePath(candidate)
		if err != nil || !workspace.IsWithinDir(canon, root) {
			continue
		}
		if info, statErr := os.Stat(canon); statErr == nil && !info.IsDir() {
			return canon, root
		}
	}

	// Pass 2: bounded walk matching relative suffix or basename (for inline chips like `useOwlStore.ts`)
	querySlash := filepath.ToSlash(cleaned)
	queryBase := filepath.Base(cleaned)
	var suffixMatch, suffixRoot string
	var baseMatch, baseRoot string
	visited := 0

	for _, root := range roots {
		rootDepth := strings.Count(filepath.ToSlash(root), "/")
		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, err error) error {
			if err != nil {
				return nil
			}
			visited++
			if visited > maxPreviewWalkFiles {
				return fs.SkipAll
			}
			if d.IsDir() {
				if p != root {
					if shouldSkipPreviewWalkDir(d.Name()) {
						return fs.SkipDir
					}
					depth := strings.Count(filepath.ToSlash(p), "/") - rootDepth
					if depth > maxPreviewWalkDepth {
						return fs.SkipDir
					}
				}
				return nil
			}
			rel, rerr := filepath.Rel(root, p)
			if rerr != nil {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			if relSlash == querySlash || strings.HasSuffix(relSlash, "/"+querySlash) {
				if canon, cerr := workspace.CanonicalizePath(p); cerr == nil && workspace.IsWithinDir(canon, root) {
					suffixMatch = canon
					suffixRoot = root
					return fs.SkipAll
				}
			}
			if baseMatch == "" && d.Name() == queryBase {
				if canon, cerr := workspace.CanonicalizePath(p); cerr == nil && workspace.IsWithinDir(canon, root) {
					baseMatch = canon
					baseRoot = root
				}
			}
			return nil
		})
		if suffixMatch != "" {
			return suffixMatch, suffixRoot
		}
	}
	if baseMatch != "" {
		return baseMatch, baseRoot
	}
	return "", ""
}

func (s *WorkspaceService) resolvePreviewTarget(ctx context.Context, rawPath, sessionID, workspaceID string) (resolved, matchedRoot string, startLine, endLine int, err error) {
	cleanPath, startLine, endLine := parsePreviewPathAndLines(rawPath)
	if cleanPath == "" {
		return "", "", 0, 0, errors.New("workspace: file path must not be empty")
	}

	primary, secondary := s.collectPreviewRoots(ctx, sessionID, workspaceID)
	allRoots := make([]string, 0, len(primary)+len(secondary))
	allRoots = append(allRoots, primary...)
	allRoots = append(allRoots, secondary...)

	if filepath.IsAbs(cleanPath) || strings.HasPrefix(cleanPath, "~/") {
		canon, cerr := workspace.CanonicalizePath(cleanPath)
		if cerr != nil {
			return "", "", 0, 0, cerr
		}
		info, statErr := os.Stat(canon)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return "", "", 0, 0, fmt.Errorf("%w: %s", sdk.ErrNotFound, cleanPath)
			}
			return "", "", 0, 0, statErr
		}
		if info.IsDir() {
			return "", "", 0, 0, fmt.Errorf("workspace: path is a directory, not a file: %s", cleanPath)
		}
		for _, root := range allRoots {
			if workspace.IsWithinDir(canon, root) {
				return canon, root, startLine, endLine, nil
			}
		}
		return "", "", 0, 0, ErrPreviewOutsideWorkspace
	}

	// Relative path: search primary workspace roots first, then secondary workspaces.
	if p, r := findRelativeFileInRoots(primary, cleanPath); p != "" {
		return p, r, startLine, endLine, nil
	}
	if p, r := findRelativeFileInRoots(secondary, cleanPath); p != "" {
		return p, r, startLine, endLine, nil
	}
	return "", "", 0, 0, fmt.Errorf("%w: %s", sdk.ErrNotFound, cleanPath)
}

func detectPreviewLanguage(name string) string {
	lower := strings.ToLower(strings.TrimSpace(name))
	switch lower {
	case "makefile", "gnumakefile":
		return "makefile"
	case "dockerfile":
		return "dockerfile"
	case "go.mod", "go.sum":
		return "go"
	}
	switch strings.ToLower(filepath.Ext(lower)) {
	case ".go":
		return "go"
	case ".ts", ".mts", ".cts":
		return "typescript"
	case ".tsx":
		return "tsx"
	case ".js", ".mjs", ".cjs":
		return "javascript"
	case ".jsx":
		return "jsx"
	case ".json", ".jsonc":
		return "json"
	case ".md", ".mdx", ".markdown":
		return "markdown"
	case ".sql":
		return "sql"
	case ".yaml", ".yml":
		return "yaml"
	case ".toml":
		return "toml"
	case ".sh", ".bash", ".zsh":
		return "shell"
	case ".ps1":
		return "powershell"
	case ".css", ".scss", ".less":
		return "css"
	case ".html", ".htm", ".svg":
		return "html"
	case ".xml":
		return "xml"
	case ".py":
		return "python"
	case ".rs":
		return "rust"
	case ".java":
		return "java"
	case ".c", ".h":
		return "c"
	case ".cc", ".cpp", ".cxx", ".hpp":
		return "cpp"
	case ".rb":
		return "ruby"
	case ".php":
		return "php"
	case ".env", ".ini", ".conf":
		return "ini"
	default:
		return "text"
	}
}

func trimTrailingIncompleteUTF8(b []byte) []byte {
	for i := 0; i < 4 && len(b) > 0; i++ {
		if utf8.Valid(b) {
			return b
		}
		b = b[:len(b)-1]
	}
	return b
}

// PreviewFile safely resolves and reads a file within configured workspaces for inline preview in the UI.
func (s *WorkspaceService) PreviewFile(ctx context.Context, rawPath, sessionID, workspaceID string) (*FilePreviewResult, error) {
	ctx = defaultCtx(ctx)
	resolved, matchedRoot, startLine, endLine, err := s.resolvePreviewTarget(ctx, rawPath, sessionID, workspaceID)
	if err != nil {
		return nil, err
	}

	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}

	f, err := os.Open(resolved)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()

	buf, err := io.ReadAll(io.LimitReader(f, maxFilePreviewBytes+1))
	if err != nil {
		return nil, err
	}
	truncated := len(buf) > maxFilePreviewBytes
	if truncated {
		buf = buf[:maxFilePreviewBytes]
		buf = trimTrailingIncompleteUTF8(buf)
	}

	sample := buf
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	isBinary := bytes.IndexByte(sample, 0) >= 0 || (len(sample) > 0 && !utf8.Valid(sample))

	relPath := ""
	if matchedRoot != "" {
		if rel, rerr := filepath.Rel(matchedRoot, resolved); rerr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}

	name := filepath.Base(resolved)
	ext := strings.ToLower(filepath.Ext(name))
	res := &FilePreviewResult{
		Path:         resolved,
		RelativePath: relPath,
		Name:         name,
		Ext:          ext,
		Language:     detectPreviewLanguage(name),
		SizeBytes:    info.Size(),
		Truncated:    truncated,
		IsBinary:     isBinary,
		StartLine:    startLine,
		EndLine:      endLine,
	}
	if !isBinary {
		content := strings.ReplaceAll(string(buf), "\r\n", "\n")
		res.Content = content
		if content == "" {
			res.TotalLines = 0
		} else {
			res.TotalLines = strings.Count(content, "\n") + 1
		}
	}
	return res, nil
}

// RevealFile opens the host OS file manager focused on the resolved workspace file.
func (s *WorkspaceService) RevealFile(ctx context.Context, rawPath, sessionID, workspaceID string) (string, error) {
	ctx = defaultCtx(ctx)
	resolved, _, _, _, err := s.resolvePreviewTarget(ctx, rawPath, sessionID, workspaceID)
	if err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		cmd = exec.Command("open", "-R", resolved)
	case "windows":
		cmd = exec.Command("explorer", "/select,"+resolved)
	default:
		cmd = exec.Command("xdg-open", filepath.Dir(resolved))
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("reveal file: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return resolved, nil
}

// WorkspaceFileEntry describes a file or directory inside a workspace returned for `@` autocomplete.
type WorkspaceFileEntry struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	IsDir        bool   `json:"is_dir"`
	RootName     string `json:"root_name,omitempty"`
}

// SearchFiles walks the mounted roots of workspaceID and returns files/folders matching query
// for fast `@` mention autocomplete in the chat composer.
func (s *WorkspaceService) SearchFiles(ctx context.Context, workspaceID, query string, limit int) ([]WorkspaceFileEntry, error) {
	ctx = defaultCtx(ctx)
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" {
		return []WorkspaceFileEntry{}, nil
	}
	if s.k.Workspaces == nil {
		return []WorkspaceFileEntry{}, nil
	}
	ws, err := s.k.Workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, err
	}
	if len(ws.Paths) == 0 {
		return []WorkspaceFileEntry{}, nil
	}

	if limit <= 0 {
		limit = 30
	}
	if limit > 100 {
		limit = 100
	}

	q := strings.ToLower(strings.TrimSpace(query))
	multiRoot := len(ws.Paths) > 1

	type scoredEntry struct {
		entry WorkspaceFileEntry
		score int
		depth int
	}

	candidates := make([]scoredEntry, 0, 64)
	visited := 0

	for _, wp := range ws.Paths {
		root, cerr := workspace.CanonicalizePath(wp.Path)
		if cerr != nil {
			continue
		}
		rootName := filepath.Base(root)
		rootDepth := strings.Count(filepath.ToSlash(root), "/")

		_ = filepath.WalkDir(root, func(p string, d fs.DirEntry, werr error) error {
			if werr != nil {
				return nil
			}
			if p == root {
				return nil
			}
			visited++
			if visited > maxPreviewWalkFiles {
				return fs.SkipAll
			}

			name := d.Name()
			if d.IsDir() {
				if shouldSkipPreviewWalkDir(name) {
					return fs.SkipDir
				}
				depth := strings.Count(filepath.ToSlash(p), "/") - rootDepth
				if depth > maxPreviewWalkDepth {
					return fs.SkipDir
				}
			}

			rel, rerr := filepath.Rel(root, p)
			if rerr != nil || strings.HasPrefix(rel, "..") {
				return nil
			}
			relSlash := filepath.ToSlash(rel)
			displayRel := relSlash
			if multiRoot {
				displayRel = rootName + "/" + relSlash
			}
			depth := strings.Count(relSlash, "/")

			score := 0
			if q == "" {
				// Empty query: prefer shallower files and directories first.
				score = 100 - depth*10
				if d.IsDir() {
					score -= 2
				}
			} else {
				lowerName := strings.ToLower(name)
				lowerRel := strings.ToLower(displayRel)
				switch {
				case lowerName == q:
					score = 500
				case strings.HasPrefix(lowerName, q):
					score = 400 - depth*2
				case strings.Contains(lowerName, q):
					score = 300 - depth*2
				case strings.Contains(lowerRel, q):
					score = 200 - depth*2
				default:
					return nil
				}
				if d.IsDir() {
					score -= 5
				}
			}

			candidates = append(candidates, scoredEntry{
				entry: WorkspaceFileEntry{
					Path:         p,
					RelativePath: displayRel,
					Name:         name,
					IsDir:        d.IsDir(),
					RootName:     rootName,
				},
				score: score,
				depth: depth,
			})
			return nil
		})
	}

	sort.Slice(candidates, func(i, j int) bool {
		if candidates[i].score != candidates[j].score {
			return candidates[i].score > candidates[j].score
		}
		if candidates[i].depth != candidates[j].depth {
			return candidates[i].depth < candidates[j].depth
		}
		if candidates[i].entry.IsDir != candidates[j].entry.IsDir {
			return !candidates[i].entry.IsDir
		}
		return candidates[i].entry.RelativePath < candidates[j].entry.RelativePath
	})

	if len(candidates) > limit {
		candidates = candidates[:limit]
	}
	out := make([]WorkspaceFileEntry, 0, len(candidates))
	for _, c := range candidates {
		out = append(out, c.entry)
	}
	return out, nil
}
