package requirementruntime

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
)

var stageGitOID = regexp.MustCompile("^(?:[a-f0-9]{40}|[a-f0-9]{64})$")

func historyRef(revision int) string {
	return fmt.Sprintf("refs/aih/reviews/r%d", revision)
}

// Materialize only the pinned objects in a separate repository. No user branch,
// worktree, index, hooks, filters or external remotes participate in checkout.
func (d *WorkDispatcher) stageReviewDirectory(ctx context.Context, item requirements.Requirement, r requirements.StageRun, owner stageOwner) (string, error) {
	c := item.ReviewSnapshot
	if c == nil || c.CommitSHA != r.CandidateSHA || !stageGitOID.MatchString(c.CommitSHA) || c.BaseSHA != "" && !stageGitOID.MatchString(c.BaseSHA) {
		return "", fmt.Errorf("固定候选或比较版本无效")
	}
	target := owner.projectPath
	root := filepath.Dir(target)
	if err := os.MkdirAll(root, 0700); err != nil {
		return "", err
	}
	temp, err := os.MkdirTemp(root, ".preparing-")
	if err != nil {
		return "", err
	}
	defer os.RemoveAll(temp)
	bounded, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	git := func(args ...string) (string, error) {
		cmd := exec.CommandContext(bounded, "git", args...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=file", "GIT_NO_REPLACE_OBJECTS=1", "LC_ALL=C"}
		b, e := cmd.Output()
		return strings.TrimSpace(string(b)), e
	}
	if stat, e := os.Lstat(target); e == nil {
		if stat.Mode()&os.ModeSymlink != 0 || !stat.IsDir() {
			return "", fmt.Errorf("审核目录类型无效")
		}
		head, e := git("-C", target, "rev-parse", "HEAD")
		if e != nil || head != c.CommitSHA {
			return "", fmt.Errorf("审核目录与候选不匹配")
		}
		return target, nil
	} else if !os.IsNotExist(e) {
		return "", e
	}
	if _, e := git("init", "-q", "--template=", temp); e != nil {
		return "", fmt.Errorf("创建隔离审核仓库失败")
	}
	args := []string{"-C", temp, "-c", "core.hooksPath=/dev/null", "fetch", "--quiet", "--no-tags", "--no-write-fetch-head", "--depth=1", "--", item.WorkspacePath, c.CommitSHA + ":refs/aih/candidate"}
	if c.BaseSHA != "" {
		args = append(args, c.BaseSHA+":refs/aih/base")
	}
	for _, old := range item.PriorReviewCandidates(r) {
		args = append(args, old.CommitSHA+":"+historyRef(old.Revision))
	}
	if _, e := git(args...); e != nil {
		return "", fmt.Errorf("读取固定候选、基线或历史审核对象失败")
	}
	if _, e := git("-C", temp, "-c", "core.hooksPath=/dev/null", "checkout", "--quiet", "--detach", c.CommitSHA); e != nil {
		return "", fmt.Errorf("固定候选检出失败")
	}
	if head, e := git("-C", temp, "rev-parse", "HEAD"); e != nil || head != c.CommitSHA {
		return "", fmt.Errorf("审核目录 HEAD 不一致")
	}
	if err := os.Rename(temp, target); err != nil {
		return "", err
	}
	return target, nil
}

func verifyStageReviewDirectory(ctx context.Context, dir string, item requirements.Requirement, r requirements.StageRun) error {
	sha, base := r.CandidateSHA, item.ReviewSnapshot.BaseSHA
	if !stageGitOID.MatchString(sha) || base != "" && !stageGitOID.MatchString(base) {
		return fmt.Errorf("审核候选无效")
	}
	run := func(args ...string) (string, error) {
		cmd := exec.CommandContext(ctx, "git", append([]string{"--no-replace-objects", "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false", "-C", dir}, args...)...)
		cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_OPTIONAL_LOCKS=0", "GIT_NO_LAZY_FETCH=1", "LC_ALL=C"}
		b, e := cmd.Output()
		return strings.TrimSpace(string(b)), e
	}
	refs := map[string]string{"HEAD": sha, "refs/aih/candidate": sha, "refs/aih/base": base}
	for _, old := range item.PriorReviewCandidates(r) {
		refs[historyRef(old.Revision)] = old.CommitSHA
		// A first workspace has no recorded BoundaryParent. Inspect the raw
		// commit: rev-parse ^ and log %P hide parents at a shallow boundary.
		raw, err := run("cat-file", "commit", old.CommitSHA)
		header, _, _ := strings.Cut(raw, "\n\n")
		lines := strings.Split(header, "\n")
		var parents []string
		for _, line := range lines {
			if parent, ok := strings.CutPrefix(line, "parent "); ok {
				parents = append(parents, parent)
			}
		}
		if err != nil || len(parents) > 1 || strings.Join(parents, "") != base {
			return fmt.Errorf("历史审核 R%d 的对象或比较基线不匹配", old.Revision)
		}
		if _, err := run("cat-file", "-e", old.CommitSHA+"^{tree}"); err != nil {
			return fmt.Errorf("历史审核 R%d 缺少固定文件树", old.Revision)
		}
	}
	for ref, want := range refs {
		if want != "" {
			got, e := run("rev-parse", "--verify", ref)
			if e != nil || got != want {
				return fmt.Errorf("独立审核目录的固定版本已变化")
			}
		}
	}
	state, e := run("status", "--porcelain=v1", "-z", "--untracked-files=all", "--ignored")
	if e != nil || state != "" {
		return fmt.Errorf("独立审核目录包含与固定候选不一致的文件")
	}
	return nil
}
