// Package launchflow composes the pieces every app launch shares: proxy
// options handed to applaunch and the instance row recorded for the desk.
// CLI and WebUI callers keep their own proxy resolution and guard attach;
// this package only removes duplicated launch bookkeeping.
package launchflow

import (
	"context"
	"crypto/sha256"
	"fmt"
	"strings"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/appproxyregion"
	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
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
	Target     netguard.Target
	Activation *applaunch.Activation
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

// ProfileDir keeps Chromium from handing different account/slot launches
// to one process even when both use the same proxy port. Never use a raw
// account or user-supplied slot as a path component.
func ProfileDir(app launcher.App, proxyURL, home string, target netguard.Target) string {
	dir := applaunch.ProfileDir(app, proxyURL, home)
	if dir == "" || (target.AccountRef == "" && target.InstanceSlot == "") {
		return dir
	}
	scope := sha256.Sum256([]byte(app.ID + "\x00" + target.AccountRef + "\x00" + target.InstanceSlot))
	return fmt.Sprintf("%s-%x", dir, scope[:12])
}

// Open starts the app with the resolved proxy, using the shared applaunch
// options (independent instance, sandbox, Chromium extra args).
func Open(ctx context.Context, options Options) (applaunch.ProxyMode, error) {
	return applaunch.OpenWithProxy(ctx, options.App, applaunch.ProxyOptions{
		Activation:  options.Activation,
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
	if activation := options.Activation; activation != nil && activation.PID > 1 {
		instance.PIDs = []int{activation.PID}
		instance.PIDStarts = map[int]int64{activation.PID: activation.StartedMicro}
		instance.Adopted = activation.Adopted
		instance.Executable = activation.Image
	}
	instance.AccountRef = options.Target.AccountRef
	instance.InstanceSlot = options.Target.InstanceSlot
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
