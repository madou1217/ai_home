package chatruntime

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

const checkpointRefRoot = "refs/aih/checkpoints"

var (
	safeCheckpointSegRegex = regexp.MustCompile(`^[A-Za-z0-9_-]{1,96}$`)
	checkpointCommitRegex  = regexp.MustCompile(`^[0-9a-f]{40,64}$`)
	checkpointSnapRegex    = regexp.MustCompile(`AIH_CKPT ([0-9a-f]{40,64}) ([0-9a-f]{40,64}) ([01])`)
	checkpointRefRegex     = regexp.MustCompile(`^AIH_REF (\S+) ([0-9a-f]{40,64}) (\d+) ?(.*)$`)
)

// CheckpointScriptResult 表示一次本机或远端 sh 脚本执行结果。
type CheckpointScriptResult struct {
	Code   int
	Stdout string
	Stderr string
}

// CheckpointRunner 抽象本机 child_process 与远端 SSH git plumbing 执行面。
type CheckpointRunner interface {
	Kind() string
	Run(ctx context.Context, script string) (CheckpointScriptResult, error)
}

// WorkspaceCheckpointsOpener 按 projectPath 解析检查点管理器，返回 nil 表示不可用。
type WorkspaceCheckpointsOpener func(ctx context.Context, projectPath string) (*WorkspaceCheckpoints, error)

// CheckpointSnapshotResult 对应 workspace-checkpoints.js snapshot() 返回。
type CheckpointSnapshotResult struct {
	Commit  string `json:"commit,omitempty"`
	Tree    string `json:"tree,omitempty"`
	Reused  bool   `json:"reused,omitempty"`
	Skipped string `json:"skipped,omitempty"`
}

// CheckpointEntry 对应一条检查点 ref 记录。
type CheckpointEntry struct {
	Ref       string `json:"ref"`
	Commit    string `json:"commit"`
	CreatedAt int64  `json:"createdAt"`
	Label     string `json:"label"`
}

// CheckpointListResult 对应 list() 响应载荷。
type CheckpointListResult struct {
	Skipped     string            `json:"skipped,omitempty"`
	Checkpoints []CheckpointEntry `json:"checkpoints"`
}

// CheckpointChangedFile 描述恢复检查点会影响的单个工作区文件。
type CheckpointChangedFile struct {
	Status string `json:"status"`
	Path   string `json:"path"`
}

// CheckpointChangesResult 对应 changes() 响应载荷。
type CheckpointChangesResult struct {
	Skipped string                  `json:"skipped,omitempty"`
	Files   []CheckpointChangedFile `json:"files"`
}

// CheckpointRestoreResult 对应 restore() 响应载荷。
type CheckpointRestoreResult struct {
	Skipped    string `json:"skipped,omitempty"`
	Restored   string `json:"restored,omitempty"`
	PreRestore string `json:"preRestore,omitempty"`
}

// WorkspaceCheckpoints 通过 git plumbing refs/aih/checkpoints/* 提供无侵入快照与回滚。
type WorkspaceCheckpoints struct {
	runner CheckpointRunner
}

// NewWorkspaceCheckpoints 构造检查点控制器。
func NewWorkspaceCheckpoints(runner CheckpointRunner) *WorkspaceCheckpoints {
	if runner == nil {
		return nil
	}
	return &WorkspaceCheckpoints{runner: runner}
}

