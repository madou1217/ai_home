package workspaceconnectorapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// MountRead sends only the read-plane operations. The helper owns the
// management transport; credentials must not be passed to a provider process.
func (client *Client) MountRead(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsMountReadOperation(operation) {
		return errors.New("invalid read-only mount operation")
	}
	if (operation == p.OperationMountRead || operation == p.OperationMountWriteRead) && output != nil {
		if readOut, ok := output.(*p.RemoteFSReadResult); ok {
			return client.mountReadBinary(ctx, workspaceID, operation, input, readOut)
		}
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

// MountWrite is available only with explicit native enrollment and connector
// capability negotiation. This is the authenticated management transport.
func (client *Client) MountWrite(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsMountWriteOperation(operation) {
		return errors.New("invalid mount write operation")
	}
	if operation == p.OperationMountWriteHandle {
		if req, ok := input.(p.BinaryWriteRequest); ok && p.CanEncodeBinaryWrite(req) {
			return client.mountWriteBinary(ctx, workspaceID, operation, req, output)
		}
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

// Call exposes only the structured command/approval plane used by native ACP.
func (client *Client) Call(ctx context.Context, workspaceID, operation string, input any) (json.RawMessage, error) {
	switch operation {
	case p.OperationRemoteExecStart, p.OperationRemoteExecStartOwned, p.OperationRemoteExecInspect, p.OperationRemoteExecCancelOwned, p.OperationRemoteExecCancelLaunch, p.OperationListApprovals, p.OperationDecideApproval, p.OperationWatchJob, p.OperationInterruptJob:
	default:
		return nil, errors.New("operation outside native command plane")
	}
	var out json.RawMessage
	err := client.mountRPC(ctx, workspaceID, operation, input, &out)
	return out, err
}

// PTY is an explicit management-only surface. Native provider command
// clients do not inherit it through Call, and the Hub still enforces the
// enrolled/negotiated capability for every request.
func (client *Client) PTY(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" || !p.IsPTYOperation(operation) {
		return errors.New("invalid remote PTY operation")
	}
	return client.mountRPC(ctx, workspaceID, operation, input, output)
}

func (client *Client) mountRPC(ctx context.Context, workspaceID, operation string, input, output any) error {
	if workspaceID == "" {
		return errors.New("workspace ID required")
	}
	body, err := json.Marshal(map[string]any{"operation": operation, "payload": input})
	if err != nil {
		return err
	}
	var response struct {
		OK          bool            `json:"ok"`
		WorkspaceID string          `json:"workspaceId"`
		Operation   string          `json:"operation"`
		Result      json.RawMessage `json:"result"`
	}
	err = client.doJSON(ctx, http.MethodPost, p.ManagementPath+"/"+url.PathEscape(workspaceID)+"/rpc", body, &response)
	if err != nil {
		var remote RemoteError
		if errors.As(err, &remote) {
			return p.NewProtocolError(remote.Code, remote.Message)
		}
		return err
	}
	if !response.OK || response.WorkspaceID != workspaceID || response.Operation != operation {
		return errors.New("unexpected remote mount response")
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(response.Result, output)
}

func (client *Client) mountReadBinary(ctx context.Context, workspaceID, operation string, input any, output *p.RemoteFSReadResult) error {
	if client == nil || client.httpClient == nil || client.baseURL == "" || client.managementKey == "" {
		return ErrInvalidConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	body, err := json.Marshal(map[string]any{"operation": operation, "payload": input})
	if err != nil {
		return err
	}
	reqURL := client.baseURL + p.ManagementPath + "/" + url.PathEscape(workspaceID) + "/rpc"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(body))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", p.BinaryReadMediaType+", application/json")
	request.Header.Set("Authorization", "Bearer "+client.managementKey)
	request.Header.Set("Content-Type", "application/json")
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("execute workspace connector request: %w", err)
	}
	if response == nil || response.Body == nil {
		return errors.New("workspace connector server returned no response")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read workspace connector response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return errors.New("workspace connector response is too large")
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		err = decodeRemoteError(response.StatusCode, raw)
		var remote RemoteError
		if errors.As(err, &remote) {
			return p.NewProtocolError(remote.Code, remote.Message)
		}
		return err
	}
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(response.Header.Get("Content-Type"))), p.BinaryReadMediaType) {
		msg, decErr := p.DecodeBinaryRead(raw)
		if decErr != nil || msg.BinaryRead == nil {
			return errors.New("invalid binary read response from workspace connector server")
		}
		*output = *msg.BinaryRead
		return nil
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		WorkspaceID string          `json:"workspaceId"`
		Operation   string          `json:"operation"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decode workspace connector response: %w", err)
	}
	if !envelope.OK || envelope.WorkspaceID != workspaceID || envelope.Operation != operation {
		return errors.New("unexpected remote mount response")
	}
	return json.Unmarshal(envelope.Result, output)
}

func (client *Client) mountWriteBinary(ctx context.Context, workspaceID, operation string, req p.BinaryWriteRequest, output any) error {
	if client == nil || client.httpClient == nil || client.baseURL == "" || client.managementKey == "" {
		return ErrInvalidConfig
	}
	if ctx == nil {
		ctx = context.Background()
	}
	frame, err := p.EncodeBinaryWrite("", operation, req)
	if err != nil {
		return client.mountRPC(ctx, workspaceID, operation, req, output)
	}
	reqURL := client.baseURL + p.ManagementPath + "/" + url.PathEscape(workspaceID) + "/rpc"
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, reqURL, bytes.NewReader(frame))
	if err != nil {
		return err
	}
	request.Header.Set("Accept", "application/json")
	request.Header.Set("Authorization", "Bearer "+client.managementKey)
	request.Header.Set("Content-Type", p.BinaryWriteMediaType)
	response, err := client.httpClient.Do(request)
	if err != nil {
		return fmt.Errorf("execute workspace connector request: %w", err)
	}
	if response == nil || response.Body == nil {
		return errors.New("workspace connector server returned no response")
	}
	defer response.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(response.Body, maxResponseBytes+1))
	if err != nil {
		return fmt.Errorf("read workspace connector response: %w", err)
	}
	if len(raw) > maxResponseBytes {
		return errors.New("workspace connector response is too large")
	}
	if response.StatusCode == http.StatusUnsupportedMediaType ||
		(response.StatusCode == http.StatusBadRequest && bytes.Contains(raw, []byte("rpc body must be JSON"))) {
		// Backward-compatible fallback for older Hubs that only accept JSON RPC bodies.
		return client.mountRPC(ctx, workspaceID, operation, req, output)
	}
	if response.StatusCode < http.StatusOK || response.StatusCode >= http.StatusMultipleChoices {
		err = decodeRemoteError(response.StatusCode, raw)
		var remote RemoteError
		if errors.As(err, &remote) {
			return p.NewProtocolError(remote.Code, remote.Message)
		}
		return err
	}
	var envelope struct {
		OK          bool            `json:"ok"`
		WorkspaceID string          `json:"workspaceId"`
		Operation   string          `json:"operation"`
		Result      json.RawMessage `json:"result"`
	}
	if err := json.Unmarshal(raw, &envelope); err != nil {
		return fmt.Errorf("decode workspace connector response: %w", err)
	}
	if !envelope.OK || envelope.WorkspaceID != workspaceID || envelope.Operation != operation {
		return errors.New("unexpected remote mount response")
	}
	if output == nil {
		return nil
	}
	return json.Unmarshal(envelope.Result, output)
}
