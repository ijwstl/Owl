package kernel

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"mime"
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

	"github.com/owl-agent/owl/core/plugin"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

const (
	maxFilePreviewBytes = 256 * 1024
	maxPluginFileBytes  = 10 * 1024 * 1024
	maxPreviewWalkFiles = 4000
	maxPreviewWalkDepth = 7
)

var (
	reHashLineRange  = regexp.MustCompile(`#L(\d+)(?:-L?(\d+))?$`)
	reColonLineRange = regexp.MustCompile(`:(\d+)(?:-(\d+))?$`)
)

// ErrPreviewOutsideWorkspace is returned when a preview target falls outside configured workspaces.
var ErrPreviewOutsideWorkspace = errors.New("workspace: file is outside configured workspaces")

// FilePreviewResult returns syntax-ready metadata and text content (or media classification)
// for a workspace file preview.
type FilePreviewResult struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path,omitempty"`
	Name         string `json:"name"`
	Ext          string `json:"ext"`
	Language     string `json:"language"`
	MediaKind    string `json:"media_kind,omitempty"` // "text" | "image" | "video" | "binary"
	MIMEType     string `json:"mime_type,omitempty"`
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

func findRelativeDirInRoots(roots []string, relQuery string) (resolved string, matchedRoot string) {
	cleaned := filepath.Clean(strings.TrimPrefix(relQuery, "./"))
	if cleaned == "" || strings.HasPrefix(cleaned, "..") {
		return "", ""
	}
	for _, root := range roots {
		candidate := root
		if cleaned != "." {
			candidate = filepath.Join(root, cleaned)
		}
		canon, err := workspace.CanonicalizePath(candidate)
		if err != nil || !workspace.IsWithinDir(canon, root) {
			continue
		}
		if info, statErr := os.Stat(canon); statErr == nil && info.IsDir() {
			return canon, root
		}
	}
	return "", ""
}

func (s *WorkspaceService) resolvePreviewTarget(ctx context.Context, rawPath, sessionID, workspaceID string) (resolved, matchedRoot string, startLine, endLine int, err error) {
	resolved, matchedRoot, startLine, endLine, _, err = s.resolvePreviewTargetWithOptions(ctx, rawPath, sessionID, workspaceID, false)
	return resolved, matchedRoot, startLine, endLine, err
}

