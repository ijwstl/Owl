package vcs

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
)

var reGitHash = regexp.MustCompile(`^[0-9a-fA-F]{4,64}$`)

func populateGitSummary(ctx context.Context, repo *RepoInfo) {
	if out, _, _, err := runVCSCommand(ctx, repo.RootPath, defaultCommandTimeout, 4096, "git", "rev-parse", "--show-toplevel"); err == nil {
		if top := strings.TrimSpace(string(out)); top != "" {
			repo.RepoRoot = top
		}
	}
	if out, _, _, err := runVCSCommand(ctx, repo.RepoRoot, defaultCommandTimeout, 4096, "git", "symbolic-ref", "--short", "HEAD"); err == nil {
		repo.Branch = strings.TrimSpace(string(out))
	} else if out2, _, _, err2 := runVCSCommand(ctx, repo.RepoRoot, defaultCommandTimeout, 4096, "git", "rev-parse", "--short", "HEAD"); err2 == nil {
		rev := strings.TrimSpace(string(out2))
		repo.Branch = "HEAD (" + rev + ")"
		repo.Revision = rev
	}
	if repo.Revision == "" {
		if out, _, _, err := runVCSCommand(ctx, repo.RepoRoot, defaultCommandTimeout, 4096, "git", "rev-parse", "--short", "HEAD"); err == nil {
			repo.Revision = strings.TrimSpace(string(out))
		}
	}
}

func gitStatus(ctx context.Context, repo RepoInfo) (*StatusResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	out, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxCommandOutputBytes,
		"git", "status", "--porcelain=v2", "--branch", "-z", "-uall",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git status: %s", msg)
	}

	res := &StatusResult{
		Repo:    repo,
		Changes: make([]ChangeEntry, 0),
	}

	tokens := bytes.Split(out, []byte{0})
	for i := 0; i < len(tokens); i++ {
		tok := string(tokens[i])
		if tok == "" {
			continue
		}
		switch {
		case strings.HasPrefix(tok, "# branch.oid "):
			oid := strings.TrimSpace(strings.TrimPrefix(tok, "# branch.oid "))
			if oid != "(initial)" && len(oid) >= 7 {
				res.Repo.Revision = oid[:7]
			}
		case strings.HasPrefix(tok, "# branch.head "):
			head := strings.TrimSpace(strings.TrimPrefix(tok, "# branch.head "))
			if head == "(detached)" {
				if res.Repo.Revision != "" {
					res.Repo.Branch = "HEAD (" + res.Repo.Revision + ")"
				} else {
					res.Repo.Branch = "HEAD"
				}
			} else if head != "" {
				res.Repo.Branch = head
			}
		case strings.HasPrefix(tok, "# branch.upstream "):
			res.Repo.Upstream = strings.TrimSpace(strings.TrimPrefix(tok, "# branch.upstream "))
		case strings.HasPrefix(tok, "# branch.ab "):
			ab := strings.Fields(strings.TrimPrefix(tok, "# branch.ab "))
			if len(ab) >= 2 {
				if n, parseErr := strconv.Atoi(strings.TrimPrefix(ab[0], "+")); parseErr == nil {
					res.Repo.Ahead = n
				}
				if n, parseErr := strconv.Atoi(strings.TrimPrefix(ab[1], "-")); parseErr == nil {
					res.Repo.Behind = n
				}
			}
		case strings.HasPrefix(tok, "1 "):
			// 1 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <path>
			parts := strings.SplitN(tok, " ", 9)
			if len(parts) < 9 || len(parts[1]) < 2 {
				continue
			}
			xy := parts[1]
			path := parts[8]
			if xy[0] != '.' {
				res.Changes = append(res.Changes, ChangeEntry{
					Path:    path,
					Status:  normalizeGitStatusChar(xy[0]),
					Section: "staged",
				})
			}
			if xy[1] != '.' {
				res.Changes = append(res.Changes, ChangeEntry{
					Path:    path,
					Status:  normalizeGitStatusChar(xy[1]),
					Section: "unstaged",
				})
			}
		case strings.HasPrefix(tok, "2 "):
			// 2 <XY> <sub> <mH> <mI> <mW> <hH> <hI> <X><score> <path>\0<origPath>
			parts := strings.SplitN(tok, " ", 10)
			if len(parts) < 10 || len(parts[1]) < 2 {
				continue
			}
			xy := parts[1]
			path := parts[9]
			origPath := ""
			if i+1 < len(tokens) {
				i++
				origPath = string(tokens[i])
			}
			if xy[0] != '.' {
				res.Changes = append(res.Changes, ChangeEntry{
					Path:     path,
					OrigPath: origPath,
					Status:   normalizeGitStatusChar(xy[0]),
					Section:  "staged",
				})
			}
			if xy[1] != '.' {
				res.Changes = append(res.Changes, ChangeEntry{
					Path:     path,
					OrigPath: origPath,
					Status:   normalizeGitStatusChar(xy[1]),
					Section:  "unstaged",
				})
			}
		case strings.HasPrefix(tok, "u "):
			// u <XY> <sub> <m1> <m2> <m3> <mW> <h1> <h2> <h3> <path>
			parts := strings.SplitN(tok, " ", 11)
			if len(parts) < 11 {
				continue
			}
			res.Changes = append(res.Changes, ChangeEntry{
				Path:    parts[10],
				Status:  "U",
				Section: "conflicted",
			})
		case strings.HasPrefix(tok, "? "):
			path := strings.TrimPrefix(tok, "? ")
			if path != "" {
				res.Changes = append(res.Changes, ChangeEntry{
					Path:    path,
					Status:  "?",
					Section: "untracked",
				})
			}
		}
	}

	return res, nil
}

