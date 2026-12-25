package sessionprotocol

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/platform"
)

const (
	codexProbeTimeout = 500 * time.Millisecond
	codexSendTimeout  = 15 * time.Second
)

type codexControlStatus struct {
	OK           bool   `json:"ok"`
	Ready        bool   `json:"ready"`
	ThreadID     string `json:"threadId"`
	ActiveTurnID string `json:"activeTurnId"`
	State        string `json:"state"`
}

func wsToHTTPBase(wsURL string) (string, bool) {
	raw := strings.TrimSpace(wsURL)
	switch {
	case strings.HasPrefix(raw, "ws://"):
		return "http://" + strings.TrimRight(strings.TrimPrefix(raw, "ws://"), "/"), true
	case strings.HasPrefix(raw, "wss://"):
		return "https://" + strings.TrimRight(strings.TrimPrefix(raw, "wss://"), "/"), true
	default:
		return "", false
	}
}

func probeCodexControl(ctx context.Context, baseURL, token string) (codexControlStatus, bool) {
	probeCtx, cancel := context.WithTimeout(ctx, codexProbeTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, baseURL+"/_aih/control/status", nil)
	if err != nil {
		return codexControlStatus{}, false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	resp, err := (&http.Client{Timeout: codexProbeTimeout}).Do(req)
	if err != nil {
		return codexControlStatus{}, false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return codexControlStatus{}, false
	}
	var status codexControlStatus
	if json.NewDecoder(io.LimitReader(resp.Body, 16<<10)).Decode(&status) != nil {
		return codexControlStatus{}, false
	}
	return status, status.OK
}

func matchCodexRow(ctx context.Context, row persistent.SessionRow, records []LocalCodexServerInfo) (*Endpoint, bool) {
	if len(records) == 0 || !strings.EqualFold(strings.TrimSpace(row.Provider), "codex") {
		return nil, false
	}
	targetKey := persistent.NativeSessionKey(row)
	if targetKey == "" {
		return nil, false
	}
	var matched *LocalCodexServerInfo
	for i := range records {
		rec := &records[i]
		if !platform.ProcessAlive(rec.ParentPID) {
			continue
		}
		if row.PanePID > 0 && rec.ParentPID == row.PanePID {
			matched = rec
			break
		}
		if rec.TmuxSession != "" && rec.TmuxSession == row.Name {
			if rec.TmuxSocket == "" || rec.TmuxSocket == row.Socket {
				matched = rec
			}
		}
	}
	if matched == nil {
		return nil, false
	}
	baseURL, ok := wsToHTTPBase(matched.URL)
	if !ok {
		return nil, false
	}
	status, ok := probeCodexControl(ctx, baseURL, matched.Token)
	if !ok || !status.Ready || strings.TrimSpace(status.ThreadID) == "" {
		return nil, false
	}
	state := strings.TrimSpace(status.State)
	if state == "" {
		state = "idle"
	}
	return &Endpoint{
		CapabilityView: CapabilityView{
			Protocol:      ProtocolCodexAppServer,
			Label:         "Codex App Server",
			TargetKey:     targetKey,
			TargetID:      strings.TrimSpace(status.ThreadID),
			State:         state,
			SupportsSteer: true,
			Features:      []string{"turn/start", "turn/steer"},
		},
		controlURL: baseURL,
		authToken:  matched.Token,
		threadID:   strings.TrimSpace(status.ThreadID),
		turnID:     strings.TrimSpace(status.ActiveTurnID),
	}, true
}

func sendCodexAppServer(ctx context.Context, ep Endpoint, req SendRequest) (SendReceipt, error) {
	payload, err := json.Marshal(map[string]string{
		"body": req.Body,
		"mode": strings.TrimSpace(req.Mode),
	})
	if err != nil {
		return SendReceipt{}, err
	}
	callCtx, cancel := context.WithTimeout(ctx, codexSendTimeout)
	defer cancel()
	httpReq, err := http.NewRequestWithContext(callCtx, http.MethodPost, ep.controlURL+"/_aih/control/send", bytes.NewReader(payload))
	if err != nil {
		return SendReceipt{}, err
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+ep.authToken)
	resp, err := (&http.Client{Timeout: codexSendTimeout}).Do(httpReq)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			return SendReceipt{}, fmt.Errorf("%w: codex control send timed out", ErrProtocolFailed)
		}
		return SendReceipt{}, fmt.Errorf("%w: codex control send: %v", ErrProtocolFailed, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 32<<10))
	var parsed struct {
		OK            bool   `json:"ok"`
		ReceiptStatus string `json:"receiptStatus"`
		ThreadID      string `json:"threadId"`
		TurnID        string `json:"turnId"`
		Error         string `json:"error"`
		Message       string `json:"message"`
	}
	_ = json.Unmarshal(raw, &parsed)
	if resp.StatusCode != http.StatusOK || !parsed.OK {
		detail := strings.TrimSpace(parsed.Message)
		if detail == "" {
			detail = strings.TrimSpace(parsed.Error)
		}
		if detail == "" {
			detail = fmt.Sprintf("HTTP %d", resp.StatusCode)
		}
		if resp.StatusCode == http.StatusConflict {
			return SendReceipt{}, fmt.Errorf("%w: %s", ErrTargetNotReady, detail)
		}
		return SendReceipt{}, fmt.Errorf("%w: %s", ErrProtocolFailed, detail)
	}
	status := strings.TrimSpace(parsed.ReceiptStatus)
	if status == "" {
		status = ReceiptAccepted
	}
	return SendReceipt{
		OK:              true,
		Protocol:        ProtocolCodexAppServer,
		ReceiptStatus:   status,
		TargetSessionID: firstNonEmpty(parsed.ThreadID, ep.threadID),
		TurnID:          strings.TrimSpace(parsed.TurnID),
		SentAt:          time.Now().UTC().Format(time.RFC3339Nano),
	}, nil
}
