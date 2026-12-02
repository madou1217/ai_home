package chatruntime

import (
	"context"
	"errors"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/providercli"
	"github.com/madou1217/ai_home/internal/runtime/providercli/sessionchat"
)

// prepareCodexAccountLaunch binds app-server to the same account strategy and
// private configuration used by native CLI launches. Named accounts must never
// inherit the server's credentials or silently fall back to the official API.
func (s *Service) prepareCodexAccountLaunch(ctx context.Context, opts *CodexDriverOptions) (prepareErr error) {
	runner := execNativeTurnRunner{launchPreparer: s.opts.NativeLaunchPreparer}
	plan, err := runner.prepareNativeLaunch(ctx, NativeRunRequest{
		Provider: "codex", AccountRef: opts.Session.ExecutionAccountRef,
	}, sessionchat.Command{
		CommandName: "codex",
		Args:        []string{"app-server", "--listen", "stdio://", "-c", "thread_unload_delay_secs=0"},
	})
	if err != nil {
		return err
	}
	prepared := false
	defer func() {
		if !prepared {
			prepareErr = errors.Join(prepareErr, releaseNativeLaunch(ctx, plan))
		}
	}()
	binary := strings.TrimSpace(opts.ExecutablePath)
	if binary == "" {
		binary = plan.BinaryName
	}
	executable, err := providercli.ResolveBinary("codex", binary)
	if err != nil {
		return err
	}
	opts.ExecutablePath = executable
	opts.Args = append([]string(nil), plan.Args...)
	opts.Env = append([]string(nil), plan.Env...)
	// The driver owns this prepared process and captures refreshed credentials
	// after it exits; a per-session release must not retire another pool lease.
	opts.Pool = nil
	opts.ReleaseLaunch = plan.Release
	prepared = true
	return nil
}

// closePreparedCodexClient waits for the actual process exit before Capture.
// Close has a bounded join, so a slow exit completes Capture asynchronously.
func closePreparedCodexClient(client *CodexAppServerClient, release func(context.Context) error, failureSink func(map[string]any)) {
	client.mu.Lock()
	waitDone := client.waitDone
	client.mu.Unlock()
	_ = client.Close()
	capture := func() {
		if release != nil {
			if err := release(context.Background()); err != nil && failureSink != nil {
				failureSink(map[string]any{"code": "native_launch_capture_failed", "provider": "codex"})
			}
		}
	}
	if waitDone == nil {
		capture()
		return
	}
	select {
	case <-waitDone:
		capture()
	default:
		go func() {
			<-waitDone
			capture()
		}()
	}
}
