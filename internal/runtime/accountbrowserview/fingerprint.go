package accountbrowserview

import (
	"context"
	"errors"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
)

// fingerprintAttachment keeps the DevTools session that owns the emulation
// overrides. Chromium reverts setUserAgentOverride/locale/timezone when the
// session disconnects, so the connection must last for the whole surface.
type fingerprintAttachment struct {
	close func()
}

func (a *fingerprintAttachment) Close() {
	if a != nil && a.close != nil {
		a.close()
	}
}

// attachFingerprint loads or creates the profile fingerprint and applies it to
// the running page before the first navigation. Launch-time flags cannot carry
// locale/timezone/WebGL, so the values go through DevTools.
func attachFingerprint(ctx context.Context, profileDir, targetURL string, browser accountbrowserhost.BrowserIdentity) (browserfingerprint.Fingerprint, *fingerprintAttachment, error) {
	fp, err := browserfingerprint.LoadOrCreate(profileDir, browser)
	if err != nil {
		return browserfingerprint.Fingerprint{}, nil, err
	}
	session, closeSession, err := dialCDP(ctx, targetURL)
	if err != nil {
		return fp, nil, err
	}
	if err := session.call(ctx, "Network.enable", nil); err != nil {
		closeSession()
		return fp, nil, err
	}
	if err := session.call(ctx, "Page.enable", nil); err != nil {
		closeSession()
		return fp, nil, err
	}
	if _, err := session.callWithResult(ctx, "Network.setUserAgentOverride", map[string]any{
		"userAgent":         fp.UserAgent,
		"acceptLanguage":    fp.Locale,
		"platform":          fp.Platform,
		"userAgentMetadata": browserfingerprint.UserAgentMetadata(fp),
	}); err != nil {
		closeSession()
		return fp, nil, err
	}
	// Locale/timezone overrides are best-effort: older builds may not expose
	// them, and the profile is still usable without them.
	_, _ = session.callWithResult(ctx, "Emulation.setLocaleOverride", map[string]any{"locale": fp.Locale})
	_, _ = session.callWithResult(ctx, "Emulation.setTimezoneOverride", map[string]any{"timezoneId": fp.Timezone})
	if _, err := session.callWithResult(ctx, "Page.addScriptToEvaluateOnNewDocument", map[string]any{
		"source": browserfingerprint.Script(fp),
	}); err != nil {
		closeSession()
		return fp, nil, err
	}
	return fp, &fingerprintAttachment{close: closeSession}, nil
}

// Fingerprint returns the profile's persisted fingerprint for the picker. It
// creates one on first read, using the installed browser version.
func (s *Service) Fingerprint(ctx context.Context, profileDir, browserID string) (browserfingerprint.Fingerprint, error) {
	if !filepath.IsAbs(profileDir) {
		return browserfingerprint.Fingerprint{}, surfaceFailure("browser_storage_unavailable")
	}
	identity, err := installedBrowserIdentity(ctx, browserID)
	if err != nil {
		return browserfingerprint.Fingerprint{}, err
	}
	return browserfingerprint.LoadOrCreate(profileDir, identity)
}

// UpdateFingerprint applies explicit editor choices. The profile must be idle;
// the next start applies them without changing the seed again.
func (s *Service) UpdateFingerprint(ctx context.Context, profileDir, browserID string, patch browserfingerprint.UpdatePatch) (browserfingerprint.Fingerprint, error) {
	if !filepath.IsAbs(profileDir) {
		return browserfingerprint.Fingerprint{}, surfaceFailure("browser_storage_unavailable")
	}
	s.mu.Lock()
	active := s.active[profileDir]
	s.mu.Unlock()
	if active {
		return browserfingerprint.Fingerprint{}, ErrBusy
	}
	preferred := strings.TrimSpace(patch.BrowserID)
	if preferred == "" {
		preferred = browserID
	}
	identity, err := installedBrowserIdentity(ctx, preferred)
	if err != nil {
		return browserfingerprint.Fingerprint{}, err
	}
	return browserfingerprint.Update(profileDir, identity, patch)
}

// ResetFingerprint discards the seed. A running profile keeps its applied
// values, so reset is rejected while that profile is active.
func (s *Service) ResetFingerprint(ctx context.Context, profileDir string) error {
	if !filepath.IsAbs(profileDir) {
		return surfaceFailure("browser_storage_unavailable")
	}
	s.mu.Lock()
	active := s.active[profileDir]
	s.mu.Unlock()
	if active {
		return ErrBusy
	}
	return browserfingerprint.Reset(profileDir)
}

func installedBrowserIdentity(ctx context.Context, browserID string) (accountbrowserhost.BrowserIdentity, error) {
	wanted := accountbrowserhost.NormalizeVendor(browserID)
	browsers := accountbrowserhost.AvailableBrowsers(ctx)
	for _, browser := range browsers {
		if browser.ID == wanted {
			return browser, nil
		}
	}
	if len(browsers) > 0 && strings.TrimSpace(browserID) == "" {
		return browsers[0], nil
	}
	return accountbrowserhost.BrowserIdentity{}, errors.New("browser_fingerprint_unavailable")
}
