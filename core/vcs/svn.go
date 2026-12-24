package vcs

import (
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"time"
)

var reSVNRev = regexp.MustCompile(`^[0-9]+$`)

type svnInfoXML struct {
	Entries []struct {
		Revision    string `xml:"revision,attr"`
		URL         string `xml:"url"`
		RelativeURL string `xml:"relative-url"`
		WCInfo      struct {
			WCRootAbsPath string `xml:"wcroot-abspath"`
		} `xml:"wc-info"`
	} `xml:"entry"`
}

type svnStatusXML struct {
	Targets []struct {
		Entries []struct {
			Path     string `xml:"path,attr"`
			WCStatus struct {
				Item  string `xml:"item,attr"`
				Props string `xml:"props,attr"`
			} `xml:"wc-status"`
		} `xml:"entry"`
	} `xml:"target"`
}

type svnLogXML struct {
	Entries []struct {
		Revision string `xml:"revision,attr"`
		Author   string `xml:"author"`
		Date     string `xml:"date"`
		Msg      string `xml:"msg"`
		Paths    struct {
			Items []struct {
				Action       string `xml:"action,attr"`
				CopyFromPath string `xml:"copyfrom-path,attr"`
				Path         string `xml:",chardata"`
			} `xml:"path"`
		} `xml:"paths"`
	} `xml:"logentry"`
}

func populateSVNSummary(ctx context.Context, repo *RepoInfo) {
	out, stderr, _, err := runVCSCommand(ctx, repo.RootPath, defaultCommandTimeout, 64*1024, "svn", "info", "--xml", "--non-interactive")
	if err != nil {
		if stderr != "" {
			repo.Error = stderr
		}
		return
	}
	var parsed svnInfoXML
	if err := xml.Unmarshal(out, &parsed); err != nil || len(parsed.Entries) == 0 {
		return
	}
	entry := parsed.Entries[0]
	if wcRoot := strings.TrimSpace(entry.WCInfo.WCRootAbsPath); wcRoot != "" {
		repo.RepoRoot = wcRoot
	}
	if rev := strings.TrimSpace(entry.Revision); rev != "" {
		repo.Revision = "r" + rev
	}
	repo.Branch = extractSVNBranchLabel(entry.RelativeURL, entry.URL)
}

func extractSVNBranchLabel(relURL, fullURL string) string {
	s := strings.TrimSpace(relURL)
	if s == "" {
		s = strings.TrimSpace(fullURL)
	}
	s = strings.TrimPrefix(s, "^/")
	s = strings.TrimSuffix(s, "/")
	if s == "" {
		return "trunk"
	}
	// Strip scheme://host for full URLs
	if idx := strings.Index(s, "://"); idx >= 0 {
		rest := s[idx+3:]
		if slash := strings.Index(rest, "/"); slash >= 0 {
			s = rest[slash+1:]
		}
	}
	parts := strings.Split(s, "/")
	if len(parts) >= 2 {
		// e.g. branches/feature-x or tags/v1.0
		lastTwo := parts[len(parts)-2] + "/" + parts[len(parts)-1]
		if parts[len(parts)-2] == "branches" || parts[len(parts)-2] == "tags" {
			return lastTwo
		}
	}
	return parts[len(parts)-1]
}

func svnStatus(ctx context.Context, repo RepoInfo) (*StatusResult, error) {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}

	// Refresh summary metadata (revision/branch) cleanly.
	populateSVNSummary(ctx, &repo)

	out, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxCommandOutputBytes,
		"svn", "status", "--xml", "--non-interactive",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn status: %s", msg)
	}

	var parsed svnStatusXML
	if err := xml.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("svn status parse xml: %w", err)
	}

	changes := make([]ChangeEntry, 0)
	for _, tgt := range parsed.Targets {
		for _, entry := range tgt.Entries {
			item := strings.ToLower(strings.TrimSpace(entry.WCStatus.Item))
			props := strings.ToLower(strings.TrimSpace(entry.WCStatus.Props))
			status, section, include := mapSVNStatus(item, props)
			if !include {
				continue
			}
			rel := filepath.ToSlash(strings.TrimSpace(entry.Path))
			if rel == "" || rel == "." {
				continue
			}
			changes = append(changes, ChangeEntry{
				Path:    rel,
				Status:  status,
				Section: section,
			})
		}
	}

	return &StatusResult{
		Repo:    repo,
		Changes: changes,
	}, nil
}