func normalizeGitStatusChar(ch byte) string {
	switch ch {
	case 'M', 'A', 'D', 'R', 'C', 'U':
		return string(ch)
	case 'T':
		return "M"
	default:
		return "M"
	}
}

func gitWorkingDiff(ctx context.Context, repo RepoInfo, relPath, section string) (*DiffResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	if section == "untracked" {
		return buildUntrackedFileDiff(workDir, relPath)
	}

	args := []string{"diff", "--no-color", "--unified=3"}
	if section == "staged" {
		args = append(args, "--cached")
	}
	args = append(args, "--", relPath)

	out, stderr, trunc, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxDiffBytes+4096, "git", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git diff: %s", msg)
	}
	diffText, isBinary, truncated := truncateDiffText(out, trunc)
	return &DiffResult{
		Path:      relPath,
		Diff:      diffText,
		IsBinary:  isBinary,
		Truncated: truncated,
	}, nil
}

func gitHistory(ctx context.Context, repo RepoInfo, opts HistoryOptions) (*HistoryResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	// Fetch limit+1 commits to reliably compute HasMore.
	// Use --date-order (still topologically valid for graph lanes: children always appear before parents)
	// so the newest commits across ALL branches surface immediately at the top rather than being buried
	// behind older commits on the current branch lineage.
	args := []string{
		"log",
		"--date-order",
		fmt.Sprintf("--max-count=%d", opts.Limit+1),
		fmt.Sprintf("--skip=%d", opts.Skip),
		"--format=%x1e%H%x1f%h%x1f%P%x1f%D%x1f%an%x1f%ae%x1f%at%x1f%s%x1f%b",
	}
	if opts.AllBranches {
		args = append(args, "--all")
	}

	out, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxCommandOutputBytes, "git", args...)
	if err != nil {
		lower := strings.ToLower(stderr)
		// Empty repository with no commits yet is a normal empty state, not an error.
		if strings.Contains(lower, "does not have any commits yet") ||
			strings.Contains(lower, "bad default revision") ||
			strings.Contains(lower, "your current branch") {
			return &HistoryResult{Repo: repo, Commits: []CommitEntry{}, HasMore: false}, nil
		}
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git log: %s", msg)
	}

	records := bytes.Split(out, []byte{0x1e})
	commits := make([]CommitEntry, 0, opts.Limit+1)
	for _, rec := range records {
		if len(rec) == 0 {
			continue
		}
		fields := strings.Split(string(rec), "\x1f")
		if len(fields) < 8 {
			continue
		}
		hash := strings.TrimSpace(fields[0])
		if hash == "" {
			continue
		}
		shortHash := strings.TrimSpace(fields[1])
		parents := []string{}
		if pRaw := strings.TrimSpace(fields[2]); pRaw != "" {
			parents = strings.Fields(pRaw)
		}
		refs := parseGitRefs(fields[3])
		author := strings.TrimSpace(fields[4])
		email := strings.TrimSpace(fields[5])
		tsSec, _ := strconv.ParseInt(strings.TrimSpace(fields[6]), 10, 64)
		subject := strings.TrimSpace(fields[7])
		body := ""
		if len(fields) > 8 {
			body = strings.TrimSpace(fields[8])
		}
		commits = append(commits, CommitEntry{
			Hash:        hash,
			ShortHash:   shortHash,
			Parents:     parents,
			Refs:        refs,
			Author:      author,
			AuthorEmail: email,
			Timestamp:   tsSec * 1000,
			Subject:     subject,
			Body:        body,
		})
	}

	hasMore := false
	if len(commits) > opts.Limit {
		hasMore = true
		commits = commits[:opts.Limit]
	}
	return &HistoryResult{
		Repo:    repo,
		Commits: commits,
		HasMore: hasMore,
	}, nil
}

