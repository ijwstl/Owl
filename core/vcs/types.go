package vcs

// Kind identifies the version control system backing a workspace directory.
type Kind string

const (
	KindGit Kind = "git"
	KindSVN Kind = "svn"
)

// RepoInfo summarizes a detected Git or SVN repository attached to a workspace root path.
type RepoInfo struct {
	PathID      string `json:"path_id"`
	Name        string `json:"name"`
	RootPath    string `json:"root_path"`
	RepoRoot    string `json:"repo_root"`
	Kind        Kind   `json:"kind"`
	Branch      string `json:"branch,omitempty"`
	Revision    string `json:"revision,omitempty"`
	Upstream    string `json:"upstream,omitempty"`
	Ahead       int    `json:"ahead,omitempty"`
	Behind      int    `json:"behind,omitempty"`
	Readonly    bool   `json:"readonly,omitempty"`
	ToolMissing bool   `json:"tool_missing,omitempty"`
	Error       string `json:"error,omitempty"`
}

// CommitResult summarizes a completed Git or SVN commit operation.
type CommitResult struct {
	Hash    string `json:"hash,omitempty"`
	Summary string `json:"summary,omitempty"`
}

// ActionResult summarizes a pull, update, fetch, push, discard, or delete VCS operation.
type ActionResult struct {
	Summary string `json:"summary,omitempty"`
}

// ChangeEntry represents a single modified/added/deleted/untracked file in the working tree.
type ChangeEntry struct {
	Path     string `json:"path"`
	OrigPath string `json:"orig_path,omitempty"`
	Status   string `json:"status"`  // M | A | D | R | C | U | ? | !
	Section  string `json:"section"` // staged | unstaged | untracked | conflicted
}

// StatusResult returns the repository summary plus working tree changes.
type StatusResult struct {
	Repo    RepoInfo      `json:"repo"`
	Changes []ChangeEntry `json:"changes"`
}

// RefBadge represents a branch, remote branch, tag, or HEAD decoration on a Git commit.
type RefBadge struct {
	Name string `json:"name"`
	Kind string `json:"kind"` // head | branch | remote | tag
}

// CommitEntry represents a single commit (Git) or revision (SVN).
type CommitEntry struct {
	Hash        string     `json:"hash"`
	ShortHash   string     `json:"short_hash"`
	Parents     []string   `json:"parents"`
	Refs        []RefBadge `json:"refs,omitempty"`
	Author      string     `json:"author"`
	AuthorEmail string     `json:"author_email,omitempty"`
	Timestamp   int64      `json:"timestamp"`
	Subject     string     `json:"subject"`
	Body        string     `json:"body,omitempty"`
}

// HistoryResult returns paginated commit history for a repository.
type HistoryResult struct {
	Repo    RepoInfo      `json:"repo"`
	Commits []CommitEntry `json:"commits"`
	HasMore bool          `json:"has_more"`
}

// CommitFileChange lists a file modified within a specific commit/revision.
type CommitFileChange struct {
	Path     string `json:"path"`
	OrigPath string `json:"orig_path,omitempty"`
	Status   string `json:"status"` // M | A | D | R | C
}

// CommitDetail describes a single commit and its changed files.
type CommitDetail struct {
	Commit    CommitEntry        `json:"commit"`
	Files     []CommitFileChange `json:"files"`
	Truncated bool               `json:"truncated,omitempty"`
}

// DiffResult holds a unified diff snippet for a working-tree file or commit file.
type DiffResult struct {
	Path      string `json:"path"`
	Diff      string `json:"diff"`
	Truncated bool   `json:"truncated,omitempty"`
	IsBinary  bool   `json:"is_binary,omitempty"`
}

// HistoryOptions controls commit log pagination and branch scope.
type HistoryOptions struct {
	Limit       int
	Skip        int
	AllBranches bool
	BeforeRev   string // SVN pagination cursor (exclusive upper revision)
}
