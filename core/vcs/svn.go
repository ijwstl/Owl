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
		Repository  struct {
			Root string `xml:"root"`
		} `xml:"repository"`
		WCInfo struct {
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

func querySVNInfo(ctx context.Context, workDir string) (*svnInfoXML, string, error) {
	out, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "svn", "info", "--xml", "--non-interactive")
	if err != nil {
		return nil, stderr, err
	}
	var parsed svnInfoXML
	if err := xml.Unmarshal(out, &parsed); err != nil || len(parsed.Entries) == 0 {
		return nil, stderr, fmt.Errorf("svn info parse failed")
	}
	return &parsed, stderr, nil
}

func populateSVNSummary(ctx context.Context, repo *RepoInfo) {
	parsed, stderr, err := querySVNInfo(ctx, repo.RootPath)
	if err != nil {
		if stderr != "" {
			repo.Error = stderr
		}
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

	localTarget := filepath.FromSlash(relPath)
	out, stderr, trunc, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, maxDiffBytes+4096,
		"svn", "diff", "--non-interactive", "--", localTarget,
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn diff: %s", msg)
	}
	// Guard against SVN returning multi-file output if relPath is ambiguous.
	if isolated, ok := extractSVNSingleFileDiff(out, relPath, ""); ok {
		out = isolated
		trunc = false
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

	// Whole-revision diff requested explicitly.
	if relPath == "" {
		out, stderr, trunc, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096,
			"svn", "diff", "--non-interactive", "-c", rev,
		)
		if err != nil {
			msg := stderr
			if msg == "" {
				msg = err.Error()
			}
			return nil, fmt.Errorf("svn diff -c %s: %s", rev, msg)
		}
		diffText, isBinary, truncated := truncateDiffText(out, trunc)
		return &DiffResult{Path: "", Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
	}

	// Resolve exact working-copy relative prefix and repository root URL from `svn info --xml`.
	var repoRootURL, wcRelPrefix string
	if info, _, ierr := querySVNInfo(ctx, workDir); ierr == nil && len(info.Entries) > 0 {
		repoRootURL = strings.TrimRight(strings.TrimSpace(info.Entries[0].Repository.Root), "/")
		wcRelPrefix = strings.Trim(strings.TrimPrefix(strings.TrimSpace(info.Entries[0].RelativeURL), "^/"), "/")
	}

	localCandidate := ""
	normRel := strings.TrimPrefix(strings.ReplaceAll(relPath, "\\", "/"), "/")
	if wcRelPrefix != "" && strings.HasPrefix(normRel, wcRelPrefix+"/") {
		localCandidate = strings.TrimPrefix(normRel, wcRelPrefix+"/")
	}

	// 1. Try exact working-copy local path first (fast, avoids extra network round-trips when path exists).
	localTargets := make([]string, 0, 3)
	if localCandidate != "" {
		localTargets = append(localTargets, localCandidate)
	}
	if normRel != localCandidate {
		localTargets = append(localTargets, normRel)
	}
	if stripped := stripLeadingPathSegment(normRel); stripped != "" && stripped != localCandidate && stripped != normRel {
		localTargets = append(localTargets, stripped)
	}
	for _, cand := range localTargets {
		out, _, trunc, err := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096,
			"svn", "diff", "--non-interactive", "-c", rev, "--", filepath.FromSlash(cand),
		)
		if err == nil && len(out) > 0 {
			if isolated, ok := extractSVNSingleFileDiff(out, normRel, localCandidate); ok {
				out = isolated
				trunc = false
			}
			diffText, isBinary, truncated := truncateDiffText(out, trunc)
			return &DiffResult{Path: relPath, Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
		}
	}

	// 2. Try direct repository URL target (works accurately for deleted/renamed files and nested checkouts).
	if repoRootURL != "" {
		targetURL := repoRootURL + "/" + normRel + "@" + rev
		outURL, _, truncURL, errURL := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxDiffBytes+4096,
			"svn", "diff", "--non-interactive", "-c", rev, targetURL,
		)
		if errURL == nil && len(outURL) > 0 {
			if isolated, ok := extractSVNSingleFileDiff(outURL, normRel, localCandidate); ok {
				outURL = isolated
				truncURL = false
			}
			diffText, isBinary, truncated := truncateDiffText(outURL, truncURL)
			return &DiffResult{Path: relPath, Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
		}
	}

	// 3. Final fallback: fetch full revision diff and isolate ONLY the requested file section
	//    by splitting on `Index: ` headers — never dumping unrelated files' diffs.
	outAll, stderrAll, _, errAll := runVCSCommand(ctx, workDir, svnLogCommandTimeout, maxCommandOutputBytes,
		"svn", "diff", "--non-interactive", "-c", rev,
	)
	if errAll != nil {
		msg := stderrAll
		if msg == "" {
			msg = errAll.Error()
		}
		return nil, fmt.Errorf("svn diff -c %s: %s", rev, msg)
	}
	if isolated, ok := extractSVNSingleFileDiff(outAll, normRel, localCandidate); ok {
		diffText, isBinary, truncated := truncateDiffText(isolated, false)
		return &DiffResult{Path: relPath, Diff: diffText, IsBinary: isBinary, Truncated: truncated}, nil
	}
	return &DiffResult{Path: relPath, Diff: ""}, nil
}

// extractSVNSingleFileDiff parses SVN unified diff output split on `Index: <path>` boundaries
// and returns ONLY the section corresponding to targetRel (or localRel).
func extractSVNSingleFileDiff(fullDiff []byte, targetRel, localRel string) ([]byte, bool) {
	if len(fullDiff) == 0 {
		return nil, false
	}
	normTarget := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(targetRel), "\\", "/"), "/")
	normLocal := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(localRel), "\\", "/"), "/")
	if normTarget == "" && normLocal == "" {
		return nil, false
	}

	raw := strings.ReplaceAll(string(fullDiff), "\r\n", "\n")
	lines := strings.Split(raw, "\n")

	type diffSection struct {
		path  string
		start int
		end   int
	}
	var sections []diffSection
	for i, line := range lines {
		if strings.HasPrefix(line, "Index: ") {
			if len(sections) > 0 {
				sections[len(sections)-1].end = i
			}
			secPath := strings.TrimPrefix(strings.ReplaceAll(strings.TrimSpace(strings.TrimPrefix(line, "Index: ")), "\\", "/"), "/")
			sections = append(sections, diffSection{path: secPath, start: i, end: len(lines)})
		}
	}
	if len(sections) == 0 {
		return nil, false
	}

	// Pass 1: exact match against normLocal or normTarget.
	for _, sec := range sections {
		if (normLocal != "" && sec.path == normLocal) || (normTarget != "" && sec.path == normTarget) {
			return []byte(strings.Join(lines[sec.start:sec.end], "\n")), true
		}
	}
	// Pass 2: segment-aligned suffix match (e.g. target="proj/trunk/src/a.go" vs Index="src/a.go" or vice versa).
	for _, sec := range sections {
		if normTarget != "" && (strings.HasSuffix(normTarget, "/"+sec.path) || strings.HasSuffix(sec.path, "/"+normTarget)) {
			return []byte(strings.Join(lines[sec.start:sec.end], "\n")), true
		}
		if normLocal != "" && (strings.HasSuffix(normLocal, "/"+sec.path) || strings.HasSuffix(sec.path, "/"+normLocal)) {
			return []byte(strings.Join(lines[sec.start:sec.end], "\n")), true
		}
	}
	return nil, false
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