func mapSVNStatus(item, props string) (status, section string, include bool) {
	switch item {
	case "modified":
		return "M", "unstaged", true
	case "added":
		return "A", "unstaged", true
	case "deleted":
		return "D", "unstaged", true
	case "replaced":
		return "R", "unstaged", true
	case "conflicted":
		return "U", "conflicted", true
	case "unversioned":
		return "?", "untracked", true
	case "missing", "obstructed":
		return "!", "unstaged", true
	case "normal", "none", "":
		if props == "modified" {
			return "M", "unstaged", true
		}
		if props == "conflicted" {
			return "U", "conflicted", true
		}
		return "", "", false
	default:
		return "", "", false
	}
}

func svnWorkingDiff(ctx context.Context, repo RepoInfo, relPath, section string) (*DiffResult, error) {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}

	if section == "untracked" {
		return buildUntrackedFileDiff(workDir, relPath)
	}

	out, stderr, trunc, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxDiffBytes+4096,
		"svn", "diff", "--non-interactive", "--", relPath,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn diff: %s", msg)
	}
	diffText, isBinary, truncated := truncateDiffText(out, trunc)
	return &DiffResult{
		Path:      relPath,
		Diff:      diffText,
		IsBinary:  isBinary,
		Truncated: truncated,
	}, nil
}

func svnHistory(ctx context.Context, repo RepoInfo, opts HistoryOptions) (*HistoryResult, error) {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}

	args := []string{
		"log",
		"--xml",
		"--non-interactive",
		"-l", strconv.Itoa(opts.Limit + 1),
	}
	if before := strings.TrimPrefix(strings.TrimSpace(opts.BeforeRev), "r"); before != "" {
		if !reSVNRev.MatchString(before) {
			return nil, errors.New("vcs: invalid svn before_rev")
		}
		if revNum, err := strconv.Atoi(before); err == nil && revNum > 1 {
			args = append(args, "-r", fmt.Sprintf("%d:1", revNum-1))
		} else {
			return &HistoryResult{Repo: repo, Commits: []CommitEntry{}, HasMore: false}, nil
		}
	}

	out, stderr, _, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxCommandOutputBytes, "svn", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn log: %s", msg)
	}

	var parsed svnLogXML
	if err := xml.Unmarshal(out, &parsed); err != nil {
		return nil, fmt.Errorf("svn log parse xml: %w", err)
	}

	commits := make([]CommitEntry, 0, len(parsed.Entries))
	for _, entry := range parsed.Entries {
		rev := strings.TrimSpace(entry.Revision)
		if rev == "" {
			continue
		}
		tsMs := parseSVNDate(entry.Date)
		subject, body := splitCommitMessage(entry.Msg)
		commits = append(commits, CommitEntry{
			Hash:      rev,
			ShortHash: "r" + rev,
			Parents:   []string{},
			Author:    strings.TrimSpace(entry.Author),
			Timestamp: tsMs,
			Subject:   subject,
			Body:      body,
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

func svnCommitDetail(ctx context.Context, repo RepoInfo, rev string) (*CommitDetail, error) {
	rev = strings.TrimPrefix(strings.TrimSpace(rev), "r")
	if !reSVNRev.MatchString(rev) {
		return nil, errors.New("vcs: invalid svn revision")
	}
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}

	out, stderr, trunc, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxCommandOutputBytes,
		"svn", "log", "--xml", "-v", "--non-interactive", "-r", rev,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn log -r %s: %s", rev, msg)
	}

	var parsed svnLogXML
	if err := xml.Unmarshal(out, &parsed); err != nil || len(parsed.Entries) == 0 {
		return nil, fmt.Errorf("svn log -r %s: revision not found", rev)
	}

	entry := parsed.Entries[0]
	subject, body := splitCommitMessage(entry.Msg)
	files := make([]CommitFileChange, 0, len(entry.Paths.Items))
	for _, p := range entry.Paths.Items {
		act := strings.ToUpper(strings.TrimSpace(p.Action))
		if act == "" {
			act = "M"
		}
		pathStr := strings.TrimPrefix(strings.TrimSpace(p.Path), "/")
		origStr := strings.TrimPrefix(strings.TrimSpace(p.CopyFromPath), "/")
		files = append(files, CommitFileChange{
			Path:     pathStr,
			OrigPath: origStr,
			Status:   act,
		})
	}

	return &CommitDetail{
		Commit: CommitEntry{
			Hash:      rev,
			ShortHash: "r" + rev,
			Parents:   []string{},
			Author:    strings.TrimSpace(entry.Author),
			Timestamp: parseSVNDate(entry.Date),
			Subject:   subject,
			Body:      body,
		},
		Files:     files,
		Truncated: trunc,
	}, nil
}

func svnCommitDiff(ctx context.Context, repo RepoInfo, rev, relPath string) (*DiffResult, error) {
	rev = strings.TrimPrefix(strings.TrimSpace(rev), "r")
	if !reSVNRev.MatchString(rev) {
		return nil, errors.New("vcs: invalid svn revision")
	}
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}

	args := []string{"diff", "--non-interactive", "-c", rev}
	if relPath != "" {
		// In SVN log -v, paths are repo-root relative (e.g. trunk/foo.go); try matching local path first,
		// otherwise pass whole revision diff filtered or let svn diff handle local relative path.
		args = append(args, "--", relPath)
	}

	out, stderr, trunc, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096, "svn", args...)
	if err != nil && relPath != "" {
		// Fallback: SVN log -v reports repository-relative paths (like trunk/src/a.go) while working copy is at trunk/.
		// Retry stripping leading branch prefix segments if needed, or diff whole revision.
		if trimmed := stripLeadingPathSegment(relPath); trimmed != "" {
			out2, _, trunc2, err2 := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096,
				"svn", "diff", "--non-interactive", "-c", rev, "--", trimmed,
			)
			if err2 == nil && len(out2) > 0 {
				diffText, isBinary, truncated := truncateDiffText(out2, trunc2)
				return &DiffResult{Path: relPath, Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
			}
		}
		// Final fallback: diff the whole revision so user still sees the change.
		outAll, stderrAll, truncAll, errAll := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096,
			"svn", "diff", "--non-interactive", "-c", rev,
		)
		if errAll == nil {
			diffText, isBinary, truncated := truncateDiffText(outAll, truncAll)
			return &DiffResult{Path: relPath, Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
		}
		if stderrAll != "" {
			stderr = stderrAll
		}
		return nil, fmt.Errorf("svn diff -c %s: %s", rev, stderr)
	}
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn diff -c %s: %s", rev, msg)
	}

	diffText, isBinary, truncated := truncateDiffText(out, trunc)
	return &DiffResult{
		Path:      relPath,
		Diff:      diffText,
		IsBinary:  isBinary,
		Truncated: truncated,
	}, nil
}

