package sessioninventory

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/regularnativefile"
)

// PaneHarnessProcess is the verified live harness child process of one tmux pane.
// EndpointURL is the harness's own loopback HTTP endpoint from sessions/<pid>.json;
// querying it yields the process's live current session id (including after /clear
// or /resume, which CodeBuddy's PID file sessionId does not track because its
// syncSessionId subscription is one-shot).
type PaneHarnessProcess struct {
	PID         int
	SessionID   string
	EndpointURL string
}

// ResolvePaneHarnessProcess locates the live harness child process belonging to
// one pane via the shared process-tree rules, then reads its sessions/<pid>.json
// record. Returns ok=false when no verified child record exists.
func ResolvePaneHarnessProcess(
	ctx context.Context,
	home, hostHome, provider, accountRef, socket, session string,
	panePID int,
) (PaneHarnessProcess, bool) {
	provider = strings.ToLower(strings.TrimSpace(provider))
	if ctx == nil || ctx.Err() != nil || !publishesHarnessSessions(provider) ||
		panePID <= 0 || strings.TrimSpace(socket) == "" || strings.TrimSpace(session) == "" {
		return PaneHarnessProcess{}, false
	}
	rows := []persistent.SessionRow{{
		Name:       strings.TrimSpace(session),
		Provider:   provider,
		AccountRef: strings.TrimSpace(accountRef),
		Socket:     strings.TrimSpace(socket),
		PanePID:    panePID,
	}}
	inv := &nativeInventory{home: home, hostHome: hostHome}
	paneOfPID, _ := paneProcessTree(ctx, rows)
	const maxEntries = 512

	for _, dir := range inv.harnessRecordDirs(rows) {
		entries, err := os.ReadDir(dir.path)
		if err != nil {
			continue
		}
		for idx, entry := range entries {
			if idx >= maxEntries {
				break
			}
			name := entry.Name()
			if !entry.Type().IsRegular() || !strings.HasSuffix(name, ".json") || strings.HasPrefix(name, "manual-") {
				continue
			}
			raw, readErr := regularnativefile.ReadLimited(filepath.Join(dir.path, name), harnessPaneRecordMaxBytes)
			if readErr != nil {
				continue
			}
			var doc struct {
				PID       int    `json:"pid"`
				SessionID string `json:"sessionId"`
				URL       string `json:"url"`
				Endpoint  string `json:"endpoint"`
			}
			if json.Unmarshal(raw, &doc) != nil || doc.PID <= 0 || paneOfPID[doc.PID] != panePID {
				continue
			}
			sid := strings.TrimSpace(doc.SessionID)
			if !harnessSessionIDPattern.MatchString(sid) || strings.HasPrefix(strings.ToLower(sid), "interactive-") {
				sid = ""
			}
			ep := strings.TrimSpace(doc.URL)
			if ep == "" {
				ep = strings.TrimSpace(doc.Endpoint)
			}
			if dir.provider == provider {
				return PaneHarnessProcess{PID: doc.PID, SessionID: sid, EndpointURL: ep}, true
			}
		}
	}
	return PaneHarnessProcess{}, false
}

// FetchHarnessLiveSessionID performs a loopback-only GET on the harness's own
// /api/v1/sessions/live endpoint. Proxy is disabled and the custom header
// matches the harness's CSRF guard (x-codebuddy-request).
func FetchHarnessLiveSessionID(ctx context.Context, rawBaseURL string) string {
	u, err := url.Parse(strings.TrimSpace(rawBaseURL))
	if err != nil || u.Scheme != "http" {
		return ""
	}
	switch strings.ToLower(u.Hostname()) {
	case "127.0.0.1", "localhost", "::1":
	default:
		return ""
	}
	base := strings.TrimRight(u.String(), "/")
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/api/v1/sessions/live", nil)
	if err != nil {
		return ""
	}
	req.Header.Set("x-codebuddy-request", "1")
	req.Header.Set("Accept", "application/json")
	client := &http.Client{Transport: &http.Transport{Proxy: nil, DisableKeepAlives: true}}
	resp, err := client.Do(req)
	if err != nil {
		return ""
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, harnessPaneRecordMaxBytes))
	if err != nil {
		return ""
	}
	var payload struct {
		SessionID string `json:"sessionId"`
		Data      *struct {
			SessionID string `json:"sessionId"`
		} `json:"data"`
	}
	if json.Unmarshal(raw, &payload) != nil {
		return ""
	}
	sid := strings.TrimSpace(payload.SessionID)
	if payload.Data != nil && strings.TrimSpace(payload.Data.SessionID) != "" {
		sid = strings.TrimSpace(payload.Data.SessionID)
	}
	if !harnessSessionIDPattern.MatchString(sid) || strings.HasPrefix(strings.ToLower(sid), "interactive-") {
		return ""
	}
	return sid
}
