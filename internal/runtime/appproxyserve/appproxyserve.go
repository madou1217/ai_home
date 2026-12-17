// Package appproxyserve provides temporary, per-selector local proxy entries
// for app launches.
//
// An app that asks for `us,jp,exclude:cn` or a specific node cannot share the
// single resident 6152 entry, because that entry has one upstream. This package
// owns a proxyserve.Pool: each selector gets its own local HTTP entry on an
// OS-assigned port, with the selector's own rotation/self-heal semantics.
package appproxyserve

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/appsessions"
	"github.com/madou1217/ai_home/internal/runtime/proxyendpoints"
	"github.com/madou1217/ai_home/internal/runtime/proxyregion"
	"github.com/madou1217/ai_home/internal/runtime/proxyserve"
)

// Entry is the launch-facing view of one temporary proxy entry.
type Entry struct {
	URL      string `json:"url"`
	Name     string `json:"name,omitempty"`
	Selector string `json:"selector"`
	Country  string `json:"country,omitempty"`
	CityCode string `json:"cityCode,omitempty"`
	Region   string `json:"region,omitempty"`
	PID      int    `json:"pid,omitempty"`
}

// Provider wraps a proxy entry pool.
type Provider struct {
	pool      *proxyserve.Pool
	aiHomeDir string
}

// New creates a provider that will start `aih proxy serve` children.
func New(options proxyserve.Options) *Provider {
	return &Provider{pool: proxyserve.NewPool(options), aiHomeDir: options.AIHomeDir}
}

// NewWithPool wraps an existing pool (the server shares one across launches).
func NewWithPool(pool *proxyserve.Pool, aiHomeDir string) *Provider {
	return &Provider{pool: pool, aiHomeDir: aiHomeDir}
}

// ProfileSelector resolves a profile choice without starting an entry.
func (provider *Provider) ProfileSelector(ctx context.Context, raw string) (string, error) {
	if provider == nil || provider.pool == nil {
		return "", proxyserve.ErrStartFailed
	}
	return provider.pool.ProfileSelector(ctx, raw)
}

// Ensure returns a live entry for selector, starting it on a random port if
// this is the first app using that selection.
func (provider *Provider) Ensure(ctx context.Context, selector string) (Entry, error) {
	selector = strings.TrimSpace(selector)
	if provider == nil || provider.pool == nil {
		return Entry{}, proxyserve.ErrStartFailed
	}
	view, err := provider.pool.Ensure(ctx, selector)
	if err != nil {
		return Entry{}, err
	}
	return entryFor(view), nil
}

// EntryKey identifies one temporary listener shared by running apps.
type EntryKey struct {
	Selector string
	Port     int
}

// TemporaryKey recognizes selector launches (including auto/pool). Only the
// local HTTP listener can be rebuilt; a custom proxy using the same port on
// another host is not a consumer of this entry.
func TemporaryKey(aiHomeDir string, instance appsessions.Instance) EntryKey {
	endpoint, err := url.Parse(strings.TrimSpace(instance.ProxyURL))
	if err != nil || endpoint.Scheme != "http" || endpoint.Hostname() != "127.0.0.1" {
		return EntryKey{}
	}
	selector := strings.TrimSpace(instance.ProxySelector)
	if selector == "" {
		if instance.ProxyPID <= 1 {
			return EntryKey{}
		}
		// Legacy URL metadata alone cannot distinguish auto/pool from the
		// resident proxy. Never claim that listener as a temporary entry.
		info, ok := proxyendpoints.Lookup(aiHomeDir, instance.ProxyURL)
		if !ok || info.PID != instance.ProxyPID {
			return EntryKey{}
		}
		selector = strings.TrimSpace(info.Selector)
		switch strings.ToLower(selector) {
		case "", "auto", "pool":
			return EntryKey{}
		}
	}
	port, err := strconv.Atoi(endpoint.Port())
	if err != nil || port <= 0 || port > 65535 {
		return EntryKey{Selector: selector}
	}
	return EntryKey{Selector: selector, Port: port}
}

