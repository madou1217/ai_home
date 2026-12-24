package accountbrowserhost

import (
	"errors"
	"path/filepath"
)

const (
	BrowserEdge   = "edge"
	BrowserChrome = "chrome"
)

var (
	ErrUnsupported      = errors.New("stable browser host is unsupported on this platform")
	ErrUnavailable      = errors.New("signed stable browser is unavailable")
	ErrUnsafePath       = errors.New("browser host path is unsafe")
	ErrBusy             = errors.New("browser host directory is already owned")
	ErrRecoveryRequired = errors.New("browser host has an unclean lifecycle; explicit recovery is required")
	ErrHostExited       = errors.New("browser host exited unexpectedly")
)

// Options selects a pre-existing, private, dedicated task directory. This is
// not an account profile directory or the user's everyday browser data.
type Options struct {
	SessionDir string
	// ProxyURL is an optional account-scoped, credential-free proxy endpoint.
	// Credentials must not cross into a browser process command line.
	ProxyURL string
	// Interactive opens one ordinary about:blank window. Call only after an
	// explicit user action: the OS/browser can bring it to the foreground.
	Interactive bool
	// Vendor selects an installed, signed Chromium browser ("edge" or
	// "chrome"). Empty keeps the historical Edge default.
	Vendor string
	// RemoteDebugging opens a loopback-only DevTools endpoint. It exists so the
	// host can restore cookies into the isolated profile through the browser's
	// own storage layer instead of writing its encrypted database.
	RemoteDebugging bool
	// Width/Height size the browser window (and therefore the captured frame).
	// Zero keeps the historical 1200x900 default.
	Width  int
	Height int
}

// BrowserIdentity describes the verified installed application, not a page,
// account or login state. Filesystem paths remain internal to the runtime.
type BrowserIdentity struct {
	ID      string `json:"id,omitempty"`
	Vendor  string `json:"vendor"`
	Channel string `json:"channel"`
	Version string `json:"version"`
	// Executable and BundleID are the host-verified launch identity passed to
	// the native surface helper. They never enter an HTTP response.
	Executable string `json:"-"`
	BundleID   string `json:"-"`
}

// Status reports process lifecycle only. Running never implies that a view,
// input bridge, isolated account or restored website login is available.
type Status struct {
	State   string          `json:"state"`
	PID     int             `json:"pid,omitempty"`
	Browser BrowserIdentity `json:"browser"`
	Started uint64          `json:"-"`
}

type installation struct {
	identity   BrowserIdentity
	executable string
}

// UserDataDir returns the Chromium profile directory inside a session root.
// Callers that need a browser-owned file (for example DevToolsActivePort) must
// use this instead of re-deriving the layout.
func UserDataDir(sessionDir string) string {
	return filepath.Join(sessionDir, "user-data")
}
