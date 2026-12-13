package chatruntime

import (
	"context"
	"os/exec"
	"time"
)

func (d *CodexSessionDriver) canParkStage(root string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return d.privateStage && d.nativeThreadID == root && d.active == nil && !d.disposed
}

// A child can spawn another thread after the initial enumeration and then
// become idle. Re-list after all subscriptions have been released. Also check
// the in-memory set for newly loaded threads not yet present on disk. Any
// uncertainty vetoes parking, not the workflow's original decision.
func stageScopeStable(ctx context.Context, c *CodexAppServerClient, root string, tree []stageThread) bool {
	// Parking is optional. Reserve time for the mailbox to deliver the
	// original result even if an extra native RPC stalls.
	const budget = 150 * time.Millisecond
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) < budget+100*time.Millisecond {
		return false
	}
	ctx, cancel := context.WithTimeout(ctx, budget)
	defer cancel()
	checked := make(map[string]bool, len(tree))
	for _, node := range tree {
		checked[node.id] = true
	}
	ids, err := stageDescendantIDs(ctx, c, root)
	if err != nil || !checked[root] {
		return false
	}
	for id := range ids {
		if !checked[id] {
			return false
		}
	}
	page, err := c.Request(ctx, "thread/loaded/list", map[string]any{"limit": 100})
	loaded, ok := page["data"].([]any)
	if err != nil || !ok || page["nextCursor"] != nil {
		return false
	}
	for _, id := range loaded {
		if !checked[asString(id)] {
			return false
		}
	}
	return ctx.Err() == nil
}

// A stage keeps its actor, thread ID and prepared account for a later resume.
// Drop only the private stdio process that supplied the quiet-tree proof.
// Do not Close the reusable client or consume the driver's final Capture.
func (d *CodexSessionDriver) parkStageProcess(ctx context.Context, c *CodexAppServerClient, root string) {
	cmd, _ := ctx.Value(codexRPCConnectionKey{}).(*exec.Cmd)
	d.mu.Lock()
	if d.disposed || d.active != nil || !d.privateStage || d.client != c || d.nativeThreadID != root || cmd == nil {
		d.mu.Unlock()
		return
	}
	c.mu.Lock()
	if ctx.Err() != nil || c.cmd != cmd || !c.connected || !c.ready || c.closed || c.retiring ||
		c.connecting != nil || c.recovery != nil || len(c.bindings)+len(c.releases)+len(c.pending) != 0 ||
		c.dispatchers != 1 || c.dispatch == nil || c.stdin == nil || c.waitDone == nil {
		c.mu.Unlock()
		d.mu.Unlock()
		return
	}
	q := c.dispatch
	q.mu.Lock()
	if q.stopped || q.gated || q.active != 0 || q.count != 0 || len(q.awaitingAnchor) != 0 {
		q.mu.Unlock()
		c.mu.Unlock()
		d.mu.Unlock()
		return
	}
	// Unpublish atomically with the idle checks. Keep waitDone as a barrier
	// for both the next connection and closePreparedCodexClient.
	stdin, stdout, stderr, done := c.stdin, c.stdout, c.stderr, c.waitDone
	c.cmd, c.dispatch, c.stdin, c.stdout, c.stderr = nil, nil, nil, nil, nil
	c.connected, c.ready = false, false
	q.mu.Unlock()
	c.mu.Unlock()
	d.mu.Unlock()

	q.finish(nil, nil, false)
	_ = stdin.Close() // EOF lets Codex flush state; readLoop owns cmd.Wait.
	go func() {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-done:
		case <-timer.C:
			_ = cmd.Process.Kill()
			_ = stdout.Close()
			_ = stderr.Close()
		}
	}()
}
