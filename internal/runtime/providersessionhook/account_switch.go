package providersessionhook

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
)

const AccountSwitchEventName = "AihAccountSwitch"

// SendAccountSwitch reuses the hook ingress. No subprocess, spool or terminal
// output is involved. The caller owns the bounded async worker and its lifetime.
func SendAccountSwitch(ctx context.Context, home, provider, launchToken string, event sessionevents.AccountSwitch) error {
	if normalizeLaunchToken(launchToken) == "" {
		return errors.New("account_switch_launch_unavailable")
	}
	getenv := func(key string) string {
		if key == "AIH_HOME_DIR" {
			return home
		}
		return ""
	}
	body := map[string]any{
		"provider": provider, "eventName": AccountSwitchEventName,
		"launchToken": launchToken, "accountSwitch": event,
	}
	encoded, err := json.Marshal(body)
	if err != nil {
		return err
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, configuredReceiverURL(getenv), bytes.NewReader(encoded))
	if err != nil {
		return err
	}
	request.Header.Set("Content-Type", "application/json")
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	response, err := client.Do(request)
	if err != nil {
		return err
	}
	defer response.Body.Close()
	_, _ = io.Copy(io.Discard, io.LimitReader(response.Body, maxBodyBytes))
	if response.StatusCode != http.StatusOK {
		return errors.New("account_switch_delivery_failed")
	}
	return nil
}