// OpenWorkspaceCheckpoints 按 projectPath 打开本机或 SSH 远程检查点管理器；非目录或无远程配置返回 nil。
func OpenWorkspaceCheckpoints(ctx context.Context, aiHomeDir, hostHomeDir, projectPath string, pool *webuiremoteworkspace.Transports) (*WorkspaceCheckpoints, error) {
	trimmed := strings.TrimSpace(projectPath)
	if trimmed == "" {
		return nil, nil
	}
	if wsID, reserved := webuiremoteworkspace.ParseShadowProject(aiHomeDir, trimmed); reserved {
		if wsID == "" {
			return nil, ErrInvalid("invalid_remote_workspace")
		}
		ws, conn, err := webuiremoteworkspace.LoadWorkspaceTarget(ctx, aiHomeDir, wsID)
		if err != nil {
			var remote *webuiremoteworkspace.RemoteError
			if errors.As(err, &remote) && remote.Code == "workspace_not_found" {
				return nil, nil
			}
			return nil, checkpointTargetError(err)
		}
		bound, err := webuiremoteworkspace.BindTransport(ctx, pool, aiHomeDir, hostHomeDir, conn)
		if err != nil {
			return nil, checkpointTargetError(err)
		}
		return NewWorkspaceCheckpoints(&remoteCheckpointRunner{
			aiHomeDir: aiHomeDir, hostHomeDir: hostHomeDir,
			workspace: ws, bound: bound,
		}), nil
	}
	info, err := os.Stat(trimmed)
	if err != nil || !info.IsDir() {
		return nil, nil
	}
	return NewWorkspaceCheckpoints(&localCheckpointRunner{projectPath: trimmed}), nil
}

// DefaultWorkspaceCheckpointsOpener 返回适配 Service 的默认 opener。
func DefaultWorkspaceCheckpointsOpener(aiHomeDir, hostHomeDir string, pool *webuiremoteworkspace.Transports) WorkspaceCheckpointsOpener {
	return func(ctx context.Context, projectPath string) (*WorkspaceCheckpoints, error) {
		return OpenWorkspaceCheckpoints(ctx, aiHomeDir, hostHomeDir, projectPath, pool)
	}
}

type localCheckpointRunner struct {
	projectPath string
}

func (r *localCheckpointRunner) Kind() string { return "local" }

func (r *localCheckpointRunner) Run(ctx context.Context, script string) (CheckpointScriptResult, error) {
	cmd := exec.CommandContext(ctx, "sh", "-c", script)
	cmd.Dir = r.projectPath
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr
	err := cmd.Run()
	exitCode := 0
	if err != nil {
		if ee, ok := err.(*exec.ExitError); ok {
			exitCode = ee.ExitCode()
		} else {
			return CheckpointScriptResult{}, err
		}
	}
	return CheckpointScriptResult{
		Code:   exitCode,
		Stdout: stdout.String(),
		Stderr: stderr.String(),
	}, nil
}

type remoteCheckpointRunner struct {
	aiHomeDir   string
	hostHomeDir string
	workspace   webuiremoteworkspace.WorkspaceRecord
	bound       *webuiremoteworkspace.BoundTransport
}

func checkpointTargetError(err error) error {
	var remote *webuiremoteworkspace.RemoteError
	if errors.As(err, &remote) && remote.Status == http.StatusNotFound {
		return NewError("workspace_connection_not_found", http.StatusNotFound, nil)
	}
	return NewErrorWithMessage("workspace_ssh_unavailable", http.StatusBadGateway, "无法确认远程工作区，请检查 SSH 连接和主机密钥。", nil)
}

func (c *WorkspaceCheckpoints) remoteKey() (string, error) {
	if r, ok := c.runner.(*remoteCheckpointRunner); ok {
		return r.bound.WorkspaceKey(r.workspace.ID, r.workspace.RemoteRoot), nil
	}
	return "", NewError("remote_workspace_unavailable", http.StatusConflict, nil)
}

func (r *remoteCheckpointRunner) Kind() string { return "remote" }

