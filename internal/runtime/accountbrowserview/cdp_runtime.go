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
func serveCDP(ctx context.Context, transport Transport, targetURL string, width, height int, commands <-chan Command, fingerprint browserfingerprint.Fingerprint, onFrame func(string), snapshotDir string) error {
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
	// Keep a viewport set before first capture; retry a transient resize once
	// instead of failing an otherwise healthy browser launch.
	viewportErr := applyViewport(ctx, client, viewport, width, height)
	if viewportErr != nil {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-client.closed:
			return surfaceFailure("browser_stream_unavailable")
		case <-time.After(200 * time.Millisecond):
		}
		viewportErr = applyViewport(ctx, client, viewport, width, height)
	}
	if viewportErr != nil {
		// Non-fatal: page is still viewable and captures its default viewport.
		_ = viewportErr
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
	var snapshotTicker *time.Ticker
	var snapshotC <-chan time.Time
	if snapshotDir != "" {
		// Capture an initial snapshot once the session is live, then refresh on
		// a bounded interval so even a browser crash never loses fresh cookies.
		_ = saveCookieSnapshotViaClient(ctx, client, snapshotDir)
		snapshotTicker = time.NewTicker(cookieSnapshotPeriod)
		snapshotC = snapshotTicker.C
		defer snapshotTicker.Stop()
	}
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-snapshotC:
			_ = saveCookieSnapshotViaClient(ctx, client, snapshotDir)
		case err := <-framesErr:
			return err
		case <-client.closed:
			return surfaceFailure("browser_stream_unavailable")
		case command := <-commands:
			if command.Type == "resize" {
				if err := applyViewport(ctx, client, viewport, command.Width, command.Height); err != nil {
					_ = transport.Send(ctx, Event{Type: "resize_error", Error: "browser_window_resize_failed"})
				}
				continue
			}
			// Individual command failures (busy renderer during load, navigation
			// timeout, etc.) must never tear down the whole browser surface.
			_ = dispatchCDPCommand(ctx, client, viewport, command)
		}
	}
}

