package chatruntime

import (
	"context"
	"errors"
	"strings"
	"sync"
	"time"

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
	opts.captures = &s.codexCaptures
	opts.privateStage = requirementStage(opts.Session) != nil && IsPublicAccountRef(plan.Target.AccountRef) &&
		opts.Runtime.RuntimeScope == plan.Target.AccountRef && opts.Session.ExecutionAccountRef == plan.Target.AccountRef
	prepared = true
	return nil
}

// A slow exit can outlive actor disposal, but Capture still needs the store.
// Drain before the service closes its dependencies. Late disposals run inline
// instead of registering new work concurrently with Wait.
type codexCaptureGroup struct {
	mu      sync.Mutex
	closing bool
	wg      sync.WaitGroup
}

func (g *codexCaptureGroup) wait() {
	g.mu.Lock()
	g.closing = true
	g.mu.Unlock()
	g.wg.Wait()
}

func (g *codexCaptureGroup) deferCapture(fn func()) {
	if g == nil {
		go fn()
		return
	}
	g.mu.Lock()
	if g.closing {
		g.mu.Unlock()
		fn()
		return
	}
	g.wg.Go(fn)
	g.mu.Unlock()
}

// closePreparedCodexClient waits for the actual process exit before Capture.
// Close has a bounded join, so a slow exit completes Capture asynchronously.
func closePreparedCodexClient(client *CodexAppServerClient, release func(context.Context) error, failureSink func(map[string]any), captures *codexCaptureGroup) {
	_ = client.Close()
	if release == nil {
		return
	}
	// Close has barred future publications. An outstanding dial may still
	// be inside Start; it must reap its unpublished process before Capture.
	client.mu.Lock()
	flight, waitDone := client.connecting, client.waitDone
	client.mu.Unlock()
	capture := func() {
		if err := release(context.Background()); err != nil && failureSink != nil {
			failureSink(map[string]any{"code": "native_launch_capture_failed", "provider": "codex"})
		}
	}
	var dialDone <-chan struct{}
	if flight != nil {
		dialDone = flight.done
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	for _, done := range []<-chan struct{}{dialDone, waitDone} {
		if done == nil {
			continue
		}
		select {
		case <-done:
		case <-ctx.Done():
			captures.deferCapture(func() {
				if dialDone != nil {
					<-dialDone
				}
				if waitDone != nil {
					<-waitDone
				}
				capture()
			})
			return
		}
	}
	capture()
}
