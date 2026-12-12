// Package launchflow composes the pieces every app launch shares: proxy
// options handed to applaunch and the instance row recorded for the desk.
// CLI and WebUI callers keep their own proxy resolution and guard attach;
// this package only removes duplicated launch bookkeeping.
package launchflow

import (
	"context"
	"strings"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
)

// Entry describes a selector-backed proxy entry for the recorded row.
type Entry struct {
	Selector string
	Country  string
	CityCode string
	Region   string
	PID      int
}

// Options is one launch attempt after the caller resolved the proxy.
type Options struct {
	Home       string
	App        launcher.App
	ProxyURL   string
	ProfileDir string
	ExtraArgs  []string
	Sandbox    bool
	Strict     bool
	HoldFor    func(pid int) error
	EgressIP   string
	Entry      Entry
}

// Open starts the app with the resolved proxy, using the shared applaunch
// options (independent instance, sandbox, Chromium extra args).
func Open(ctx context.Context, options Options) (applaunch.ProxyMode, error) {
	return applaunch.OpenWithProxy(ctx, options.App, applaunch.ProxyOptions{
		URL:         strings.TrimSpace(options.ProxyURL),
		AIHomeDir:   options.Home,
		ProfileDir:  options.ProfileDir,
		ExtraArgs:   options.ExtraArgs,
		Independent: true,
		Sandbox:     options.Sandbox,
		HoldFor:     options.HoldFor,
	})
}

// Record builds and persists the desk row for a successful launch. Selector
// entries keep their lease labels; other proxies resolve the region.
func Record(ctx context.Context, options Options, mode applaunch.ProxyMode) (appsessions.Instance, error) {
	instance := appsessions.NewInstance(
		options.App,
		appsessions.ExecutableFor(options.App),
		options.ProfileDir,
		strings.TrimSpace(options.ProxyURL),
		string(mode),
	)
	instance.EgressIP = strings.TrimSpace(options.EgressIP)
	if options.Strict {
		// Fail closed on restart even when remembering was disabled or the
		// following SetGuard write fails. A confirmed attach clears this flag.
		instance.GuardError = "严格隔离登记尚未确认"
	}
	if entry := options.Entry; entry.Selector != "" {
		instance.ProxySelector = entry.Selector
		instance.ProxyPID = entry.PID
		instance.ProxyCountry = entry.Country
		instance.ProxyCity = entry.CityCode
		instance.ProxyRegion = entry.Region
	} else {
		instance.ProxyCountry, instance.ProxyCity, instance.ProxyRegion = appproxyregion.Resolve(ctx, options.Home, options.ProxyURL)
	}
	return appsessions.New(options.Home).Add(ctx, instance)
}
