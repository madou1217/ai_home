//go:build windows

package clipboarde2eeruntime

import "context"

// NotifyRootReloadSignal returns a channel closed when ctx is canceled.
// Windows does not deliver POSIX SIGHUP; callers invoke ReloadRoots explicitly.
func NotifyRootReloadSignal(ctx context.Context) <-chan struct{} {
	out := make(chan struct{})
	go func() {
		<-ctx.Done()
		close(out)
	}()
	return out
}
