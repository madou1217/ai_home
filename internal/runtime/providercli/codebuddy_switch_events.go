package providercli

import (
	"context"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/providersessionhook"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

// One bounded, joined worker per launch. A title transport failure must never
// delay a healthy-account replay, start a process, or print over the TUI.
func (proxy *codebuddyAutoSwitchProxy) startSwitchEvents(ctx context.Context, environment []string) func() {
	token, _ := environmentValue(environment, providersessionhook.LaunchTokenEnv)
	workerCtx, cancel := context.WithCancel(ctx)
	events := make(chan sessionevents.AccountSwitch, 16)
	done := make(chan struct{})
	proxy.onSwitch = func(event sessionevents.AccountSwitch) {
		if sessionevents.ObserveAccountSwitch(ctx, event) || strings.TrimSpace(token) == "" {
			return
		}
		select {
		case events <- event:
		default:
			proxy.appendLogLine("标题换号事件队列已满，跳过提示")
		}
	}
	go func() {
		defer close(done)
		for {
			select {
			case <-workerCtx.Done():
				return
			case event := <-events:
				deliveryCtx, stop := context.WithTimeout(workerCtx, 2*time.Second)
				var err error
				for attempt := 0; attempt < 3; attempt++ {
					err = providersessionhook.SendAccountSwitch(deliveryCtx, proxy.aiHomeDir, proxy.initialProviderID, token, event)
					if err == nil || deliveryCtx.Err() != nil {
						break
					}
					timer := time.NewTimer(150 * time.Millisecond)
					select {
					case <-deliveryCtx.Done():
					case <-timer.C:
					}
					timer.Stop()
				}
				stop()
				if err != nil && workerCtx.Err() == nil {
					proxy.appendLogLine("标题换号事件发送失败；不影响推理")
				}
			}
		}
	}()
	return func() { cancel(); <-done }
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
