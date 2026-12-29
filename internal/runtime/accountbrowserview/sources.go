package accountbrowserview

import (
	"context"
	"os"

	"github.com/madou1217/ai_home/internal/runtime/accountbrowserhost"
	"github.com/madou1217/ai_home/internal/runtime/browsercookieimport"
	"github.com/madou1217/ai_home/internal/runtime/desktopbuild"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

// BrowserRuntime is one installed, signed Chromium browser the host can launch.
type BrowserRuntime struct {
	ID      string `json:"id"`
	Label   string `json:"label"`
	Version string `json:"version,omitempty"`
	Default bool   `json:"default"`
}

// CookieProfile is one selectable source profile, never a filesystem path.
type CookieProfile struct {
	ID         string `json:"id"`
	Name       string `json:"name"`
	HasCookies bool   `json:"hasCookies"`
}

// CookieSource is one installed browser that can supply cookies.
type CookieSource struct {
	ID       string          `json:"id"`
	Label    string          `json:"label"`
	Profiles []CookieProfile `json:"profiles"`
}

// BrowserSources is the startup picker contract. CookieImportSupported is false
// on hosts without a verified implementation, and the UI must not offer it.
type BrowserSources struct {
	CookieImportSupported bool             `json:"cookieImportSupported"`
	ServerProxyAvailable  bool             `json:"serverProxyAvailable"`
	Reason                string           `json:"reason,omitempty"`
	PermissionHint        string           `json:"permissionHint,omitempty"`
	Runtimes              []BrowserRuntime `json:"runtimes"`
	CookieSources         []CookieSource   `json:"cookieSources"`
}

// BrowserTab is one open page in a running source browser.
type BrowserTab struct {
	Title string `json:"title"`
	URL   string `json:"url"`
}

// Tabs lists pages from a running source browser without launching it.
func (s *Service) Tabs(ctx context.Context, browser string) ([]BrowserTab, error) {
	tabs, err := browsercookieimport.Tabs(ctx, browser)
	if err != nil {
		return nil, err
	}
	result := make([]BrowserTab, 0, len(tabs))
	for _, tab := range tabs {
		result = append(result, BrowserTab{Title: tab.Title, URL: tab.URL})
	}
	return result, nil
}

// Sources never launches a browser and never returns cookie values.
func (s *Service) Sources(ctx context.Context) BrowserSources {
	result := BrowserSources{
		Runtimes:      []BrowserRuntime{},
		CookieSources: []CookieSource{},
	}
	available := accountbrowserhost.AvailableBrowsers(ctx)
	for _, browser := range available {
		result.Runtimes = append(result.Runtimes, BrowserRuntime{
			ID:      browser.ID,
			Label:   browser.Vendor,
			Version: browser.Version,
			Default: browser.ID == accountbrowserhost.BrowserEdge,
		})
	}
	if len(result.Runtimes) > 0 && !result.Runtimes[0].Default {
		for index := range result.Runtimes {
			result.Runtimes[index].Default = index == 0
		}
	}
	sources, supported, reason := browsercookieimport.Sources()
	result.CookieImportSupported = supported
	result.Reason = reason
	if reason == "browser_cookie_import_permission_required" && s != nil {
		// The managed service is attributed to AI Home.app for all macOS TCC grants.
		result.PermissionHint = desktopbuild.CanonicalMacTCCAppBundle(projectedhome.ResolveHostHome(os.LookupEnv, os.UserHomeDir))
	}
	for _, source := range sources {
		profiles := make([]CookieProfile, 0, len(source.Profiles))
		for _, profile := range source.Profiles {
			profiles = append(profiles, CookieProfile{ID: profile.ID, Name: profile.Name, HasCookies: profile.HasCookies})
		}
		result.CookieSources = append(result.CookieSources, CookieSource{ID: source.ID, Label: source.Label, Profiles: profiles})
	}
	return result
}
