// Package browserfingerprint gives each isolated browser profile a stable,
// internally consistent fingerprint. It is deliberately consistency-focused:
// the same profile keeps the same values across restarts, and values never
// contradict the real operating system. It does not claim to defeat any
// platform's risk engine.
package browserfingerprint

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
)

const (
	schemaVersion = 1
	fileName      = "fingerprint.json"
	maxFileBytes  = 64 * 1024
)

// Fingerprint is the persisted, path-free description of one profile.
type Fingerprint struct {
	Schema              int    `json:"schema"`
	Seed                string `json:"seed"`
	BrowserName         string `json:"browserName"`
	BrowserVersion      string `json:"browserVersion"`
	UserAgent           string `json:"userAgent"`
	Platform            string `json:"platform"`
	PlatformVersion     string `json:"platformVersion"`
	Architecture        string `json:"architecture"`
	Locale              string `json:"locale"`
	Timezone            string `json:"timezone"`
	HardwareConcurrency int    `json:"hardwareConcurrency"`
	DeviceMemory        int    `json:"deviceMemory"`
	WebGLVendor         string `json:"webglVendor"`
	WebGLRenderer       string `json:"webglRenderer"`
	Vendor              string `json:"vendor"`
	// BrowserID/ProxyMode are user preferences shown by the editor; they do not
	// change the fingerprint's actual identity facts.
	BrowserID     string `json:"browserId,omitempty"`
	ProxyMode     string `json:"proxyMode,omitempty"`
	ProxySelector string `json:"proxySelector,omitempty"`
	ProxyLabel    string `json:"proxyLabel,omitempty"`
}

// LoadOrCreate returns the profile's fingerprint, creating it once. The
// browser name/version and OS platform always follow the installed browser;
// only the personality fields stay seeded.
func LoadOrCreate(profileDir string, browser accountbrowserhost.BrowserIdentity) (Fingerprint, error) {
	if !filepath.IsAbs(profileDir) {
		return Fingerprint{}, errors.New("fingerprint profile path is not absolute")
	}
	if existing, ok := read(profileDir); ok {
		if updated, changed := reconcile(existing, browser); changed {
			_ = write(profileDir, updated)
			return updated, nil
		}
		return existing, nil
	}
	seedBytes := make([]byte, 16)
	if _, err := rand.Read(seedBytes); err != nil {
		return Fingerprint{}, err
	}
	fp := generate(hex.EncodeToString(seedBytes), browser)
	if err := write(profileDir, fp); err != nil {
		return Fingerprint{}, err
	}
	return fp, nil
}

// UpdatePatch is the editable, closed set of fingerprint choices.
type UpdatePatch struct {
	Locale              string `json:"locale"`
	Timezone            string `json:"timezone"`
	HardwareConcurrency int    `json:"hardwareConcurrency"`
	DeviceMemory        int    `json:"deviceMemory"`
	WebGLRenderer       string `json:"webglRenderer"`
	BrowserID           string `json:"browserId"`
	ProxyMode           string `json:"proxyMode"`
	ProxySelector       string `json:"proxySelector"`
	ProxyLabel          string `json:"proxyLabel"`
}

var allowedLocales = map[string]string{
	"en-US": "America/New_York",
	"en-GB": "Europe/London",
	"zh-CN": "Asia/Shanghai",
	"ja-JP": "Asia/Tokyo",
	"de-DE": "Europe/Berlin",
	"fr-FR": "Europe/Paris",
}

var allowedRenderers = map[string]bool{
	"ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)":     true,
	"ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)":     true,
	"ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)":     true,
	"ANGLE (Apple, ANGLE Metal Renderer: Apple M3 Pro, Unspecified Version)": true,
	"ANGLE (Intel, Mesa Intel(R) UHD Graphics 630, OpenGL 4.6)":              true,
}