func (r *remoteCheckpointRunner) Run(ctx context.Context, script string) (CheckpointScriptResult, error) {
	// A restore runs two scripts. Never snapshot one repository and then
	// restore into another if the workspace or its SSH chain was edited.
	ws, conn, err := webuiremoteworkspace.LoadWorkspaceTarget(ctx, r.aiHomeDir, r.workspace.ID)
	if err != nil {
		return CheckpointScriptResult{}, checkpointTargetError(err)
	}
	if ws.RemoteRoot != r.workspace.RemoteRoot || ws.ConnectionID != r.workspace.ConnectionID {
		return CheckpointScriptResult{}, NewErrorWithMessage("workspace_binding_changed", http.StatusConflict, "远程工作区或 SSH 连接已变化，请重新确认工作区。", nil)
	}
	sessionRunner, err := r.bound.Dial(ctx, conn, r.hostHomeDir)
	if err != nil {
		return CheckpointScriptResult{}, checkpointTargetError(err)
	}
	defer func() { _ = sessionRunner.Close() }()

	dialect, err := webuiremoteworkspace.DetectDialect(ctx, sessionRunner)
	if err != nil {
		return CheckpointScriptResult{}, NewErrorWithMessage("workspace_ssh_unavailable", http.StatusBadGateway, "无法确认远程工作区系统，请检查 SSH 连接。", nil)
	}
	if dialect != webuiremoteworkspace.DialectPOSIX {
		return CheckpointScriptResult{}, NewError("workspace_checkpoints_unsupported_remote_os", http.StatusConflict, nil)
	}
	wrapped := "cd " + checkpointShQuote(ws.RemoteRoot) + " && sh -c " + checkpointShQuote(script)
	res, err := sessionRunner.Run(ctx, wrapped, 4<<20)
	if err != nil {
		return CheckpointScriptResult{}, err
	}
	if res.Truncated {
		return CheckpointScriptResult{}, NewError("workspace_checkpoint_output_too_large", http.StatusRequestEntityTooLarge, nil)
	}
	return CheckpointScriptResult{
		Code:   res.Code,
		Stdout: string(res.Stdout),
		Stderr: string(res.Stderr),
	}, nil
}

func checkpointShQuote(value string) string {
	return "'" + strings.ReplaceAll(value, "'", "'\\''") + "'"
}

func checkpointSessionSegment(sessionID string) (string, error) {
	var b strings.Builder
	for _, r := range sessionID {
		if (r >= 'A' && r <= 'Z') || (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9') || r == '_' || r == '-' {
			b.WriteRune(r)
		} else {
			b.WriteByte('_')
		}
		if b.Len() >= 96 {
			break
		}
	}
	seg := b.String()
	if !safeCheckpointSegRegex.MatchString(seg) {
		return "", ErrInvalid("invalid_session_id")
	}
	return seg, nil
}

const checkpointRepository = `command -v git >/dev/null 2>&1 || { echo AIH_NO_GIT; exit 0; }
top=$(git rev-parse --show-toplevel 2>/dev/null) || { echo AIH_NO_REPO; exit 0; }
cd "$top" || exit 3`

// Only commands that inspect or update the working tree need a private index.
// Listing refs must not copy the index or create scratch files under .git.
const checkpointPrelude = checkpointRepository + `
gitdir=$(git rev-parse --absolute-git-dir) || exit 4
tmp="$gitdir/aih-ckpt-index.$$"
trap 'rm -f "$tmp" "$tmp.lock"' EXIT
if [ -f "$gitdir/index" ]; then cp -p "$gitdir/index" "$tmp" 2>/dev/null || rm -f "$tmp"; else rm -f "$tmp"; fi
export GIT_INDEX_FILE="$tmp"
export GIT_AUTHOR_NAME=aih GIT_AUTHOR_EMAIL=aih@localhost GIT_COMMITTER_NAME=aih GIT_COMMITTER_EMAIL=aih@localhost`

const checkpointTree = checkpointPrelude + `
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1
git add -A -- . >/dev/null 2>&1 || exit 5
tree=$(git write-tree) || exit 6`

// InspectRecoveryTree uses the same private index as the final handoff. It
// creates no commit or ref and never returns filenames to a control receipt.
func (c *WorkspaceCheckpoints) InspectRecoveryTree(ctx context.Context, input string) (string, int, error) {
	if c.Kind() != "local" || !publicationObjectID.MatchString(input) {
		return "", 0, ErrInvalid("invalid_recovery_input")
	}
	script := checkpointTree + `
printf '%s\n' "$tree"
git diff-tree --no-commit-id --no-renames --name-only -r -z ` + checkpointShQuote(input+"^{tree}") + ` "$tree"`
	res, err := c.runner.Run(ctx, script)
	if err != nil {
		return "", 0, err
	}
	tree, paths, ok := strings.Cut(res.Stdout, "\n")
	if res.Code != 0 || !ok || !publicationObjectID.MatchString(tree) || paths != "" && !strings.HasSuffix(paths, "\x00") {
		return "", 0, ErrReviewCheckpoint
	}
	return tree, strings.Count(paths, "\x00"), nil
}

