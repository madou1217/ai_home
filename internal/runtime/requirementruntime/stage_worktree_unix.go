//go:build unix

package requirementruntime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/application/requirements"
)

func privateStageDirectory(path string) bool {
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode().Perm() != 0700 {
		return false
	}
	st, ok := info.Sys().(*syscall.Stat_t)
	return ok && int(st.Uid) == os.Geteuid()
}

func stageGitLine(path string) string {
	st, err := os.Lstat(path)
	if err != nil || !st.Mode().IsRegular() || st.Size() > 4096 {
		return ""
	}
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	return strings.TrimSuffix(string(b), "\n")
}

// Admit only a canonical, private temporary checkout linked back from the
// original repository. The old worktree can be dirty and is never scanned.
func (s *CheckpointSubmitter) VerifyLinkedWorktree(ctx context.Context, move requirements.StageWorktree, clean bool) error {
	invalid := fmt.Errorf("%w: 请核实同仓库的独立临时工作树、固定基线和 detached HEAD", requirements.ErrConflict)
	src, dst := move.OriginalPath, move.TargetPath
	parent := filepath.Dir(dst)
	temp, err := filepath.EvalSymlinks(os.TempDir())
	if err != nil || filepath.Dir(parent) != temp || !strings.HasPrefix(filepath.Base(parent), "aih-stage-") ||
		!privateStageDirectory(parent) || !privateStageDirectory(dst) || !stageGitOID.MatchString(move.ExpectedBaseSHA) {
		return invalid
	}
	for _, root := range []string{src, dst} {
		if real, e := filepath.EvalSymlinks(root); e != nil || real != root || !filepath.IsAbs(root) {
			return invalid
		}
	}
	git := func(root string, args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-C", root}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "LC_ALL=C"}
		out, e := cmd.Output()
		return strings.TrimSuffix(string(out), "\n"), e
	}
	common, e := git(src, "rev-parse", "--path-format=absolute", "--git-common-dir")
	if e != nil || !filepath.IsAbs(common) {
		return invalid
	}
	gitFile := filepath.Join(dst, ".git")
	dir, linked := strings.CutPrefix(stageGitLine(gitFile), "gitdir: ")
	if !linked || filepath.Dir(dir) != filepath.Join(common, "worktrees") || filepath.Clean(dir) != dir {
		return invalid
	}
	if real, e := filepath.EvalSymlinks(dir); e != nil || real != dir || stageGitLine(filepath.Join(dir, "gitdir")) != gitFile ||
		stageGitLine(filepath.Join(dir, "HEAD")) != move.ExpectedBaseSHA {
		return invalid
	}
	for _, root := range []string{src, dst} {
		if top, e := git(root, "rev-parse", "--show-toplevel"); e != nil || top != root {
			return invalid
		}
	}
	if actual, e := git(dst, "rev-parse", "--path-format=absolute", "--git-common-dir"); e != nil || actual != common {
		return invalid
	}
	if head, e := git(dst, "rev-parse", "--verify", "HEAD"); e != nil || head != move.ExpectedBaseSHA {
		return invalid
	}
	// A copied index could otherwise hide tracked changes from both
	// status and the checkpoint reader via assume-unchanged/skip-worktree.
	files, e := git(dst, "ls-files", "-v", "-f", "-z")
	if e != nil {
		return invalid
	}
	for _, line := range strings.Split(strings.TrimSuffix(files, "\x00"), "\x00") {
		if !strings.HasPrefix(line, "H ") {
			return invalid
		}
	}
	if clean {
		status, e := git(dst, "status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored", "--ignore-submodules=none")
		if e != nil || status != "" {
			return fmt.Errorf("%w: 独立工作树包含未提交或忽略的文件", requirements.ErrConflict)
		}
		_, count, e := s.InspectRecoveryTree(ctx, requirements.Requirement{WorkspacePath: dst, WorkspaceKind: requirements.WorkspaceKindLocal}, move.ExpectedInputSHA)
		if e != nil || count != 0 {
			return fmt.Errorf("%w: 独立工作树与原规划输入不一致", requirements.ErrConflict)
		}
	}
	return nil
}
