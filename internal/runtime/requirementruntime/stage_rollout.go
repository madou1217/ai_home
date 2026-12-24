package requirementruntime

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/requirements"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/chatruntime"
	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

// A managed account's sessions link is created by accountprojection and points
// to the host Codex sessions directory. No other symlink target may extend the
// evidence boundary. Open relative to the accepted root so a nested link cannot
// escape it between validation and reading the header or model.
func (d *WorkDispatcher) openStageRollout(account, home, path, thread string) (*os.File, error) {
	nativeConfigDir := providerroot.ConfigDir("codex")
	projection := sessionread.ResolveAccountRuntimeDir(d.AIHomeDir, "codex", account)
	if !chatruntime.IsPublicAccountRef(account) || strings.TrimSpace(account) != account || !filepath.IsAbs(projection) || home != filepath.Join(projection, nativeConfigDir) ||
		!filepath.IsAbs(path) || filepath.Clean(path) != path || thread == "" || strings.TrimSpace(thread) != thread || !strings.HasSuffix(filepath.Base(path), "-"+thread+".jsonl") {
		return nil, codexrollout.ErrStageContext
	}
	// thread/start reports a projected path; thread/resume can return the same
	// rollout's physical path. Only the verified managed sessions link below
	// entitles either spelling to resolve to the configured host sessions root.
	rel, err := filepath.Rel(home, path)
	physical := err != nil || !filepath.IsLocal(rel)
	tree, name := "sessions", ""
	if !physical {
		var ok bool
		tree, name, ok = strings.Cut(rel, string(os.PathSeparator))
		if !ok || (tree != "sessions" && tree != "archived_sessions") {
			return nil, codexrollout.ErrStageContext
		}
	}
	// The sessions link is the exception, not the account projection itself.
	physicalHome, err := filepath.EvalSymlinks(home)
	if err != nil {
		return nil, err
	}
	base, err := filepath.EvalSymlinks(d.AIHomeDir)
	if err != nil {
		return nil, err
	}
	expectedHome := sessionread.ResolveAccountRuntimeDir(base, "codex", account)
	if physicalHome != filepath.Join(expectedHome, nativeConfigDir) {
		return nil, codexrollout.ErrStageContext
	}
	rootDir := filepath.Join(physicalHome, tree)
	info, err := os.Lstat(rootDir)
	if err != nil {
		return nil, err
	}
	if info.Mode()&os.ModeSymlink != 0 {
		if tree != "sessions" || !filepath.IsAbs(d.HostHomeDir) {
			return nil, codexrollout.ErrStageContext
		}
		host, err := filepath.EvalSymlinks(d.HostHomeDir)
		if err != nil {
			return nil, err
		}
		target, err := filepath.EvalSymlinks(rootDir)
		if err != nil {
			return nil, err
		}
		if target != filepath.Join(host, nativeConfigDir, "sessions") {
			return nil, codexrollout.ErrStageContext
		}
		if physical {
			name, err = filepath.Rel(target, path)
			if err != nil {
				return nil, codexrollout.ErrStageContext
			}
		}
		rootDir = target
		info, err = os.Lstat(target)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, codexrollout.ErrStageContext
		}
	} else if physical || !info.IsDir() {
		return nil, codexrollout.ErrStageContext
	}
	if !filepath.IsLocal(name) || name == "." || filepath.Ext(name) != ".jsonl" {
		return nil, codexrollout.ErrStageContext
	}
	root, err := os.OpenRoot(rootDir)
	if err != nil {
		return nil, err
	}
	defer root.Close()
	openedRoot, err := root.Stat(".")
	if err != nil {
		return nil, err
	}
	if !os.SameFile(info, openedRoot) {
		return nil, requirements.ErrStageEvidenceUnavailable
	}
	info, err = root.Lstat(name)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, codexrollout.ErrStageContext
	}
	f, err := root.Open(name)
	if err != nil {
		return nil, err
	}
	actual, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, err
	}
	if !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		f.Close()
		return nil, requirements.ErrStageEvidenceUnavailable
	}
	return f, nil
}

