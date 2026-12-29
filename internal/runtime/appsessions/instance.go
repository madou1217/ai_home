// Package appsessions tracks applications launched through `aih app` and
// resolves their live process IDs so CLI and WebUI can observe/renew/kill them.
//
// A launch record is deliberately small: the app catalog already owns names,
// icons, and proxy capability. This package only adds "what did we start,
// when, with which profile/proxy" and the current process state.
package appsessions

import (
	"runtime"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
)

// Instance is one launch performed by `aih app` or the WebUI app API.
type Instance struct {
	// Scope of the desktop policy used for restart (not account credentials).
	AccountRef   string `json:"accountRef,omitempty"`
	InstanceSlot string `json:"instanceSlot,omitempty"`
	ID           string `json:"id"`
	AppID        string `json:"appId"`
	Name         string `json:"name"`
	Path         string `json:"path"`
	// Executable is the concrete binary/exec command used for PID matching.
	Executable string `json:"executable,omitempty"`
	Kind       string `json:"kind"`
	// ProfileDir is set for Chromium launches; helpers carry the same flag, so
	// it is the strongest way to identify one browser instance.
	ProfileDir string `json:"profileDir,omitempty"`

	Proxied   bool   `json:"proxied"`
	ProxyURL  string `json:"proxyUrl,omitempty"`
	ProxyMode string `json:"proxyMode,omitempty"`
	// LaunchMode / EgressMode / EgressLabel / RelayURL capture the real route
	// resolved for CLI launches (relay vs native direct vs pool/tun/system/url).
	LaunchMode  string `json:"launchMode,omitempty"`
	EgressMode  string `json:"egressMode,omitempty"`
	EgressLabel string `json:"egressLabel,omitempty"`
	RelayURL    string `json:"relayUrl,omitempty"`
	// ProxyCountry/ProxyCity come from the serving entry's lease label (or its
	// published endpoint metadata); ProxyRegion is the ready-to-render Chinese
	// label. All three stay empty when the region cannot be resolved.
	ProxyCountry string `json:"proxyCountry,omitempty"`
	ProxyCity    string `json:"proxyCity,omitempty"`
	ProxyRegion  string `json:"proxyRegion,omitempty"`
	// ProxyHealth/ProxyHealthDetail are runtime-only desk facts (not persisted):
	// "ok" when the instance's proxy endpoint accepts TCP connections, "down"
	// with a short reason when it does not.
	ProxyHealth       string `json:"proxyHealth,omitempty"`
	ProxyHealthDetail string `json:"proxyHealthDetail,omitempty"`
	// ProxySelector/ProxyPID describe a temporary per-app entry started for a
	// node/region selection. They are persisted so the desk can show the
	// selection and stop the entry when the app is explicitly killed.
	ProxySelector string `json:"proxySelector,omitempty"`
	ProxyPID      int    `json:"proxyPid,omitempty"`
	ProxyStart    int64  `json:"proxyStart,omitempty"`
	// EgressIP is the exit address observed through ProxyURL at launch. Empty
	// when the audit probe failed; it never blocks a launch.
	EgressIP string `json:"egressIp,omitempty"`

	// GuardPID/GuardBackend identify the NetGuard process enforcing strict
	// networking for this instance. GuardError is runtime-only.
	GuardPID     int    `json:"guardPid,omitempty"`
	GuardStart   int64  `json:"guardStart,omitempty"`
	GuardBackend string `json:"guardBackend,omitempty"`
	GuardActive  bool   `json:"guardActive,omitempty"`
	GuardError   string `json:"guardError,omitempty"`
	// DNSMode/DNSAddr are the guard's own DNS facts (proxy-side resolution,
	// DoH bridge address, ...), read from its startup status file.
	DNSMode string `json:"dnsMode,omitempty"`
	DNSAddr string `json:"dnsAddr,omitempty"`

	StartedAtMs int64 `json:"startedAtMs"`
	PIDs        []int `json:"pids,omitempty"`
	Live        bool  `json:"live"`
	// Adopted means the launch handed off to an already-running instance
	// (single-instance apps). The desk still shows it, but it was not spawned
	// by this launch.
	Adopted bool `json:"adopted,omitempty"`
	// Manual rows are registered by a launcher that already knows the PIDs
	// (Provider open-app / CLI). This does not imply human interaction.
	Manual bool `json:"manual,omitempty"`
	// CLITerminal is a live observation only. Never persist a terminal state
	// or reuse one from a previous poll. A nil value means unknown.
	CLITerminal *bool `json:"-"`
	// PIDStarts pins kernel creation times in µs. pending applies only to a read,
	// never to the persisted lifecycle state.
	pending   bool
	PIDStarts map[int]int64 `json:"pidStarts,omitempty"`
	// ExitObserved marks a reconciliation timestamp, not the exact exit time.
	ExitObserved bool   `json:"exitObserved,omitempty"`
	Status       string `json:"status"`
	ExitedAtMs   int64  `json:"exitedAtMs,omitempty"`
}

