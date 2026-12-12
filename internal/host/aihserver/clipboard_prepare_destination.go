package aihserver

import (
	"bytes"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"time"

	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

var errDestinationNotReady = errors.New("clipboard_coordinator_destination_not_ready")

// Older destinations ignore async and complete inline. Never replay the
// original POST, including after a transport error or ambiguous response.
func (t clipboardCoordinatedTransport) prepareDestination(ctx context.Context, in cr.FabricTransportPrepare, d *coordinatorDiscovery) error {
	profiles := clipboardServerProfiles{home: t.bridge.aiHomeDir}
	endpoint, key, err := profiles.Resolve(ctx, t.binding.ProfileID)
	if err != nil {
		return err
	}
	url := endpoint + "/v1/management/webui/clipboard/sync/transport-prepare?async=1"
	body, _ := json.Marshal(in)
	next, err := t.postPrepare(ctx, url, key, body)
	if err != nil || next == "" {
		return err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	for delay := 60 * time.Millisecond; next != ""; delay = min(250*time.Millisecond, 2*delay) {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-time.After(delay):
		}
		current, secret, err := profiles.Resolve(ctx, t.binding.ProfileID)
		if err != nil || current != endpoint || secret != key {
			return errDestinationNotReady
		}
		if _, err := t.bridge.verifiedCoordinator(ctx, in.Transport, d, true); err != nil {
			return err
		}
		body, _ = json.Marshal(map[string]string{"continuation": next})
		previous := next
		next, err = t.postPrepare(ctx, url, key, body)
		if err != nil {
			return err
		}
		if next == previous {
			return errDestinationNotReady
		}
	}
	return nil
}

func (t clipboardCoordinatedTransport) postPrepare(ctx context.Context, url, key string, body []byte) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, bytes.NewReader(body))
	if err != nil {
		return "", err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	req.Header.Set("Content-Type", "application/json")
	resp, err := t.bridge.httpClient.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	var reply cr.FabricPrepareReply
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4097))
	if err != nil || len(raw) > 4096 || json.Unmarshal(raw, &reply) != nil {
		return "", errDestinationNotReady
	}
	if resp.StatusCode == http.StatusOK && reply.OK && reply.Continuation == "" {
		return "", nil
	}
	if resp.StatusCode == http.StatusAccepted && !reply.OK && len(reply.Continuation) == 32 {
		if _, err := hex.DecodeString(reply.Continuation); err == nil {
			return reply.Continuation, nil
		}
	}
	return "", errDestinationNotReady
}
