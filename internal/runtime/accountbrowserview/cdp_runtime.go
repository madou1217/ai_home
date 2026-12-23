package accountbrowserview

import (
	"context"
	"encoding/json"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
)

const (
	cdpFrameQuality   = 60
	cdpMaxFrameBase64 = 1_900_000
	cdpScreencastPath = "Page.screencastFrame"
	minViewportWidth  = 320
	maxViewportWidth  = 2560
	minViewportHeight = 240
	maxViewportHeight = 1600
)

type cdpViewport struct {
	mu     sync.RWMutex
	width  int
	height int
}

func (v *cdpViewport) size() (int, int) {
	v.mu.RLock()
	defer v.mu.RUnlock()
	return v.width, v.height
}

func (v *cdpViewport) set(width, height int) {
	v.mu.Lock()
	v.width, v.height = width, height
	v.mu.Unlock()
}

// serveCDP drives the visible native browser through DevTools: the WebUI gets
// only the page viewport (no tab strip or address bar), and pointer/keyboard
// input goes to the page directly. The browser window remains a real, visible
// Chromium window.
func serveCDP(ctx context.Context, transport Transport, targetURL string, width, height int, commands <-chan Command, fingerprint browserfingerprint.Fingerprint, onFrame func(string)) error {
	client, err := dialCDPClient(ctx, targetURL)
	if err != nil {
		return surfaceFailure("browser_stream_unavailable")
	}
	defer client.close()
	if _, err := client.call(ctx, "Page.enable", nil); err != nil {
		return surfaceFailure("browser_stream_unavailable")
	}
	// Apply the fingerprint on the session that navigates and captures. CDP
	// emulation is session-scoped: applying it on another connection would
	// leave this session's requests and page on the real locale/UA.
	if fingerprint.UserAgent != "" {
		_, _ = client.call(ctx, "Network.enable", nil)
		_, _ = client.call(ctx, "Network.setUserAgentOverride", map[string]any{
			"userAgent":         fingerprint.UserAgent,
			"acceptLanguage":    fingerprint.Locale,
			"platform":          fingerprint.Platform,
			"userAgentMetadata": browserfingerprint.UserAgentMetadata(fingerprint),
		})
		_, _ = client.call(ctx, "Emulation.setLocaleOverride", map[string]any{"locale": fingerprint.Locale})
		_, _ = client.call(ctx, "Emulation.setTimezoneOverride", map[string]any{"timezoneId": fingerprint.Timezone})
		_, _ = client.call(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
			"source": browserfingerprint.Script(fingerprint),
		})
	}
	viewport := &cdpViewport{}
	if err := applyViewport(ctx, client, viewport, width, height); err != nil {
		return err
	}
	if err := transport.Send(ctx, Event{Type: "ready", Width: width, Height: height}); err != nil {
		return err
	}
	var sequence int64
	framesErr := make(chan error, 1)
	go func() {
		var last string
		send := func(force bool) error {
			data, err := captureScreenshot(ctx, client)
			if err != nil {
				return err
			}
			if data == "" || (!force && data == last) {
				return nil
			}
			last = data
			if onFrame != nil {
				onFrame(data)
			}
			width, height := viewport.size()
			frameNumber := atomic.AddInt64(&sequence, 1)
			return transport.Send(ctx, Event{
				Type:   "frame",
				Frame:  frameNumber,
				Data:   data,
				Width:  width,
				Height: height,
			})
		}
		// Screenshot polling beats a screencast here: it captures the emulated
		// page viewport exactly, without browser chrome and without the window's
		// content height leaking into the frame geometry.
		_ = send(true)
		ticker := time.NewTicker(125 * time.Millisecond)
		defer ticker.Stop()
		for {
			select {
			case <-ctx.Done():
				framesErr <- ctx.Err()
				return
			case <-client.closed:
				framesErr <- surfaceFailure("browser_stream_unavailable")
				return
			case <-ticker.C:
				// Screenshots can fail transiently while the page navigates or
				// paints; skip this tick instead of ending the whole surface.
				_ = send(false)
			}
		}
	}()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case err := <-framesErr:
			return err
		case <-client.closed:
			return surfaceFailure("browser_stream_unavailable")
		case command := <-commands:
			if command.Type == "resize" {
				if err := applyViewport(ctx, client, viewport, command.Width, command.Height); err != nil {
					return err
				}
				continue
			}
			if err := dispatchCDPCommand(ctx, client, viewport, command); err != nil {
				return err
			}
		}
	}
}

