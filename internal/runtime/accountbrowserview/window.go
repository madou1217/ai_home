package accountbrowserview

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"time"
)

// ensurePageWindow creates the single page target the surface will control and
// returns its DevTools WebSocket URL. The browser is launched with
// --no-startup-window so the target, its size and the fingerprint are all
// established before the native helper attaches.
func ensurePageWindow(ctx context.Context, profileDir string, width, height int) (string, error) {
	port, err := waitDevToolsPort(ctx, profileDir)
	if err != nil {
		return "", err
	}
	client := &http.Client{Transport: &http.Transport{Proxy: nil}, Timeout: 5 * time.Second}
	targetURL := ""
	if response, err := client.Get(fmt.Sprintf("http://127.0.0.1:%d/json/list", port)); err == nil {
		var targets []struct {
			Type                 string `json:"type"`
			URL                  string `json:"url"`
			WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
		}
		if json.NewDecoder(response.Body).Decode(&targets) == nil {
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
		}
		_ = response.Body.Close()
	}
	if targetURL == "" {
		request, err := http.NewRequestWithContext(ctx, http.MethodPut, fmt.Sprintf("http://127.0.0.1:%d/json/new?about:blank", port), nil)
		if err != nil {
			return "", err
		}
		response, err := client.Do(request)
		if err != nil {
			return "", err
		}
		var created struct {
			WebSocketDebuggerURL string `json:"webSocketDebuggerUrl"`
		}
		decodeErr := json.NewDecoder(response.Body).Decode(&created)
		_, _ = io.Copy(io.Discard, response.Body)
		_ = response.Body.Close()
		if response.StatusCode/100 != 2 || decodeErr != nil || created.WebSocketDebuggerURL == "" {
			return "", errors.New("browser page target creation failed")
		}
		targetURL = created.WebSocketDebuggerURL
	}
	session, closeSession, err := dialCDP(ctx, targetURL)
	if err != nil {
		return "", err
	}
	defer closeSession()
	if width <= 0 || height <= 0 {
		width, height = 1200, 900
	}
	width = min(max(width, 320), 2560)
	height = min(max(height, 240), 1600)
	result, err := session.callWithResult(ctx, "Browser.getWindowForTarget", nil)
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
	_, _ = session.callWithResult(ctx, "Browser.setWindowBounds", map[string]any{
		"windowId": window.WindowID,
		"bounds": map[string]any{
			"width":       width,
			"height":      height,
			"windowState": "normal",
		},
	})
	return targetURL, nil
}
