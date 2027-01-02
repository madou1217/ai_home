package pluginhost

import (
	"context"
	"time"
)

// Caller holds stateMu. A terminal frame is delivered at most once and cannot
// strand the sole original reader after its parent's consumer has completed.
func deliverProcessReplyLocked(pending *processPending, reply processReply) {
	if pending == nil || pending.closed || pending.terminalDelivered || (pending.ctx != nil && pending.ctx.Err() != nil) {
		return
	}
	pending.terminalDelivered = true
	select {
	case pending.replies <- reply:
	default:
		// One finite terminal slot only. Never turn duplicates/stale frames
		// into a blocking writer after the only consumer left.
	}
}

// The original IO/parser task has its own actual completion receipt. Process
// cleanup and Runtime exit notification are separate roles: the Runtime callback
// takes its lifecycle gate and must not be required for that gate to collect the
// original IO task. Native Cmd/pipes/policy/brokers remain on the original proc.
func (proc *processPlugin) startReader(onUnexpectedExit func()) {
	proc.stateMu.Lock()
	if proc.readerStarted {
		proc.stateMu.Unlock()
		return
	}
	proc.readerStarted = true
	proc.stateMu.Unlock()
	go func() {
		proc.readerUnexpected = proc.readLoop()
		close(proc.readerDone) // ReadLoop and all synchronous frame delivery ended.
	}()
	go func() {
		<-proc.readerDone
		proc.stopOriginal(false) // No native reader join of this observer itself.
		if proc.readerUnexpected && onUnexpectedExit != nil {
			onUnexpectedExit() // No process/host lock; Runtime owns its notification.
		}
	}()
}

func (proc *processPlugin) observeOriginalReader(ctx context.Context) {
	proc.stateMu.Lock()
	started := proc.readerStarted
	proc.stateMu.Unlock()
	if !started {
		return // No original reader was acquired (for example Start failed).
	}
	select {
	case <-proc.readerDone:
	case <-ctx.Done():
		// Preserve same original reader; timeout is not an EOF/join receipt.
	}
}

func (proc *processPlugin) stop() {
	proc.stopOriginal(true)
	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	proc.observeOriginalReader(ctx) // Outside stopMu/stateMu/hostMu.
	cancel()
	proc.publishRetirement() // Fresh complete original receipts, not sampled bools.
}
