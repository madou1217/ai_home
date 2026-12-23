//go:build darwin

package browsercookieimport

import (
	"bytes"
	"context"
	"fmt"
	"io"
	"os/exec"
	"strings"
	"time"
)

const (
	tabsTimeout        = 60 * time.Second
	maxTabsOutputBytes = 4 * 1024 * 1024
	maxTabs            = 200
	tabFieldSeparator  = "\x1f"
	tabRecordSeparator = "\x1e"
)

var scriptableBrowsers = map[string]string{
	"edge":   "Microsoft Edge",
	"chrome": "Google Chrome",
}

// tabs uses the browser's own AppleScript dictionary. It never launches a
// browser and returns nothing when the source is not running.
func tabs(ctx context.Context, browserID string) ([]Tab, error) {
	app, ok := scriptableBrowsers[strings.ToLower(strings.TrimSpace(browserID))]
	if !ok {
		return nil, ErrTabsUnavailable
	}
	ctx, cancel := context.WithTimeout(ctx, tabsTimeout)
	defer cancel()
	running, err := runAppleScript(ctx, fmt.Sprintf(`application "%s" is running`, app))
	if err != nil {
		return nil, classifyTabsError(err)
	}
	if strings.TrimSpace(strings.ToLower(running)) != "true" {
		return nil, nil
	}
	script := fmt.Sprintf(`tell application "%s"
set output to ""
repeat with w in windows
repeat with t in tabs of w
set output to output & (title of t) & (ASCII character 31) & (URL of t) & (ASCII character 30)
end repeat
end repeat
return output
end tell`, app)
	raw, err := runAppleScript(ctx, script)
	if err != nil {
		return nil, classifyTabsError(err)
	}
	tabs := make([]Tab, 0, 16)
	seen := make(map[string]struct{})
	for _, record := range strings.Split(raw, tabRecordSeparator) {
		record = strings.TrimSpace(record)
		if record == "" {
			continue
		}
		parts := strings.SplitN(record, tabFieldSeparator, 2)
		if len(parts) != 2 {
			continue
		}
		title := strings.TrimSpace(parts[0])
		url := strings.TrimSpace(parts[1])
		if !strings.HasPrefix(url, "http://") && !strings.HasPrefix(url, "https://") {
			continue
		}
		if _, duplicate := seen[url]; duplicate {
			continue
		}
		seen[url] = struct{}{}
		if title == "" {
			title = url
		}
		tabs = append(tabs, Tab{Title: title, URL: url})
		if len(tabs) >= maxTabs {
			break
		}
	}
	return tabs, nil
}

func runAppleScript(ctx context.Context, script string) (string, error) {
	command := exec.CommandContext(ctx, "/usr/bin/osascript", "-e", script)
	var stdout, stderr limitedBuffer
	stdout.limit = maxTabsOutputBytes
	stderr.limit = 64 * 1024
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		if stderr.buffer.Len() > 0 {
			return "", fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.buffer.String()))
		}
		return "", err
	}
	return stdout.buffer.String(), nil
}

func classifyTabsError(err error) error {
	text := strings.ToLower(err.Error())
	if strings.Contains(text, "-1743") ||
		strings.Contains(text, "not authorized") ||
		strings.Contains(text, "未获授权") ||
		strings.Contains(text, "not allowed") {
		return ErrTabsPermission
	}
	return ErrTabsUnavailable
}

// limitedBuffer bounds subprocess output without trusting the source browser.
type limitedBuffer struct {
	buffer bytes.Buffer
	limit  int
}

func (b *limitedBuffer) Write(p []byte) (int, error) {
	remaining := b.limit - b.buffer.Len()
	if remaining > 0 {
		if len(p) > remaining {
			_, _ = b.buffer.Write(p[:remaining])
		} else {
			_, _ = b.buffer.Write(p)
		}
	}
	return len(p), nil
}

var _ io.Writer = (*limitedBuffer)(nil)