func applyViewport(ctx context.Context, client *cdpClient, viewport *cdpViewport, width, height int) error {
	if width <= 0 || height <= 0 {
		width, height = 1280, 800
	}
	width = min(max(width, minViewportWidth), maxViewportWidth)
	height = min(max(height, minViewportHeight), maxViewportHeight)
	if _, err := client.call(ctx, "Emulation.setDeviceMetricsOverride", map[string]any{
		"width":             width,
		"height":            height,
		"deviceScaleFactor": 1,
		"mobile":            false,
	}); err != nil {
		return surfaceFailure("browser_window_resize_failed")
	}
	viewport.set(width, height)
	// Resize the visible window too; the page viewport stays the emulated size,
	// so the WebUI is not constrained by browser chrome.
	if result, err := client.call(ctx, "Browser.getWindowForTarget", nil); err == nil {
		var window struct {
			WindowID int `json:"windowId"`
		}
		if json.Unmarshal(result, &window) == nil && window.WindowID > 0 {
			_, _ = client.call(ctx, "Browser.setWindowBounds", map[string]any{
				"windowId": window.WindowID,
				"bounds": map[string]any{
					"width":       width,
					"height":      height,
					"windowState": "normal",
				},
			})
		}
	}
	return nil
}

func captureScreenshot(ctx context.Context, client *cdpClient) (string, error) {
	result, err := client.call(ctx, "Page.captureScreenshot", map[string]any{
		"format":      "jpeg",
		"quality":     cdpFrameQuality,
		"fromSurface": true,
	})
	if err != nil {
		return "", err
	}
	var shot struct {
		Data string `json:"data"`
	}
	if json.Unmarshal(result, &shot) != nil || len(shot.Data) > cdpMaxFrameBase64 {
		return "", nil
	}
	return shot.Data, nil
}

func dispatchCDPCommand(ctx context.Context, client *cdpClient, viewport *cdpViewport, command Command) error {
	width, height := viewport.size()
	switch command.Type {
	case "navigate":
		// Navigation errors are recoverable; the next frame shows the actual page.
		_, _ = client.call(ctx, "Page.navigate", map[string]any{"url": command.URL})
		return nil
	case "text":
		_, _ = client.call(ctx, "Input.insertText", map[string]any{"text": command.Text})
		return nil
	case "key":
		return dispatchCDPKey(ctx, client, command.Key)
	case "pointer":
		x := command.X * float64(width)
		y := command.Y * float64(height)
		button := "left"
		if command.Button == 2 {
			button = "right"
		}
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			_, _ = client.call(ctx, "Input.dispatchMouseEvent", map[string]any{
				"type":       kind,
				"x":          x,
				"y":          y,
				"button":     button,
				"clickCount": 1,
			})
		}
		return nil
	case "scroll":
		_, _ = client.call(ctx, "Input.dispatchMouseEvent", map[string]any{
			"type":   "mouseWheel",
			"x":      float64(width) / 2,
			"y":      float64(height) / 2,
			"deltaX": command.DeltaX,
			"deltaY": command.DeltaY,
		})
		return nil
	default:
		return nil
	}
}

func dispatchCDPKey(ctx context.Context, client *cdpClient, key string) error {
	switch key {
	case "back", "forward":
		result, err := client.call(ctx, "Page.getNavigationHistory", nil)
		if err != nil {
			return nil
		}
		var history struct {
			CurrentIndex int `json:"currentIndex"`
			Entries      []struct {
				ID int `json:"id"`
			} `json:"entries"`
		}
		if json.Unmarshal(result, &history) != nil {
			return nil
		}
		index := history.CurrentIndex - 1
		if key == "forward" {
			index = history.CurrentIndex + 1
		}
		if index < 0 || index >= len(history.Entries) {
			return nil
		}
		_, _ = client.call(ctx, "Page.navigateToHistoryEntry", map[string]any{"entryId": history.Entries[index].ID})
		return nil
	case "reload":
		_, _ = client.call(ctx, "Page.reload", nil)
		return nil
	}
	code, virtualKey, ok := cdpKeyCode(key)
	if !ok {
		return nil
	}
	for _, kind := range []string{"keyDown", "keyUp"} {
		params := map[string]any{
			"type":                  kind,
			"key":                   key,
			"code":                  code,
			"windowsVirtualKeyCode": virtualKey,
			"nativeVirtualKeyCode":  virtualKey,
		}
		if key == "Enter" {
			params["text"] = "\r"
		}
		_, _ = client.call(ctx, "Input.dispatchKeyEvent", params)
	}
	return nil
}

func cdpKeyCode(key string) (string, int, bool) {
	switch strings.TrimSpace(key) {
	case "Enter":
		return "Enter", 13, true
	case "Tab":
		return "Tab", 9, true
	case "Backspace":
		return "Backspace", 8, true
	case "Delete":
		return "Delete", 46, true
	case "Escape":
		return "Escape", 27, true
	case "ArrowLeft":
		return "ArrowLeft", 37, true
	case "ArrowUp":
		return "ArrowUp", 38, true
	case "ArrowRight":
		return "ArrowRight", 39, true
	case "ArrowDown":
		return "ArrowDown", 40, true
	case "Home":
		return "Home", 36, true
	case "End":
		return "End", 35, true
	case "PageUp":
		return "PageUp", 33, true
	case "PageDown":
		return "PageDown", 34, true
	default:
		return "", 0, false
	}
}
