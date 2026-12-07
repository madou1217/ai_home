// Package clipboardruntime hosts the server-side clipboard capture loop.
package clipboardruntime

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"log/slog"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/internal/runtime/clipboardio"
	"github.com/madou1217/ai_home/internal/runtime/clipboardsource"
)

const (
	defaultPollInterval           = 900 * time.Millisecond
	defaultSettingsReloadInterval = 2 * time.Second
	defaultDebounceWindow         = 2 * time.Second
	defaultPruneInterval          = time.Hour
	debounceRetentionWindow       = 10 * time.Second
)

// Capture polls the local OS clipboard when enabled and ingests snapshots into clipboard.Service.
type Capture struct {
	service                *clipboard.Service
	io                     clipboardio.Reader
	pollInterval           time.Duration
	settingsReloadInterval time.Duration
	debounceWindow         time.Duration
	pruneInterval          time.Duration
	clock                  func() time.Time

	mu           sync.Mutex
	capability   clipboardio.Capability
	readFailure  string
	enabled      bool
	active       bool
	lastHash     string
	recentHashes map[string]time.Time
	onIngest     func()
	wakeCh       chan struct{}
	source       clipboardsource.Resolver
}

// NewCapture creates a Capture runtime bound to service and platform IO.
func NewCapture(service *clipboard.Service, reader clipboardio.Reader) *Capture {
	capStatus := clipboardio.Capability{Supported: false, Reason: "clipboard IO reader not configured"}
	if captureProbe, ok := reader.(interface{ ProbeCapture() clipboardio.Capability }); ok {
		capStatus = captureProbe.ProbeCapture()
	} else if reader != nil {
		capStatus = reader.Probe()
	}
	return &Capture{
		service:                service,
		io:                     reader,
		pollInterval:           defaultPollInterval,
		settingsReloadInterval: defaultSettingsReloadInterval,
		debounceWindow:         defaultDebounceWindow,
		pruneInterval:          defaultPruneInterval,
		clock:                  time.Now,
		capability:             capStatus,
		recentHashes:           make(map[string]time.Time),
		wakeCh:                 make(chan struct{}, 1),
	}
}

// SetSourceResolver installs the platform frontmost-application probe used to
// attribute captured items. Attribution is inferred context (V15 S01), never a
// verified writer identity.
func (c *Capture) SetSourceResolver(resolver clipboardsource.Resolver) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.source = resolver
	c.mu.Unlock()
}

// SetOnIngest registers a cheap callback fired after a successful local
// ingest, used by the syncer to start a priority metadata pass immediately.
func (c *Capture) SetOnIngest(fn func()) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.onIngest = fn
	c.mu.Unlock()
}

func (c *Capture) notifyIngest() {
	if c == nil {
		return
	}
	c.mu.Lock()
	fn := c.onIngest
	c.mu.Unlock()
	if fn != nil {
		fn()
	}
}

// SetEnabled toggles capture state immediately and wakes the run loop.
func (c *Capture) SetEnabled(enabled bool) {
	if c == nil {
		return
	}
	c.mu.Lock()
	c.enabled = enabled
	c.mu.Unlock()
	select {
	case c.wakeCh <- struct{}{}:
	default:
	}
}

// Status reports current capture capability and run state.
func (c *Capture) Status() clipboard.CaptureStatus {
	if c == nil {
		return clipboard.CaptureStatus{Supported: false, Reason: "capture runtime unavailable"}
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	reason := c.capability.Reason
	if c.readFailure != "" && c.enabled {
		reason = c.readFailure
	}
	return clipboard.CaptureStatus{
		Enabled:   c.enabled,
		Supported: c.capability.Supported,
		Running:   c.active && c.enabled && c.capability.Supported && c.readFailure == "",
		Reason:    reason,
	}
}

// Keep an unavailable subscription visible while it reconnects, without
// emitting the same diagnostic on every tick.
func (c *Capture) noteReadFailure(err error) {
	var reason string
	if err != nil {
		reason = err.Error()
	}
	c.mu.Lock()
	changed := reason != c.readFailure
	c.readFailure = reason
	c.mu.Unlock()
	if changed && err != nil {
		slog.Warn("clipboard capture read failed", "error", err)
	}
}

// CaptureStatus implements clipboard.RuntimeProbe.
func (c *Capture) CaptureStatus() clipboard.CaptureStatus {
	return c.Status()
}

// SyncStatus implements clipboard.RuntimeProbe.
func (c *Capture) SyncStatus() clipboard.SyncStatus {
	return clipboard.SyncStatus{}
}

// Transports implements clipboard.RuntimeProbe.
func (c *Capture) Transports() []clipboard.TransportStatus {
	return []clipboard.TransportStatus{}
}

// Run drives the clipboard polling and settings-reload loop until ctx is canceled.
func (c *Capture) Run(ctx context.Context) {
	if c == nil || c.service == nil || ctx == nil {
		return
	}
	c.reloadSettings(ctx)

	c.mu.Lock()
	c.active = true
	shouldPollInitially := c.enabled && c.capability.Supported
	c.mu.Unlock()
	defer func() {
		c.mu.Lock()
		c.active = false
		c.mu.Unlock()
	}()

	var session clipboardio.CaptureSession
	var pending clipboardio.Snapshot
	closeSession := func() {
		if session != nil {
			session.Close()
			session = nil
			c.noteReadFailure(nil)
		}
		pending = clipboardio.Snapshot{}
	}
	defer closeSession()
	poll := func() {
		if !c.canPoll() {
			closeSession()
			return
		}
		if provider, ok := c.io.(clipboardio.CaptureSessionProvider); ok {
			if session == nil {
				session = provider.NewCaptureSession()
			}
			item, changed, err := session.ReadChange(ctx)
			if err != nil {
				if ctx.Err() == nil {
					c.noteReadFailure(err)
				}
				return
			}
			c.noteReadFailure(nil)
			if changed {
				pending = item
			}
		} else {
			pending = c.readSnapshot(ctx)
		}
		if pending.Kind != "" {
			err := c.ingestSnapshot(ctx, pending)
			if err == nil || errors.Is(err, clipboard.ErrItemTooLarge) || errors.Is(err, clipboard.ErrEmptyContent) {
				pending = clipboardio.Snapshot{}
			}
		}
	}
	if shouldPollInitially {
		poll()
	}

	pollTicker := time.NewTicker(c.pollInterval)
	defer pollTicker.Stop()
	settingsTicker := time.NewTicker(c.settingsReloadInterval)
	defer settingsTicker.Stop()
	pruneTicker := time.NewTicker(c.pruneInterval)
	defer pruneTicker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-c.wakeCh:
			poll()
		case <-settingsTicker.C:
			prev := c.isEnabled()
			c.reloadSettings(ctx)
			if prev != c.isEnabled() {
				poll()
			}
		case <-pollTicker.C:
			poll()
		case <-pruneTicker.C:
			pruneCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
			_, _ = c.service.Prune(pruneCtx)
			cancel()
		}
	}
}