func buildCheckpointSnapshotScript(seg, label, expectedTree string, reviewBase ...string) string {
	parent := "parent=$(git rev-parse -q --verify HEAD 2>/dev/null || :)"
	reuse := ""
	if len(reviewBase) == 1 {
		if reviewBase[0] != "" {
			parent = "parent=" + checkpointShQuote(reviewBase[0]) + "\n[ \"$(git cat-file -t \"$parent\" 2>/dev/null)\" = commit ] || exit 7"
		}
		// A previous snapshot with the same content but a different parent
		// cannot represent the reviewed commit chain.
		reuse = " && [ \"$(git show -s --format=%P \"$last\")\" = \"$parent\" ]"
	}
	checkTree := ""
	if expectedTree != "" {
		// Check the very object that will be referenced, before creating or
		// reusing any commit. Never adopt drift between inspection and freeze.
		checkTree = `[ "$tree" = ` + checkpointShQuote(expectedTree) + ` ] || exit 42`
	}
	refPrefix := checkpointShQuote(checkpointRefRoot + "/" + seg + "/")
	return checkpointTree + fmt.Sprintf(`
%s
last=$(git for-each-ref --sort=-creatordate --count=1 --format='%%(objectname)' %s)
%s
if [ -n "$last" ] && [ "$(git rev-parse "$last^{tree}" 2>/dev/null)" = "$tree" ]%s; then echo "AIH_CKPT $last $tree 1"; exit 0; fi
commit=$(printf '%%s\n' %s | git commit-tree "$tree" ${parent:+-p "$parent"}) || exit 7
seq=$(date +%%s)$(od -An -N2 -tu2 /dev/urandom 2>/dev/null | tr -d ' ')
git update-ref %s"$seq" "$commit" || exit 8
echo "AIH_CKPT $commit $tree 0"`, checkTree, refPrefix, parent, reuse, checkpointShQuote(label), refPrefix)
}

func buildCheckpointListScript(seg string) string {
	refPrefix := checkpointShQuote(checkpointRefRoot + "/" + seg + "/")
	return checkpointRepository + fmt.Sprintf(`
exec git for-each-ref --sort=-creatordate --format='AIH_REF %%(refname) %%(objectname) %%(creatordate:unix) %%(subject)' %s`, refPrefix)
}

func buildCheckpointDiffScript(commit string) string {
	quotedTree := checkpointShQuote(commit) + "^{tree}"
	return checkpointPrelude + fmt.Sprintf(`
export GIT_NO_REPLACE_OBJECTS=1 GIT_NO_LAZY_FETCH=1
git add -A -- . >/dev/null 2>&1 || exit 5
now=$(git write-tree) || exit 6
echo AIH_DIFF
git diff-tree -r --name-status %s "$now"`, quotedTree)
}

func buildCheckpointRestoreScript(commit string) string {
	quotedTree := checkpointShQuote(commit) + "^{tree}"
	return checkpointPrelude + fmt.Sprintf(`
git cat-file -e %s 2>/dev/null || { echo AIH_NO_CHECKPOINT; exit 0; }
git add -A -- . >/dev/null 2>&1 || exit 5
now=$(git write-tree) || exit 6
git diff-tree -r --diff-filter=A --name-only -z %s "$now" | xargs -0 rm -f -- 2>/dev/null
git read-tree %s || exit 9
git checkout-index -a -f || exit 10
GIT_INDEX_FILE="$gitdir/index" git update-index -q --refresh >/dev/null 2>&1
echo AIH_RESTORED`, quotedTree, quotedTree, quotedTree)
}

