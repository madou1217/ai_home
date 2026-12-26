package gitsummary

import (
	"bytes"
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"
)

const localWorktreeTimeout = 5 * time.Second

// Worktree 表示 `git worktree list --porcelain` 中的单个工作树条目。
type Worktree struct {
	Path     string `json:"path"`
	Head     string `json:"head"`
	Branch   string `json:"branch"`
	Detached bool   `json:"detached,omitempty"`
	Bare     bool   `json:"bare,omitempty"`
	Locked   bool   `json:"locked,omitempty"`
	Prunable bool   `json:"prunable,omitempty"`
	Main     bool   `json:"main,omitempty"`
}

// ParseWorktreesPorcelain 解析 `git worktree list --porcelain` 输出。
func ParseWorktreesPorcelain(output string) []Worktree {
	normalized := strings.ReplaceAll(output, "\r\n", "\n")
	lines := strings.Split(normalized, "\n")
	result := make([]Worktree, 0, 4)
	var current *Worktree

	flush := func() {
		if current == nil || strings.TrimSpace(current.Path) == "" {
			current = nil
			return
		}
		current.Path = filepath.Clean(current.Path)
		result = append(result, *current)
		current = nil
	}

	for _, raw := range lines {
		line := strings.TrimSpace(raw)
		if line == "" {
			flush()
			continue
		}
		key, value, hasSpace := strings.Cut(line, " ")
		if key == "worktree" && hasSpace {
			flush()
			current = &Worktree{Path: strings.TrimSpace(value)}
			continue
		}
		if current == nil {
			continue
		}
		switch key {
		case "HEAD":
			current.Head = strings.TrimSpace(value)
		case "branch":
			branch := strings.TrimSpace(value)
			current.Branch = strings.TrimPrefix(branch, "refs/heads/")
		case "detached":
			current.Detached = true
		case "bare":
			current.Bare = true
		case "locked":
			current.Locked = true
		case "prunable":
			current.Prunable = true
		}
	}
	flush()

	// 第一条非 bare 记录为主工作树。
	for i := range result {
		if !result[i].Bare {
			result[i].Main = true
			break
		}
	}
	return result
}

// ListWorktrees 读取仓库下所有工作树。
func ListWorktrees(run Runner) ([]Worktree, error) {
	output, _, err := run([]string{"worktree", "list", "--porcelain"}, false)
	if err != nil {
		return nil, err
	}
	return ParseWorktreesPorcelain(output), nil
}

func sameCanonicalPath(a, b string) bool {
	ca := filepath.Clean(strings.TrimSpace(a))
	cb := filepath.Clean(strings.TrimSpace(b))
	if ca == "" || cb == "" {
		return false
	}
	if ca == cb {
		return true
	}
	ra, errA := filepath.EvalSymlinks(ca)
	rb, errB := filepath.EvalSymlinks(cb)
	if errA == nil && errB == nil {
		return filepath.Clean(ra) == filepath.Clean(rb)
	}
	return false
}

// MatchAuthorizedWorktree 仅匹配属于同一仓库且可用（非 bare、非 prunable）的工作树。
func MatchAuthorizedWorktree(worktrees []Worktree, requested string) (Worktree, bool) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" || !filepath.IsAbs(trimmed) {
		return Worktree{}, false
	}
	for _, wt := range worktrees {
		if wt.Bare || wt.Prunable {
			continue
		}
		if sameCanonicalPath(wt.Path, trimmed) {
			return wt, true
		}
	}
	return Worktree{}, false
}

// ErrInvalidWorktree 表示请求的 worktreePath 不属于指定仓库或不可用。
var ErrInvalidWorktree = errors.New("请求的 Git worktree 不属于当前仓库或不可用")

// ResolveLocalWorktree 在本机通过 git worktree list --porcelain 校验 worktreePath 归属并返回真实目录路径。
func ResolveLocalWorktree(ctx context.Context, repoRoot, requested string) (string, error) {
	trimmed := strings.TrimSpace(requested)
	if trimmed == "" {
		return repoRoot, nil
	}
	if !filepath.IsAbs(trimmed) {
		return "", ErrInvalidWorktree
	}
	cmdCtx, cancel := context.WithTimeout(ctx, localWorktreeTimeout)
	defer cancel()
	cmd := exec.CommandContext(cmdCtx, "git", "-C", repoRoot, "--no-optional-locks", "worktree", "list", "--porcelain")
	cmd.Env = append(os.Environ(), "GIT_PAGER=cat", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	if err := cmd.Run(); err != nil {
		return "", ErrInvalidWorktree
	}
	matched, ok := MatchAuthorizedWorktree(ParseWorktreesPorcelain(stdout.String()), trimmed)
	if !ok {
		return "", ErrInvalidWorktree
	}
	info, err := os.Stat(matched.Path)
	if err != nil || !info.IsDir() {
		return "", ErrInvalidWorktree
	}
	realPath, err := filepath.EvalSymlinks(matched.Path)
	if err != nil {
		return "", ErrInvalidWorktree
	}
	return filepath.Clean(realPath), nil
}
