package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	defaultCommandTimeout = 10 * time.Second
	svnLogCommandTimeout  = 15 * time.Second
	networkCommandTimeout = 30 * time.Second
	maxCommandOutputBytes = 4 * 1024 * 1024
	maxDiffBytes          = 256 * 1024
	defaultHistoryLimit   = 50
	maxHistoryLimit       = 200
)

// DetectRepo inspects dir (and its ancestors) for a Git or SVN repository.
// Returns (nil, nil) if the directory is not inside any supported VCS repository.
func DetectRepo(ctx context.Context, pathID, rootPath string) (*RepoInfo, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRoot := filepath.Clean(strings.TrimSpace(rootPath))
	if cleanRoot == "" {
		return nil, nil
	}
	info, err := os.Stat(cleanRoot)
	if err != nil || !info.IsDir() {
		return nil, nil
	}

	// Prefer the closest VCS marker walking upward so nested Git-in-SVN or SVN-in-Git resolves naturally.
	kind, markerRoot := findNearestVCSMarker(cleanRoot)
	if kind == "" {
		return nil, nil
	}

	repo := &RepoInfo{
		PathID:   pathID,
		Name:     filepath.Base(cleanRoot),
		RootPath: cleanRoot,
		RepoRoot: markerRoot,
		Kind:     kind,
	}

	switch kind {
	case KindGit:
		if _, err := exec.LookPath("git"); err != nil {
			repo.ToolMissing = true
			return repo, nil
		}
		populateGitSummary(ctx, repo)
		return repo, nil
	case KindSVN:
		if _, err := exec.LookPath("svn"); err != nil {
			repo.ToolMissing = true
			return repo, nil
		}
		populateSVNSummary(ctx, repo)
		return repo, nil
	default:
		return nil, nil
	}
}