// Do not normalize malformed bindings into evidence. Keep actual filesystem
// errors (including temporary permission failures) out of durable receipts.
func (d *WorkDispatcher) boundStageFile(account string, obs map[string]any) (*os.File, error) {
	home, _ := obs["codexHome"].(string)
	path, _ := obs["rolloutPath"].(string)
	thread, _ := obs["threadId"].(string)
	file, err := d.openStageRollout(account, home, path, thread)
	if err != nil && !errors.Is(err, codexrollout.ErrStageContext) {
		return nil, requirements.ErrStageEvidenceUnavailable
	}
	return file, err
}

// Progress is provisional. Keep the cheap reverse lookup and live safety
// stop, but never use this last-value projection to settle or retry a turn.
func (d *WorkDispatcher) liveStageModel(ctx context.Context, s *chatruntime.Session, b map[string]any, nativeID string) string {
	thread, _ := b["threadId"].(string)
	if nativeID == "" || strings.TrimSpace(nativeID) != nativeID || b["accountRef"] != s.ExecutionAccountRef || s.RuntimeBinding["nativeSessionId"] != thread ||
		s.ActiveTurn == nil || s.ActiveTurn.NativeTurnID != nativeID {
		return ""
	}
	file, err := d.boundStageFile(s.ExecutionAccountRef, b)
	if err != nil {
		return ""
	}
	defer file.Close()
	sc := bufio.NewScanner(file)
	sc.Buffer(make([]byte, 4096), 1<<20)
	var h struct {
		Type    string
		Payload struct{ ID, Cwd string }
	}
	if !sc.Scan() || json.Unmarshal(sc.Bytes(), &h) != nil || h.Type != "session_meta" || h.Payload.ID != thread || h.Payload.Cwd != s.ProjectPath {
		return ""
	}
	model, err := codexrollout.ReadFileModel(ctx, file, nativeID)
	if err != nil {
		return ""
	}
	return model
}

// Retrying a review or reconciling a hold must not replace the recorded
// permissions or service tier with a different (even valid) live binding.
func matchesRecordedStage(r requirements.StageRun, obs map[string]any) bool {
	actual, spec := r.Observed, r.Requested
	if actual == nil || actual.EvidenceSource == "" || actual.Provider != spec.Provider || actual.AccountRef != spec.AccountRef || obs["accountRef"] != actual.AccountRef ||
		actual.Model == "" || actual.Model != spec.Model || obs["model"] != actual.Model || actual.ReasoningEffort == "" || actual.ReasoningEffort != spec.ReasoningEffort || obs["reasoningEffort"] != actual.ReasoningEffort ||
		actual.ServiceTier == "" || obs["serviceTier"] != actual.ServiceTier || actual.ServiceTier != spec.ServiceTier && !(spec.ServiceTier == "fast" && actual.ServiceTier == "priority") ||
		actual.Sandbox == "" || obs["sandbox"] != actual.Sandbox || actual.ApprovalPolicy == "" || obs["approvalPolicy"] != actual.ApprovalPolicy {
		return false
	}
	network, set := obs["networkAccess"]
	if actual.NetworkAccess == nil {
		return !set && r.Stage != "review"
	}
	return set && network == *actual.NetworkAccess
}

