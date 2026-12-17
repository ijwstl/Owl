package workspace

import (
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/owl-agent/owl/pkg/sdk"
)

// PathScope classifies where a canonicalized filesystem path falls relative to a Workspace's roots.
type PathScope string

const (
	ScopeInsideWritable PathScope = "inside_writable"
	ScopeInsideReadonly PathScope = "inside_readonly"
	ScopeOutside        PathScope = "outside"
)

const maxSymlinkDepth = 40

// CanonicalizePath cleans rawPath, converts it to an absolute path, and resolves symlinks.
// If the target path does not exist yet, it walks up to the nearest existing ancestor,
// resolves symlinks there (including dangling symlinks along the path), and rejoins the
// remaining non-existent segments so newly created files under symlinked directories cannot escape.
func CanonicalizePath(rawPath string) (string, error) {
	cleaned := strings.TrimSpace(rawPath)
	if cleaned == "" {
		return "", errors.New("workspace: path must not be empty")
	}
	if strings.HasPrefix(cleaned, "file://") {
		if u, err := url.Parse(cleaned); err == nil && u.Path != "" {
			if unescaped, uerr := url.PathUnescape(u.Path); uerr == nil {
				cleaned = unescaped
			} else {
				cleaned = u.Path
			}
			// Convert file:///C:/Users/... to C:/Users/... on Windows (or cross-platform drive URIs).
			if len(cleaned) >= 3 && cleaned[0] == '/' && cleaned[2] == ':' {
				cleaned = cleaned[1:]
			}
		}
	}
	expanded, err := expandHome(cleaned)
	if err != nil {
		return "", err
	}
	return canonicalizePath(expanded, 0)
}

func canonicalizePath(p string, depth int) (string, error) {
	if depth > maxSymlinkDepth {
		return "", fmt.Errorf("workspace: too many levels of symbolic links resolving %q", p)
	}

	abs, err := filepath.Abs(p)
	if err != nil {
		return "", fmt.Errorf("workspace: resolve absolute path %q: %w", p, err)
	}
	abs = filepath.Clean(abs)

	// Fast path: full path exists and all symlinks resolve cleanly.
	if resolved, err := filepath.EvalSymlinks(abs); err == nil {
		return filepath.Clean(resolved), nil
	} else if !isPathWalkableErr(err) {
		return "", fmt.Errorf("workspace: eval symlinks %q: %w", abs, err)
	}

	// Slow path: target (or a symlink target along it) does not exist yet.
	// Walk upward collecting missing trailing segments until we hit an existing node.
	var tail []string
	cur := abs
	for {
		info, lerr := os.Lstat(cur)
		if lerr == nil {
			// Node exists. Try EvalSymlinks directly first.
			if resolved, eerr := filepath.EvalSymlinks(cur); eerr == nil {
				return rejoinSegments(resolved, tail), nil
			} else if info.Mode()&os.ModeSymlink != 0 {
				// Dangling symlink: resolve parent directory first (POSIX semantics for relative targets),
				// then readlink and recursively canonicalize with the remaining tail segments.
				target, rerr := os.Readlink(cur)
				if rerr != nil {
					return "", fmt.Errorf("workspace: readlink %q: %w", cur, rerr)
				}
				var combined string
				if filepath.IsAbs(target) {
					combined = rejoinSegments(target, tail)
				} else {
					parentResolved, perr := canonicalizePath(filepath.Dir(cur), depth+1)
					if perr != nil {
						return "", perr
					}
					combined = rejoinSegments(filepath.Join(parentResolved, target), tail)
				}
				return canonicalizePath(combined, depth+1)
			} else {
				return "", fmt.Errorf("workspace: eval symlinks %q: %w", cur, eerr)
			}
		}

		if !isPathWalkableErr(lerr) {
			return "", fmt.Errorf("workspace: stat %q: %w", cur, lerr)
		}

		parent := filepath.Dir(cur)
		if parent == cur {
			// Reached filesystem root without finding an existing node.
			return rejoinSegments(cur, tail), nil
		}
		tail = append(tail, filepath.Base(cur))
		cur = parent
	}
}

func rejoinSegments(base string, reversedTail []string) string {
	if len(reversedTail) == 0 {
		return filepath.Clean(base)
	}
	parts := make([]string, 0, 1+len(reversedTail))
	parts = append(parts, base)
	for i := len(reversedTail) - 1; i >= 0; i-- {
		parts = append(parts, reversedTail[i])
	}
	return filepath.Clean(filepath.Join(parts...))
}

func expandHome(p string) (string, error) {
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~"+string(filepath.Separator)) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", fmt.Errorf("workspace: resolve home directory: %w", err)
		}
		if p == "~" {
			return home, nil
		}
		return filepath.Join(home, p[2:]), nil
	}
	return p, nil
}

