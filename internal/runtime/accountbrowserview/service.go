package accountbrowserview

import (
	"context"
	"errors"
	"log"
	"path/filepath"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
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
	// concurrently, while a second live controller for one profile is rejected
	// (an already-stopping controller is awaited so immediate wake succeeds).
	active    map[string]bool
	stopping  map[string]bool
	leaseDone map[string]chan struct{}
	running   map[string]context.CancelFunc
	blocked   map[string]*accountbrowserhost.Supervisor
	importing sync.Map
	previewMu sync.Mutex
	previews  map[string]string
}

func New(options Options) *Service {
	return &Service{
		home:      options.AIHomeDir,
		active:    make(map[string]bool),
		stopping:  make(map[string]bool),
		leaseDone: make(map[string]chan struct{}),
		running:   make(map[string]context.CancelFunc),
		blocked:   make(map[string]*accountbrowserhost.Supervisor),
		previews:  make(map[string]string),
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
	// A previous stream that is already tearing down still holds active[dir]
	// until its browser shutdown finishes; wait briefly for that handoff rather
	// than failing an immediate reconnect/wake with ErrBusy. A live controller
	// that is not stopping still fails closed with ErrBusy (HTTP callers may
	// explicitly request takeover before reaching here).
	leaseWaitDeadline := time.Now().Add(15 * time.Second)
	var leaseCh chan struct{}
	for {
		s.mu.Lock()
		if !s.active[dir] {
			doneCh := make(chan struct{})
			leaseCh = doneCh
			s.active[dir] = true
			s.stopping[dir] = false
			s.leaseDone[dir] = doneCh
			// DeleteSession owns the same cancel func: it can stop a running
			// profile through the normal lifecycle instead of killing a browser
			// behind the stream's back.
			s.running[dir] = cancel
			s.mu.Unlock()
			break
		}
		doneCh := s.leaseDone[dir]
		stopping := s.stopping[dir]
		s.mu.Unlock()
		if !stopping || doneCh == nil || !time.Now().Before(leaseWaitDeadline) {
			return ErrBusy
		}
		remaining := time.Until(leaseWaitDeadline)
		timer := time.NewTimer(remaining)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-doneCh:
			timer.Stop()
		case <-timer.C:
			return ErrBusy
		}
	}
	defer func() {
		s.mu.Lock()
		if ch := s.leaseDone[dir]; ch != nil {
			close(ch)
			delete(s.leaseDone, dir)
		}
		delete(s.active, dir)
		delete(s.stopping, dir)
		delete(s.running, dir)
		s.mu.Unlock()
	}()
	// Propagate caller cancellation/disconnect into the stopping flag as soon
	// as it happens so a reconnecting stream can queue for the handoff. Bind the
	// flag update to this lease's channel so a late goroutine never marks the
	// next lease on the same directory as stopping.
	go func(ch <-chan struct{}) {
		<-ctx.Done()
		s.mu.Lock()
		if s.active[dir] && s.leaseDone[dir] == ch {
			s.stopping[dir] = true
		}
		s.mu.Unlock()
	}(leaseCh)
	tombstoneDir := options.TombstoneDir
	if tombstoneDir == "" {
		tombstoneDir = dir
	}
	// Continue reading as soon as Start is received: leaving the page or close
	// must cancel compilation/startup, not wait until a native helper exists.
	commands := make(chan Command, 32)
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
				// Bursty motion/wheel events during a slow page load may fill the
				// buffer; drop stale input instead of tearing down the browser.
				if c.Type == "mouse" || c.Type == "scroll" || c.Type == "pointer" || c.Type == "touch" {
					continue
				}
				select {
				case commands <- c:
				case <-ctx.Done():
					return
				case <-time.After(2 * time.Second):
				}
			}
		}
	}()
	defer func() { cancel(); <-receiveDone }()
	if err = t.Send(ctx, Event{Type: "starting"}); err != nil {
		return err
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
	var livePageTarget string
	snapshotDir := ""
	if cookieSnapshotEnabled() {
		snapshotDir = dir
	}
	defer func() {
		// Persist the live cookie jar before shutting the browser down; mock
		// keychain profiles cannot re-decrypt their SQLite cookie store.
		if snapshotDir != "" && livePageTarget != "" {
			_ = saveCookieSnapshot(context.Background(), livePageTarget, snapshotDir)
		}
		stop, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if e := host.Shutdown(stop); e != nil {
			log.Printf("account-browser: browser shutdown incomplete: %v", e)
			// Retain the supervisor so its lock stays held deterministically and
			// RetryCleanup / the next start on this directory can finish cleanup.
			s.mu.Lock()
			s.blocked[dir] = host
			s.mu.Unlock()
			if resultErr == nil {
				resultErr = surfaceFailure("browser_cleanup_required")
			}
			notifyCtx, notifyCancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer notifyCancel()
			_ = t.Send(notifyCtx, Event{Type: "error", Error: "browser_cleanup_required"})
		}
	}()
	// If a previous shutdown on this profile left an unclean host registered,
	// finish its cleanup first instead of launching over live processes.
	s.mu.Lock()
	priorBlocked := s.blocked[dir]
	s.mu.Unlock()
	if priorBlocked != nil {
		cleanCtx, cancelClean := context.WithTimeout(context.Background(), 15*time.Second)
		cleanErr := priorBlocked.Shutdown(cleanCtx)
		cancelClean()
		if cleanErr != nil {
			return accountbrowserhost.ErrRecoveryRequired
		}
		s.mu.Lock()
		if s.blocked[dir] == priorBlocked {
			delete(s.blocked, dir)
		}
		s.mu.Unlock()
	}
	launchNotBefore := time.Now()
	status, err := host.Start(ctx)
	if err != nil {
		return err
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	userDataDir := accountbrowserhost.UserDataDir(dir)
	targetURL, err := ensurePageWindow(ctx, userDataDir, options.Width, options.Height, launchNotBefore, func() bool {
		return host.Status().State == "running"
	})
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		log.Printf("account-browser: page window setup failed: %v", err)
		return surfaceFailure("browser_window_unavailable")
	}
	livePageTarget = targetURL
	fingerprint, fpErr := browserfingerprint.LoadOrCreate(dir, status.Browser)
	if fpErr != nil {
		// A fingerprint failure must not take down an otherwise usable browser.
		_ = t.Send(ctx, Event{Type: "fingerprint_error", Error: "browser_fingerprint_apply_failed"})
	}
	if snapshotDir != "" {
		// Restore last saved session cookies before any first navigation; an
		// explicit cookie import below then layers on top of it.
		_ = restoreCookieSnapshotBestEffort(ctx, targetURL, snapshotDir)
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
	return serveCDP(ctx, t, targetURL, options.Width, options.Height, commands, fingerprint, func(data string) {
		s.setPreview(dir, data)
	}, snapshotDir)
}
