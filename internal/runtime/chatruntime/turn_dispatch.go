package chatruntime

import (
	"context"
	"net/http"
	"sync/atomic"
	"time"
)

// Ordinary turns own a dispatch receipt. A local Work checkpoint runs in the
// mailbox only after the command wins persistent admission. Remote preparation
// and managed stages retain their separate launch and recovery rules.
type turnDispatch struct {
	checkpoint func(context.Context)
}

func unconfirmedTurn() error {
	return NewErrorWithMessage("chat_dispatch_unconfirmed", http.StatusConflict, "无法确认消息是否已提交，请刷新会话核对，勿重复发送。", nil)
}

func turnSettlementContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
}

// Driver contexts outlive their HTTP dispatch. Only the handshake observes the
// start deadline and shutdown; detach both before handing a run to its watcher.
// The driver contract is cooperative: keep ownership until StartTurn returns.
func (t *TurnLifecycle) startOrdinaryDriver(ctx context.Context, run *activeRun, tc DriverTurnContext) (*ProviderRun, error) {
	driverCtx, cancel := context.WithCancel(t.runCtx)
	timeout := time.AfterFunc(2*time.Minute, cancel)
	stopShutdown := context.AfterFunc(t.registryCtx, cancel)
	stopRequest := context.AfterFunc(ctx, cancel)
	defer timeout.Stop()
	defer stopShutdown()
	defer stopRequest()
	if ctx.Err() != nil || t.registryCtx.Err() != nil || driverCtx.Err() != nil {
		cancel()
		return nil, NewError("chat_turn_start_cancelled", http.StatusConflict, nil)
	}
	started, err := t.driver.StartTurn(driverCtx, tc)
	if err != nil {
		cancel()
		return nil, err
	}
	run.cancelDriver = cancel
	return started, nil
}

// Cancellation can withdraw a queued command, but once the mailbox owns it the
// receipt worker must join it before releasing the session or its dependencies.
func (a *SessionActor) enqueueTurn(ctx context.Context, process func() (map[string]any, error)) (map[string]any, error) {
	var claimed atomic.Bool
	done := make(chan actorSyncResult, 1)
	a.enqueueAsync(func() {
		if !claimed.CompareAndSwap(false, true) {
			return
		}
		if err := ctx.Err(); err != nil {
			done <- actorSyncResult{err: err}
			return
		}
		res, err := process()
		done <- actorSyncResult{res: res, err: err}
	})
	select {
	case out := <-done:
		return out.res, out.err
	case <-ctx.Done():
		if claimed.CompareAndSwap(false, true) {
			return nil, ctx.Err()
		}
	case <-a.stopCh:
		if claimed.CompareAndSwap(false, true) {
			return nil, NewError("chat_actor_closed", http.StatusGone, nil)
		}
	}
	out := <-done
	return out.res, out.err
}

// StopTurnStarts closes the launch gate before deferred dispatch drains. The
// service still owns existing drivers and will dispose them in Close.
func (s *Service) StopTurnStarts() {
	if s.actors != nil {
		s.actors.stop()
	}
}
