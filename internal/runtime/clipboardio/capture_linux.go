//go:build linux

package clipboardio

import (
	"context"
	"errors"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

// Keep exactly one subscription per enabled capture session. Neither the
// normal idle path nor reconnecting to an unavailable display shells out.
type linuxCapture struct {
	monitor    CaptureSession
	retryAfter time.Time
	lastErr    error
}

// The native Wayland reader doesn't need the wl-copy/wl-paste tools used by
// explicit writes. The live connection reports compositor support separately.
func (l *linuxIO) ProbeCapture() Capability {
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		return Capability{Supported: true}
	}
	return l.Probe()
}

func (*linuxIO) NewCaptureSession() CaptureSession { return &linuxCapture{} }

func (c *linuxCapture) ReadChange(ctx context.Context) (Snapshot, bool, error) {
	if c.monitor == nil {
		if time.Now().Before(c.retryAfter) {
			return Snapshot{}, false, c.lastErr
		}
		var err error
		c.monitor, err = openLinuxCapture(ctx)
		if err != nil {
			c.lastErr = err
			c.retryAfter = time.Now().Add(15 * time.Second)
			return Snapshot{}, false, err
		}
	}
	snap, changed, err := c.monitor.ReadChange(ctx)
	if err != nil {
		c.Close()
		c.lastErr = err
		c.retryAfter = time.Now().Add(15 * time.Second)
	}
	return snap, changed, err
}

func openLinuxCapture(ctx context.Context) (CaptureSession, error) {
	var waylandErr error
	if os.Getenv("WAYLAND_DISPLAY") != "" {
		w, err := openWaylandCapture(ctx)
		if err == nil {
			return w, nil
		}
		waylandErr = err
	}
	if os.Getenv("DISPLAY") != "" {
		x, err := openX11Capture()
		if err == nil {
			return x, nil
		}
		return nil, errors.Join(waylandErr, err)
	}
	return nil, errors.Join(waylandErr, ErrUnsupported)
}

func (c *linuxCapture) Close() {
	if c.monitor != nil {
		c.monitor.Close()
		c.monitor = nil
	}
}

// Prefer file references and images over the text shadow published alongside
// them. The order applies equally to X11 TARGETS and Wayland MIME offers.
var linuxClipboardTypes = []string{"text/uri-list", "image/png", "image/jpeg", "image/webp", "image/gif", "text/plain;charset=utf-8", "UTF8_STRING", "text/plain", "STRING"}

func rankedLinuxTypes(offered []string) []string {
	var matches []string
	for _, want := range linuxClipboardTypes {
		for _, got := range offered {
			if strings.EqualFold(want, got) {
				matches = append(matches, got)
				break
			}
		}
	}
	return matches
}

func linuxDataLimit(t string) int {
	switch strings.ToLower(t) {
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		return clipboard.MaxImageBytes
	default:
		return clipboard.MaxTextBytes
	}
}

func linuxSnapshot(t string, data []byte) Snapshot {
	if len(data) == 0 {
		return Snapshot{}
	}
	switch strings.ToLower(t) {
	case "text/uri-list":
		if paths := parseURIList(string(data)); len(paths) > 0 {
			return Snapshot{Kind: clipboard.KindFile, Files: paths}
		}
		return Snapshot{}
	case "image/png", "image/jpeg", "image/webp", "image/gif":
		if _, mime, ok := DetectImageMIME(data); ok {
			return Snapshot{Kind: clipboard.KindImage, MIME: mime, Data: data}
		}
		return Snapshot{}
	default:
		return Snapshot{Kind: clipboard.KindText, Text: string(data)}
	}
}