// ResolveWorkspaceScope determines whether targetPath falls inside a writable workspace root,
// a readonly workspace root, or outside the workspace entirely.
// Relative paths are resolved against ws.Paths[0].Path when available.
// Both targetPath and workspace roots are canonicalized (resolving symlinks) and compared
// using exact or path-separator-bounded prefix matching to prevent prefix spoofing
// (e.g. /tmp/app must never match /tmp/app2).
func ResolveWorkspaceScope(ws *sdk.Workspace, targetPath string) (PathScope, string, error) {
	if strings.TrimSpace(targetPath) == "" {
		return ScopeOutside, "", errors.New("workspace: target path must not be empty")
	}

	resolvedInput := targetPath
	if !filepath.IsAbs(resolvedInput) &&
		resolvedInput != "~" &&
		!strings.HasPrefix(resolvedInput, "~/") &&
		!strings.HasPrefix(resolvedInput, "~"+string(filepath.Separator)) {
		if ws != nil && len(ws.Paths) > 0 && strings.TrimSpace(ws.Paths[0].Path) != "" {
			resolvedInput = filepath.Join(ws.Paths[0].Path, resolvedInput)
		}
	}

	canonicalTarget, err := CanonicalizePath(resolvedInput)
	if err != nil {
		return ScopeOutside, "", err
	}

	if ws == nil || len(ws.Paths) == 0 {
		return ScopeOutside, canonicalTarget, nil
	}

	// Select the most specific matching root (longest canonical prefix).
	// If two roots resolve to the exact same path, prefer the stricter readonly scope.
	matched := false
	bestLen := -1
	bestReadonly := false

	for _, wp := range ws.Paths {
		if strings.TrimSpace(wp.Path) == "" {
			continue
		}
		canonicalRoot, rerr := CanonicalizePath(wp.Path)
		if rerr != nil {
			continue
		}
		if !IsWithinDir(canonicalTarget, canonicalRoot) {
			continue
		}
		rootLen := len(canonicalRoot)
		if !matched || rootLen > bestLen || (rootLen == bestLen && wp.Readonly) {
			matched = true
			bestLen = rootLen
			bestReadonly = wp.Readonly
		}
	}

	if !matched {
		return ScopeOutside, canonicalTarget, nil
	}
	if bestReadonly {
		return ScopeInsideReadonly, canonicalTarget, nil
	}
	return ScopeInsideWritable, canonicalTarget, nil
}

// IsWithinDir reports whether target is equal to root or a descendant inside root,
// strictly enforcing a path separator boundary.
func IsWithinDir(target, root string) bool {
	target = filepath.Clean(target)
	root = filepath.Clean(root)
	if runtime.GOOS == "windows" {
		target = strings.ToLower(target)
		root = strings.ToLower(root)
	}
	if target == root {
		return true
	}
	sep := string(filepath.Separator)
	if strings.HasSuffix(root, sep) {
		return strings.HasPrefix(target, root)
	}
	return strings.HasPrefix(target, root+sep)
}

// IsProtectedMemoryPath returns true if canonicalPath points to a protected user instruction
// or core memory file that Agent file tools must never directly overwrite, edit, or delete:
//   - any file named AGENTS.md (case-insensitive)
//   - any file named MEMORY.md inside a .owl directory (case-insensitive)
//   - <owlDataDir>/memory/AGENTS.md, <owlDataDir>/memory/MEMORY.md,
//     <owlDataDir>/memory/workspaces/*/MEMORY.md (or any MEMORY.md/AGENTS.md under <owlDataDir>/memory)
func IsProtectedMemoryPath(canonicalPath string, owlDataDir string) bool {
	if strings.TrimSpace(canonicalPath) == "" {
		return false
	}

	normTarget := normalizeForProtectionCheck(canonicalPath)
	base := strings.ToLower(filepath.Base(normTarget))

	// L0 instruction files are protected everywhere.
	if base == "agents.md" {
		return true
	}

	if base == "memory.md" {
		// Workspace-local .owl/MEMORY.md (including any nested path under .owl).
		if hasDirSegmentCaseInsensitive(filepath.Dir(normTarget), ".owl") {
			return true
		}

		// App-data managed core memory: <owlDataDir>/memory/MEMORY.md or
		// <owlDataDir>/memory/workspaces/*/MEMORY.md (and any MEMORY.md within <owlDataDir>/memory).
		if strings.TrimSpace(owlDataDir) != "" {
			normDataDir := normalizeForProtectionCheck(owlDataDir)
			memDir := filepath.Join(normDataDir, "memory")
			if IsWithinDir(normTarget, memDir) {
				return true
			}
		}
	}

	return false
}

func normalizeForProtectionCheck(p string) string {
	if canon, err := CanonicalizePath(p); err == nil {
		return canon
	}
	if abs, err := filepath.Abs(p); err == nil {
		return filepath.Clean(abs)
	}
	return filepath.Clean(p)
}

func hasDirSegmentCaseInsensitive(dirPath string, targetSeg string) bool {
	targetLower := strings.ToLower(targetSeg)
	cleaned := filepath.ToSlash(filepath.Clean(dirPath))
	for _, seg := range strings.Split(cleaned, "/") {
		if strings.ToLower(seg) == targetLower {
			return true
		}
	}
	return false
}