// Status values exposed to CLI/WebUI.
const (
	StatusStarting = "starting"
	StatusRunning  = "running"
	StatusExited   = "exited"
	StatusUnknown  = "unknown"
)

// ActiveNow reports whether the instance belongs on the live desk: it still
// has a matched process or is inside the launch window. Exited rows belong in
// history so a long-lived desk cannot grow into a process graveyard.
func (instance Instance) ActiveNow() bool {
	return instance.Status != StatusExited && (instance.Live || instance.Status == StatusStarting || instance.Status == StatusUnknown)
}

// SplitActive separates live rows from exited history, preserving order.
func SplitActive(instances []Instance) (active, history []Instance) {
	for _, instance := range instances {
		if instance.ActiveNow() {
			active = append(active, instance)
		} else {
			history = append(history, instance)
		}
	}
	return active, history
}

// NewInstance builds a record from the catalog app and launch decision.
func NewInstance(app launcher.App, executable, profileDir, proxyURL, proxyMode string) Instance {
	instance := Instance{
		AppID:       app.ID,
		Name:        app.Name,
		Path:        app.Path,
		Executable:  executable,
		Kind:        string(app.Kind),
		ProfileDir:  profileDir,
		Proxied:     proxyURL != "",
		ProxyURL:    proxyURL,
		ProxyMode:   proxyMode,
		StartedAtMs: time.Now().UnixMilli(),
		Status:      StatusStarting,
	}
	return instance
}

// ProxyEntry is the runtime-side update written when a per-app proxy entry is
// (re)started. Health fields are recomputed by the desk on the next read.
type ProxyEntry struct {
	URL      string
	Selector string
	Country  string
	City     string
	Region   string
	PID      int
}

// KillResult reports one instance's termination.
type KillResult struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	PIDs    []int  `json:"pids,omitempty"`
	Killed  bool   `json:"killed"`
	Message string `json:"message,omitempty"`
}

// ExecutableFor extracts the concrete binary used for PID matching. macOS app
// bundles are matched by their Contents/MacOS prefix, so they return "".
func ExecutableFor(app launcher.App) string {
	switch runtime.GOOS {
	case "linux":
		fields := strings.Fields(app.Exec)
		if len(fields) > 0 {
			return strings.Trim(fields[0], "\"'")
		}
	case "windows":
		path := strings.TrimSpace(app.Path)
		if path != "" && !strings.HasPrefix(strings.ToLower(path), "shell:") {
			return path
		}
		// UWP activations go through shell:AppsFolder. The process image lives
		// under WindowsApps and never contains that shell path, so derive a
		// matchable executable name from the AUMID (…!Claude) or the app name.
		if strings.HasPrefix(strings.ToLower(path), "shell:appsfolder\\") {
			aumid := path[len("shell:AppsFolder\\"):]
			if index := strings.LastIndex(aumid, "!"); index >= 0 && index+1 < len(aumid) {
				suffix := strings.TrimSpace(aumid[index+1:])
				// !App is a generic activation ID. An unrelated App.exe must never
				// become a target for desk actions. Package activation supplies a PID.
				if strings.EqualFold(suffix, "App") {
					return ""
				}
				return suffix
			}
			if name := strings.TrimSpace(app.Name); name != "" {
				return name
			}
		}
	}
	return ""
}
