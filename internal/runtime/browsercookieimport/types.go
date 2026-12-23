// Package browsercookieimport reads cookies from a user-selected Chromium
// browser profile so the isolated account-browser profile can start with the
// sites the user is already signed in to.
//
// It never returns cookie values to the WebUI and never copies passwords. Only
// the local execution host reads its own browser databases; the values go
// straight into the embedded browser through the DevTools protocol.
package browsercookieimport

import (
	"context"
	"errors"
)

var (
	// ErrUnsupported means this execution host cannot import Chromium cookies.
	ErrUnsupported = errors.New("browser cookie import is unsupported on this platform")
	// ErrProfileNotFound means the selected browser/profile no longer exists.
	ErrProfileNotFound = errors.New("browser profile not found")
	// ErrProfileBusy means the source cookie database could not be read.
	ErrProfileBusy = errors.New("browser cookie database is busy")
	// ErrFilePermission means the OS denied access to the source profile.
	ErrFilePermission = errors.New("browser profile access denied")
	// ErrKeychainDenied means macOS refused the browser's Safe Storage key.
	ErrKeychainDenied = errors.New("browser safe storage key is unavailable")
	// ErrTabsPermission means macOS Automation permission was not granted.
	ErrTabsPermission = errors.New("browser tabs permission is unavailable")
	// ErrTabsUnavailable means the source browser could not enumerate tabs.
	ErrTabsUnavailable = errors.New("browser tabs are unavailable")
)

// Tab is one open page in a running source browser.
type Tab struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Profile is one selectable profile of an installed browser.
type Profile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	HasCookies bool   `json:"hasCookies"`
}

// Source is one installed Chromium browser and its profiles.
type Source struct {
	ID       string    `json:"id"`
	Label    string    `json:"label"`
	Profiles []Profile `json:"profiles"`
}

// Cookie is a decrypted, transport-ready cookie. Values never leave the host.
type Cookie struct {
	Name       string
	Value      string
	Domain     string
	Path       string
	Secure     bool
	HTTPOnly   bool
	SameSite   int
	ExpiresSec float64 // 0 means a session cookie.
}

// Stats reports how many rows were usable without exposing their contents.
type Stats struct {
	Read    int
	Skipped int
}

// Sources lists installed browsers whose cookies this host can read.
func Sources() ([]Source, bool, string) {
	return sources()
}

// Read decrypts the cookies of one source profile. A non-empty domain keeps
// only cookies for that host and its subdomains.
func Read(ctx context.Context, browserID, profileID, domain string) ([]Cookie, Stats, error) {
	return read(ctx, browserID, profileID, domain)
}

// ReadFile decrypts cookies from an explicit database file, for example one the
// user selected in the WebUI when macOS blocks direct profile access.
func ReadFile(ctx context.Context, browserID, databasePath, domain string) ([]Cookie, Stats, error) {
	return readFile(ctx, browserID, databasePath, domain)
}

// CopyProfilesViaTerminal returns server-readable copies of every profile's
// cookie database for one browser, using the user's Terminal app to bypass
// macOS App Data protection. The cleanup function removes the copies.
func CopyProfilesViaTerminal(ctx context.Context, browserID string) ([]string, func(), error) {
	return copyProfilesViaTerminal(ctx, browserID)
}

// Tabs lists open pages of a running source browser. It never launches the
// browser and never reads a profile that is not already open.
func Tabs(ctx context.Context, browserID string) ([]Tab, error) {
	return tabs(ctx, browserID)
}
