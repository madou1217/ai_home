package providercli

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// One bounded, joined worker per launch. A title transport failure must never
// delay a healthy-account replay, start a process, or print over the TUI.
func (proxy *codebuddyAutoSwitchProxy) startSwitchEvents(ctx context.Context, environment []string) func() {
	emit, stop := startAutoSwitchEventsWorker(ctx, proxy.aiHomeDir, proxy.initialProviderID, environment, proxy.appendLogLine)
	proxy.onSwitch = emit
	return stop
}

// Called under switchMu after changing current. Parallel requests already using
// the new account cannot manufacture another x -> x announcement.
func (proxy *codebuddyAutoSwitchProxy) announceAccountSwitch(from, to autoSwitchAccount, model string) {
	if proxy.onSwitch == nil || from.ref == to.ref && from.providerID == to.providerID {
		return
	}
	proxy.switchSequence++
	identity := func(account autoSwitchAccount) sessionevents.AccountIdentity {
		return sessionevents.AccountIdentity{Provider: account.providerID, AccountRef: account.ref.String(), AccountID: account.displayID}
	}
	proxy.onSwitch(sessionevents.AccountSwitch{
		EventID: fmt.Sprintf("%d:%d", proxy.now().UnixNano(), proxy.switchSequence),
		From:    identity(from), To: identity(to), Model: model, At: proxy.now().UnixMilli(),
	})
}
