//go:build !windows

package clipboarde2eeruntime

import (
	"context"
	"os"
	"os/signal"
	"syscall"
)

// NotifyRootReloadSignal delivers a non-blocking tick whenever SIGHUP arrives,
// stopping signal registration automatically when ctx is canceled.
func NotifyRootReloadSignal(ctx context.Context) <-chan struct{} {
	out := make(chan struct{}, 1)
	sigCh := make(chan os.Signal, 1)
	signal.Notify(sigCh, syscall.SIGHUP)
	go func() {
		defer signal.Stop(sigCh)
		defer close(out)
		for {
			select {
			case <-ctx.Done():
				return
			case <-sigCh:
				select {
				case out <- struct{}{}:
				default:
				}
			}
		}
	}()
	return out
}
