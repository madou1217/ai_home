package chatruntime

import (
	"context"
	"net/http"
	"strings"

	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
)

// Remote Work only. Do not move the requirements stage handoff or a local
// submission across its existing checkpoint boundary.
type turnPreparation func(ctx context.Context, commandID string) (string, error)

func (s *Service) remoteWorkSession(sess *Session) bool {
	return sess != nil && !IsChatSession(sess) && !stageOwnedSession(sess) &&
		webuiremoteworkspace.WorkspaceIDFromProjectPath(s.opts.AIHomeDir, sess.ProjectPath) != ""
}

func (s *Service) remoteTurnPreparation(sess *Session) turnPreparation {
	if s.workspaceCheckpoints == nil || !s.remoteWorkSession(sess) {
		return nil
	}
	project, id := sess.ProjectPath, sess.SessionID
	return func(ctx context.Context, commandID string) (string, error) {
		cp, err := s.workspaceCheckpoints(ctx, project)
		if err != nil || cp == nil || cp.Kind() != "remote" {
			if e, ok := AsRuntimeError(err); ok && (e.Code == "workspace_connection_not_found" || e.Code == "workspace_ssh_unavailable") {
				return "", e
			}
			return "", NewError("remote_workspace_unavailable", http.StatusConflict, nil)
		}
		// Snapshot explicitly skips non-Git workspaces. Transport errors and
		// failed snapshots are not skips; do not expose remote stderr in chat.
		_, err = cp.Snapshot(ctx, id, strings.TrimSpace("aih turn "+commandID))
		if ctx.Err() != nil {
			return "", NewErrorWithMessage("remote_workspace_timeout", http.StatusGatewayTimeout, "远程工作区准备超时，请检查 SSH 连接。", nil)
		}
		if err != nil {
			if e, ok := AsRuntimeError(err); ok {
				switch e.Code {
				case "workspace_ssh_unavailable", "workspace_connection_not_found", "workspace_binding_changed", "workspace_checkpoint_output_too_large":
					return "", e
				case "workspace_checkpoints_unsupported_remote_os":
					// Checkpoints use POSIX Git plumbing. Do not disable a
					// Windows workspace solely because that feature is absent.
					return cp.remoteKey()
				}
			}
			return "", NewErrorWithMessage("remote_checkpoint_failed", http.StatusBadGateway, "远程工作区准备失败，请检查 SSH 连接和 Git 检查点。", nil)
		}
		return cp.remoteKey()
	}
}

// The mailbox owns this run. A later preparation callback sees no active run.
func (t *TurnLifecycle) cancelPendingStart() {
	if run := t.currentActiveRun(); run != nil && run.cancelPreparation != nil {
		run.cancelPreparation()
		run.cancelPreparation = nil
		t.finish(run, nil, NewErrorWithMessage("chat_actor_closed", http.StatusGone, "工作区准备期间服务已关闭，请重试。", nil))
	}
}

// BeginTurn has persisted the turn and its idempotency key. Only the SSH
// work runs outside the mailbox. Interrupt and shutdown can cancel it, and
// the mailbox still owns the single transition from starting to running.
func (t *TurnLifecycle) prepareAndStart(run *activeRun, cmd *Command) {
	ctx, cancel := context.WithTimeout(t.registryCtx, webuiremoteworkspace.OperationTimeout)
	run.cancelPreparation = cancel
	t.watchWG.Add(1)
	go func() {
		defer t.watchWG.Done()
		defer cancel()
		workspaceKey, err := t.prepareTurn(ctx, cmd.CommandID)
		t.enqueue(func() {
			if t.currentActiveRun() != run {
				return
			}
			t.startMu.Lock()
			defer t.startMu.Unlock()
			if t.closing || t.registryCtx.Err() != nil || t.runCtx.Err() != nil {
				t.cancelPendingStart()
				return
			}
			run.cancelPreparation = nil
			if run.InterruptRequested || err != nil {
				t.finish(run, nil, err)
				return
			}
			// Startup errors settle the already accepted turn via failStart.
			_, _ = t.startDriver(t.runCtx, run, cmd, workspaceKey)
		})
	}()
}
