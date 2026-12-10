package clipboardruntime

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

const contentTransferMaxAttempts = 3

type contentTransferAttempt struct {
	RequestAtMs int64 `json:"requestAtMs"`
	StartedAtMs int64 `json:"startedAtMs"`
	NextTryMs   int64 `json:"nextTryMs"`
	Attempts    int   `json:"attempts"`
	Complete    bool  `json:"complete"`
}

// A persisted budget prevents restarts and five-second sync passes from
// repeatedly sending the same multi-gigabyte package after a failed delivery.
func (s *Syncer) beginContentTransfer(ctx context.Context, profileID, sha string, requestedAtMs int64) (bool, error) {
	stateKey := "content-transfer." + profileID + "." + sha
	raw, found, err := s.Service.GetSyncState(ctx, stateKey)
	if err != nil {
		return false, err
	}
	var state contentTransferAttempt
	if found && json.Unmarshal([]byte(raw), &state) != nil {
		return false, fmt.Errorf("invalid persisted content transfer state")
	}
	now := s.Clock()
	if !found || state.RequestAtMs != requestedAtMs {
		state = contentTransferAttempt{RequestAtMs: requestedAtMs, StartedAtMs: now.UnixMilli()}
	}
	if state.Complete || state.Attempts >= contentTransferMaxAttempts || now.UnixMilli() < state.NextTryMs ||
		now.Sub(time.UnixMilli(state.StartedAtMs)) >= clipboard.ContentRequestTTL {
		return false, nil
	}
	state.Attempts++
	delay := 30 * time.Second
	if state.Attempts > 1 {
		delay = 2 * time.Minute
	}
	state.NextTryMs = now.Add(delay).UnixMilli()
	encoded, err := json.Marshal(state)
	if err != nil {
		return false, err
	}
	if err := s.Service.SetSyncState(ctx, stateKey, string(encoded)); err != nil {
		return false, err
	}
	return true, nil
}

func (s *Syncer) finishContentTransfer(profileID, sha string, requestedAtMs int64) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	stateKey := "content-transfer." + profileID + "." + sha
	raw, found, err := s.Service.GetSyncState(ctx, stateKey)
	var state contentTransferAttempt
	if err != nil || !found || json.Unmarshal([]byte(raw), &state) != nil || state.RequestAtMs != requestedAtMs {
		return
	}
	state.Complete = true
	encoded, err := json.Marshal(state)
	if err == nil {
		_ = s.Service.SetSyncState(ctx, stateKey, string(encoded))
	}
}

func (s *Syncer) peerContentRequestActive(ctx context.Context, endpoint, managementKey, sha string, requestedAtMs int64) (bool, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		endpoint+syncPathPrefix+"/sync/requests?limit=200&sha="+url.QueryEscape(sha), nil)
	if err != nil {
		return false, err
	}
	req.Header.Set("Authorization", "Bearer "+managementKey)
	resp, err := s.HTTPClient.Do(req)
	if err != nil {
		return false, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return false, fmt.Errorf("check content request: HTTP %d", resp.StatusCode)
	}
	var body struct {
		SHAs     []string                   `json:"shas"`
		Requests []clipboard.ContentRequest `json:"requests"`
		Ready    bool                       `json:"ready"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return false, err
	}
	// Publication clears the request just before the last chunk's success
	// response. Do not cancel that response after the durable receipt exists.
	if body.Ready {
		return true, nil
	}
	for _, request := range body.Requests {
		if request.SHA256 == sha && request.RequestedAtMs == requestedAtMs {
			return true, nil
		}
	}
	if body.Requests == nil {
		for _, value := range body.SHAs {
			if value == sha {
				return true, nil
			}
		}
	}
	return false, nil
}

func (s *Syncer) watchContentRequest(ctx context.Context, cancel context.CancelFunc, endpoint, managementKey, sha string, requestedAtMs int64) {
	ticker := time.NewTicker(5 * time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			probeCtx, done := context.WithTimeout(ctx, 10*time.Second)
			active, err := s.peerContentRequestActive(probeCtx, endpoint, managementKey, sha, requestedAtMs)
			done()
			if err != nil || !active {
				cancel()
				return
			}
		}
	}
}

// contextReader stops archive creation and verification promptly on cancellation.
type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
