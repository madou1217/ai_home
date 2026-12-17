// Package proxycontrol is the loopback control channel for a running
// `aih proxy serve` process. The CLI dashboard and WebUI use it to renew the
// upstream lease and read live proxy state. Recovery is in-place when the entry supports it.
//
// The control file contains a per-process token and lives under run/ with 0600;
// it is never logged or returned by the management API.
package proxycontrol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	// ControlFile is the published loopback endpoint + token.
	ControlFile = "run/proxy/control.json"
	// tokenHeader avoids putting the control token in query strings or logs.
	tokenHeader = "X-AIH-Control"
)

// Status is the live view of the local proxy entry.
type Status struct {
	Selector  string `json:"selector,omitempty"`
	Running   bool   `json:"running"`
	PID       int    `json:"pid,omitempty"`
	HTTPURL   string `json:"httpUrl,omitempty"`
	SOCKS5URL string `json:"socks5Url,omitempty"`
	LeaseName string `json:"leaseName,omitempty"`
	// Region is the Chinese country/city label derived from LeaseName; empty
	// when the name carries no recognizable geo ("AWS", custom names).
	Region      string `json:"region,omitempty"`
	LeaseActive bool   `json:"leaseActive"`
	// InPlace reports whether this entry can swap its upstream without
	// rebinding listeners (anonymous, non-TUN). Recovery is always in-place
	// when possible, otherwise it falls back to a full rebuild.
	InPlace       bool   `json:"inPlace"`
	LastRenewAtMs int64  `json:"lastRenewAtMs,omitempty"`
	LastError     string `json:"lastError,omitempty"`
	Reconnects    int    `json:"reconnects,omitempty"`
	UpdatedAtMs   int64  `json:"updatedAtMs,omitempty"`
}

// Client talks to one proxy serve control endpoint.
type Client struct {
	appPID    int
	publisher int
	base      string
	token     string
	http      *http.Client
}

type controlFile struct {
	Version int    `json:"version"`
	PID     int    `json:"pid"`
	URL     string `json:"url"`
	Token   string `json:"token"`
}

// ControlPath returns the control file under an AIH home.
func ControlPath(aiHomeDir string) string {
	return filepath.Join(strings.TrimSpace(aiHomeDir), ControlFile)
}

// Load reads the control endpoint; a missing/stopped entry returns an error.
func Load(aiHomeDir string) (*Client, error) {
	return load(ControlPath(aiHomeDir), 0)
}

func appPath(home string, pid int) string {
	return filepath.Join(filepath.Dir(ControlPath(home)), "apps", strconv.Itoa(pid)+".json")
}

// LoadApp binds control to one specific listener, not the global service.
// Never trust a TCP accept, a display name or a PID alone as ownership.
func LoadApp(ctx context.Context, home string, pid int, endpoint, selector string) (*Client, error) {
	if pid <= 1 || pid == os.Getpid() || selector == "" || !loopback(endpoint) {
		return nil, errors.New("临时代理身份无效")
	}
	client, err := load(appPath(home, pid), pid)
	if err != nil {
		return nil, err
	}
	probe, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	status, err := client.Status(probe)
	if err != nil {
		return nil, err
	}
	if !status.Running || !status.InPlace || status.PID != pid || status.HTTPURL != endpoint || status.Selector != selector {
		return nil, errors.New("临时入口归属已变化")
	}
	return client, nil
}

func loopback(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Hostname() != "127.0.0.1" || raw != "http://"+u.Host {
		return false
	}
	port, err := strconv.Atoi(u.Port())
	return err == nil && port > 0 && port <= 65535
}

func load(path string, appPID int) (*Client, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("代理入口控制文件不可用: %w", err)
	}
	var file controlFile
	if json.Unmarshal(raw, &file) != nil || file.Version != 1 ||
		strings.TrimSpace(file.URL) == "" || strings.TrimSpace(file.Token) == "" {
		return nil, errors.New("代理入口控制文件无效")
	}
	if !loopback(file.URL) || file.PID <= 1 || (appPID != 0 && file.PID != appPID) {
		return nil, errors.New("代理入口控制地址必须是 loopback")
	}
	return &Client{
		base: file.URL, appPID: appPID, publisher: file.PID,
		token: file.Token,
		http:  &http.Client{Timeout: 32 * time.Second, Transport: localTransport, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }},
	}, nil
}

var localTransport = &http.Transport{Proxy: nil, DisableKeepAlives: true}

// StopApp is unavailable on any client loaded from the resident control file.
func (client *Client) StopApp(ctx context.Context) error {
	if client.appPID <= 1 {
		return errors.New("不是临时应用入口")
	}
	stop, cancel := context.WithTimeout(ctx, time.Second)
	defer cancel()
	_, err := client.call(stop, http.MethodPost, "/stop", nil)
	return err
}

// Status reads the live proxy state.
func (client *Client) Status(ctx context.Context) (Status, error) {
	return client.call(ctx, http.MethodGet, "/status", nil)
}

// Renew renews the current lease. Recovery is in-place when the entry supports
// it; otherwise the caller may observe a short rebuild.
func (client *Client) Renew(ctx context.Context) (Status, error) {
	return client.call(ctx, http.MethodPost, "/renew", map[string]any{})
}

func (client *Client) call(ctx context.Context, method, path string, payload any) (Status, error) {
	var body []byte
	if payload != nil {
		encoded, err := json.Marshal(payload)
		if err != nil {
			return Status{}, err
		}
		body = encoded
	}
	request, err := http.NewRequestWithContext(ctx, method, client.base+path, bytes.NewReader(body))
	if err != nil {
		return Status{}, err
	}
	request.Header.Set(tokenHeader, client.token)
	request.Header.Set("Accept", "application/json")
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	response, err := client.http.Do(request)
	if err != nil {
		return Status{}, fmt.Errorf("代理入口控制请求失败: %w", err)
	}
	defer response.Body.Close()
	var decoded struct {
		OK      bool   `json:"ok"`
		Status  Status `json:"status"`
		Error   string `json:"error"`
		Message string `json:"message"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 64<<10)).Decode(&decoded); err != nil {
		return Status{}, fmt.Errorf("代理入口控制响应无效: HTTP %d", response.StatusCode)
	}
	if !decoded.OK || response.StatusCode != http.StatusOK || (client.appPID != 0 && decoded.Status.PID != client.appPID) {
		message := decoded.Message
		if message == "" {
			message = decoded.Error
		}
		if message == "" {
			message = fmt.Sprintf("HTTP %d", response.StatusCode)
		}
		return decoded.Status, errors.New(message)
	}
	return decoded.Status, nil
}