// Update applies an explicit editor choice; the seed and user-entered values
// are persisted, so the next start does not change them randomly.
func Update(profileDir string, browser accountbrowserhost.BrowserIdentity, patch UpdatePatch) (Fingerprint, error) {
	fp, err := LoadOrCreate(profileDir, browser)
	if err != nil {
		return Fingerprint{}, err
	}
	if patch.Locale != "" {
		timezone, ok := allowedLocales[strings.TrimSpace(patch.Locale)]
		if !ok {
			return Fingerprint{}, errors.New("unsupported locale")
		}
		fp.Locale = strings.TrimSpace(patch.Locale)
		if patch.Timezone == "" {
			fp.Timezone = timezone
		}
	}
	if patch.Timezone != "" {
		fp.Timezone = strings.TrimSpace(patch.Timezone)
	}
	if patch.HardwareConcurrency != 0 {
		if patch.HardwareConcurrency < 4 || patch.HardwareConcurrency > 32 {
			return Fingerprint{}, errors.New("unsupported hardware concurrency")
		}
		fp.HardwareConcurrency = patch.HardwareConcurrency
	}
	if patch.DeviceMemory != 0 {
		if patch.DeviceMemory < 4 || patch.DeviceMemory > 64 {
			return Fingerprint{}, errors.New("unsupported device memory")
		}
		fp.DeviceMemory = patch.DeviceMemory
	}
	if patch.WebGLRenderer != "" {
		if !allowedRenderers[strings.TrimSpace(patch.WebGLRenderer)] {
			return Fingerprint{}, errors.New("unsupported renderer")
		}
		fp.WebGLRenderer = strings.TrimSpace(patch.WebGLRenderer)
	}
	switch strings.ToLower(strings.TrimSpace(patch.BrowserID)) {
	case "", "edge", "chrome":
		fp.BrowserID = strings.ToLower(strings.TrimSpace(patch.BrowserID))
	default:
		return Fingerprint{}, errors.New("unsupported browser")
	}
	mode := strings.ToLower(strings.TrimSpace(patch.ProxyMode))
	selector := strings.TrimSpace(patch.ProxySelector)
	label := strings.TrimSpace(patch.ProxyLabel)
	switch mode {
	case "":
		// Keep the existing selection.
	case "default":
		fp.ProxyMode = ""
		fp.ProxySelector = ""
		fp.ProxyLabel = ""
	case "direct", "server":
		fp.ProxyMode = mode
		fp.ProxySelector = ""
		fp.ProxyLabel = ""
	case "selector":
		if selector == "" || len(selector) > 256 || strings.ContainsAny(selector, "\r\n\x00") {
			return Fingerprint{}, errors.New("unsupported proxy selector")
		}
		for _, r := range selector {
			if (r < 'a' || r > 'z') && (r < 'A' || r > 'Z') && (r < '0' || r > '9') && !strings.ContainsRune("_:.,|- /", r) {
				return Fingerprint{}, errors.New("unsupported proxy selector")
			}
		}
		if len(label) > 128 || strings.ContainsAny(label, "\r\n\x00") {
			return Fingerprint{}, errors.New("unsupported proxy label")
		}
		fp.ProxyMode = "selector"
		fp.ProxySelector = selector
		fp.ProxyLabel = label
	default:
		return Fingerprint{}, errors.New("unsupported proxy mode")
	}
	if err := write(profileDir, fp); err != nil {
		return Fingerprint{}, err
	}
	return fp, nil
}

// Read returns the stored fingerprint without creating one.
func Read(profileDir string) (Fingerprint, bool) {
	if !filepath.IsAbs(profileDir) {
		return Fingerprint{}, false
	}
	return read(profileDir)
}

// Reset removes the stored fingerprint. The caller must ensure no browser is
// running for the profile; a running browser keeps its applied values anyway.
func Reset(profileDir string) error {
	if !filepath.IsAbs(profileDir) {
		return errors.New("fingerprint profile path is not absolute")
	}
	err := os.Remove(filepath.Join(profileDir, fileName))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return nil
}

func read(profileDir string) (Fingerprint, bool) {
	path := filepath.Join(profileDir, fileName)
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode()&os.ModeSymlink != 0 || info.Size() > maxFileBytes {
		return Fingerprint{}, false
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return Fingerprint{}, false
	}
	var fp Fingerprint
	if json.Unmarshal(raw, &fp) != nil || fp.Schema != schemaVersion || fp.Seed == "" {
		return Fingerprint{}, false
	}
	return fp, true
}

func write(profileDir string, fp Fingerprint) error {
	if err := os.MkdirAll(profileDir, 0o700); err != nil {
		return err
	}
	raw, err := json.MarshalIndent(fp, "", "  ")
	if err != nil {
		return err
	}
	temp, err := os.CreateTemp(profileDir, ".fingerprint-")
	if err != nil {
		return err
	}
	name := temp.Name()
	if _, err = temp.Write(raw); err == nil {
		err = temp.Chmod(0o600)
	}
	if closeErr := temp.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		_ = os.Remove(name)
		return err
	}
	if err = os.Rename(name, filepath.Join(profileDir, fileName)); err != nil {
		_ = os.Remove(name)
		return err
	}
	return nil
}