// SessionEntry records the same proxy process and location for all its users.
func (entry Entry) SessionEntry() appsessions.ProxyEntry {
	return appsessions.ProxyEntry{
		URL: entry.URL, Selector: entry.Selector, PID: entry.PID,
		Country: entry.Country, City: entry.CityCode, Region: entry.Region,
	}
}

// Restore runs after a server start: every active app whose temporary proxy
// entry died is restarted on the port recorded in its launch. Server restarts
// must not leave already-open browsers without an upstream.
func (provider *Provider) Restore(ctx context.Context, aiHomeDir string) {
	if provider == nil || provider.pool == nil || strings.TrimSpace(aiHomeDir) == "" {
		return
	}
	store := appsessions.New(aiHomeDir)
	instances, err := store.List(ctx)
	if err != nil {
		return
	}
	// Resolve every consumer before starting any listener: a successful Ensure
	// makes the port look healthy and may replace its published metadata.
	groups := make(map[EntryKey][]appsessions.Instance)
	var keys []EntryKey // Preserve the newest-first order of the session store.
	for _, instance := range instances {
		if !instance.Proxied || !instance.ActiveNow() {
			continue
		}
		key := TemporaryKey(aiHomeDir, instance)
		if key.Port == 0 {
			continue
		}
		if len(groups[key]) == 0 {
			keys = append(keys, key)
		}
		groups[key] = append(groups[key], instance)
	}
	for _, key := range keys {
		if endpointAlive(fmt.Sprintf("http://127.0.0.1:%d", key.Port)) {
			continue
		}
		entry, ensureErr := provider.EnsureOnPort(ctx, key.Selector, key.Port)
		if ensureErr != nil {
			continue
		}
		_, _ = store.ReplaceProxyEntries(groups[key], entry.SessionEntry())
	}
}

func endpointAlive(rawURL string) bool {
	endpoint, err := url.Parse(strings.TrimSpace(rawURL))
	if err != nil || endpoint == nil || endpoint.Host == "" {
		return false
	}
	connection, err := net.DialTimeout("tcp", endpoint.Host, 300*time.Millisecond)
	if err != nil {
		return false
	}
	_ = connection.Close()
	return true
}

// RestartOnPort force-replaces the entry on the app's existing port.
func (provider *Provider) RestartOnPort(ctx context.Context, selector string, port int) (Entry, error) {
	selector = strings.TrimSpace(selector)
	if provider == nil || provider.pool == nil {
		return Entry{}, proxyserve.ErrStartFailed
	}
	if selector == "" {
		return Entry{}, proxyserve.ErrSelectorInvalid
	}
	view, err := provider.pool.RestartOnPort(ctx, selector, port)
	if err == nil {
		return entryFor(view), nil
	}
	// A responding endpoint is not evidence of a successful renewal. Do
	// not adopt the PID of an unrelated service or a CLI owned by another task.
	return Entry{}, err
}

// EnsureOnPort restarts the entry on the port the running app already uses.
func (provider *Provider) EnsureOnPort(ctx context.Context, selector string, port int) (Entry, error) {
	selector = strings.TrimSpace(selector)
	if provider == nil || provider.pool == nil {
		return Entry{}, proxyserve.ErrStartFailed
	}
	view, err := provider.pool.EnsureOnPort(ctx, selector, port)
	if err != nil {
		return Entry{}, err
	}
	return entryFor(view), nil
}

func entryFor(view proxyserve.View) Entry {
	country, cityCode := proxyregion.ParseNodeLabel(view.Name)
	return Entry{
		URL:      view.HTTPURL,
		Name:     view.Name,
		Selector: view.Selector,
		Country:  country,
		CityCode: cityCode,
		Region:   proxyregion.RegionLabel(country, cityCode),
		PID:      view.PID,
	}
}

// Stop terminates the entry for selector.
func (provider *Provider) Stop(selector string) {
	if provider == nil || provider.pool == nil {
		return
	}
	provider.pool.Stop(selector)
}

// StopAll terminates every temporary entry owned by this provider.
func (provider *Provider) StopAll() {
	if provider == nil || provider.pool == nil {
		return
	}
	provider.pool.StopAll()
}