func (s *WorkspaceService) resolvePreviewTargetWithOptions(ctx context.Context, rawPath, sessionID, workspaceID string, allowDir bool) (resolved, matchedRoot string, startLine, endLine int, isDir bool, err error) {
	cleanPath, startLine, endLine := parsePreviewPathAndLines(rawPath)
	if cleanPath == "" {
		return "", "", 0, 0, false, errors.New("workspace: file path must not be empty")
	}

	primary, secondary := s.collectPreviewRoots(ctx, sessionID, workspaceID)
	allRoots := make([]string, 0, len(primary)+len(secondary))
	allRoots = append(allRoots, primary...)
	allRoots = append(allRoots, secondary...)

	if filepath.IsAbs(cleanPath) || strings.HasPrefix(cleanPath, "~/") {
		canon, cerr := workspace.CanonicalizePath(cleanPath)
		if cerr != nil {
			return "", "", 0, 0, false, cerr
		}
		info, statErr := os.Stat(canon)
		if statErr != nil {
			if errors.Is(statErr, os.ErrNotExist) {
				return "", "", 0, 0, false, fmt.Errorf("%w: %s", sdk.ErrNotFound, cleanPath)
			}
			return "", "", 0, 0, false, statErr
		}
		if info.IsDir() && !allowDir {
			return "", "", 0, 0, true, fmt.Errorf("workspace: path is a directory, not a file: %s", cleanPath)
		}
		for _, root := range allRoots {
			if workspace.IsWithinDir(canon, root) {
				return canon, root, startLine, endLine, info.IsDir(), nil
			}
		}
		return "", "", 0, 0, info.IsDir(), ErrPreviewOutsideWorkspace
	}

	// Relative path: search primary workspace roots first, then secondary workspaces.
	if p, r := findRelativeFileInRoots(primary, cleanPath); p != "" {
		return p, r, startLine, endLine, false, nil
	}
	if allowDir {
		if p, r := findRelativeDirInRoots(primary, cleanPath); p != "" {
			return p, r, startLine, endLine, true, nil
		}
	}
	if p, r := findRelativeFileInRoots(secondary, cleanPath); p != "" {
		return p, r, startLine, endLine, false, nil
	}
	if allowDir {
		if p, r := findRelativeDirInRoots(secondary, cleanPath); p != "" {
			return p, r, startLine, endLine, true, nil
		}
	}
	return "", "", 0, 0, false, fmt.Errorf("%w: %s", sdk.ErrNotFound, cleanPath)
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

func detectPreviewMedia(ext string) (mediaKind, mimeType string) {
	switch strings.ToLower(strings.TrimSpace(ext)) {
	case ".png":
		return "image", "image/png"
	case ".jpg", ".jpeg":
		return "image", "image/jpeg"
	case ".gif":
		return "image", "image/gif"
	case ".webp":
		return "image", "image/webp"
	case ".bmp":
		return "image", "image/bmp"
	case ".ico":
		return "image", "image/x-icon"
	case ".avif":
		return "image", "image/avif"
	case ".svg":
		return "image", "image/svg+xml"
	case ".mp4", ".m4v":
		return "video", "video/mp4"
	case ".mov":
		return "video", "video/quicktime"
	case ".webm":
		return "video", "video/webm"
	case ".ogv":
		return "video", "video/ogg"
	case ".mkv":
		return "video", "video/x-matroska"
	case ".avi":
		return "video", "video/x-msvideo"
	default:
		if ext != "" {
			if m := mime.TypeByExtension(ext); m != "" {
				return "", m
			}
		}
		return "", ""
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

	relPath := ""
	if matchedRoot != "" {
		if rel, rerr := filepath.Rel(matchedRoot, resolved); rerr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}

	name := filepath.Base(resolved)
	ext := strings.ToLower(filepath.Ext(name))
	mediaKind, mimeType := detectPreviewMedia(ext)

	// Raster images and videos are streamed directly via /api/v1/workspaces/file-raw
	// (with native HTTP Range support for video seeking), so skip reading text bytes.
	if (mediaKind == "image" && ext != ".svg") || mediaKind == "video" {
		return &FilePreviewResult{
			Path:         resolved,
			RelativePath: relPath,
			Name:         name,
			Ext:          ext,
			Language:     mediaKind,
			MediaKind:    mediaKind,
			MIMEType:     mimeType,
			SizeBytes:    info.Size(),
			IsBinary:     true,
			StartLine:    startLine,
			EndLine:      endLine,
		}, nil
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

	if mediaKind == "" {
		if isBinary {
			mediaKind = "binary"
		} else {
			mediaKind = "text"
		}
	}

	res := &FilePreviewResult{
		Path:         resolved,
		RelativePath: relPath,
		Name:         name,
		Ext:          ext,
		Language:     detectPreviewLanguage(name),
		MediaKind:    mediaKind,
		MIMEType:     mimeType,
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

// ResolvePreviewFile validates rawPath against configured workspaces (and DataDir) and returns
// its canonical path and MIME type for safe raw streaming (images, videos, etc.).
func (s *WorkspaceService) ResolvePreviewFile(ctx context.Context, rawPath, sessionID, workspaceID string) (absPath, mimeType string, err error) {
	ctx = defaultCtx(ctx)
	resolved, _, _, _, err := s.resolvePreviewTarget(ctx, rawPath, sessionID, workspaceID)
	if err != nil {
		return "", "", err
	}
	ext := strings.ToLower(filepath.Ext(resolved))
	_, detectedMime := detectPreviewMedia(ext)
	return resolved, detectedMime, nil
}

// RevealFile opens the host OS file manager on a resolved workspace file (selected in parent)
// or opens a resolved workspace directory directly in the OS file manager.
func (s *WorkspaceService) RevealFile(ctx context.Context, rawPath, sessionID, workspaceID string) (string, error) {
	ctx = defaultCtx(ctx)
	resolved, _, _, _, isDir, err := s.resolvePreviewTargetWithOptions(ctx, rawPath, sessionID, workspaceID, true)
	if err != nil {
		return "", err
	}

	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "darwin":
		if isDir {
			cmd = exec.Command("open", resolved)
		} else {
			cmd = exec.Command("open", "-R", resolved)
		}
	case "windows":
		if isDir {
			cmd = exec.Command("explorer", resolved)
		} else {
			cmd = exec.Command("explorer", "/select,"+resolved)
		}
	default:
		if isDir {
			cmd = exec.Command("xdg-open", resolved)
		} else {
			cmd = exec.Command("xdg-open", filepath.Dir(resolved))
		}
	}
	if err := cmd.Start(); err != nil {
		return "", fmt.Errorf("reveal file: %w", err)
	}
	go func() { _ = cmd.Wait() }()
	return resolved, nil
}

// isCanonicalPathReadOnly reports whether canonPath is NOT located inside any writable workspace mount.
func (s *WorkspaceService) isCanonicalPathReadOnly(ctx context.Context, canonPath, sessionID, workspaceID string) bool {
	if s == nil || s.k == nil || s.k.Workspaces == nil {
		return true
	}
	checkWorkspace := func(ws *sdk.Workspace) (matched bool, writable bool) {
		if ws == nil {
			return false, false
		}
		for _, wp := range ws.Paths {
			p := strings.TrimSpace(wp.Path)
			if p == "" {
				continue
			}
			canonRoot, err := workspace.CanonicalizePath(p)
			if err != nil {
				continue
			}
			if workspace.IsWithinDir(canonPath, canonRoot) {
				matched = true
				if !wp.Readonly {
					return true, true
				}
			}
		}
		return matched, false
	}

	activeWsID := strings.TrimSpace(workspaceID)
	if activeWsID == "" && strings.TrimSpace(sessionID) != "" && s.k.Sessions != nil {
		if sess, err := s.k.Sessions.GetSession(ctx, strings.TrimSpace(sessionID)); err == nil && sess != nil {
			activeWsID = strings.TrimSpace(sess.WorkspaceID)
		}
	}
	if activeWsID != "" {
		if ws, err := s.k.Workspaces.Get(ctx, activeWsID); err == nil {
			if matched, writable := checkWorkspace(ws); matched {
				return !writable
			}
		}
	}
	if all, err := s.k.Workspaces.List(ctx); err == nil {
		for i := range all {
			if matched, writable := checkWorkspace(&all[i]); matched && writable {
				return false
			}
		}
	}
	return true
}

// ReadPluginFile implements plugin.WorkspaceFileBridge for custom file viewers/editors.
func (s *WorkspaceService) ReadPluginFile(ctx context.Context, rawPath, sessionID, workspaceID string) (*plugin.PluginFileContent, error) {
	ctx = defaultCtx(ctx)
	resolved, matchedRoot, _, _, err := s.resolvePreviewTarget(ctx, rawPath, sessionID, workspaceID)
	if err != nil {
		return nil, err
	}
	info, err := os.Stat(resolved)
	if err != nil {
		return nil, err
	}
	if info.Size() > maxPluginFileBytes {
		return nil, fmt.Errorf("workspace: file exceeds maximum editor size (%d MB)", maxPluginFileBytes/(1024*1024))
	}

	raw, err := os.ReadFile(resolved)
	if err != nil {
		return nil, err
	}

	relPath := ""
	if matchedRoot != "" {
		if rel, rerr := filepath.Rel(matchedRoot, resolved); rerr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}
	name := filepath.Base(resolved)
	ext := strings.ToLower(filepath.Ext(name))
	sample := raw
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	isBinary := bytes.IndexByte(sample, 0) >= 0 || (len(sample) > 0 && !utf8.Valid(sample))
	readOnly := s.isCanonicalPathReadOnly(ctx, resolved, sessionID, workspaceID)

	res := &plugin.PluginFileContent{
		Path:         resolved,
		RelativePath: relPath,
		Name:         name,
		Ext:          ext,
		IsBinary:     isBinary,
		ReadOnly:     readOnly,
		SizeBytes:    int64(len(raw)),
	}
	if isBinary {
		res.Base64 = base64.StdEncoding.EncodeToString(raw)
	} else {
		res.Content = string(raw)
	}
	return res, nil
}

// WritePluginFile atomically persists edits from a custom file editor back to an existing writable
// workspace file while enforcing workspace boundaries and read-only mount guards.
func (s *WorkspaceService) WritePluginFile(ctx context.Context, rawPath, sessionID, workspaceID, content, contentBase64 string) (*plugin.PluginFileContent, error) {
	ctx = defaultCtx(ctx)
	resolved, matchedRoot, _, _, err := s.resolvePreviewTarget(ctx, rawPath, sessionID, workspaceID)
	if err != nil {
		return nil, err
	}
	if s.isCanonicalPathReadOnly(ctx, resolved, sessionID, workspaceID) {
		return nil, fmt.Errorf("%w: workspace mount is read-only", sdk.ErrUnauthorizedOperator)
	}

	var payload []byte
	isBinary := false
	if strings.TrimSpace(contentBase64) != "" {
		decoded, derr := base64.StdEncoding.DecodeString(strings.TrimSpace(contentBase64))
		if derr != nil {
			return nil, fmt.Errorf("workspace: invalid base64 file content: %w", derr)
		}
		payload = decoded
		isBinary = true
	} else {
		payload = []byte(content)
	}
	if len(payload) > maxPluginFileBytes {
		return nil, fmt.Errorf("workspace: payload exceeds maximum editor size (%d MB)", maxPluginFileBytes/(1024*1024))
	}

	mode := os.FileMode(0o644)
	if info, statErr := os.Stat(resolved); statErr == nil {
		mode = info.Mode().Perm()
	}

	dir := filepath.Dir(resolved)
	tmpFile, err := os.CreateTemp(dir, ".owl-editor-*.tmp")
	if err != nil {
		return nil, fmt.Errorf("workspace: create temp file: %w", err)
	}
	tmpPath := tmpFile.Name()
	cleanupTmp := true
	defer func() {
		if cleanupTmp {
			_ = os.Remove(tmpPath)
		}
	}()

	if _, err := tmpFile.Write(payload); err != nil {
		_ = tmpFile.Close()
		return nil, fmt.Errorf("workspace: write temp file: %w", err)
	}
	if err := tmpFile.Close(); err != nil {
		return nil, fmt.Errorf("workspace: close temp file: %w", err)
	}
	_ = os.Chmod(tmpPath, mode)
	if err := os.Rename(tmpPath, resolved); err != nil {
		return nil, fmt.Errorf("workspace: save file: %w", err)
	}
	cleanupTmp = false

	relPath := ""
	if matchedRoot != "" {
		if rel, rerr := filepath.Rel(matchedRoot, resolved); rerr == nil && !strings.HasPrefix(rel, "..") {
			relPath = filepath.ToSlash(rel)
		}
	}
	name := filepath.Base(resolved)
	return &plugin.PluginFileContent{
		Path:         resolved,
		RelativePath: relPath,
		Name:         name,
		Ext:          strings.ToLower(filepath.Ext(name)),
		IsBinary:     isBinary,
		ReadOnly:     false,
		SizeBytes:    int64(len(payload)),
	}, nil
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

const maxTreeDirEntries = 500

// WorkspaceTreeEntry represents a single immediate child node inside a workspace directory
// for the VS Code-style project file explorer.
type WorkspaceTreeEntry struct {
	Path         string `json:"path"`
	RelativePath string `json:"relative_path"`
	Name         string `json:"name"`
	IsDir        bool   `json:"is_dir"`
	SizeBytes    int64  `json:"size_bytes,omitempty"`
	Readonly     bool   `json:"readonly,omitempty"`
}

// ListDirectory lists immediate child files and subdirectories for a mounted directory inside workspaceID.
// When rawDir is empty and the workspace has a single root path, it lists that root's children;
// when rawDir is empty and the workspace has multiple roots, it returns each mounted root as a directory entry.
func (s *WorkspaceService) ListDirectory(ctx context.Context, workspaceID, rawDir string) ([]WorkspaceTreeEntry, error) {
	ctx = defaultCtx(ctx)
	wsID := strings.TrimSpace(workspaceID)
	if wsID == "" || s.k.Workspaces == nil {
		return []WorkspaceTreeEntry{}, nil
	}
	ws, err := s.k.Workspaces.Get(ctx, wsID)
	if err != nil {
		return nil, err
	}
	if len(ws.Paths) == 0 {
		return []WorkspaceTreeEntry{}, nil
	}

	type rootInfo struct {
		canon    string
		name     string
		readonly bool
	}
	roots := make([]rootInfo, 0, len(ws.Paths))
	for _, wp := range ws.Paths {
		canon, cerr := workspace.CanonicalizePath(wp.Path)
		if cerr != nil {
			continue
		}
		roots = append(roots, rootInfo{
			canon:    canon,
			name:     filepath.Base(canon),
			readonly: wp.Readonly,
		})
	}
	if len(roots) == 0 {
		return []WorkspaceTreeEntry{}, nil
	}

	targetDir := strings.TrimSpace(rawDir)
	if targetDir == "" {
		if len(roots) > 1 {
			out := make([]WorkspaceTreeEntry, 0, len(roots))
			for _, r := range roots {
				out = append(out, WorkspaceTreeEntry{
					Path:         r.canon,
					RelativePath: r.name,
					Name:         r.name,
					IsDir:        true,
					Readonly:     r.readonly,
				})
			}
			return out, nil
		}
		targetDir = roots[0].canon
	}

	canonDir, err := workspace.CanonicalizePath(targetDir)
	if err != nil {
		return nil, err
	}

	var matchedRoot *rootInfo
	for i := range roots {
		if workspace.IsWithinDir(canonDir, roots[i].canon) {
			matchedRoot = &roots[i]
			break
		}
	}
	if matchedRoot == nil {
		return nil, ErrPreviewOutsideWorkspace
	}

	info, err := os.Stat(canonDir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("%w: %s", sdk.ErrNotFound, targetDir)
		}
		return nil, err
	}
	if !info.IsDir() {
		return nil, fmt.Errorf("workspace: path is not a directory: %s", targetDir)
	}

	dirEntries, err := os.ReadDir(canonDir)
	if err != nil {
		return nil, err
	}

	multiRoot := len(roots) > 1
	items := make([]WorkspaceTreeEntry, 0, len(dirEntries))
	for _, de := range dirEntries {
		name := de.Name()
		if name == ".DS_Store" || name == "Thumbs.db" {
			continue
		}
		childPath := filepath.Join(canonDir, name)
		isDir := de.IsDir()
		var sizeBytes int64
		if de.Type()&os.ModeSymlink != 0 {
			if st, serr := os.Stat(childPath); serr == nil {
				isDir = st.IsDir()
				if !isDir {
					sizeBytes = st.Size()
				}
			}
		} else if !isDir {
			if fi, ferr := de.Info(); ferr == nil {
				sizeBytes = fi.Size()
			}
		}

		rel, rerr := filepath.Rel(matchedRoot.canon, childPath)
		if rerr != nil || strings.HasPrefix(rel, "..") {
			continue
		}
		relSlash := filepath.ToSlash(rel)
		if multiRoot {
			relSlash = matchedRoot.name + "/" + relSlash
		}

		items = append(items, WorkspaceTreeEntry{
			Path:         childPath,
			RelativePath: relSlash,
			Name:         name,
			IsDir:        isDir,
			SizeBytes:    sizeBytes,
			Readonly:     matchedRoot.readonly,
		})
	}

	sort.Slice(items, func(i, j int) bool {
		if items[i].IsDir != items[j].IsDir {
			return items[i].IsDir
		}
		li := strings.ToLower(items[i].Name)
		lj := strings.ToLower(items[j].Name)
		if li != lj {
			return li < lj
		}
		return items[i].Name < items[j].Name
	})

	if len(items) > maxTreeDirEntries {
		items = items[:maxTreeDirEntries]
	}
	return items, nil
}
