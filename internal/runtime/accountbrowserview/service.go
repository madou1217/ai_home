package accountbrowserview

import (
	"context"
	"errors"
	"path/filepath"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
)

var errPermission = surfaceFailure("browser_system_permission_required")

// CookieImportOptions selects a local Chromium profile whose cookies are
// restored into the isolated profile before the first frame is exposed.
type CookieImportOptions struct {
	Browser string
	Profile string
	Domain  string
}

type ScopedOptions struct {
	// Task keeps the project-studio profile when DataDir is empty.
	Task bool
	// DataDir is a server-validated private profile directory.
	DataDir string
	// TombstoneDir records the last URL so the next wake can restore it.
	TombstoneDir string
	ProxyURL     string
	// Browser selects the installed Chromium runtime ("edge" or "chrome").
	Browser string
	// Width/Height size the browser window and captured frame.
	Width  int
	Height int
	// Import, when non-nil, restores cookies from a local browser profile.
	Import *CookieImportOptions
}

type Service struct {
	home string
	mu   sync.Mutex
	// active/blocked are keyed by profile directory: different profiles can run
	// concurrently, while a second controller for one profile is rejected.
	active    map[string]bool
	blocked   map[string]*accountbrowserhost.Supervisor
	importing sync.Map
}

func New(options Options) *Service {
	return &Service{
		home:    options.AIHomeDir,
		active:  make(map[string]bool),
		blocked: make(map[string]*accountbrowserhost.Supervisor),
	}
}
func (s *Service) Supported() bool { return s != nil && platformSupported() && filepath.IsAbs(s.home) }

// Serve owns one controller and never accepts a client-supplied native PID.
// The explicit start command is the user consent boundary for foreground UI.
func (s *Service) Serve(ctx context.Context, t Transport) (resultErr error) {
	return s.serve(ctx, t, ScopedOptions{Task: true})
}

// ServeScoped uses a server-validated durable account profile directory. The
// directory is never accepted from the browser client and is not exposed over
// HTTP. An empty directory keeps the project-studio task scope.
func (s *Service) ServeScoped(ctx context.Context, t Transport, dataDir string) (resultErr error) {
	return s.ServeScopedWithOptions(ctx, t, ScopedOptions{DataDir: dataDir})
}

func (s *Service) ServeScopedWithOptions(ctx context.Context, t Transport, options ScopedOptions) (resultErr error) {
	if !options.Task && options.DataDir == "" {
		return surfaceFailure("browser_storage_unavailable")
	}
	return s.serve(ctx, t, options)
}

func (s *Service) serve(ctx context.Context, t Transport, options ScopedOptions) (resultErr error) {
	if !s.Supported() {
		return ErrUnsupported
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	if err := t.Send(ctx, Event{Type: "waiting-for-start"}); err != nil {
		return err
	}
	first, err := t.Receive(ctx)
	if err != nil {
		return err
	}
	if first.Type != "start" {
		return errors.New("browser_start_required")
	}
	dir := options.DataDir
	if dir == "" {
		dir, err = s.sessionDir()
		if err != nil {
			return err
		}
	}
	s.mu.Lock()
	if s.active[dir] {
		s.mu.Unlock()
		return ErrBusy
	}
	s.active[dir] = true
	s.mu.Unlock()
	defer func() {
		s.mu.Lock()
		delete(s.active, dir)
		s.mu.Unlock()
	}()
	tombstoneDir := options.TombstoneDir
	if tombstoneDir == "" {
		tombstoneDir = dir
	}
	// Continue reading as soon as Start is received: leaving the page or close
	// must cancel compilation/startup, not wait until a native helper exists.
	commands := make(chan Command, 8)
	receiveDone := make(chan struct{})
	go func() {
		defer close(receiveDone)
		defer cancel()
		for {
			c, err := t.Receive(ctx)
			if err != nil || ctx.Err() != nil {
				return
			}
			if !validCommand(c) || c.Type == "close" {
				return
			}
			if c.Type == "start" {
				continue
			}
			if c.Type == "navigate" {
				recordTombstone(tombstoneDir, c.URL, options.Browser)
			}
			if c.Type == "import" {
				go s.importIntoRunning(dir, t, c)
				continue
			}
			select {
			case commands <- c:
			default:
				return
			}
		}
	}()
	defer func() { cancel(); <-receiveDone }()
	if err = t.Send(ctx, Event{Type: "starting"}); err != nil {
		return err
	}
	binary, cleanup, err := buildHelper(ctx, s.home)
	if err != nil {
		_ = t.Send(ctx, Event{Type: "error", Error: "browser_native_build_unavailable"})
		return surfaceFailure("browser_native_build_unavailable")
	}
	defer cleanup()
	if err = preflight(ctx, binary); err != nil {
		_ = t.Send(ctx, Event{Type: "error", Error: "browser_system_permission_required"})
		return errPermission
	}
	host, err := accountbrowserhost.New(accountbrowserhost.Options{
		SessionDir:      dir,
		Interactive:     true,
		ProxyURL:        options.ProxyURL,
		Vendor:          options.Browser,
		RemoteDebugging: true,
		Width:           options.Width,
		Height:          options.Height,
	})
	if err != nil {
		return err
	}
	defer func() {
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := host.Shutdown(stop); e != nil {
			// Keep the marker; the next start checks whether any process still
			// owns this profile and recovers or fails closed there.
			resultErr = surfaceFailure("browser_cleanup_required")
			_ = t.Send(ctx, Event{Type: "error", Error: "browser_cleanup_required"})
		}
	}()
	status, err := host.Start(ctx)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	userDataDir := accountbrowserhost.UserDataDir(dir)
	targetURL, err := ensurePageWindow(ctx, userDataDir, options.Width, options.Height)
	if err != nil {
		return surfaceFailure("browser_window_unavailable")
	}
	if _, attachment, fpErr := attachFingerprint(ctx, dir, targetURL, status.Browser); fpErr != nil {
		// A fingerprint failure must not take down an otherwise usable browser.
		_ = t.Send(ctx, Event{Type: "fingerprint_error", Error: "browser_fingerprint_apply_failed"})
	} else {
		// The DevTools session owns the emulation; keep it until the surface ends.
		defer attachment.Close()
	}
	if options.Import != nil {
		// Keep the client's idle watchdog fresh while the browser initializes its
		// profile and cookies are restored through DevTools.
		_ = t.Send(ctx, Event{Type: "importing"})
		imported, skipped, importErr := importCookiesIntoProfile(ctx, accountbrowserhost.UserDataDir(dir), *options.Import)
		if importErr != nil {
			_ = t.Send(ctx, Event{Type: "import_error", Error: publicImportError(importErr)})
		} else {
			_ = t.Send(ctx, Event{Type: "imported", Imported: imported, Skipped: skipped})
		}
	}
	return serveNative(ctx, binary, status.PID, status.Started, status.Browser.Executable, status.Browser.BundleID, commands, t)
}