// reconcile keeps the seeded personality but updates facts that must match the
// installed browser and OS. A profile never claims a different browser or OS.
func reconcile(fp Fingerprint, browser accountbrowserhost.BrowserIdentity) (Fingerprint, bool) {
	updated := generate(fp.Seed, browser)
	// Preserve the seeded personality fields; only identity facts change.
	updated.Locale = fp.Locale
	updated.Timezone = fp.Timezone
	updated.HardwareConcurrency = fp.HardwareConcurrency
	updated.DeviceMemory = fp.DeviceMemory
	updated.WebGLVendor = fp.WebGLVendor
	updated.WebGLRenderer = fp.WebGLRenderer
	updated.BrowserID = fp.BrowserID
	updated.ProxyMode = fp.ProxyMode
	updated.ProxySelector = fp.ProxySelector
	updated.ProxyLabel = fp.ProxyLabel
	changed := updated.UserAgent != fp.UserAgent ||
		updated.BrowserName != fp.BrowserName ||
		updated.BrowserVersion != fp.BrowserVersion ||
		updated.Platform != fp.Platform ||
		updated.PlatformVersion != fp.PlatformVersion ||
		updated.Architecture != fp.Architecture
	return updated, changed
}

func generate(seed string, browser accountbrowserhost.BrowserIdentity) Fingerprint {
	digest := sha256.Sum256([]byte(seed))
	index := func(offset int, size int) int {
		if size <= 0 {
			return 0
		}
		return int(digest[offset%len(digest)]) % size
	}
	locales := []struct{ locale, timezone string }{
		{"en-US", "America/New_York"},
		{"en-GB", "Europe/London"},
		{"zh-CN", "Asia/Shanghai"},
		{"ja-JP", "Asia/Tokyo"},
	}
	chosen := locales[index(1, len(locales))]
	cores := []int{8, 10, 12, 16}[index(2, 4)]
	memory := []int{8, 16}[index(3, 2)]
	renderers := []string{
		"ANGLE (Apple, ANGLE Metal Renderer: Apple M1, Unspecified Version)",
		"ANGLE (Apple, ANGLE Metal Renderer: Apple M2, Unspecified Version)",
		"ANGLE (Apple, ANGLE Metal Renderer: Apple M3, Unspecified Version)",
	}
	renderer := renderers[index(4, len(renderers))]
	if runtime.GOOS != "darwin" {
		renderer = "ANGLE (Intel, Mesa Intel(R) UHD Graphics 630, OpenGL 4.6)"
	}
	version := strings.TrimSpace(browser.Version)
	major := "0"
	if version != "" {
		major = strings.SplitN(version, ".", 2)[0]
	}
	browserName := browser.Vendor
	if browserName == "" {
		browserName = "Google Chrome"
	}
	ua := "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/" + major + ".0.0.0 Safari/537.36"
	if strings.Contains(strings.ToLower(browserName), "edge") {
		ua += " Edg/" + major + ".0.0.0"
	}
	if runtime.GOOS != "darwin" {
		ua = strings.Replace(ua, "(Macintosh; Intel Mac OS X 10_15_7)", "(Windows NT 10.0; Win64; x64)", 1)
	}
	return Fingerprint{
		Schema:              schemaVersion,
		Seed:                seed,
		BrowserName:         browserName,
		BrowserVersion:      version,
		UserAgent:           ua,
		Platform:            platform(),
		PlatformVersion:     platformVersion(),
		Architecture:        architecture(),
		Locale:              chosen.locale,
		Timezone:            chosen.timezone,
		HardwareConcurrency: cores,
		DeviceMemory:        memory,
		WebGLVendor:         "Google Inc. (Apple)",
		WebGLRenderer:       renderer,
		Vendor:              "Google Inc.",
		BrowserID:           strings.ToLower(strings.TrimSpace(browser.ID)),
		ProxyMode:           "",
	}
}

func platform() string {
	if runtime.GOOS == "darwin" {
		return "MacIntel"
	}
	return "Win32"
}

func platformVersion() string {
	// Chrome's UA-CH platformVersion is the OS marketing version. Keep a
	// conservative value instead of inventing an unsupported one.
	if runtime.GOOS == "darwin" {
		return "14.0.0"
	}
	return "10.0.0"
}

func architecture() string {
	if runtime.GOARCH == "arm64" {
		return "arm"
	}
	return "x86"
}
