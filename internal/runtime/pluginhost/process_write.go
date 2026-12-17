package pluginhost

import (
	"context"
	"io"
)

// At most one blocked pipe writer per child. After a timeout a partial frame
// must still finish (or be interrupted by disposal), never interleave JSON.
// Requests which time out waiting for the slot are never sent later.
func (proc *processPlugin) writeLine(ctx context.Context, method string, frame []byte) error {
	select {
	case proc.writeSlot <- struct{}{}:
	case <-ctx.Done():
		return ctx.Err()
	}
	if ctx.Err() != nil || (method == "invoke" && proc.retiring) {
		<-proc.writeSlot
		return io.ErrClosedPipe
	}
	if method == "retiring" {
		proc.retiring = true
	}
	done := make(chan error, 1)
	go func() {
		_, err := proc.stdin.Write(append(frame, '\n'))
		<-proc.writeSlot
		done <- err
	}()
	select {
	case err := <-done:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
