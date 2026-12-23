//go:build darwin

package accountbrowserhost

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

// browserSpec pins the exact signed application identity a host may launch.
// The stable list is closed on purpose: never accept a client-supplied path.
type browserSpec struct {
	ID         string
	BundlePath string
	BundleID   string
	Executable string
	TeamID     string
}

const (
	BrowserEdge   = "edge"
	BrowserChrome = "chrome"
)

var stableVersion = regexp.MustCompile(`^[0-9]+\.[0-9]+\.[0-9]+\.[0-9]+$`)

var darwinBrowsers = []browserSpec{
	{
		ID:         BrowserEdge,
		BundlePath: "/Applications/Microsoft Edge.app",
		BundleID:   "com.microsoft.edgemac",
		Executable: "Microsoft Edge",
		TeamID:     "UBF8T346G9",
	},
	{
		ID:         BrowserChrome,
		BundlePath: "/Applications/Google Chrome.app",
		BundleID:   "com.google.Chrome",
		Executable: "Google Chrome",
		TeamID:     "EQHXZ8M8AV",
	},
}

// NormalizeVendor maps client spellings to the closed browser IDs. An empty
// value keeps the historical Edge default; unknown values return "".
func NormalizeVendor(raw string) string {
	switch strings.ToLower(strings.TrimSpace(raw)) {
	case "", "edge", "microsoft edge", "msedge":
		return BrowserEdge
	case "chrome", "google chrome", "google-chrome", "googlechrome":
		return BrowserChrome
	default:
		return ""
	}
}

func browserSpecByID(id string) (browserSpec, bool) {
	for _, spec := range darwinBrowsers {
		if spec.ID == id {
			return spec, true
		}
	}
	return browserSpec{}, false
}

func discover(ctx context.Context, vendor string) (installation, error) {
	spec, ok := browserSpecByID(NormalizeVendor(vendor))
	if !ok {
		return installation{}, ErrUnsupported
	}
	return verifyBrowser(ctx, spec)
}

// AvailableBrowsers lists the signed browsers this host can launch. It never
// launches a process; callers use it for the startup picker only.
func AvailableBrowsers(ctx context.Context) []BrowserIdentity {
	result := make([]BrowserIdentity, 0, len(darwinBrowsers))
	for _, spec := range darwinBrowsers {
		installed, err := verifyBrowser(ctx, spec)
		if err == nil {
			result = append(result, installed.identity)
		}
	}
	return result
}

func verifyBrowser(ctx context.Context, spec browserSpec) (installation, error) {
	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	bundle, err := filepath.EvalSymlinks(spec.BundlePath)
	if err != nil || bundle != spec.BundlePath {
		return installation{}, ErrUnavailable
	}
	metadata, err := exec.CommandContext(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", bundle+"/Contents/Info.plist").Output()
	if err != nil || len(metadata) > 1024*1024 {
		return installation{}, ErrUnavailable
	}
	var info struct {
		ID         string `json:"CFBundleIdentifier"`
		Name       string `json:"CFBundleName"`
		Executable string `json:"CFBundleExecutable"`
		Version    string `json:"CFBundleShortVersionString"`
	}
	if json.Unmarshal(metadata, &info) != nil ||
		info.ID != spec.BundleID ||
		info.Executable != spec.Executable ||
		!stableVersion.MatchString(info.Version) {
		return installation{}, ErrUnavailable
	}
	requirement := `identifier "` + spec.BundleID + `" and anchor apple generic and certificate leaf[subject.OU] = "` + spec.TeamID + `"`
	// Verify the installed signature without altering bundle attributes. Strict
	// resource/xattr policy is not required to establish the signed identity.
	if exec.CommandContext(ctx, "/usr/bin/codesign", "--verify", "-R="+requirement, bundle).Run() != nil {
		return installation{}, ErrUnavailable
	}
	executable := bundle + "/Contents/MacOS/" + spec.Executable
	canonical, err := filepath.EvalSymlinks(executable)
	if err != nil || canonical != executable {
		return installation{}, ErrUnavailable
	}
	file, err := os.Stat(executable)
	if err != nil || !file.Mode().IsRegular() || file.Mode().Perm()&0o111 == 0 {
		return installation{}, ErrUnavailable
	}
	vendor := "Microsoft Edge"
	if spec.ID == BrowserChrome {
		vendor = "Google Chrome"
	}
	return installation{
		identity: BrowserIdentity{
			ID:         spec.ID,
			Vendor:     vendor,
			Channel:    "stable",
			Version:    info.Version,
			Executable: executable,
			BundleID:   spec.BundleID,
		},
		executable: executable,
	}, nil
}