func parseGitRefs(raw string) []RefBadge {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, ",")
	out := make([]RefBadge, 0, len(parts))
	for _, p := range parts {
		item := strings.TrimSpace(p)
		if item == "" {
			continue
		}
		if strings.HasPrefix(item, "HEAD -> ") {
			branch := strings.TrimSpace(strings.TrimPrefix(item, "HEAD -> "))
			out = append(out, RefBadge{Name: branch, Kind: "head"})
			continue
		}
		if item == "HEAD" {
			out = append(out, RefBadge{Name: "HEAD", Kind: "head"})
			continue
		}
		if strings.HasPrefix(item, "tag: ") {
			tag := strings.TrimSpace(strings.TrimPrefix(item, "tag: "))
			out = append(out, RefBadge{Name: tag, Kind: "tag"})
			continue
		}
		if strings.Contains(item, "/") {
			// Skip symbolic remote HEAD pointers like origin/HEAD
			if strings.HasSuffix(item, "/HEAD") {
				continue
			}
			out = append(out, RefBadge{Name: item, Kind: "remote"})
			continue
		}
		out = append(out, RefBadge{Name: item, Kind: "branch"})
	}
	return out
}

func gitCommitDetail(ctx context.Context, repo RepoInfo, hash string) (*CommitDetail, error) {
	hash = strings.TrimSpace(hash)
	if !reGitHash.MatchString(hash) {
		return nil, errors.New("vcs: invalid git commit hash")
	}
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	// 1. Metadata
	metaOut, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024,
		"git", "show", "--no-patch", "--format=%H%x1f%h%x1f%P%x1f%D%x1f%an%x1f%ae%x1f%at%x1f%s%x1f%b", hash,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git show metadata: %s", msg)
	}
	fields := strings.Split(string(metaOut), "\x1f")
	if len(fields) < 8 {
		return nil, errors.New("vcs: unexpected git show metadata format")
	}
	parents := []string{}
	if pRaw := strings.TrimSpace(fields[2]); pRaw != "" {
		parents = strings.Fields(pRaw)
	}
	tsSec, _ := strconv.ParseInt(strings.TrimSpace(fields[6]), 10, 64)
	body := ""
	if len(fields) > 8 {
		body = strings.TrimSpace(fields[8])
	}
	commit := CommitEntry{
		Hash:        strings.TrimSpace(fields[0]),
		ShortHash:   strings.TrimSpace(fields[1]),
		Parents:     parents,
		Refs:        parseGitRefs(fields[3]),
		Author:      strings.TrimSpace(fields[4]),
		AuthorEmail: strings.TrimSpace(fields[5]),
		Timestamp:   tsSec * 1000,
		Subject:     strings.TrimSpace(fields[7]),
		Body:        body,
	}

	// 2. Changed files (handles root commits and merge commits cleanly via -m --first-parent)
	filesOut, stderr, trunc, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxCommandOutputBytes,
		"git", "diff-tree", "--no-commit-id", "--name-status", "-r", "--root", "-m", "--first-parent", "-z", hash,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git diff-tree: %s", msg)
	}

	tokens := bytes.Split(filesOut, []byte{0})
	files := make([]CommitFileChange, 0)
	for i := 0; i < len(tokens); i++ {
		code := string(tokens[i])
		if code == "" {
			continue
		}
		st := normalizeGitStatusChar(code[0])
		if (st == "R" || st == "C") && i+2 < len(tokens) {
			orig := string(tokens[i+1])
			dest := string(tokens[i+2])
			i += 2
			files = append(files, CommitFileChange{
				Path:     dest,
				OrigPath: orig,
				Status:   st,
			})
		} else if i+1 < len(tokens) {
			p := string(tokens[i+1])
			i++
			files = append(files, CommitFileChange{
				Path:   p,
				Status: st,
			})
		}
	}

	return &CommitDetail{
		Commit:    commit,
		Files:     files,
		Truncated: trunc,
	}, nil
}

