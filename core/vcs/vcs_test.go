package vcs

import (
	"context"
	"encoding/xml"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

func runGit(t *testing.T, dir string, args ...string) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = dir
	cmd.Env = append(os.Environ(),
		"GIT_AUTHOR_NAME=Owl Tester",
		"GIT_AUTHOR_EMAIL=tester@owl.local",
		"GIT_COMMITTER_NAME=Owl Tester",
		"GIT_COMMITTER_EMAIL=tester@owl.local",
	)
	out, err := cmd.CombinedOutput()
	if err != nil {
		t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
	}
}

func TestGitEndToEndStatusHistoryAndDiff(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}

	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "sample-git")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	runGit(t, repoDir, "init", "-b", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Owl\nLine 1\n"), 0o644); err != nil {
		t.Fatalf("write README: %v", err)
	}
	runGit(t, repoDir, "add", "README.md")
	runGit(t, repoDir, "commit", "-m", "feat: initial commit")

	// Create a feature branch + merge commit to test parent hashes & refs for Git Graph.
	runGit(t, repoDir, "checkout", "-b", "feat/graph")
	if err := os.WriteFile(filepath.Join(repoDir, "feature.txt"), []byte("hello graph\n"), 0o644); err != nil {
		t.Fatalf("write feature: %v", err)
	}
	runGit(t, repoDir, "add", "feature.txt")
	runGit(t, repoDir, "commit", "-m", "feat: add graph file")

	runGit(t, repoDir, "checkout", "main")
	if err := os.WriteFile(filepath.Join(repoDir, "main.txt"), []byte("main work\n"), 0o644); err != nil {
		t.Fatalf("write main: %v", err)
	}
	runGit(t, repoDir, "add", "main.txt")
	runGit(t, repoDir, "commit", "-m", "chore: main commit")
	runGit(t, repoDir, "merge", "--no-ff", "feat/graph", "-m", "Merge feat/graph")

	// Create staged, unstaged, and untracked working-tree changes.
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Owl\nLine 1\nStaged change\n"), 0o644); err != nil {
		t.Fatalf("write staged README: %v", err)
	}
	runGit(t, repoDir, "add", "README.md")
	if err := os.WriteFile(filepath.Join(repoDir, "README.md"), []byte("# Owl\nLine 1\nStaged change\nUnstaged change\n"), 0o644); err != nil {
		t.Fatalf("write unstaged README: %v", err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, "new_note.txt"), []byte("brand new line\n"), 0o644); err != nil {
		t.Fatalf("write untracked: %v", err)
	}

	// 1. DetectRepo
	repo, err := DetectRepo(ctx, "path-1", repoDir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if repo == nil || repo.Kind != KindGit || repo.Branch != "main" {
		t.Fatalf("unexpected repo: %+v", repo)
	}

	// 2. Status
	st, err := Status(ctx, *repo)
	if err != nil {
		t.Fatalf("Status: %v", err)
	}
	var hasStaged, hasUnstaged, hasUntracked bool
	for _, ch := range st.Changes {
		if ch.Path == "README.md" && ch.Section == "staged" && ch.Status == "M" {
			hasStaged = true
		}
		if ch.Path == "README.md" && ch.Section == "unstaged" && ch.Status == "M" {
			hasUnstaged = true
		}
		if ch.Path == "new_note.txt" && ch.Section == "untracked" && ch.Status == "?" {
			hasUntracked = true
		}
	}
	if !hasStaged || !hasUnstaged || !hasUntracked {
		t.Fatalf("expected staged+unstaged+untracked changes, got: %+v", st.Changes)
	}

	// 3. Working Diff (staged, unstaged, untracked, and traversal rejection)
	stagedDiff, err := WorkingDiff(ctx, *repo, "README.md", "staged")
	if err != nil || !strings.Contains(stagedDiff.Diff, "+Staged change") {
		t.Fatalf("unexpected staged diff: %+v err=%v", stagedDiff, err)
	}
	unstagedDiff, err := WorkingDiff(ctx, *repo, "README.md", "unstaged")
	if err != nil || !strings.Contains(unstagedDiff.Diff, "+Unstaged change") {
		t.Fatalf("unexpected unstaged diff: %+v err=%v", unstagedDiff, err)
	}
	untrackedDiff, err := WorkingDiff(ctx, *repo, "new_note.txt", "untracked")
	if err != nil || !strings.Contains(untrackedDiff.Diff, "+brand new line") {
		t.Fatalf("unexpected untracked diff: %+v err=%v", untrackedDiff, err)
	}
	if _, err := WorkingDiff(ctx, *repo, "../secret.txt", "unstaged"); err == nil {
		t.Fatal("expected path traversal rejection")
	}

	// 4. History & merge parents
	hist, err := History(ctx, *repo, HistoryOptions{Limit: 10, AllBranches: true})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(hist.Commits) != 4 {
		t.Fatalf("expected 4 commits, got %d", len(hist.Commits))
	}
	if len(hist.Commits[0].Parents) != 2 {
		t.Fatalf("expected merge commit with 2 parents, got %+v", hist.Commits[0].Parents)
	}

	// 5. Commit detail & commit file diff
	detail, err := CommitInfo(ctx, *repo, hist.Commits[1].Hash)
	if err != nil {
		t.Fatalf("CommitInfo: %v", err)
	}
	if len(detail.Files) == 0 {
		t.Fatalf("expected changed files in commit detail")
	}
	cDiff, err := CommitDiff(ctx, *repo, hist.Commits[1].Hash, detail.Files[0].Path)
	if err != nil || cDiff.Diff == "" {
		t.Fatalf("expected non-empty commit diff, got %+v err=%v", cDiff, err)
	}

	// 6. Readonly guard must block stage/unstage/commit
	roRepo := *repo
	roRepo.Readonly = true
	if err := Stage(ctx, roRepo, []string{"new_note.txt"}); err == nil {
		t.Fatal("expected readonly Stage error")
	}
	if _, err := Commit(ctx, roRepo, "should fail"); err == nil {
		t.Fatal("expected readonly Commit error")
	}

	// 7. Unstage + Stage + Commit flow
	if err := Unstage(ctx, *repo, []string{"README.md"}); err != nil {
		t.Fatalf("Unstage: %v", err)
	}
	if err := Stage(ctx, *repo, []string{"new_note.txt"}); err != nil {
		t.Fatalf("Stage new_note.txt: %v", err)
	}
	commitRes, err := Commit(ctx, *repo, "feat: add new note")
	if err != nil {
		t.Fatalf("Commit: %v", err)
	}
	if commitRes.Hash == "" {
		t.Fatalf("expected non-empty commit hash, got %+v", commitRes)
	}
	histAfter, err := History(ctx, *repo, HistoryOptions{Limit: 10, AllBranches: true})
	if err != nil || len(histAfter.Commits) != 5 || histAfter.Commits[0].Subject != "feat: add new note" {
		t.Fatalf("expected 5 commits with new commit on top, got %+v err=%v", histAfter, err)
	}
}