func stripLeadingPathSegment(p string) string {
	parts := strings.Split(p, "/")
	if len(parts) <= 1 {
		return ""
	}
	// Handle both trunk/foo -> foo and branches/feat/foo -> foo
	if (parts[0] == "branches" || parts[0] == "tags") && len(parts) > 2 {
		return strings.Join(parts[2:], "/")
	}
	return strings.Join(parts[1:], "/")
}

func parseSVNDate(raw string) int64 {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if t, err := time.Parse(layout, raw); err == nil {
			return t.UnixMilli()
		}
	}
	return 0
}

func splitCommitMessage(msg string) (subject, body string) {
	trimmed := strings.TrimSpace(strings.ReplaceAll(msg, "\r\n", "\n"))
	if trimmed == "" {
		return "(no message)", ""
	}
	if idx := strings.IndexByte(trimmed, '\n'); idx >= 0 {
		return strings.TrimSpace(trimmed[:idx]), strings.TrimSpace(trimmed[idx+1:])
	}
	return trimmed, ""
}

var reSVNCommittedRev = regexp.MustCompile(`Committed revision (\d+)`)

func svnAdd(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}
	if len(paths) == 0 {
		return errors.New("svn add: no files specified")
	}
	args := append([]string{"add", "--non-interactive", "--"}, paths...)
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "svn", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("svn add: %s", msg)
	}
	return nil
}

func svnCommit(ctx context.Context, repo RepoInfo, message string) (*CommitResult, error) {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}
	out, stderr, _, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, 64*1024,
		"svn", "commit", "--non-interactive", "-m", message,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn commit: %s", msg)
	}
	text := strings.TrimSpace(string(out))
	rev := ""
	if m := reSVNCommittedRev.FindStringSubmatch(text); len(m) >= 2 {
		rev = "r" + m[1]
	}
	return &CommitResult{
		Hash:    rev,
		Summary: text,
	}, nil
}
