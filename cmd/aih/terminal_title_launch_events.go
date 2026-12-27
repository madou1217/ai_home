package main

import (
	"context"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// Launch-scoped runtime events do not wait for a native session id. The same
// authenticated watch stream is used; no file polling or notification spool.
func (facts *providerTitleFacts) watchLaunchEvents(ctx context.Context, wake chan<- providerTitleEvent) {
	if facts.opts.LaunchToken == "" || facts.opts.ManagementKey == "" || facts.opts.BaseURL == "" {
		return
	}
	backoff := time.Second
	for ctx.Err() == nil {
		started := time.Now()
		_ = facts.streamSessionEvents(ctx, strings.TrimRight(facts.opts.BaseURL, "/"), facts.opts.ManagementKey,
			facts.opts.Provider, sessionevents.AccountSwitchSession(facts.opts.LaunchToken), wake)
		if time.Since(started) > titleWatchMaxBackoff {
			backoff = time.Second
		}
		if !sleepContext(ctx, backoff) {
			return
		}
		backoff = min(backoff*2, titleWatchMaxBackoff)
	}
}
