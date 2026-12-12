package main

import (
	"context"
	"encoding/hex"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// Submit exactly once, even if the server or the terminal goes away. Keep
// the original endpoint and credential rather than resolving them per poll.
func pluginInstanceCommand(ctx context.Context, instanceID, action string, payload map[string]any, runtime commandRuntime) (map[string]any, error) {
	ctx, cancel := context.WithTimeout(ctx, 130*time.Second)
	defer cancel()
	path := "/v1/management/plugins/instances/" + url.PathEscape(strings.TrimSpace(instanceID)) + "/" + action
	req, err := newPluginRequest(ctx, http.MethodPost, path+"?async=1", payload, runtime)
	if err != nil {
		return nil, err
	}
	client := runtime.managementAPI
	if base, ok := client.(*http.Client); ok {
		clone := *base
		clone.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		client = &clone
	}
	incomplete := pluginerr.New("plugin_instance_incomplete", "无法确认插件操作结果，请先用 aih plugin list 核对状态，勿重复提交")
	var id string
	delay := 35 * time.Millisecond
	for {
		resp, err := client.Do(req)
		if err != nil {
			return nil, incomplete
		}
		reply, err := pluginDecodeResponse(resp)
		_ = resp.Body.Close()
		if err != nil {
			if resp.StatusCode < 400 || pluginErrorCode(err) == "plugin_request_invalid" {
				return nil, incomplete
			}
			return nil, err
		}
		receipt, _ := reply["operationId"].(string)
		if id != "" && id != receipt {
			return nil, incomplete
		}
		switch resp.StatusCode {
		case http.StatusOK:
			// Legacy servers complete the POST directly and do not send an ID.
			_, hasRevision := reply["revision"].(float64)
			_, hasGeneration := reply["generation"].(float64)
			state, _ := reply["state"].(string)
			if reply["ok"] != true || reply["pending"] == true || !hasRevision || !hasGeneration || state == "" {
				return nil, incomplete
			}
			delete(reply, "operationId")
			return reply, nil
		case http.StatusAccepted:
			if reply["kind"] != "plugin_instance" || reply["pending"] != true || len(receipt) != 32 {
				return nil, incomplete
			}
			if _, err := hex.DecodeString(receipt); err != nil {
				return nil, incomplete
			}
		default:
			return nil, incomplete
		}
		if id == "" {
			id = receipt
			endpoint := *req.URL
			endpoint.RawQuery = "operationId=" + id
			poll, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint.String(), nil)
			if err != nil {
				return nil, incomplete
			}
			poll.Header.Set("Authorization", req.Header.Get("Authorization"))
			poll.Header.Set("Cache-Control", "no-store")
			req = poll
		}
		select {
		case <-ctx.Done():
			return nil, incomplete
		case <-time.After(delay):
			delay = min(2*delay, time.Second)
		}
	}
}