// Status returns working tree changes and branch/revision metadata for repo.
func Status(ctx context.Context, repo RepoInfo) (*StatusResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.ToolMissing {
		return &StatusResult{Repo: repo, Changes: []ChangeEntry{}}, nil
	}
	switch repo.Kind {
	case KindGit:
		return gitStatus(ctx, repo)
	case KindSVN:
		return svnStatus(ctx, repo)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// WorkingDiff returns a unified diff for a changed/untracked working-tree file.
func WorkingDiff(ctx context.Context, repo RepoInfo, relPath, section string) (*DiffResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	cleanRel, err := sanitizeRepoRelPath(relPath)
	if err != nil {
		return nil, err
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitWorkingDiff(ctx, repo, cleanRel, section)
	case KindSVN:
		return svnWorkingDiff(ctx, repo, cleanRel, section)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// History returns paginated commit/revision logs (with Git parent hashes for graph layout).
func History(ctx context.Context, repo RepoInfo, opts HistoryOptions) (*HistoryResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if opts.Limit <= 0 {
		opts.Limit = defaultHistoryLimit
	}
	if opts.Limit > maxHistoryLimit {
		opts.Limit = maxHistoryLimit
	}
	if opts.Skip < 0 {
		opts.Skip = 0
	}
	if repo.ToolMissing {
		return &HistoryResult{Repo: repo, Commits: []CommitEntry{}}, nil
	}
	switch repo.Kind {
	case KindGit:
		return gitHistory(ctx, repo, opts)
	case KindSVN:
		return svnHistory(ctx, repo, opts)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// CommitInfo returns metadata and changed file list for a single commit/revision.
func CommitInfo(ctx context.Context, repo RepoInfo, hash string) (*CommitDetail, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitCommitDetail(ctx, repo, hash)
	case KindSVN:
		return svnCommitDetail(ctx, repo, hash)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// CommitDiff returns the unified diff for a commit (whole commit or a single file within it).
func CommitDiff(ctx context.Context, repo RepoInfo, hash, relPath string) (*DiffResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	var cleanRel string
	if strings.TrimSpace(relPath) != "" {
		var err error
		cleanRel, err = sanitizeRepoRelPath(relPath)
		if err != nil {
			return nil, err
		}
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitCommitDiff(ctx, repo, hash, cleanRel)
	case KindSVN:
		return svnCommitDiff(ctx, repo, hash, cleanRel)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Stage stages files in Git (or runs svn add for untracked files in SVN).
// When paths is empty on Git, stages all changes (`git add -A`).
func Stage(ctx context.Context, repo RepoInfo, paths []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := sanitizeRepoRelPath(raw)
		if err != nil {
			return err
		}
		cleanPaths = append(cleanPaths, p)
	}
	switch repo.Kind {
	case KindGit:
		return gitStage(ctx, repo, cleanPaths)
	case KindSVN:
		return svnAdd(ctx, repo, cleanPaths)
	default:
		return fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Unstage unstages files from the Git index. When paths is empty, unstages all staged files.
func Unstage(ctx context.Context, repo RepoInfo, paths []string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := sanitizeRepoRelPath(raw)
		if err != nil {
			return err
		}
		cleanPaths = append(cleanPaths, p)
	}
	switch repo.Kind {
	case KindGit:
		return gitUnstage(ctx, repo, cleanPaths)
	case KindSVN:
		return errors.New("vcs: unstage is only supported for Git repositories")
	default:
		return fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Commit creates a new commit in Git or SVN with the provided message.
// On Git, if no changes are staged yet, all working-tree changes are staged automatically before committing.
func Commit(ctx context.Context, repo RepoInfo, message string) (*CommitResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return nil, errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	msg := strings.TrimSpace(message)
	if msg == "" {
		return nil, errors.New("vcs: commit message must not be empty")
	}
	switch repo.Kind {
	case KindGit:
		return gitCommit(ctx, repo, msg)
	case KindSVN:
		return svnCommit(ctx, repo, msg)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Pull updates the working copy from remote (`git pull --no-edit` or `svn update`).
func Pull(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return nil, errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitPull(ctx, repo)
	case KindSVN:
		return svnUpdate(ctx, repo)
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Fetch fetches all remote refs (`git fetch --all --prune`) so other branches' latest commits appear.
func Fetch(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitFetch(ctx, repo)
	case KindSVN:
		return nil, errors.New("vcs: fetch is only supported for Git repositories; use Pull/Update for SVN")
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Push pushes local Git commits to the configured upstream remote.
func Push(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return nil, errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return nil, fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	switch repo.Kind {
	case KindGit:
		return gitPush(ctx, repo)
	case KindSVN:
		return nil, errors.New("vcs: push is only supported for Git repositories")
	default:
		return nil, fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// Discard reverts tracked working-tree changes (`git restore`/`git checkout` or `svn revert`),
// or deletes untracked/unversioned files safely within the repository root when section == "untracked".
func Discard(ctx context.Context, repo RepoInfo, paths []string, section string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	if len(paths) == 0 {
		return errors.New("vcs: no files specified to discard")
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := sanitizeRepoRelPath(raw)
		if err != nil {
			return err
		}
		cleanPaths = append(cleanPaths, p)
	}

	section = strings.ToLower(strings.TrimSpace(section))
	if section == "untracked" {
		workDir := repo.RootPath
		if repo.Kind == KindGit && repo.RepoRoot != "" {
			workDir = repo.RepoRoot
		} else if workDir == "" {
			workDir = repo.RepoRoot
		}
		return removeUntrackedPathsSafely(workDir, cleanPaths)
	}

	switch repo.Kind {
	case KindGit:
		return gitDiscard(ctx, repo, cleanPaths, section)
	case KindSVN:
		return svnRevert(ctx, repo, cleanPaths)
	default:
		return fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

// DeleteFiles deletes tracked or untracked files via Git (`git rm -f`), SVN (`svn delete --force`),
// or safe local deletion for untracked files.
func DeleteFiles(ctx context.Context, repo RepoInfo, paths []string, section string) error {
	if ctx == nil {
		ctx = context.Background()
	}
	if repo.Readonly {
		return errors.New("vcs: repository path is read-only")
	}
	if repo.ToolMissing {
		return fmt.Errorf("vcs: %s CLI not available", repo.Kind)
	}
	if len(paths) == 0 {
		return errors.New("vcs: no files specified to delete")
	}
	cleanPaths := make([]string, 0, len(paths))
	for _, raw := range paths {
		p, err := sanitizeRepoRelPath(raw)
		if err != nil {
			return err
		}
		cleanPaths = append(cleanPaths, p)
	}
	if strings.EqualFold(strings.TrimSpace(section), "untracked") {
		workDir := repo.RootPath
		if repo.Kind == KindGit && repo.RepoRoot != "" {
			workDir = repo.RepoRoot
		} else if workDir == "" {
			workDir = repo.RepoRoot
		}
		return removeUntrackedPathsSafely(workDir, cleanPaths)
	}
	switch repo.Kind {
	case KindGit:
		return gitDeleteFiles(ctx, repo, cleanPaths)
	case KindSVN:
		return svnDeleteFiles(ctx, repo, cleanPaths)
	default:
		return fmt.Errorf("vcs: unsupported kind %q", repo.Kind)
	}
}

func removeUntrackedPathsSafely(baseDir string, relPaths []string) error {
	cleanBase, err := filepath.Abs(filepath.Clean(baseDir))
	if err != nil {
		return fmt.Errorf("vcs: resolve repo root: %w", err)
	}
	if evalBase, eerr := filepath.EvalSymlinks(cleanBase); eerr == nil {
		cleanBase = filepath.Clean(evalBase)
	}
	sep := string(filepath.Separator)

	for _, rel := range relPaths {
		for _, seg := range strings.Split(rel, "/") {
			if seg == ".git" || seg == ".svn" {
				return fmt.Errorf("vcs: refusing to delete VCS metadata path %q", rel)
			}
		}
		target := filepath.Clean(filepath.Join(cleanBase, filepath.FromSlash(rel)))
		if target == cleanBase || !strings.HasPrefix(target, cleanBase+sep) {
			return fmt.Errorf("vcs: path %q escapes repository root", rel)
		}
		// Ensure parent directory does not traverse through a symlink outside baseDir.
		parentDir := filepath.Dir(target)
		if evalParent, perr := filepath.EvalSymlinks(parentDir); perr == nil {
			evalParent = filepath.Clean(evalParent)
			if evalParent != cleanBase && !strings.HasPrefix(evalParent, cleanBase+sep) {
				return fmt.Errorf("vcs: parent symlink for %q escapes repository root", rel)
			}
		}
		info, lerr := os.Lstat(target)
		if errors.Is(lerr, os.ErrNotExist) {
			continue
		}
		if lerr != nil {
			return fmt.Errorf("vcs: stat %q: %w", rel, lerr)
		}
		if info.Mode()&os.ModeSymlink != 0 {
			if err := os.Remove(target); err != nil {
				return fmt.Errorf("vcs: remove symlink %q: %w", rel, err)
			}
			continue
		}
		if err := os.RemoveAll(target); err != nil {
			return fmt.Errorf("vcs: delete %q: %w", rel, err)
		}
	}
	return nil
}

func findNearestVCSMarker(startDir string) (Kind, string) {
	dir := filepath.Clean(startDir)
	for i := 0; i < 64; i++ {
		if _, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			return KindGit, dir
		}
		if info, err := os.Stat(filepath.Join(dir, ".svn")); err == nil && info.IsDir() {
			return KindSVN, dir
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", ""
}

func sanitizeRepoRelPath(raw string) (string, error) {
	p := strings.TrimSpace(raw)
	if p == "" {
		return "", errors.New("vcs: empty file path")
	}
	if strings.ContainsRune(p, '\x00') {
		return "", errors.New("vcs: invalid file path")
	}
	// Normalize backslashes to forward slashes and clean.
	p = strings.ReplaceAll(p, "\\", "/")
	p = strings.TrimPrefix(p, "./")
	// Reject absolute paths or parent traversals.
	if strings.HasPrefix(p, "/") || (len(p) >= 2 && p[1] == ':') {
		return "", errors.New("vcs: file path must be repository-relative")
	}
	parts := strings.Split(p, "/")
	cleaned := make([]string, 0, len(parts))
	for _, seg := range parts {
		if seg == "" || seg == "." {
			continue
		}
		if seg == ".." {
			return "", errors.New("vcs: path traversal is not allowed")
		}
		cleaned = append(cleaned, seg)
	}
	if len(cleaned) == 0 {
		return "", errors.New("vcs: empty file path")
	}
	return strings.Join(cleaned, "/"), nil
}

type limitedBuffer struct {
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (l *limitedBuffer) Write(p []byte) (int, error) {
	if l.limit <= 0 {
		return l.buf.Write(p)
	}
	rem := l.limit - l.buf.Len()
	if rem <= 0 {
		l.truncated = true
		return len(p), nil
	}
	if len(p) > rem {
		l.buf.Write(p[:rem])
		l.truncated = true
		return len(p), nil
	}
	return l.buf.Write(p)
}

func runVCSCommand(ctx context.Context, dir string, timeout time.Duration, maxBytes int, bin string, args ...string) (stdout []byte, stderr string, truncated bool, err error) {
	if timeout <= 0 {
		timeout = defaultCommandTimeout
	}
	if maxBytes <= 0 {
		maxBytes = maxCommandOutputBytes
	}
	cmdCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	cmd := exec.CommandContext(cmdCtx, bin, args...)
	configureVCSProcAttr(cmd)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"LC_ALL=C",
		"LANG=C",
		"GIT_TERMINAL_PROMPT=0",
		"GIT_OPTIONAL_LOCKS=0",
	)

	outBuf := &limitedBuffer{limit: maxBytes}
	errBuf := &limitedBuffer{limit: 64 * 1024}
	cmd.Stdout = outBuf
	cmd.Stderr = errBuf

	runErr := cmd.Run()
	return outBuf.buf.Bytes(), strings.TrimSpace(errBuf.buf.String()), outBuf.truncated, runErr
}

// buildUntrackedFileDiff reads a newly created/untracked local file safely within baseDir
// and synthesizes a unified diff suitable for DiffViewer.
func buildUntrackedFileDiff(baseDir, relPath string) (*DiffResult, error) {
	fullPath := filepath.Join(baseDir, filepath.FromSlash(relPath))
	cleanBase := filepath.Clean(baseDir)
	cleanFull := filepath.Clean(fullPath)
	if cleanFull != cleanBase && !strings.HasPrefix(cleanFull, cleanBase+string(filepath.Separator)) {
		return nil, errors.New("vcs: path escapes repository root")
	}

	info, err := os.Stat(cleanFull)
	if err != nil {
		return nil, fmt.Errorf("vcs: stat untracked file: %w", err)
	}
	if info.IsDir() {
		return &DiffResult{
			Path: relPath,
			Diff: fmt.Sprintf("--- /dev/null\n+++ b/%s\n@@ -0,0 +1,1 @@\n+[Directory]", relPath),
		}, nil
	}

	f, err := os.Open(cleanFull)
	if err != nil {
		return nil, fmt.Errorf("vcs: open untracked file: %w", err)
	}
	defer func() { _ = f.Close() }()

	data, err := io.ReadAll(io.LimitReader(f, maxDiffBytes+1))
	if err != nil {
		return nil, fmt.Errorf("vcs: read untracked file: %w", err)
	}
	truncated := false
	if len(data) > maxDiffBytes {
		data = data[:maxDiffBytes]
		truncated = true
	}

	// Detect binary content via NUL byte or invalid UTF-8 ratio.
	sample := data
	if len(sample) > 8192 {
		sample = sample[:8192]
	}
	if bytes.IndexByte(sample, 0) >= 0 || (!utf8.Valid(sample) && len(sample) > 0) {
		return &DiffResult{
			Path:     relPath,
			IsBinary: true,
			Diff:     fmt.Sprintf("--- /dev/null\n+++ b/%s\nBinary file (%d bytes)", relPath, info.Size()),
		}, nil
	}

	text := strings.ReplaceAll(string(data), "\r\n", "\n")
	lines := strings.Split(text, "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}
	var sb strings.Builder
	sb.WriteString("--- /dev/null\n")
	sb.WriteString("+++ b/" + relPath + "\n")
	sb.WriteString(fmt.Sprintf("@@ -0,0 +1,%d @@\n", len(lines)))
	for _, line := range lines {
		sb.WriteByte('+')
		sb.WriteString(line)
		sb.WriteByte('\n')
	}
	if truncated {
		sb.WriteString("... (diff truncated)\n")
	}
	return &DiffResult{
		Path:      relPath,
		Diff:      sb.String(),
		Truncated: truncated,
	}, nil
}

func truncateDiffText(raw []byte, alreadyTruncated bool) (string, bool, bool) {
	if len(raw) == 0 {
		return "", false, alreadyTruncated
	}
	sample := raw
	if len(sample) > 4096 {
		sample = sample[:4096]
	}
	if bytes.IndexByte(sample, 0) >= 0 {
		return "Binary files differ", true, false
	}
	truncated := alreadyTruncated
	if len(raw) > maxDiffBytes {
		raw = raw[:maxDiffBytes]
		truncated = true
	}
	text := string(raw)
	isBinary := strings.Contains(text, "Binary files ") && strings.Contains(text, " differ")
	return text, isBinary, truncated
}