func parseCheckpointMarker(stdout string) string {
	if strings.Contains(stdout, "AIH_NO_GIT") {
		return "git_not_installed"
	}
	if strings.Contains(stdout, "AIH_NO_REPO") {
		return "not_a_git_repository"
	}
	return ""
}

func checkpointFailure(res CheckpointScriptResult, code string) error {
	detail := strings.TrimSpace(res.Stderr)
	if detail == "" {
		detail = strings.TrimSpace(res.Stdout)
	}
	if len(detail) > 400 {
		detail = detail[len(detail)-400:]
	}
	if detail == "" {
		detail = fmt.Sprintf("%s (exit %d)", code, res.Code)
	}
	return &Error{
		Code:       code,
		StatusCode: http.StatusInternalServerError,
		Message:    detail,
	}
}

// Kind 返回检查点执行面类型（local/remote）。
func (c *WorkspaceCheckpoints) Kind() string {
	if c == nil || c.runner == nil {
		return ""
	}
	return c.runner.Kind()
}

// Snapshot 拍一张工作区快照，未变动则复用上一检查点，非 git 仓库返回 skipped。
func (c *WorkspaceCheckpoints) Snapshot(ctx context.Context, sessionID, label string) (*CheckpointSnapshotResult, error) {
	return c.snapshot(ctx, sessionID, label, "")
}

// SnapshotForReview freezes the reviewed tree with its exact comparison commit
// as parent. The first accepted version uses the current HEAD, including an unborn HEAD.
func (c *WorkspaceCheckpoints) SnapshotForReview(ctx context.Context, sessionID, label, acceptedBase string) (*CheckpointSnapshotResult, error) {
	if acceptedBase != "" && !publicationObjectID.MatchString(acceptedBase) {
		return nil, ErrInvalid("invalid_review_baseline")
	}
	return c.snapshot(ctx, sessionID, label, "", acceptedBase)
}

// SnapshotForRecovery is only a handoff to a new plan, not a review submission.
func (c *WorkspaceCheckpoints) SnapshotForRecovery(ctx context.Context, sessionID, label, parent, expectedTree string) (*CheckpointSnapshotResult, error) {
	if c.Kind() != "local" || !publicationObjectID.MatchString(parent) || !publicationObjectID.MatchString(expectedTree) {
		return nil, ErrInvalid("invalid_recovery_boundary")
	}
	return c.snapshot(ctx, sessionID, label, expectedTree, parent)
}

func (c *WorkspaceCheckpoints) snapshot(ctx context.Context, sessionID, label, expectedTree string, reviewBase ...string) (*CheckpointSnapshotResult, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", http.StatusConflict, nil)
	}
	seg, err := checkpointSessionSegment(sessionID)
	if err != nil {
		return nil, err
	}
	trimmedLabel := strings.TrimSpace(label)
	if trimmedLabel == "" {
		trimmedLabel = "aih checkpoint"
	}
	res, err := c.runner.Run(ctx, buildCheckpointSnapshotScript(seg, trimmedLabel, expectedTree, reviewBase...))
	if err != nil {
		return nil, err
	}
	if skipped := parseCheckpointMarker(res.Stdout); skipped != "" {
		return &CheckpointSnapshotResult{Skipped: skipped}, nil
	}
	m := checkpointSnapRegex.FindStringSubmatch(res.Stdout)
	if res.Code != 0 || len(m) < 4 {
		return nil, checkpointFailure(res, "checkpoint_failed")
	}
	return &CheckpointSnapshotResult{
		Commit: m[1],
		Tree:   m[2],
		Reused: m[3] == "1",
	}, nil
}