func gitCommitDiff(ctx context.Context, repo RepoInfo, hash, relPath string) (*DiffResult, error) {
	hash = strings.TrimSpace(hash)
	if !reGitHash.MatchString(hash) {
		return nil, errors.New("vcs: invalid git commit hash")
	}
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	args := []string{"show", "--no-color", "--unified=3", "--format=", "-m", "--first-parent", hash}
	if relPath != "" {
		args = append(args, "--", relPath)
	}

	out, stderr, trunc, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxDiffBytes+4096, "git", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git show diff: %s", msg)
	}
	diffText, isBinary, truncated := truncateDiffText(out, trunc)
	return &DiffResult{
		Path:      relPath,
		Diff:      diffText,
		IsBinary:  isBinary,
		Truncated: truncated,
	}, nil
}

func gitStage(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	args := []string{"add"}
	if len(paths) == 0 {
		args = append(args, "-A")
	} else {
		args = append(args, "--")
		args = append(args, paths...)
	}
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "git", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git add: %s", msg)
	}
	return nil
}

func gitUnstage(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	args := []string{"reset", "HEAD"}
	if len(paths) > 0 {
		args = append(args, "--")
		args = append(args, paths...)
	}
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "git", args...)
	if err != nil {
		// Unborn HEAD (before initial commit): fallback to git rm --cached
		lower := strings.ToLower(stderr)
		if strings.Contains(lower, "ambiguous argument 'head'") || strings.Contains(lower, "failed to resolve 'head'") {
			rmArgs := []string{"rm", "--cached", "-q"}
			if len(paths) == 0 {
				rmArgs = append(rmArgs, "-r", "--", ".")
			} else {
				rmArgs = append(rmArgs, "--")
				rmArgs = append(rmArgs, paths...)
			}
			_, stderr2, _, err2 := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "git", rmArgs...)
			if err2 == nil {
				return nil
			}
			if stderr2 != "" {
				stderr = stderr2
			}
		}
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git reset: %s", msg)
	}
	return nil
}

