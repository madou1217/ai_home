//go:build darwin || linux

package requirementruntime

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// A pin is a local administrator's attestation of repository ownership, not
// evidence of publication. The original Git transaction must still verify.
const pinDirectory = "requirement-publication-pins"

var invalidPin = fmt.Errorf("%w: 发布仓库、工作树关联或原始回执已变化", requirements.ErrConflict)

type publicationPin struct {
	Version     int    `json:"version"`
	Workspace   string `json:"workspace"`
	Repository  string `json:"repository"`
	GitIdentity string `json:"gitIdentity"`
	ReceiptOID  string `json:"receiptOid"`
	Operation   string `json:"operationId"`
	Commit      string `json:"commit"`
	Base        string `json:"base"`
}

func canonicalPinDir(path string) bool {
	actual, err := filepath.EvalSymlinks(path)
	if err != nil || !filepath.IsAbs(path) || actual != path || strings.ContainsAny(path, "\n\r") {
		return false
	}
	st, err := os.Lstat(path)
	return err == nil && st.IsDir() && st.Mode().Perm()&0022 == 0 && int(st.Sys().(*syscall.Stat_t).Uid) == os.Geteuid()
}

func pinGit(ctx context.Context, root string, args ...string) (string, error) {
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", root, "-c", "core.hooksPath=/dev/null", "-c", "core.fsmonitor=false"}, args...)...)
	cmd.Env = []string{"PATH=" + os.Getenv("PATH"), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1", "GIT_NO_REPLACE_OBJECTS=1", "GIT_NO_LAZY_FETCH=1", "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=", "LC_ALL=C"}
	out, err := cmd.Output()
	if err != nil || len(out) > 32768 {
		return "", invalidPin
	}
	return strings.TrimSuffix(string(out), "\n"), nil
}

func pinRoot(ctx context.Context, root, common, dir string) bool {
	info, err := pinGit(ctx, root, "rev-parse", "--path-format=absolute", "--show-toplevel", "--git-common-dir", "--absolute-git-dir", "--is-bare-repository")
	return err == nil && info == strings.Join([]string{root, common, dir, "false"}, "\n")
}

func linkedPin(ctx context.Context, workspace, common string, requirePresent bool) bool {
	if _, err := os.Lstat(workspace); errors.Is(err, os.ErrNotExist) && !requirePresent {
		// Missing checkout is allowed; a redirected ancestor is not.
		for parent := filepath.Dir(workspace); ; parent = filepath.Dir(parent) {
			_, e := os.Lstat(parent)
			if !errors.Is(e, os.ErrNotExist) || parent == filepath.Dir(parent) {
				actual, e := filepath.EvalSymlinks(parent)
				return e == nil && actual == parent
			}
		}
	}
	if !canonicalPinDir(workspace) || !privateStageDirectory(workspace) {
		return false
	}
	file := filepath.Join(workspace, ".git")
	if _, err := os.Lstat(file); errors.Is(err, os.ErrNotExist) {
		// A canonical private leftover directory with no .git entry at all has
		// no repository linkage that could redirect a read. Ownership, the
		// original commit/tree and the immutable receipt tag are still verified
		// against the common repository by inspectPin and git.Publication.
		return true
	}
	dir, ok := strings.CutPrefix(stageGitLine(file), "gitdir: ")
	return ok && filepath.Dir(dir) == filepath.Join(common, "worktrees") && canonicalPinDir(dir) &&
		stageGitLine(filepath.Join(dir, "gitdir")) == file && stageGitLine(filepath.Join(dir, "commondir")) == "../.." && pinRoot(ctx, workspace, common, dir)
}

func (s *CheckpointSubmitter) inspectPin(ctx context.Context, item requirements.Requirement, repo string, requirePresent bool) (publicationPin, error) {
	var empty publicationPin
	p, c := item.Publication, item.ReviewSnapshot
	workspace := item.WorkspacePath
	common := filepath.Join(repo, ".git")
	for _, root := range []string{workspace, repo} {
		if _, reserved := webuiremoteworkspace.ParseShadowProject(s.aiHomeDir, root); reserved {
			return empty, invalidPin
		}
	}
	if p == nil || c == nil || (c.BaseSHA != "" && !stageGitOID.MatchString(c.BaseSHA)) || item.WorkspaceKind != requirements.WorkspaceKindLocal || p.PublishedAt <= 0 || p.SourceCommit != c.CommitSHA || p.SourceTree != c.TreeSHA ||
		!stageGitOID.MatchString(c.CommitSHA) || !stageGitOID.MatchString(c.TreeSHA) || !filepath.IsAbs(workspace) || filepath.Clean(workspace) != workspace ||
		!canonicalPinDir(repo) || !canonicalPinDir(common) || !pinRoot(ctx, repo, common, common) || !linkedPin(ctx, workspace, common, requirePresent) {
		return empty, invalidPin
	}
	st, err := os.Lstat(common)
	if err != nil {
		return empty, invalidPin
	}
	id := st.Sys().(*syscall.Stat_t)
	// Read the real commit header, not a shallow or grafted view of its parents.
	size, err := pinGit(ctx, repo, "cat-file", "-s", p.SourceCommit)
	n, parseErr := strconv.Atoi(size)
	if err != nil || parseErr != nil || n < 1 || n > 32768 {
		return empty, invalidPin
	}
	if c.BaseSHA != "" {
		if kind, e := pinGit(ctx, repo, "cat-file", "-t", c.BaseSHA); e != nil || kind != "commit" {
			return empty, invalidPin
		}
	}
	if kind, e := pinGit(ctx, repo, "cat-file", "-t", c.TreeSHA); e != nil || kind != "tree" {
		return empty, invalidPin
	}
	commit, err := pinGit(ctx, repo, "cat-file", "commit", p.SourceCommit)
	if err != nil {
		return empty, err
	}
	header, _, ok := strings.Cut(commit, "\n\n")
	lines := strings.Split(header, "\n")
	var parents []string
	for _, line := range lines {
		if parent, found := strings.CutPrefix(line, "parent "); found {
			parents = append(parents, parent)
		}
	}
	if !ok || lines[0] != "tree "+c.TreeSHA || len(parents) > 1 || strings.Join(parents, "") != c.BaseSHA {
		return empty, invalidPin
	}
	oid, err := pinGit(ctx, repo, "show-ref", "--verify", "--hash", p.ReceiptRef)
	if err != nil || !stageGitOID.MatchString(oid) {
		return empty, invalidPin
	}
	original, err := json.Marshal(publicationReceipt{Workspace: workspace, RequirementID: item.ID, SourcePublication: *p})
	if err != nil || !publicationTarget(*p, oid).MatchesReceipt(original, p.PublishedAt) {
		return empty, invalidPin
	}
	return publicationPin{1, workspace, repo, fmt.Sprintf("%d:%d", id.Dev, id.Ino), oid, p.OperationID, p.SourceCommit, c.BaseSHA}, nil
}

func (s *CheckpointSubmitter) publicationRepository(ctx context.Context, item requirements.Requirement) (string, string, error) {
	op := item.Publication.OperationID
	if len(op) != 64 || !stageGitOID.MatchString(op) {
		return "", "", invalidPin
	}
	dir := filepath.Join(s.aiHomeDir, pinDirectory)
	file := filepath.Join(dir, op+".json")
	if s.aiHomeDir == "" {
		return item.WorkspacePath, "", nil
	}
	if _, err := os.Lstat(dir); errors.Is(err, os.ErrNotExist) {
		return item.WorkspacePath, "", nil
	}
	if !canonicalPinDir(s.aiHomeDir) || !canonicalPinDir(dir) || !privateStageDirectory(dir) {
		return "", "", invalidPin
	}
	f, err := os.OpenFile(file, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if errors.Is(err, os.ErrNotExist) {
		return item.WorkspacePath, "", nil
	}
	if err != nil {
		return "", "", invalidPin
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm() != 0600 || st.Size() > 16384 || int(st.Sys().(*syscall.Stat_t).Uid) != os.Geteuid() || st.Sys().(*syscall.Stat_t).Nlink != 1 {
		return "", "", invalidPin
	}
	data, err := io.ReadAll(io.LimitReader(f, 16385))
	var saved publicationPin
	if err != nil || json.Unmarshal(data, &saved) != nil {
		return "", "", invalidPin
	}
	actual, err := s.inspectPin(ctx, item, saved.Repository, false)
	canonical, _ := json.Marshal(actual)
	if err != nil || actual != saved || !bytes.Equal(data, canonical) {
		return "", "", invalidPin
	}
	return saved.Repository, saved.ReceiptOID, nil
}

// RetainPublication pins only an already recorded local receipt, verified
// against the administrator-confirmed common repository even after a temporary
// worktree checkout is gone. Never accept a repository path from a card or export.
func (s *CheckpointSubmitter) RetainPublication(ctx context.Context, item requirements.Requirement, repo, expectedOperation string) error {
	p := item.Publication
	if p == nil || expectedOperation != p.OperationID || len(expectedOperation) != 64 || !stageGitOID.MatchString(expectedOperation) || !canonicalPinDir(s.aiHomeDir) {
		return invalidPin
	}
	pin, err := s.inspectPin(ctx, item, repo, false)
	if err != nil {
		return err
	}
	// The original tag and source must be direct refs in the common repository,
	// not just visible via the linked checkout or environment overrides.
	target := publicationTarget(*p, pin.ReceiptOID)
	git, err := s.open(ctx, repo)
	if err != nil || git == nil {
		return invalidPin
	}
	body, err := git.Publication(ctx, target, nil, 0)
	want, _ := json.Marshal(publicationReceipt{Workspace: item.WorkspacePath, RequirementID: item.ID, SourcePublication: *p})
	if err != nil || !bytes.Equal(body, want) {
		return invalidPin
	}
	dir := filepath.Join(s.aiHomeDir, pinDirectory)
	if err = os.Mkdir(dir, 0700); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	if !canonicalPinDir(dir) || !privateStageDirectory(dir) {
		return invalidPin
	}
	current, _, err := s.publicationRepository(ctx, item)
	if err != nil {
		return err
	}
	if current == repo {
		return syncPinDirectories(dir)
	}
	data, err := json.Marshal(pin)
	if err != nil || len(data) > 16384 {
		return invalidPin
	}
	if err = installPin(dir, expectedOperation, data); err != nil {
		return err
	}
	current, oid, err := s.publicationRepository(ctx, item)
	if err != nil || current != repo || oid != pin.ReceiptOID {
		return invalidPin
	}
	return nil
}

// Publish a complete record without ever replacing a concurrent writer's pin.
func installPin(dir, op string, data []byte) error {
	f, err := os.CreateTemp(dir, ".pending-")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	// Never link then unlink: a crash between them strands a multi-link file
	// which the reader must reject. No overwrite fallback on unsupported FS.
	if err = publishPinFile(f.Name(), filepath.Join(dir, op+".json")); err != nil && !errors.Is(err, os.ErrExist) {
		return err
	}
	return syncPinDirectories(dir)
}

func syncPinDirectories(dir string) error {
	for _, path := range []string{dir, filepath.Dir(dir)} {
		d, err := os.Open(path)
		if err != nil {
			return err
		}
		err = d.Sync()
		closeErr := d.Close()
		if err != nil {
			return err
		}
		if closeErr != nil {
			return closeErr
		}
	}
	return nil
}