// List 列出某会话的全部检查点（按创建时间倒序）。
func (c *WorkspaceCheckpoints) List(ctx context.Context, sessionID string) (*CheckpointListResult, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", http.StatusConflict, nil)
	}
	seg, err := checkpointSessionSegment(sessionID)
	if err != nil {
		return nil, err
	}
	res, err := c.runner.Run(ctx, buildCheckpointListScript(seg))
	if err != nil {
		return nil, err
	}
	if skipped := parseCheckpointMarker(res.Stdout); skipped != "" {
		return &CheckpointListResult{Skipped: skipped, Checkpoints: []CheckpointEntry{}}, nil
	}
	if res.Code != 0 {
		return nil, checkpointFailure(res, "checkpoint_list_failed")
	}
	entries := make([]CheckpointEntry, 0)
	for _, rawLine := range strings.Split(string(res.Stdout), "\n") {
		line := strings.TrimSpace(rawLine)
		if line == "" {
			continue
		}
		m := checkpointRefRegex.FindStringSubmatch(line)
		if len(m) < 5 {
			continue
		}
		sec, _ := strconv.ParseInt(m[3], 10, 64)
		entries = append(entries, CheckpointEntry{
			Ref:       m[1],
			Commit:    m[2],
			CreatedAt: sec * 1000,
			Label:     m[4],
		})
	}
	return &CheckpointListResult{Checkpoints: entries}, nil
}

// Changes 列出指定检查点相对于当前工作区的改动文件。
func (c *WorkspaceCheckpoints) Changes(ctx context.Context, commit string) (*CheckpointChangesResult, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", http.StatusConflict, nil)
	}
	if !checkpointCommitRegex.MatchString(commit) {
		return nil, ErrInvalid("invalid_checkpoint")
	}
	res, err := c.runner.Run(ctx, buildCheckpointDiffScript(commit))
	if err != nil {
		return nil, err
	}
	if skipped := parseCheckpointMarker(res.Stdout); skipped != "" {
		return &CheckpointChangesResult{Skipped: skipped, Files: []CheckpointChangedFile{}}, nil
	}
	if res.Code != 0 {
		return nil, checkpointFailure(res, "checkpoint_diff_failed")
	}
	idx := strings.Index(string(res.Stdout), "AIH_DIFF\n")
	body := ""
	if idx >= 0 {
		body = res.Stdout[idx+len("AIH_DIFF\n"):]
	}
	files := make([]CheckpointChangedFile, 0)
	for _, line := range strings.Split(body, "\n") {
		if line == "" {
			continue
		}
		parts := strings.Split(line, "\t")
		status := ""
		if len(parts[0]) > 0 {
			status = parts[0][:1]
		}
		filePath := ""
		if len(parts) > 1 {
			filePath = strings.Join(parts[1:], "\t")
		}
		files = append(files, CheckpointChangedFile{Status: status, Path: filePath})
	}
	return &CheckpointChangesResult{Files: files}, nil
}

// Restore 先对当前工作区拍 pre-restore 检查点，再恢复到指定检查点。
func (c *WorkspaceCheckpoints) Restore(ctx context.Context, sessionID, commit string) (*CheckpointRestoreResult, error) {
	if c == nil || c.runner == nil {
		return nil, NewError("workspace_checkpoints_unavailable", http.StatusConflict, nil)
	}
	if !checkpointCommitRegex.MatchString(commit) {
		return nil, ErrInvalid("invalid_checkpoint")
	}
	before, err := c.Snapshot(ctx, sessionID, "aih pre-restore")
	if err != nil {
		return nil, err
	}
	if before.Skipped != "" {
		return &CheckpointRestoreResult{Skipped: before.Skipped}, nil
	}
	res, err := c.runner.Run(ctx, buildCheckpointRestoreScript(commit))
	if err != nil {
		return nil, err
	}
	if strings.Contains(string(res.Stdout), "AIH_NO_CHECKPOINT") {
		return nil, NewError("checkpoint_not_found", http.StatusNotFound, nil)
	}
	if res.Code != 0 || !strings.Contains(string(res.Stdout), "AIH_RESTORED") {
		return nil, checkpointFailure(res, "checkpoint_restore_failed")
	}
	return &CheckpointRestoreResult{
		Restored:   commit,
		PreRestore: before.Commit,
	}, nil
}
