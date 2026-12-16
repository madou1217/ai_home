package chatruntime

import (
	"context"
	"errors"
	"net/http"
	"os"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/providercli/sessionchat"
	"github.com/madou1217/ai_home/internal/runtime/pty"
)

// ClaudeWorkspaceTools attaches the host's SSH tools without changing the
// account, executable, model or transport selected for this turn.
type ClaudeWorkspaceTools func(ctx context.Context, workspaceID, workspaceKey, accountRef string, fullAccess bool) (args []string, cleanup func(), err error)

// Consume the host's prepared direct execution plan without reimplementing its
// account strategies, gateway topology or credential projection.
func (r *execNativeTurnRunner) startPreparedNativeProcess(
	ctx context.Context, req NativeRunRequest, command sessionchat.Command, interactive bool,
) (_ *NativeRunHandle, startErr error) {
	// GetTarget describes the provider, not this turn's resume transport. Check
	// before Prepare so unsupported desktop/transcript turns allocate nothing.
	if !interactive && !req.Slash {
		resume := strings.TrimSpace(req.NativeSessionID) != ""
		transport := sessionchat.ResolveNativeChatTransport(req.Provider, resume)
		if transport.Mode != sessionchat.ModeHeadlessStream || transport.PromptDelivery != sessionchat.PromptDeliveryArgv {
			return nil, NewError("native_execution_transport_unsupported", http.StatusUnprocessableEntity, map[string]any{
				"provider": sessionchat.NormalizeProvider(req.Provider), "transport": transport.Mode,
				"promptDelivery": transport.PromptDelivery, "resume": resume,
			})
		}
	}
	plan, err := r.prepareNativeLaunch(ctx, req, command)
	if err != nil {
		return nil, err
	}
	release := func() error { return releaseNativeLaunch(ctx, plan) }
	defer func() {
		if startErr != nil {
			startErr = errors.Join(startErr, release())
		}
	}()
	launch, err := providercli.ResolveLaunchBinary(plan.Target.Provider, plan.BinaryName, r.hostHomeDir, runtime.GOOS)
	if err != nil {
		return nil, NewErrorWithMessage("provider_cli_not_found", http.StatusServiceUnavailable,
			"AIH Server 本机无法启动 "+plan.Target.Provider+" CLI，请检查本机安装路径和工具箱所选来源。",
			map[string]any{"provider": plan.Target.Provider, "message": err.Error()})
	}
	binPath := launch.Path
	launchArgs := append([]string(nil), launch.PrefixArgs...)
	if wsID := r.claudeWorkspaceID; wsID != "" {
		if r.claudeWorkspaceTools == nil {
			return nil, NewError("remote_workspace_tools_unavailable", http.StatusServiceUnavailable, nil)
		}
		args, cleanup, err := r.claudeWorkspaceTools(ctx, wsID, req.workspaceKey, plan.Target.AccountRef, !req.Slash && req.ApprovalMode == "bypass")
		if err != nil {
			return nil, err
		}
		// Both stream and PTY release on exit, interruption and start failure.
		// Prepare wraps account capture in sync.Once; cleanup is idempotent too.
		release = func() error {
			cleanup()
			return releaseNativeLaunch(ctx, plan)
		}
		launchArgs = append(launchArgs, args...)
	}
	launchArgs = append(launchArgs, plan.Args...)
	launchEnv := providercli.ApplyLaunchEnv(plan.Env, launch.Env)
	if plan.Target.Provider == "claude" {
		// Pin the selected account in session settings, as the CLI launcher does.
		// Otherwise user-level settings.env can override this prepared environment.
		launchArgs, err = providercli.PrepareClaudeLaunchSettings(r.aiHomeDir, launchArgs, launchEnv)
		if err != nil {
			return nil, err
		}
	}
	workDir := strings.TrimSpace(req.Session.ProjectPath)
	if workDir == "" {
		if dir, err := ChatWorkingDirectory(r.aiHomeDir, req.Session.SessionID); err == nil {
			workDir = dir
		}
	}
	if req.Slash && !pty.Available() {
		return nil, NewError("native_pty_unavailable", http.StatusServiceUnavailable, nil)
	}
	if plan.Target.ClientProtocol == NativeClientProtocolPTY && !interactive {
		// Do not claim an interactive descriptor while actually starting a stream runner.
		return nil, NewError("native_execution_transport_mismatch", http.StatusUnprocessableEntity, nil)
	}
	if plan.Target.Provider == "agy" {
		if err := verifyAGYStreamProtocol(ctx, binPath, workDir, launchEnv); err != nil {
			return nil, err
		}
	}
	if interactive {
		return r.startInteractivePTYWithLaunch(ctx, req, binPath, launchArgs, workDir, launchEnv, release)
	}
	args, cleanup := launchArgs, func() {}
	if strings.EqualFold(req.Provider, "claude") {
		args, cleanup = configureClaudeApprovalArgs(r.aiHomeDir, r.approvalCallbackURL, req.RunID, req.ApprovalMode, args)
	}
	return startNativeStreamProcess(ctx, req, binPath, args, workDir, launchEnv, release, cleanup)
}

// Preserve the existing unprepared PTY entry point. Account-bound launches must
// use startInteractivePTYWithLaunch with the host-prepared environment instead.
func (r *execNativeTurnRunner) startInteractivePTY(
	ctx context.Context, req NativeRunRequest, binPath string, args []string, workDir string,
) (*NativeRunHandle, error) {
	return r.startInteractivePTYWithLaunch(ctx, req, binPath, args, workDir, os.Environ(), nil)
}
