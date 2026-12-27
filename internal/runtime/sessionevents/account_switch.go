package sessionevents

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"strings"
)

// AccountIdentity is display/routing metadata, never an authentication token.
type AccountIdentity struct {
	Provider   string `json:"provider"`
	AccountRef string `json:"accountRef"`
	AccountID  string `json:"accountId"`
}

// AccountSwitch is a native runtime event. Providers report facts; consumers
// decide how to display them. EventID distinguishes repeated switches x -> y.
type AccountSwitch struct {
	EventID string          `json:"eventId"`
	From    AccountIdentity `json:"from"`
	To      AccountIdentity `json:"to"`
	Model   string          `json:"model"`
	At      int64           `json:"at"`
}

// AccountSwitchSession addresses this launch before a native session is bound.
// The hook receiver verifies the launch token against the existing registry.
func AccountSwitchSession(launchToken string) string {
	sum := sha256.Sum256([]byte(strings.TrimSpace(launchToken)))
	return "launch:" + hex.EncodeToString(sum[:])
}

type accountSwitchObserverKey struct{}

// HasAccountSwitchObserver lets an inner CLI preserve its terminal owner's
// observer rather than starting a second title loop inside a mux pane.
func HasAccountSwitchObserver(ctx context.Context) bool {
	observer, _ := ctx.Value(accountSwitchObserverKey{}).(func(AccountSwitch))
	return observer != nil
}

// WithAccountSwitchObserver installs a process-local observer for this run.
// Observers must not block inference or write to the provider's terminal.
func WithAccountSwitchObserver(ctx context.Context, observer func(AccountSwitch)) context.Context {
	return context.WithValue(ctx, accountSwitchObserverKey{}, observer)
}

// ObserveAccountSwitch returns false when the terminal owner is in another
// process; the caller can then use the existing provider-hook event transport.
func ObserveAccountSwitch(ctx context.Context, event AccountSwitch) bool {
	observer, _ := ctx.Value(accountSwitchObserverKey{}).(func(AccountSwitch))
	if observer == nil {
		return false
	}
	observer(event)
	return true
}

// PublishAccountSwitch delivers only to existing launch subscribers. Unlike a
// refresh tick this fact cannot be recovered by re-reading session files, so a
// false result asks the sender to retry briefly, without persisting a spool.
func (bus *Bus) PublishAccountSwitch(session Session, event AccountSwitch) bool {
	session = NormalizeSession(session)
	bus.mu.Lock()
	defer bus.mu.Unlock()
	if bus.closed {
		return false
	}
	delivered := false
	for _, entry := range bus.entries {
		if !IsCompatibleSession(session, entry.session) {
			continue
		}
		payload := bus.buildPayloadLocked(entry.session, session, Event{
			Type: "session:account-switched", Source: "provider-runtime",
			At: event.At, EventName: "AihAccountSwitch", AccountSwitch: &event,
		})
		for sub := range entry.subscribers {
			select {
			case <-sub.done:
			case sub.ch <- payload:
				delivered = true
			default:
			}
		}
	}
	return delivered
}