func TestSVNXMLParsingAndBranchExtraction(t *testing.T) {
	// Verify SVN status XML mapping
	statusSample := `<?xml version="1.0" encoding="UTF-8"?>
<status>
  <target path=".">
    <entry path="src/app.go"><wc-status item="modified" props="none"/></entry>
    <entry path="src/new.go"><wc-status item="unversioned" props="none"/></entry>
    <entry path="src/old.go"><wc-status item="deleted" props="none"/></entry>
    <entry path="src/conflict.go"><wc-status item="conflicted" props="none"/></entry>
  </target>
</status>`
	var parsed svnStatusXML
	if err := xml.Unmarshal([]byte(statusSample), &parsed); err != nil {
		t.Fatalf("xml unmarshal: %v", err)
	}
	if len(parsed.Targets) != 1 || len(parsed.Targets[0].Entries) != 4 {
		t.Fatalf("unexpected entries: %+v", parsed)
	}
	st, sec, ok := mapSVNStatus("modified", "none")
	if !ok || st != "M" || sec != "unstaged" {
		t.Fatalf("unexpected modified map: %s %s %v", st, sec, ok)
	}
	st, sec, ok = mapSVNStatus("unversioned", "none")
	if !ok || st != "?" || sec != "untracked" {
		t.Fatalf("unexpected unversioned map: %s %s %v", st, sec, ok)
	}
	st, sec, ok = mapSVNStatus("conflicted", "none")
	if !ok || st != "U" || sec != "conflicted" {
		t.Fatalf("unexpected conflicted map: %s %s %v", st, sec, ok)
	}

	if got := extractSVNBranchLabel("^/branches/release-1.0", ""); got != "branches/release-1.0" {
		t.Fatalf("got %q, want branches/release-1.0", got)
	}
	if got := extractSVNBranchLabel("^/trunk", ""); got != "trunk" {
		t.Fatalf("got %q, want trunk", got)
	}
}

func TestDetectRepoNonVCSDirectory(t *testing.T) {
	dir := t.TempDir()
	repo, err := DetectRepo(context.Background(), "p1", dir)
	if err != nil {
		t.Fatalf("DetectRepo: %v", err)
	}
	if repo != nil {
		t.Fatalf("expected nil for plain directory, got %+v", repo)
	}
}

