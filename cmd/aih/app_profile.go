package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/launcher"
	"github.com/madou1217/ai_home/internal/runtime/appcatalog"
	"github.com/madou1217/ai_home/internal/runtime/applaunch"
	"github.com/madou1217/ai_home/internal/runtime/launchprofile"
	"github.com/madou1217/ai_home/internal/runtime/netguard"
	"github.com/madou1217/ai_home/internal/runtime/proxyserve"
)

func (options appOptions) desktopTarget(id string) netguard.Target {
	return netguard.Target{Provider: id, Surface: "desktop", AccountRef: strings.TrimSpace(options.accountRef), InstanceSlot: strings.TrimSpace(options.instanceSlot)}
}

func (options appOptions) desktopSettings() launchprofile.DesktopSettings {
	input := launchprofile.DesktopSettings{Mode: options.networkMode, Selector: options.proxySelector, URL: options.proxyURL}
	if options.proxy {
		input.Proxy = &options.proxy
	}
	return input
}

// Resolve exactly like an app launch; keep literal IDs for stale entries or
// provider-specific targets that do not appear in the local app catalog.
func runAppProfile(ctx context.Context, runtime commandRuntime, homeDir string, options appOptions) error {
	if options.query == "" {
		return errors.New("--profile/--forget-profile 需要应用名或 ID")
	}
	catalog := appcatalog.NewWithOptions(appcatalog.Options{CachePath: appcatalog.CachePath(homeDir)})
	snapshot, err := catalog.List(ctx, options.refresh)
	if err != nil {
		return err
	}
	app, err := launcher.ResolveQuery(snapshot.Apps, options.query)
	if errors.Is(err, launcher.ErrNotFound) {
		app.ID = options.query
	} else if err != nil {
		return fmt.Errorf("应用匹配不唯一，请使用完整名称或 ID: %w", err)
	}
	provider := app.ID
	system := applaunch.ProxyModeFor(app) == applaunch.ProxyModeSystem
	target := options.desktopTarget(provider)
	store := launchprofile.New(homeDir)
	if options.forgetProfile {
		if err := store.Delete(target, nil); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "已重置 %s 的启动配置\n", provider)
		return nil
	}
	profile, found, err := store.Get(target)
	if err != nil {
		return err
	}
	if options.networkMode != "" || options.proxy {
		policy, err := options.desktopSettings().Apply(profile.Policy)
		if err != nil {
			return err
		}
		if system && policy.Mode != netguard.ModeDirect {
			return applaunch.ErrSystemNetwork
		}
		if reason := applaunch.StrictUnavailable(app); policy.Mode == netguard.ModeStrict && reason != "" && app.Path != "" {
			return errors.New(reason)
		}
		if policy.Proxy.Kind == netguard.ProxySelector {
			opts := proxyserve.Options{ServerURL: resolveManagementBaseURL(runtime), ManagementKey: func() string { return readEnv(runtime.lookupEnv, "AIH_SERVER_MANAGEMENT_KEY") }}
			policy.Proxy.Selector, err = opts.ProfileSelector(ctx, policy.Proxy.Selector)
			if err != nil {
				return err
			}
		}
		profile.Target = target
		profile.Policy = policy
		if _, err := store.Put(profile); err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "已保存 %s 的启动配置\n", provider)
		return nil
	}
	if !found {
		_, _ = fmt.Fprintf(runtime.stdout, "%s 还没有记住的启动配置\n", provider)
		return nil
	}
	if options.json {
		encoded, _ := json.MarshalIndent(profile, "", "  ")
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
		return nil
	}
	proxy := profile.Policy.Proxy
	proxyText := string(proxy.Kind)
	switch proxy.Kind {
	case netguard.ProxyURL:
		proxyText += " " + proxy.URL
	case netguard.ProxySelector:
		proxyText += " " + proxy.Selector
	case netguard.ProxyLocal:
		proxyText += " 本机入口"
	}
	network := string(profile.Policy.Mode)
	if system && proxy.Kind == netguard.ProxyDirect {
		network = applaunch.ProxyModeSystem.Label()
		proxyText = "不指定单应用代理"
	}
	if renderAppProfileHUD(runtime, provider, network, proxyText, profile) {
		return nil
	}
	_, _ = fmt.Fprintf(runtime.stdout, "应用: %s\n网络: %s\n代理: %s\n上次代理: %s\n上次出口: %s %s\n更新: %s\n",
		provider, network, proxyText,
		strings.TrimSpace(profile.LastProxy), strings.TrimSpace(profile.LastRegion), strings.TrimSpace(profile.LastExitIP),
		time.UnixMilli(profile.UpdatedAt).Format(time.RFC3339))
	return nil
}
