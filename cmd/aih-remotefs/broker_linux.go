//go:build linux

package main

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"crypto/tls"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// brokerClient is intentionally limited to the mount protocol. It receives
// one session-scoped bearer over stdin and cannot invoke command or PTY RPCs.
type brokerClient struct {
	endpoint  string
	workspace string
	token     string
	http      *http.Client
}

type brokerRPCRequest struct {
	WorkspaceID string `json:"workspaceId"`
	Operation   string `json:"operation"`
	Payload     any    `json:"payload"`
}
type brokerRPCResponse struct {
	OK           bool            `json:"ok"`
	Operation    string          `json:"operation"`
	Result       json.RawMessage `json:"result"`
	ErrorCode    string          `json:"errorCode"`
	ErrorMessage string          `json:"errorMessage"`
}

func newBrokerClient(endpoint, workspace, token, certificatePin string) (*brokerClient, error) {
	u, err := url.Parse(endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || u.Path != "" || u.Port() == "" {
		return nil, errors.New("invalid WSL mount broker endpoint")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || ip.To4() == nil || !ip.IsPrivate() {
		return nil, errors.New("WSL mount broker must use a private IPv4 endpoint")
	}
	decoded, err := base64.RawURLEncoding.DecodeString(token)
	if err != nil || len(decoded) != 32 || workspace == "" {
		return nil, errors.New("invalid WSL mount broker credential")
	}
	pin, err := base64.RawURLEncoding.DecodeString(certificatePin)
	if err != nil || len(pin) != sha256.Size {
		return nil, errors.New("invalid WSL mount broker TLS pin")
	}
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS13, ServerName: "aih-wsl-broker", InsecureSkipVerify: true, VerifyConnection: func(state tls.ConnectionState) error {
		if len(state.PeerCertificates) != 1 {
			return errors.New("invalid WSL broker certificate chain")
		}
		sum := sha256.Sum256(state.PeerCertificates[0].Raw)
		if subtle.ConstantTimeCompare(sum[:], pin) != 1 {
			return errors.New("WSL broker certificate pin mismatch")
		}
		return nil
	}}
	client := &http.Client{Timeout: 35 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }, Transport: &http.Transport{Proxy: nil, TLSClientConfig: tlsConfig, DisableCompression: true, MaxIdleConns: 8, MaxIdleConnsPerHost: 8, IdleConnTimeout: 15 * time.Second}}
	return &brokerClient{endpoint: strings.TrimRight(endpoint, "/"), workspace: workspace, token: token, http: client}, nil
}
func (c *brokerClient) request(ctx context.Context, method, path string, body []byte, dst any) error {
	req, err := http.NewRequestWithContext(ctx, method, c.endpoint+path, bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Accept", "application/json")
	if len(body) > 0 {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, (3<<20)+1))
	if err != nil || len(raw) > 3<<20 {
		return errors.New("WSL mount broker response unavailable")
	}
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("WSL mount broker rejected request: HTTP %d", resp.StatusCode)
	}
	if dst == nil {
		return nil
	}
	if err = json.Unmarshal(raw, dst); err != nil {
		return errors.New("invalid WSL mount broker response")
	}
	return nil
}
func (c *brokerClient) InspectAuthority(ctx context.Context, workspace string) (p.AuthorityView, error) {
	var out p.AuthorityView
	if workspace != c.workspace {
		return out, p.NewProtocolError(p.CodeStaleHandle, "workspace identity changed")
	}
	if err := c.request(ctx, http.MethodGet, "/v1/authority", nil, &out); err != nil {
		return out, err
	}
	if out.WorkspaceID != workspace || out.ConnectorID == "" || out.SessionID == "" {
		return p.AuthorityView{}, errors.New("invalid WSL mount authority view")
	}
	return out, nil
}
func (c *brokerClient) call(ctx context.Context, workspace, operation string, input, output any, write bool) error {
	if workspace != c.workspace {
		return p.NewProtocolError(p.CodeStaleHandle, "workspace identity changed")
	}
	if write && !p.IsMountWriteOperation(operation) || !write && !p.IsMountReadOperation(operation) {
		return p.NewProtocolError(p.CodeUnsupportedOperation, "operation outside WSL mount protocol")
	}
	body, err := json.Marshal(brokerRPCRequest{WorkspaceID: workspace, Operation: operation, Payload: input})
	if err != nil {
		return err
	}
	var response brokerRPCResponse
	if err = c.request(ctx, http.MethodPost, "/v1/rpc", body, &response); err != nil {
		return err
	}
	if !response.OK {
		if response.ErrorCode == "" {
			return errors.New("WSL mount broker returned an invalid error")
		}
		return p.NewProtocolError(response.ErrorCode, response.ErrorMessage)
	}
	if response.Operation != operation {
		return errors.New("WSL mount broker operation mismatch")
	}
	if output == nil {
		return nil
	}
	if len(response.Result) == 0 {
		return errors.New("WSL mount broker omitted result")
	}
	return json.Unmarshal(response.Result, output)
}
func (c *brokerClient) MountRead(ctx context.Context, workspace, operation string, input, output any) error {
	return c.call(ctx, workspace, operation, input, output, false)
}
func (c *brokerClient) MountWrite(ctx context.Context, workspace, operation string, input, output any) error {
	return c.call(ctx, workspace, operation, input, output, true)
}
