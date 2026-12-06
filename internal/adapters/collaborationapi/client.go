// Package collaborationapi is an operator-only adapter to the existing
// Canonical Chat Runtime management API. It is never exposed as an MCP tool.
package collaborationapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

const sessionPath = "/v1/management/webui/chat/sessions"
const maxResponse = 16 * 1024 * 1024

// HTTPClient is the minimal HTTP transport port, enabling Fabric-backed clients.
type HTTPClient interface {
	Do(*http.Request) (*http.Response, error)
}

type Client struct {
	base string
	key  string
	http HTTPClient
}

func New(origin, key string) (*Client, error) {
	transport := &http.Transport{
		DialContext:     (&net.Dialer{Timeout: 5 * time.Second, KeepAlive: 30 * time.Second}).DialContext,
		IdleConnTimeout: 30 * time.Second,
		MaxIdleConns:    4,
	}
	defaultClient := &http.Client{
		Transport:     transport,
		Timeout:       15 * time.Second,
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return NewWithHTTPClient(origin, key, defaultClient)
}

// NewWithHTTPClient creates a canonical bridge client using a caller-supplied
// HTTPClient (e.g., Fabric transport) while enforcing TLS/loopback validation.
func NewWithHTTPClient(origin, key string, httpClient HTTPClient) (*Client, error) {
	if httpClient == nil {
		return nil, errors.New("canonical bridge requires an HTTP client")
	}
	if err := network.ValidateEndpoint(origin); err != nil {
		return nil, err
	}
	u, err := url.Parse(strings.TrimSpace(origin))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") {
		return nil, errors.New("canonical bridge requires a valid HTTPS or HTTP loopback origin")
	}
	if u.Port() != "" {
		port, err := strconv.Atoi(u.Port())
		if err != nil || port < 1 || port > 65535 {
			return nil, errors.New("invalid canonical bridge port")
		}
	} else if u.Scheme == "http" {
		return nil, errors.New("canonical bridge HTTP loopback origin requires an explicit port")
	}
	key = strings.TrimSpace(key)
	if key == "" || strings.ContainsAny(key, "\r\n\x00") {
		return nil, errors.New("invalid operator management key")
	}
	if standard, ok := httpClient.(*http.Client); ok {
		if standard == nil {
			return nil, errors.New("canonical bridge requires a non-nil HTTP client")
		}
		isolated := *standard
		isolated.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		httpClient = &isolated
	}
	return &Client{base: u.Scheme + "://" + u.Host, key: key, http: httpClient}, nil
}

func (c *Client) Close() {
	if c == nil || c.http == nil {
		return
	}
	if standard, ok := c.http.(*http.Client); ok && standard != nil {
		standard.CloseIdleConnections()
	}
}

func (c *Client) request(ctx context.Context, method, path string, body any, out any) error {
	var reader io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		reader = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base+path, reader)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.key)
	req.Header.Set("Accept", "application/json")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return fmt.Errorf("canonical runtime returned HTTP %d", resp.StatusCode)
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		return err
	}
	if len(raw) > maxResponse {
		return errors.New("canonical runtime response exceeds limit")
	}
	return json.Unmarshal(raw, out)
}

func (c *Client) Check(ctx context.Context, provider, sessionID string) error {
	var snap struct {
		OK       bool `json:"ok"`
		Snapshot struct {
			SessionID string `json:"sessionId"`
			State     string `json:"state"`
			Binding   struct {
				RuntimeID string `json:"runtimeId"`
			} `json:"runtimeBinding"`
		} `json:"snapshot"`
	}
	path := sessionPath + "/" + url.PathEscape(sessionID)
	if err := c.request(ctx, http.MethodGet, path+"/snapshot", nil, &snap); err != nil {
		return err
	}
	if !snap.OK || snap.Snapshot.SessionID != sessionID || !strings.HasPrefix(snap.Snapshot.Binding.RuntimeID, provider+":") || snap.Snapshot.State == "closed" {
		return errors.New("canonical session does not match the enrolled provider or is closed")
	}
	var catalog struct {
		OK       bool `json:"ok"`
		Commands []struct {
			Type string `json:"type"`
		} `json:"commands"`
	}
	if err := c.request(ctx, http.MethodGet, path+"/commands/catalog", nil, &catalog); err != nil {
		return err
	}
	if catalog.OK {
		for _, command := range catalog.Commands {
			if command.Type == "queue.add" {
				return nil
			}
		}
	}
	return errors.New("canonical session does not advertise queue.add")
}

func (c *Client) Enqueue(ctx context.Context, sessionID, commandID, content string) (string, bool, error) {
	body := map[string]any{"commandId": commandID, "type": "queue.add", "payload": map[string]any{"content": content, "policy": "after_turn"}}
	var receipt struct {
		OK        bool   `json:"ok"`
		CommandID string `json:"commandId"`
		SessionID string `json:"sessionId"`
		Duplicate bool   `json:"duplicate"`
		Result    struct {
			QueueID   string `json:"queueId"`
			SessionID string `json:"sessionId"`
			CommandID string `json:"commandId"`
		} `json:"result"`
	}
	if err := c.request(ctx, http.MethodPost, sessionPath+"/"+url.PathEscape(sessionID)+"/commands", body, &receipt); err != nil {
		return "", false, err
	}
	if !receipt.OK || receipt.CommandID != commandID || receipt.SessionID != sessionID || receipt.Result.QueueID == "" || receipt.Result.SessionID != sessionID || receipt.Result.CommandID != commandID {
		return "", false, errors.New("canonical command has no confirmed queue receipt; do not acknowledge the message")
	}
	return receipt.Result.QueueID, receipt.Duplicate, nil
}