func (c *Capture) reloadSettings(ctx context.Context) {
	readCtx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	settings, err := c.service.GetSettings(readCtx)
	if err != nil {
		return
	}
	c.mu.Lock()
	c.enabled = settings.CaptureEnabled
	c.mu.Unlock()
}

func (c *Capture) isEnabled() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.enabled
}

func (c *Capture) canPoll() bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.active && c.enabled && c.capability.Supported && c.io != nil
}

// Rich representations take priority over their filename/URL text shadows.
func (c *Capture) readSnapshot(ctx context.Context) clipboardio.Snapshot {
	if files, ok, err := c.io.ReadFiles(ctx); err == nil && ok && len(files) > 0 {
		return clipboardio.Snapshot{Kind: clipboard.KindFile, Files: files}
	}
	if data, mime, ok, err := c.io.ReadImage(ctx, clipboard.MaxImageBytes); err == nil && ok && len(data) > 0 {
		return clipboardio.Snapshot{Kind: clipboard.KindImage, Data: data, MIME: mime}
	}
	if text, ok, err := c.io.ReadText(ctx, clipboard.MaxTextBytes); err == nil && ok {
		return clipboardio.Snapshot{Kind: clipboard.KindText, Text: text}
	}
	return clipboardio.Snapshot{}
}

func (c *Capture) ingestSnapshot(ctx context.Context, item clipboardio.Snapshot) error {
	input := clipboard.IngestInput{}
	var content []byte
	switch item.Kind {
	case clipboard.KindFile:
		input.Kind = clipboard.KindFile
		input.Files = clipboard.FilterIgnoredClipboardFiles(item.Files)
		content = canonicalFilesBytes(input.Files)
	case clipboard.KindImage:
		input.Kind, input.MIME, input.Data = item.Kind, item.MIME, item.Data
		content = input.Data
	case clipboard.KindText:
		if strings.TrimSpace(item.Text) == "" {
			return nil
		}
		input.Text = item.Text
		content = []byte(item.Text)
	default:
		return nil
	}
	if len(content) == 0 {
		return nil
	}
	now := c.clock()
	hash := hashBytes(content)
	if c.shouldSkip(hash, now) {
		return nil
	}
	input.SourceApp = c.sourceApp(ctx, item.Source)
	if _, err := c.service.Ingest(ctx, input); err != nil {
		return err
	}
	c.recordSeen(hash, now)
	c.notifyIngest()
	return nil
}

// Resolve attribution only when an item is about to be ingested.
func (c *Capture) sourceApp(ctx context.Context, observed *clipboardsource.App) string {
	if observed != nil {
		if clipboardsource.Ignored(*observed) {
			return ""
		}
		return observed.AttributionValue()
	}
	c.mu.Lock()
	probe := c.source
	c.mu.Unlock()
	if probe != nil {
		if app, ok := probe.Frontmost(ctx); ok && !clipboardsource.Ignored(app) {
			return app.AttributionValue()
		}
	}
	return ""
}

func (c *Capture) shouldSkip(hash string, now time.Time) bool {
	if hash == "" {
		return true
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	if hash == c.lastHash {
		return true
	}
	if prev, seen := c.recentHashes[hash]; seen && now.Sub(prev) < c.debounceWindow {
		return true
	}
	return false
}

func (c *Capture) recordSeen(hash string, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.lastHash = hash
	c.recentHashes[hash] = now
	for k, ts := range c.recentHashes {
		if now.Sub(ts) > debounceRetentionWindow {
			delete(c.recentHashes, k)
		}
	}
}

func hashBytes(data []byte) string {
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:])
}

func canonicalFilesBytes(files []string) []byte {
	seen := make(map[string]struct{}, len(files))
	out := make([]string, 0, len(files))
	for _, raw := range files {
		trimmed := strings.TrimSpace(raw)
		if trimmed == "" {
			continue
		}
		abs, err := filepath.Abs(trimmed)
		if err != nil {
			continue
		}
		abs = filepath.Clean(abs)
		if _, dup := seen[abs]; dup {
			continue
		}
		seen[abs] = struct{}{}
		out = append(out, abs)
	}
	if len(out) == 0 {
		return nil
	}
	sort.Strings(out)
	return []byte(strings.Join(out, "\n"))
}

var _ clipboard.RuntimeProbe = (*Capture)(nil)