// Check only the submitted terminal's native window. A codex_turn_failed
// receipt can also have a native task_complete; it proves context, NOT success.
// Management write failures instead require the dedicated late projection proof.
func (d *WorkDispatcher) closedStageModel(ctx context.Context, s *chatruntime.Session, r requirements.StageRun, end chatruntime.EventEnvelope) (string, error) {
	b := s.RuntimeBinding
	obs, _ := b["requirementStageObserved"].(map[string]any)
	thread, _ := obs["threadId"].(string)
	native, _ := b["stageNativeTurnId"].(string)
	sandbox, _ := obs["sandbox"].(string)
	tier, tierOK := obs["serviceTier"].(string)
	spec := r.Requested
	if end.SessionID == "" || end.SessionID != s.SessionID || r.SessionID != "" && r.SessionID != s.SessionID || r.TurnID != "" && r.TurnID != end.TurnID ||
		end.TurnID == "" || strings.TrimSpace(end.TurnID) != end.TurnID || end.TurnID != b["stageCanonicalTurnId"] || end.TurnID != obs["turnId"] ||
		thread == "" || thread != b["nativeSessionId"] || native == "" || strings.TrimSpace(native) != native || s.ExecutionAccountRef != spec.AccountRef || obs["accountRef"] != spec.AccountRef ||
		obs["model"] != spec.Model || obs["reasoningEffort"] != spec.ReasoningEffort || !tierOK || strings.TrimSpace(tier) != tier ||
		sandbox == "readOnly" && obs["networkAccess"] != false {
		return "", codexrollout.ErrStageContext
	}
	target := codexrollout.HistoricalTurn{ThreadID: thread, TurnID: native, Cwd: s.ProjectPath, Terminal: end.Type, NotBefore: r.CreatedAt, NotAfter: end.At}
	runtimeKilled := false
	if end.Type == "turn.failed" {
		failure, _ := end.Payload["error"].(map[string]any)
		switch failure["code"] {
		case "codex_turn_failed":
			// The provider reported its own terminal failure; the native rollout
			// still records the completed turn and proves its model settings.
			target.Terminal = "turn.completed"
		case "codex_tool_order_capacity":
			// A bounded presentation-order failure is raised by this runtime,
			// not by the model. The provider may stay alive until the service
			// restart aborts it, so its native turn_aborted can be later than
			// the held runtime failure. Read through now, but still require the
			// same bound native turn, model settings and native abort marker.
			target.Terminal = "turn.interrupted"
			if now := time.Now().UnixMilli(); now > target.NotAfter {
				target.NotAfter = now
			}
		case "codex_app_server_notification_overflow":
			// The dispatcher deliberately killed its own app-server for a full
			// bounded notification queue. No native terminal can be appended
			// after SIGKILL; verify the complete stable prefix and settings echo.
			runtimeKilled = true
			if now := time.Now().UnixMilli(); now > target.NotAfter {
				target.NotAfter = now
			}
		default:
			return "", codexrollout.ErrStageContext
		}
	}
	file, err := d.boundStageFile(spec.AccountRef, obs)
	if err != nil {
		return "", err
	}
	defer file.Close()
	var proof codexrollout.StageContext
	if runtimeKilled {
		proof, err = target.ReadKilledStageContext(ctx, file)
	} else {
		proof, err = target.ReadStageContext(ctx, file)
		if err != nil && end.Type == "turn.failed" {
			failure, _ := end.Payload["error"].(map[string]any)
			if failure["code"] == "codex_tool_order_capacity" {
				// The provider may not append a native abort marker after the runtime
				// reports a bounded tool-order failure. Accept the same stable,
				// idle-session settings proof that the overflow path uses.
				proof, err = target.ReadKilledStageContext(ctx, file)
			}
		}
	}
	if err != nil && !errors.Is(err, codexrollout.ErrStageContext) {
		return "", requirements.ErrStageEvidenceUnavailable
	}
	wantSandbox := map[string]string{"readOnly": "read-only", "workspaceWrite": "workspace-write", "dangerFullAccess": "danger-full-access"}[sandbox]
	if err != nil || proof.Model != spec.Model || proof.Effort != spec.ReasoningEffort || proof.Approval != obs["approvalPolicy"] || proof.Sandbox != wantSandbox ||
		proof.HasSettings && proof.ServiceTier != tier {
		return "", codexrollout.ErrStageContext
	}
	return proof.Model, nil
}
