package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

const (
	windowSetupTimeout   = 20 * time.Second
	windowAttemptTimeout = 4 * time.Second
	windowRetryInterval  = 150 * time.Millisecond
)

type devToolsTargetInfo struct {
	Type                 string `json:"type"`
	URL                  string `json:"url"`
	WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
}

// ensurePageWindow returns the DevTools WebSocket URL of the page target owned
// by this browser launch. The browser is launched with --no-startup-window so
// the target, its size and the fingerprint are established before the surface
// streams frames. Port-file freshness, live HTTP readiness and window creation
// are verified with bounded retries so a slow or cold browser never fails on a
// single transient connection refusal or a leftover port file.
func ensurePageWindow(ctx context.Context, profileDir string, width, height int, notBefore time.Time, isRunning func() bool) (string, error) {
	if width <= 0 || height <= 0 {
		width, height = 1200, 900
	}
	width = min(max(width, 320), 2560)
	height = min(max(height, 240), 1600)

	setupCtx, cancel := context.WithTimeout(ctx, windowSetupTimeout)
	defer cancel()
	transport := &http.Transport{Proxy: nil}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport}

	var lastErr error
	for {
		if ctx.Err() != nil {
			return "", ctx.Err()
		}
		if setupCtx.Err() != nil {
			if lastErr != nil {
				return "", lastErr
			}
			return "", setupCtx.Err()
		}
		if isRunning != nil && !isRunning() {
			return "", errors.New("browser process exited before window was ready")
		}

		port, portErr := freshDevToolsPort(profileDir, notBefore)
		if portErr != nil {
			lastErr = portErr
		} else if targetURL, targetErr := openPageWindowTarget(setupCtx, client, port, width, height); targetErr == nil {
			return targetURL, nil
		} else if ctx.Err() != nil {
			return "", ctx.Err()
		} else {
			lastErr = targetErr
		}

		select {
		case <-setupCtx.Done():
			continue
		case <-time.After(windowRetryInterval):
		}
	}
}

func freshDevToolsPort(profileDir string, notBefore time.Time) (int, error) {
	path := filepath.Join(profileDir, devToolsActivePortFile)
	info, err := os.Stat(path)
	if err != nil {
		return 0, err
	}
	if !notBefore.IsZero() && info.ModTime().Before(notBefore.Add(-time.Second)) {
		return 0, errors.New("devtools port file predates this browser launch")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return 0, err
	}
	line := strings.SplitN(strings.TrimSpace(string(raw)), "\n", 2)[0]
	port, err := strconv.Atoi(strings.TrimSpace(line))
	if err != nil || port <= 0 || port >= 65536 {
		return 0, errors.New("invalid devtools port")
	}
	return port, nil
}

func openPageWindowTarget(ctx context.Context, client *http.Client, port, width, height int) (string, error) {
	attemptCtx, cancel := context.WithTimeout(ctx, windowAttemptTimeout)
	defer cancel()
	base := fmt.Sprintf("http://127.0.0.1:%d", port)

	// The port file alone does not prove the HTTP debugger is accepting
	// requests. Require /json/list to answer 200 before listing or creating a
	// page on that port; failures here are retried by the caller.
	listReq, err := http.NewRequestWithContext(attemptCtx, http.MethodGet, base+"/json/list", nil)
	if err != nil {
		return "", err
	}
	response, err := client.Do(listReq)
	if err != nil {
		return "", err
	}
	if response.StatusCode != http.StatusOK {
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		return "", fmt.Errorf("devtools list status %d", response.StatusCode)
	}
	var targets []devToolsTargetInfo
	decodeListErr := json.NewDecoder(response.Body).Decode(&targets)
	_ = response.Body.Close()
	if decodeListErr != nil {
		return "", decodeListErr
	}

	targetURL := ""
	for _, target := range targets {
		if target.Type != "page" || target.WebSocketDebuggerURL == "" {
			continue
		}
		if targetURL == "" || target.URL == "about:blank" {
			targetURL = target.WebSocketDebuggerURL
		}
		if target.URL == "about:blank" {
			break
		}
	}
	if targetURL == "" {
		newReq, reqErr := http.NewRequestWithContext(attemptCtx, http.MethodPut, base+"/json/new?about:blank", nil)
		if reqErr != nil {
			return "", reqErr
		}
		createdResp, createErr := client.Do(newReq)
		if createErr != nil {
			return "", createErr
		}
		var created struct {
			WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
		}
		decodeErr := json.NewDecoder(createdResp.Body).Decode(&created)
		_, _ = io.Copy(io.Discard, createdResp.Body)
		_ = createdResp.Body.Close()
		if createdResp.StatusCode/100 != 2 || decodeErr != nil || created.WebSocketDebuggerURL == "" {
			return "", errors.New("browser page target creation failed")
		}
		targetURL = created.WebSocketDebuggerURL
	}

	session, closeSession, err := dialCDP(attemptCtx, targetURL)
	if err != nil {
		return "", err
	}
	defer closeSession()
	result, err := session.callWithResult(attemptCtx, "Browser.getWindowForTarget", nil)
	if err != nil {
		return "", err
	}
	var window struct {
		WindowID int `json:"windowId"`
	}
	if json.Unmarshal(result, &window) != nil || window.WindowID <= 0 {
		return "", errors.New("browser window is unavailable")
	}
	// A bounds failure is non-fatal: the surface can still resize after the
	// first frame, and the window already exists at its default size.
	_, _ = session.callWithResult(attemptCtx, "Browser.setWindowBounds", map[string]any{
		"windowId": window.WindowID,
		"bounds": map[string]any{
			"left":        40,
			"top":         60,
			"width":       width,
			"height":      height,
			"windowState": "normal",
		},
	})
	return targetURL, nil
}