func TestExtractSVNSingleFileDiffIsolatesTargetFile(t *testing.T) {
	multiDiff := strings.Join([]string{
		"Index: src/alpha.go",
		"===================================================================",
		"--- src/alpha.go\t(revision 10)",
		"+++ src/alpha.go\t(revision 11)",
		"@@ -1,2 +1,3 @@",
		" package src",
		"+// alpha change",
		"Index: src/beta.go",
		"===================================================================",
		"--- src/beta.go\t(revision 10)",
		"+++ src/beta.go\t(revision 11)",
		"@@ -1,2 +1,3 @@",
		" package src",
		"+// beta change",
	}, "\n")

	got, ok := extractSVNSingleFileDiff([]byte(multiDiff), "myrepo/trunk/src/beta.go", "src/beta.go")
	if !ok {
		t.Fatal("expected single file section extracted")
	}
	text := string(got)
	if !strings.Contains(text, "+// beta change") {
		t.Fatalf("expected beta change in isolated diff, got:\n%s", text)
	}
	if strings.Contains(text, "alpha.go") || strings.Contains(text, "alpha change") {
		t.Fatalf("isolated diff leaked unrelated file:\n%s", text)
	}
}

func TestGitDateOrderAcrossBranchesAndDiscardDelete(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("git binary not installed")
	}
	ctx := context.Background()
	repoDir := filepath.Join(t.TempDir(), "branch-order-git")
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	runGitAt := func(date string, args ...string) {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir = repoDir
		cmd.Env = append(os.Environ(),
			"GIT_AUTHOR_NAME=Owl",
			"GIT_AUTHOR_EMAIL=owl@local",
			"GIT_COMMITTER_NAME=Owl",
			"GIT_COMMITTER_EMAIL=owl@local",
			"GIT_AUTHOR_DATE="+date,
			"GIT_COMMITTER_DATE="+date,
		)
		if out, err := cmd.CombinedOutput(); err != nil {
			t.Fatalf("git %v failed: %v\n%s", args, err, string(out))
		}
	}

	runGitAt("2025-01-01T00:00:00Z", "init", "-b", "main")
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("v1\n"), 0o644)
	runGitAt("2025-01-01T00:00:00Z", "add", "a.txt")
	runGitAt("2025-01-01T00:00:00Z", "commit", "-m", "root")

	// Create 3 commits on main (older)
	for i, d := range []string{"2025-01-02T00:00:00Z", "2025-01-03T00:00:00Z", "2025-01-04T00:00:00Z"} {
		_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte(strings.Repeat("m", i+2)+"\n"), 0o644)
		runGitAt(d, "add", "a.txt")
		runGitAt(d, "commit", "-m", "main-"+string(rune('1'+i)))
	}

	// Create a newer commit on another branch, then switch back to main!
	runGitAt("2025-01-05T00:00:00Z", "checkout", "-b", "other-branch")
	_ = os.WriteFile(filepath.Join(repoDir, "other.txt"), []byte("fresh\n"), 0o644)
	runGitAt("2025-01-05T00:00:00Z", "add", "other.txt")
	runGitAt("2025-01-05T00:00:00Z", "commit", "-m", "other-branch-latest")
	runGitAt("2025-01-05T00:00:00Z", "checkout", "main")

	repo, err := DetectRepo(ctx, "p1", repoDir)
	if err != nil || repo == nil {
		t.Fatalf("DetectRepo: %v", err)
	}

	// Even with Limit=2 while checked out on main, --date-order surfaces other-branch's newest commit first!
	hist, err := History(ctx, *repo, HistoryOptions{Limit: 2, AllBranches: true})
	if err != nil {
		t.Fatalf("History: %v", err)
	}
	if len(hist.Commits) == 0 || hist.Commits[0].Subject != "other-branch-latest" {
		t.Fatalf("expected other-branch-latest on top with --date-order, got %+v", hist.Commits)
	}

	// Modify tracked file & add untracked file, then verify Discard reverts tracked and deletes untracked.
	_ = os.WriteFile(filepath.Join(repoDir, "a.txt"), []byte("dirty\n"), 0o644)
	_ = os.WriteFile(filepath.Join(repoDir, "temp_untracked.txt"), []byte("junk\n"), 0o644)

	if err := Discard(ctx, *repo, []string{"a.txt"}, "unstaged"); err != nil {
		t.Fatalf("Discard tracked failed: %v", err)
	}
	gotA, _ := os.ReadFile(filepath.Join(repoDir, "a.txt"))
	if strings.TrimSpace(string(gotA)) == "dirty" {
		t.Fatalf("expected a.txt reverted, still got %q", string(gotA))
	}

	if err := Discard(ctx, *repo, []string{"temp_untracked.txt"}, "untracked"); err != nil {
		t.Fatalf("Discard untracked failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "temp_untracked.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected temp_untracked.txt deleted, stat err=%v", err)
	}

	// Verify DeleteFiles removes tracked file cleanly.
	if err := DeleteFiles(ctx, *repo, []string{"a.txt"}, "unstaged"); err != nil {
		t.Fatalf("DeleteFiles failed: %v", err)
	}
	if _, err := os.Stat(filepath.Join(repoDir, "a.txt")); !os.IsNotExist(err) {
		t.Fatalf("expected a.txt removed by DeleteFiles, stat err=%v", err)
	}
}