func applyViewport(ctx context.Context, client *cdpClient, viewport *cdpViewport, width, height int) error {
	if width <= 0 || height <= 0 {
		width, height = 1280, 800
	}
	width = min(max(width, minViewportWidth), maxViewportWidth)
	height = min(max(height, minViewportHeight), maxViewportHeight)
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	if _, err := client.call(callCtx, "Emulation.setDeviceMetricsOverride", map[string]any{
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
	if result, err := client.call(callCtx, "Browser.getWindowForTarget", nil); err == nil {
		var window struct {
			WindowID int `json:"windowId"`
		}
		if json.Unmarshal(result, &window) == nil && window.WindowID > 0 {
			_, _ = client.call(callCtx, "Browser.setWindowBounds", map[string]any{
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
	// Bound each capture so a slow compositor frame on an occluded/background
	// window skips one tick instead of stalling the screenshot loop forever.
	callCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	result, err := client.call(callCtx, "Page.captureScreenshot", map[string]any{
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
		// Page.navigate only replies once the provisional load commits or fails;
		// on a slow network that can take tens of seconds. Run it off the command
		// loop (with a bounded ack wait) so clicks/keys stay responsive while a
		// page is loading, and navigation errors are left to the next frame.
		go func(target string) {
			navCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
			defer cancel()
			_, _ = client.call(navCtx, "Page.navigate", map[string]any{"url": target})
		}(command.URL)
		return nil
	}
	callCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
	defer cancel()
	switch command.Type {
	case "text":
		_, _ = client.call(callCtx, "Input.insertText", map[string]any{"text": command.Text})
		return nil
	case "key":
		return dispatchCDPKey(callCtx, client, command.Key)
	case "pointer":
		x := command.X * float64(width)
		y := command.Y * float64(height)
		button := "left"
		if command.Button == 2 {
			button = "right"
		}
		for _, kind := range []string{"mousePressed", "mouseReleased"} {
			_, _ = client.call(callCtx, "Input.dispatchMouseEvent", map[string]any{
				"type":       kind,
				"x":          x,
				"y":          y,
				"button":     button,
				"clickCount": 1,
			})
		}
		return nil
	case "scroll":
		_, _ = client.call(callCtx, "Input.dispatchMouseEvent", map[string]any{
			"type":   "mouseWheel",
			"x":      float64(width) / 2,
			"y":      float64(height) / 2,
			"deltaX": command.DeltaX,
			"deltaY": command.DeltaY,
		})
		return nil
	case "mouse":
		dispatchCDPMouse(callCtx, client, viewport, command)
		return nil
	case "touch":
		dispatchCDPTouch(callCtx, client, viewport, command)
		return nil
	default:
		return nil
	}
}

func cdpMouseButton(button int) string {
	switch button {
	case 0:
		return "left"
	case 1:
		return "middle"
	case 2:
		return "right"
	case 3:
		return "back"
	case 4:
		return "forward"
	default:
		return "none"
	}
}

func cdpMouseButtonMask(button int) int {
	switch button {
	case 0:
		return 1
	case 2:
		return 2
	case 1:
		return 4
	case 3:
		return 8
	case 4:
		return 16
	default:
		return 0
	}
}

func cdpMouseClickCount(clickCount int) int {
	if clickCount < 1 {
		return 1
	}
	if clickCount > maxMouseClickCount {
		return maxMouseClickCount
	}
	return clickCount
}

func dispatchCDPMouse(ctx context.Context, client *cdpClient, viewport *cdpViewport, command Command) {
	width, height := viewport.size()
	if width <= 0 || height <= 0 {
		return
	}
	params := map[string]any{
		"x":         command.X * float64(width),
		"y":         command.Y * float64(height),
		"modifiers": command.Modifiers,
	}
	switch command.Action {
	case "move":
		params["type"] = "mouseMoved"
		params["buttons"] = command.Buttons
	case "down":
		params["type"] = "mousePressed"
		params["button"] = cdpMouseButton(command.Button)
		buttons := command.Buttons
		if buttons == 0 {
			buttons = cdpMouseButtonMask(command.Button)
		}
		params["buttons"] = buttons
		params["clickCount"] = cdpMouseClickCount(command.ClickCount)
	case "up":
		params["type"] = "mouseReleased"
		params["button"] = cdpMouseButton(command.Button)
		params["buttons"] = command.Buttons
		params["clickCount"] = cdpMouseClickCount(command.ClickCount)
	case "wheel":
		params["type"] = "mouseWheel"
		params["buttons"] = command.Buttons
		params["deltaX"] = command.DeltaX
		params["deltaY"] = command.DeltaY
	default:
		return
	}
	_, _ = client.call(ctx, "Input.dispatchMouseEvent", params)
}

func dispatchCDPTouch(ctx context.Context, client *cdpClient, viewport *cdpViewport, command Command) {
	width, height := viewport.size()
	if width <= 0 || height <= 0 {
		return
	}
	eventType := ""
	switch command.Action {
	case "start":
		eventType = "touchStart"
	case "move":
		eventType = "touchMove"
	case "end":
		eventType = "touchEnd"
	case "cancel":
		eventType = "touchCancel"
	default:
		return
	}
	points := make([]map[string]any, 0, len(command.Touches))
	for _, touch := range command.Touches {
		point := map[string]any{
			"id": touch.ID,
			"x":  touch.X * float64(width),
			"y":  touch.Y * float64(height),
		}
		if touch.RadiusX > 0 {
			point["radiusX"] = touch.RadiusX
		}
		if touch.RadiusY > 0 {
			point["radiusY"] = touch.RadiusY
		}
		if touch.RotationAngle != 0 {
			point["rotationAngle"] = touch.RotationAngle
		}
		if touch.Force > 0 {
			point["force"] = touch.Force
		}
		points = append(points, point)
	}
	_, _ = client.call(ctx, "Input.dispatchTouchEvent", map[string]any{
		"type":        eventType,
		"touchPoints": points,
		"modifiers":   command.Modifiers,
	})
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
