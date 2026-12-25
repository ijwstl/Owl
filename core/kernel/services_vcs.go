package kernel

import (
	"context"
	"fmt"
	"strings"

	"github.com/owl-agent/owl/core/vcs"
	"github.com/owl-agent/owl/pkg/sdk"
)

// ListVCSRepos inspects all mounted root directories of a workspace and returns detected Git/SVN repos.
func (s *WorkspaceService) ListVCSRepos(ctx context.Context, workspaceID string) ([]vcs.RepoInfo, error) {
	ctx = defaultCtx(ctx)
	ws, err := s.k.Workspaces.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	repos := make([]vcs.RepoInfo, 0, len(ws.Paths))
	seenRepoRoot := make(map[string]struct{}, len(ws.Paths))
	for _, wp := range ws.Paths {
		info, derr := vcs.DetectRepo(ctx, wp.ID, wp.Path)
		if derr != nil || info == nil {
			continue
		}
		info.Readonly = wp.Readonly
		dedupKey := string(info.Kind) + ":" + info.RepoRoot
		if _, dup := seenRepoRoot[dedupKey]; dup {
			continue
		}
		seenRepoRoot[dedupKey] = struct{}{}
		repos = append(repos, *info)
	}
	return repos, nil
}

func (s *WorkspaceService) resolveWorkspaceVCSRepo(ctx context.Context, workspaceID, pathID string) (*vcs.RepoInfo, error) {
	ctx = defaultCtx(ctx)
	ws, err := s.k.Workspaces.Get(ctx, workspaceID)
	if err != nil {
		return nil, err
	}
	pathID = strings.TrimSpace(pathID)
	for _, wp := range ws.Paths {
		if pathID != "" && wp.ID != pathID {
			continue
		}
		info, derr := vcs.DetectRepo(ctx, wp.ID, wp.Path)
		if derr != nil {
			return nil, derr
		}
		if info != nil {
			info.Readonly = wp.Readonly
			return info, nil
		}
		if pathID != "" {
			return nil, fmt.Errorf("%w: path %s is not a git or svn repository", sdk.ErrNotFound, pathID)
		}
	}
	return nil, fmt.Errorf("%w: no git or svn repository found in workspace %s", sdk.ErrNotFound, workspaceID)
}

// GetVCSStatus returns working-tree changes and branch/revision summary for a workspace repository.
func (s *WorkspaceService) GetVCSStatus(ctx context.Context, workspaceID, pathID string) (*vcs.StatusResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.Status(defaultCtx(ctx), *repo)
}

// GetVCSWorkingDiff returns a read-only unified diff for a changed working-tree file.
func (s *WorkspaceService) GetVCSWorkingDiff(ctx context.Context, workspaceID, pathID, file, section string) (*vcs.DiffResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.WorkingDiff(defaultCtx(ctx), *repo, file, section)
}

// GetVCSHistory returns paginated commit history (with Git parent hashes for graph rendering).
func (s *WorkspaceService) GetVCSHistory(ctx context.Context, workspaceID, pathID string, opts vcs.HistoryOptions) (*vcs.HistoryResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.History(defaultCtx(ctx), *repo, opts)
}

// GetVCSCommitDetail returns commit metadata and changed files for a commit/revision.
func (s *WorkspaceService) GetVCSCommitDetail(ctx context.Context, workspaceID, pathID, hash string) (*vcs.CommitDetail, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.CommitInfo(defaultCtx(ctx), *repo, hash)
}

// GetVCSCommitDiff returns a read-only unified diff for a commit or a file inside that commit.
func (s *WorkspaceService) GetVCSCommitDiff(ctx context.Context, workspaceID, pathID, hash, file string) (*vcs.DiffResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.CommitDiff(defaultCtx(ctx), *repo, hash, file)
}

// StageVCSFiles stages working-tree files in Git (or adds untracked files in SVN).
func (s *WorkspaceService) StageVCSFiles(ctx context.Context, workspaceID, pathID string, files []string) error {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return err
	}
	return vcs.Stage(defaultCtx(ctx), *repo, files)
}

// UnstageVCSFiles unstages files from the Git index.
func (s *WorkspaceService) UnstageVCSFiles(ctx context.Context, workspaceID, pathID string, files []string) error {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return err
	}
	return vcs.Unstage(defaultCtx(ctx), *repo, files)
}

// CommitVCS commits staged (or all on Git when none staged) changes with the given message.
func (s *WorkspaceService) CommitVCS(ctx context.Context, workspaceID, pathID, message string) (*vcs.CommitResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.Commit(defaultCtx(ctx), *repo, message)
}

// PullVCS pulls/updates remote changes (`git pull` or `svn update`).
func (s *WorkspaceService) PullVCS(ctx context.Context, workspaceID, pathID string) (*vcs.ActionResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.Pull(defaultCtx(ctx), *repo)
}

// FetchVCS fetches remote Git branches and refs (`git fetch --all --prune`).
func (s *WorkspaceService) FetchVCS(ctx context.Context, workspaceID, pathID string) (*vcs.ActionResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.Fetch(defaultCtx(ctx), *repo)
}

// PushVCS pushes local Git commits to upstream remote (`git push`).
func (s *WorkspaceService) PushVCS(ctx context.Context, workspaceID, pathID string) (*vcs.ActionResult, error) {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return nil, err
	}
	return vcs.Push(defaultCtx(ctx), *repo)
}

// DiscardVCSFiles reverts tracked working-tree changes or deletes untracked files safely.
func (s *WorkspaceService) DiscardVCSFiles(ctx context.Context, workspaceID, pathID string, files []string, section string) error {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return err
	}
	return vcs.Discard(defaultCtx(ctx), *repo, files, section)
}

// DeleteVCSFiles deletes tracked or untracked files via `git rm -f` / `svn delete --force` / local remove.
func (s *WorkspaceService) DeleteVCSFiles(ctx context.Context, workspaceID, pathID string, files []string, section string) error {
	repo, err := s.resolveWorkspaceVCSRepo(ctx, workspaceID, pathID)
	if err != nil {
		return err
	}
	return vcs.DeleteFiles(defaultCtx(ctx), *repo, files, section)
}