func gitCommit(ctx context.Context, repo RepoInfo, message string) (*CommitResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	// Check current status: if nothing is staged yet, stage all changes automatically (VS Code smart commit).
	st, err := gitStatus(ctx, repo)
	if err != nil {
		return nil, err
	}
	hasStaged := false
	for _, ch := range st.Changes {
		if ch.Section == "staged" {
			hasStaged = true
			break
		}
	}
	if !hasStaged {
		if len(st.Changes) == 0 {
			return nil, errors.New("git commit: nothing to commit")
		}
		if err := gitStage(ctx, repo, nil); err != nil {
			return nil, err
		}
	}

	out, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024,
		"git", "commit", "-m", message,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git commit: %s", msg)
	}

	var hash string
	if revOut, _, _, revErr := runVCSCommand(ctx, workDir, defaultCommandTimeout, 1024, "git", "rev-parse", "--short", "HEAD"); revErr == nil {
		hash = strings.TrimSpace(string(revOut))
	}
	summary := strings.TrimSpace(string(out))
	if nl := strings.IndexByte(summary, '\n'); nl >= 0 {
		summary = strings.TrimSpace(summary[:nl])
	}
	return &CommitResult{
		Hash:    hash,
		Summary: summary,
	}, nil
}

func gitPull(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	out, stderr, _, err := runVCSCommand(ctx, workDir, networkCommandTimeout, 64*1024,
		"git", "pull", "--no-edit",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git pull: %s", msg)
	}
	summary := strings.TrimSpace(string(out))
	if summary == "" {
		summary = strings.TrimSpace(stderr)
	}
	return &ActionResult{Summary: summary}, nil
}

func gitFetch(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	out, stderr, _, err := runVCSCommand(ctx, workDir, networkCommandTimeout, 64*1024,
		"git", "fetch", "--all", "--prune",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git fetch: %s", msg)
	}
	summary := strings.TrimSpace(string(out))
	if summary == "" {
		summary = strings.TrimSpace(stderr)
	}
	return &ActionResult{Summary: summary}, nil
}

func gitPush(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	out, stderr, _, err := runVCSCommand(ctx, workDir, networkCommandTimeout, 64*1024,
		"git", "push",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("git push: %s", msg)
	}
	summary := strings.TrimSpace(string(out))
	if summary == "" {
		summary = strings.TrimSpace(stderr)
	}
	return &ActionResult{Summary: summary}, nil
}

func gitDiscard(ctx context.Context, repo RepoInfo, paths []string, section string) error {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}

	// If discarding staged changes, unstage first; for newly staged files absent from HEAD, remove them cleanly.
	if section == "staged" {
		if err := gitUnstage(ctx, repo, paths); err != nil {
			return err
		}
		for _, p := range paths {
			// Check if file exists in HEAD; if not, it was a brand-new staged file so delete it from disk.
			_, _, _, catErr := runVCSCommand(ctx, workDir, defaultCommandTimeout, 1024,
				"git", "cat-file", "-e", "HEAD:"+p,
			)
			if catErr != nil {
				if err := removeUntrackedPathsSafely(workDir, []string{p}); err != nil {
					return err
				}
				continue
			}
			_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024,
				"git", "checkout", "HEAD", "--", p,
			)
			if err != nil {
				msg := stderr
				if msg == "" {
					msg = err.Error()
				}
				return fmt.Errorf("git checkout %s: %s", p, msg)
			}
		}
		return nil
	}

	args := append([]string{"checkout", "--"}, paths...)
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "git", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git checkout: %s", msg)
	}
	return nil
}

func gitDeleteFiles(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RepoRoot
	if workDir == "" {
		workDir = repo.RootPath
	}
	args := append([]string{"rm", "-f", "-r", "--"}, paths...)
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "git", args...)
	if err != nil {
		// Fall back to removing untracked files if any path wasn't tracked in the index.
		if strings.Contains(strings.ToLower(stderr), "did not match any files") {
			return removeUntrackedPathsSafely(workDir, paths)
		}
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("git rm: %s", msg)
	}
	return nil
}