func svnUpdate(ctx context.Context, repo RepoInfo) (*ActionResult, error) {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}
	out, stderr, _, err := runVCSCommand(ctx, workDir, networkCommandTimeout, 64*1024,
		"svn", "update", "--non-interactive",
	)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = strings.TrimSpace(string(out))
		}
		if msg == "" {
			msg = err.Error()
		}
		return nil, fmt.Errorf("svn update: %s", msg)
	}
	summary := strings.TrimSpace(string(out))
	if summary == "" {
		summary = strings.TrimSpace(stderr)
	}
	return &ActionResult{Summary: summary}, nil
}

func svnRevert(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}
	if len(paths) == 0 {
		return errors.New("svn revert: no files specified")
	}
	args := []string{"revert", "--non-interactive", "-R", "--"}
	for _, p := range paths {
		args = append(args, filepath.FromSlash(p))
	}
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "svn", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("svn revert: %s", msg)
	}
	return nil
}

func svnDeleteFiles(ctx context.Context, repo RepoInfo, paths []string) error {
	workDir := repo.RootPath
	if workDir == "" {
		workDir = repo.RepoRoot
	}
	if len(paths) == 0 {
		return errors.New("svn delete: no files specified")
	}
	args := []string{"delete", "--force", "--non-interactive", "--"}
	for _, p := range paths {
		args = append(args, filepath.FromSlash(p))
	}
	_, stderr, _, err := runVCSCommand(ctx, workDir, defaultCommandTimeout, 64*1024, "svn", args...)
	if err != nil {
		msg := stderr
		if msg == "" {
			msg = err.Error()
		}
		return fmt.Errorf("svn delete: %s", msg)
	}
	return nil
}
