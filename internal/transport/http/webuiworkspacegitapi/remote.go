package webuiworkspacegitapi

import (
	"context"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/gitsummary"
	"github.com/madou1217/ai_home/internal/transport/http/workspaceop"
)

func (handler *Handler) serveRemoteWorktrees(w http.ResponseWriter, r *http.Request, workspaceID string) {
	handler.operations.Read(w, r, func(ctx context.Context) (workspaceop.Result, error) {
		session, err := handler.remote.OpenSession(ctx, workspaceID)
		if err != nil {
			return workspaceop.Result{}, err
		}
		defer session.Close()
		worktrees, err := gitsummary.ListWorktrees(func(args []string, optional bool) (string, bool, error) {
			res, err := session.RunGit(ctx, args, maxRemoteGitBytes)
			if err != nil {
				return "", false, err
			}
			if !optional && res.Code != 0 {
				return string(res.Stdout), false, classifyRemoteGitFailure(res.Code, string(res.Stdout), string(res.Stderr))
			}
			return string(res.Stdout), res.Code == 0, nil
		})
		if err != nil {
			if strings.Contains(strings.ToLower(err.Error()), "not_a_git_repository") {
				return workspaceop.Result{Data: map[string]any{
					"ok": true, "remote": true, "isRepo": false, "worktrees": []gitsummary.Worktree{},
				}}, nil
			}
			return workspaceop.Result{}, err
		}
		return workspaceop.Result{Data: map[string]any{
			"ok": true, "remote": true, "isRepo": true, "worktrees": worktrees,
		}}, nil
	}, writeRemoteError)
}

func (handler *Handler) serveRemoteSummary(w http.ResponseWriter, r *http.Request, workspaceID string) {
	handler.operations.Read(w, r, func(ctx context.Context) (workspaceop.Result, error) {
		session, err := handler.remote.OpenSession(ctx, workspaceID)
		if err != nil {
			return workspaceop.Result{}, err
		}
		defer session.Close()
		// Read tracking and file state from one consistent status snapshot.
		summary, err := gitsummary.Read(func(args []string, optional bool) (string, bool, error) {
			res, err := session.RunGit(ctx, args, maxRemoteGitBytes)
			if err != nil {
				return "", false, err
			}
			if res.Truncated {
				return "", false, &gitErr{http.StatusRequestEntityTooLarge, "git_output_too_large", "远端 Git 状态过大，无法给出完整变更清单"}
			}
			if !optional && res.Code != 0 {
				return "", false, classifyRemoteGitFailure(res.Code, string(res.Stdout), string(res.Stderr))
			}
			return string(res.Stdout), res.Code == 0, nil
		})
		if err != nil {
			return workspaceop.Result{}, err
		}
		return workspaceop.Result{Data: map[string]any{
			"ok": true, "remote": true, "branch": summary.Branch, "upstream": summary.Upstream,
			"ahead": summary.Ahead, "behind": summary.Behind, "files": ParsePorcelain(summary.Files),
		}}, nil
	}, writeRemoteError)
}

func (handler *Handler) serveRemoteDiff(w http.ResponseWriter, r *http.Request, workspaceID, filePath string, staged bool) {
	handler.operations.Read(w, r, func(ctx context.Context) (workspaceop.Result, error) {
		session, err := handler.remote.OpenSession(ctx, workspaceID)
		if err != nil {
			return workspaceop.Result{}, err
		}
		defer session.Close()
		args := []string{"--literal-pathspecs", "diff", "--no-ext-diff", "--no-textconv", "--no-color", "--unified=3"}
		if staged {
			args = append(args, "--cached")
		}
		res, err := session.RunGit(ctx, append(args, "--", filePath), maxRemoteGitBytes)
		if err != nil {
			return workspaceop.Result{}, err
		}
		if res.Code != 0 {
			return workspaceop.Result{}, classifyRemoteGitFailure(res.Code, string(res.Stdout), string(res.Stderr))
		}
		return workspaceop.Result{Data: map[string]any{"ok": true, "path": filePath, "content": string(res.Stdout), "truncated": res.Truncated}}, nil
	}, writeRemoteError)
}
