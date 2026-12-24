package aihserver

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountauth"
	"github.com/madou1217/ai_home/internal/runtime/accountbrowser"
	"github.com/madou1217/ai_home/internal/runtime/accountbrowserview"
	"github.com/madou1217/ai_home/internal/runtime/appproxyserve"
	"github.com/madou1217/ai_home/internal/runtime/browserfingerprint"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/outboundproxy"
	"github.com/madou1217/ai_home/internal/runtime/proxyserve"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountbrowserapi"
	"github.com/madou1217/ai_home/internal/transport/http/webuiaccountbrowserliveapi"
)

type accountBrowserLiveScopeResolver struct {
	authority webuiaccountbrowserapi.Authority
	runtime   *accountbrowser.Service
	egress    *runtimeegress.Manager
	jobs      *accountauth.Service
	proxyPool *outboundproxy.Manager
	proxies   *appproxyserve.Provider
	homeDir   string
}

// SupportsJobScope reports whether this host can resolve per-job OAuth browser
// profiles. New OAuth jobs have no accountRef until the callback creates the
// account, so the browser must not fall back to the shared task profile.
func (r accountBrowserLiveScopeResolver) SupportsJobScope() bool {
	return r.jobs != nil && r.homeDir != ""
}

// ServerProxyURL is the credential-free endpoint of the host's egress pool.
// The browser start picker uses it only to offer "route through this Server".
func (r accountBrowserLiveScopeResolver) ServerProxyURL() string {
	if r.proxyPool == nil {
		return ""
	}
	return strings.TrimSpace(r.proxyPool.Status().ProxyURL)
}

// ResolveTask returns the project-studio scope. An instance ID selects a
// separate private profile so multiple browser tabs can run concurrently;
// without one the historical live-host profile is kept.
func (r accountBrowserLiveScopeResolver) ResolveTask(ctx context.Context, instance string) (webuiaccountbrowserliveapi.Scope, error) {
	if r.homeDir == "" {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	if instance == "" {
		liveHost := filepath.Join(r.homeDir, "run", "account-browser", "live-host")
		return r.withProfileProxy(ctx, webuiaccountbrowserliveapi.Scope{
			Kind:         webuiaccountbrowserliveapi.ScopeTask,
			TombstoneDir: liveHost,
		}, liveHost)
	}
	base := filepath.Join(r.homeDir, "run", "account-browser", "instances")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	info, err := os.Lstat(base)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	dir := filepath.Join(base, instance)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	dirInfo, err := os.Lstat(dir)
	if err != nil || !dirInfo.IsDir() || dirInfo.Mode()&os.ModeSymlink != 0 || dirInfo.Mode().Perm()&0o077 != 0 {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	return r.withProfileProxy(ctx, webuiaccountbrowserliveapi.Scope{
		Kind:         webuiaccountbrowserliveapi.ScopeTask,
		DataDir:      dir,
		TombstoneDir: dir,
	}, dir)
}

// withProfileProxy applies the profile's explicit proxy preset as hints. It
// never starts an entry: fingerprint/resume reads must stay usable even when
// the selected exit is temporarily unreachable. BindProxy resolves the hints
// on the launch path and fails closed if the exit cannot be established.
func (r accountBrowserLiveScopeResolver) withProfileProxy(_ context.Context, scope webuiaccountbrowserliveapi.Scope, dir string) (webuiaccountbrowserliveapi.Scope, error) {
	fp, ok := browserfingerprint.Read(dir)
	if !ok {
		return scope, nil
	}
	if selector := strings.TrimSpace(fp.ProxySelector); selector != "" {
		scope.ProxyURL = ""
		scope.ProxyRequired = true
		scope.ProxySelector = selector
		scope.ProxyMode = "selector"
		return scope, nil
	}
	switch strings.ToLower(strings.TrimSpace(fp.ProxyMode)) {
	case "direct":
		scope.ProxyURL = ""
		scope.ProxyRequired = false
		scope.ProxySelector = ""
		scope.ProxyMode = "direct"
	case "server":
		scope.ProxyURL = ""
		scope.ProxyRequired = true
		scope.ProxySelector = ""
		scope.ProxyMode = "server"
	}
	return scope, nil
}

// BindProxy resolves a profile's proxy hint to a live local entry. It runs
// only when a browser is about to launch.
func (r accountBrowserLiveScopeResolver) BindProxy(ctx context.Context, scope webuiaccountbrowserliveapi.Scope) (webuiaccountbrowserliveapi.Scope, error) {
	if strings.TrimSpace(scope.ProxyURL) != "" {
		scope.ProxyRequired = true
		return scope, nil
	}
	if selector := strings.TrimSpace(scope.ProxySelector); selector != "" {
		if r.proxies == nil {
			return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrProxyUnavailable
		}
		// The exit probe can fail transiently (a slow node or a lease handoff);
		// retry once before refusing the session.
		for attempt := 0; attempt < 2; attempt++ {
			entry, err := r.proxies.Ensure(ctx, selector)
			if err == nil && strings.TrimSpace(entry.URL) != "" {
				scope.ProxyURL = entry.URL
				scope.ProxyRequired = true
				return scope, nil
			}
			if attempt == 0 {
				select {
				case <-ctx.Done():
					return webuiaccountbrowserliveapi.Scope{}, ctx.Err()
				case <-time.After(700 * time.Millisecond):
				}
			}
		}
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrProxyUnavailable
	}
	if strings.EqualFold(scope.ProxyMode, "server") {
		if r.proxyPool == nil {
			return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrProxyUnavailable
		}
		proxyURL := strings.TrimSpace(r.proxyPool.Status().ProxyURL)
		if proxyURL == "" {
			return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrProxyUnavailable
		}
		scope.ProxyURL = proxyURL
		scope.ProxyRequired = true
	}
	return scope, nil
}

// WarmProxy starts the selected exit's local entry so the first precheck only
// pays the network sample, not the entry/lease startup.
func (r accountBrowserLiveScopeResolver) WarmProxy(ctx context.Context, selector string) error {
	if r.proxies == nil || strings.TrimSpace(selector) == "" {
		return webuiaccountbrowserliveapi.ErrProxyUnavailable
	}
	entry, err := r.proxies.Ensure(ctx, selector)
	if err != nil || strings.TrimSpace(entry.URL) == "" {
		return webuiaccountbrowserliveapi.ErrProxyUnavailable
	}
	return nil
}

// ProbeProxy checks one exit through its own local entry. It never falls back
// to the host's direct route and never launches a browser.
func (r accountBrowserLiveScopeResolver) ProbeProxy(ctx context.Context, selector string) (webuiaccountbrowserliveapi.ProxyProbeResult, error) {
	started := time.Now()
	var out webuiaccountbrowserliveapi.ProxyProbeResult
	finish := func() webuiaccountbrowserliveapi.ProxyProbeResult {
		out.ElapsedMs = time.Since(started).Milliseconds()
		return out
	}
	if r.proxies == nil || strings.TrimSpace(selector) == "" {
		out.Error = "proxy_unavailable"
		return finish(), nil
	}
	entry, err := r.proxies.Ensure(ctx, selector)
	if err != nil || strings.TrimSpace(entry.URL) == "" {
		out.Error = "proxy_unavailable"
		return finish(), nil
	}
	proxyURL, err := url.Parse(entry.URL)
	if err != nil || proxyURL.Host == "" {
		out.Error = "proxy_unavailable"
		return finish(), nil
	}
	transport := &http.Transport{
		Proxy:                 http.ProxyURL(proxyURL),
		TLSHandshakeTimeout:   6 * time.Second,
		ResponseHeaderTimeout: 6 * time.Second,
	}
	client := &http.Client{Transport: transport, Timeout: 8 * time.Second}
	defer transport.CloseIdleConnections()

	// The address lookup and the Google request are independent; run them in
	// parallel so a warm entry answers in roughly one request's time.
	var (
		ip         string
		available  bool
		challenged bool
		status     int
		googleErr  string
		wg         sync.WaitGroup
	)
	wg.Add(2)
	go func() {
		defer wg.Done()
		ipCtx, cancel := context.WithTimeout(ctx, 4*time.Second)
		defer cancel()
		request, reqErr := http.NewRequestWithContext(ipCtx, http.MethodGet, "https://api.ipify.org", nil)
		if reqErr != nil {
			return
		}
		response, reqErr := client.Do(request)
		if reqErr != nil {
			return
		}
		raw, _ := io.ReadAll(io.LimitReader(response.Body, 64))
		_ = response.Body.Close()
		ip = strings.TrimSpace(string(raw))
	}()
	go func() {
		defer wg.Done()
		googleCtx, cancel := context.WithTimeout(ctx, 6*time.Second)
		defer cancel()
		request, reqErr := http.NewRequestWithContext(googleCtx, http.MethodGet,
			"https://www.google.com/search?q=aih+exit+check&hl=en&gl=us&num=1", nil)
		if reqErr != nil {
			googleErr = "google_unreachable"
			return
		}
		request.Header.Set("User-Agent", "Mozilla/5.0 (Macintosh; Intel Mac OS X 10_15_7) AppleWebKit/537.36 (KHTML, like Gecko) Chrome/131.0.0.0 Safari/537.36")
		request.Header.Set("Accept-Language", "en-US,en;q=0.9")
		response, reqErr := client.Do(request)
		if reqErr != nil {
			googleErr = "google_unreachable"
			// A completed ipify request still proves the exit is alive.
			return
		}
		// A challenge is a redirect to /sorry or a rate limit; the final URL is
		// enough, so the (large) result page body is never read.
		available = true
		status = response.StatusCode
		challenged = strings.Contains(response.Request.URL.Path, "/sorry") ||
			response.StatusCode == http.StatusTooManyRequests
		_ = response.Body.Close()
	}()
	wg.Wait()
	out.IP = ip
	out.Available = available
	out.Challenged = challenged
	out.HTTPStatus = status
	if !available {
		out.Error = googleErr
		if out.Error == "" {
			out.Error = "google_unreachable"
		}
	}
	return finish(), nil
}

func (r accountBrowserLiveScopeResolver) resolveJob(ctx context.Context, jobID string) (webuiaccountbrowserliveapi.Scope, error) {
	jobID = strings.TrimSpace(jobID)
	if len(jobID) < 8 || len(jobID) > 80 {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	for _, char := range jobID {
		if (char < 'a' || char > 'z') && (char < 'A' || char > 'Z') && (char < '0' || char > '9') && char != '-' && char != '_' {
			return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
		}
	}
	job, err := r.jobs.GetJob(ctx, jobID)
	if err != nil {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	if job.AuthMode() != "oauth-browser" || job.AccountRef() != "" {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	switch job.Status() {
	case accountauth.StatusPending, accountauth.StatusProcessing:
	default:
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	base := filepath.Join(r.homeDir, "run", "account-browser", "pending")
	if err := os.MkdirAll(base, 0o700); err != nil {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	dir := filepath.Join(base, jobID)
	if err := os.Mkdir(dir, 0o700); err != nil && !errors.Is(err, os.ErrExist) {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	scope := webuiaccountbrowserliveapi.Scope{Kind: webuiaccountbrowserliveapi.ScopeJob, DataDir: dir, TombstoneDir: dir}
	// A new account has no egress binding yet, but the authorize page may only
	// be reachable through the server's configured outbound proxy. Use the same
	// proxy pool the server uses for upstream calls; an empty pool stays direct.
	if r.proxyPool != nil {
		if proxyURL := strings.TrimSpace(r.proxyPool.Status().ProxyURL); proxyURL != "" {
			scope.ProxyURL = proxyURL
		}
	}
	return r.withProfileProxy(ctx, scope, dir)
}

func (r accountBrowserLiveScopeResolver) Resolve(ctx context.Context, request webuiaccountbrowserliveapi.ScopeRequest) (webuiaccountbrowserliveapi.Scope, error) {
	if request.Scope == webuiaccountbrowserliveapi.ScopeJob {
		if r.jobs == nil || r.homeDir == "" {
			return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
		}
		return r.resolveJob(ctx, request.AuthJob)
	}
	if request.Scope != webuiaccountbrowserliveapi.ScopeAccount || r.authority == nil || r.runtime == nil {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	identity, err := r.authority.Resolve(ctx, request.Provider, request.AccountRef)
	if err != nil {
		return webuiaccountbrowserliveapi.Scope{}, err
	}
	_, dataDir, _, err := r.runtime.EnsureDataDir(ctx, identity)
	if err != nil {
		return webuiaccountbrowserliveapi.Scope{}, err
	}
	// A brand-new OAuth account keeps the browser profile of the login job, so
	// the account browser opens with the session the user just established.
	if jobID, ok := accountbrowser.BoundJobProfile(r.homeDir, identity.Provider, identity.AccountRef); ok {
		pending := filepath.Join(r.homeDir, "run", "account-browser", "pending", jobID)
		if info, statErr := os.Lstat(pending); statErr == nil && info.IsDir() && info.Mode()&os.ModeSymlink == 0 {
			dataDir = pending
		}
	}
	scope := webuiaccountbrowserliveapi.Scope{Kind: webuiaccountbrowserliveapi.ScopeAccount, DataDir: dataDir, TombstoneDir: dataDir}
	if r.egress == nil {
		return scope, nil
	}
	resolved, resolveErr := r.egress.ResolveAccountEgress(ctx, runtimeegress.ResolveAccountEgressOptions{
		Provider: request.Provider, AccountRef: request.AccountRef, SkipProbe: false,
	})
	if resolveErr != nil {
		return webuiaccountbrowserliveapi.Scope{}, resolveErr
	}
	if !resolved.Bound || resolved.Direct {
		// The account has no egress binding, but the profile may still carry
		// an explicit proxy preset that must not be dropped.
		return r.withProfileProxy(ctx, scope, dataDir)
	}
	scope.ProxyRequired = true
	if !resolved.OK || resolved.ProxyServer == "" {
		return webuiaccountbrowserliveapi.Scope{}, webuiaccountbrowserliveapi.ErrScopeUnavailable
	}
	scope.ProxyURL = resolved.ProxyServer
	return r.withProfileProxy(ctx, scope, dataDir)
}

// Live surfaces keep task scope for the studio, while account scope is selected
// only after the server resolves Provider+accountRef and the durable profile.

func buildWebUIAccountBrowserLiveRoutes(deps webuiRouteDependencies) ([]webuiRoute, error) {
	if deps.Authorizer == nil || deps.AIHomeDir == "" {
		return nil, nil
	}
	runtime := accountbrowserview.New(accountbrowserview.Options{AIHomeDir: deps.AIHomeDir})
	profileRuntime, err := accountbrowser.NewService(accountbrowser.Options{AIHomeDir: deps.AIHomeDir})
	if err != nil {
		return nil, err
	}
	proxyEntries := appproxyserve.New(proxyserve.Options{
		AIHomeDir:     deps.AIHomeDir,
		ServerURL:     deps.SelfBaseURL,
		ManagementKey: deps.ManagementKey,
		LogDir:        filepath.Join(deps.AIHomeDir, "logs", "browser-proxy"),
		// The browser owns long-lived sessions but has no app-desk consumer
		// row; keep its entry until the server restarts.
		PersistentAppEntries: true,
	})
	var scopeResolver webuiaccountbrowserliveapi.ScopeResolver
	if deps.Store != nil {
		authority := webuiaccountbrowserapi.AccountAuthority{
			Accounts: deps.Store,
			ServerID: func(ctx context.Context) (string, error) {
				return webuiaccountbrowserapi.ReadServerID(ctx, deps.AIHomeDir)
			},
		}
		scopeResolver = accountBrowserLiveScopeResolver{authority: authority, runtime: profileRuntime, egress: deps.EgressManager, jobs: deps.AuthJobs, proxyPool: deps.ProxyPool, proxies: proxyEntries, homeDir: deps.AIHomeDir}
	}
	handler, err := webuiaccountbrowserliveapi.NewHandler(webuiaccountbrowserliveapi.Dependencies{
		Authorizer:    deps.Authorizer,
		Runtime:       runtime,
		ScopeResolver: scopeResolver,
	})
	if err != nil {
		return nil, err
	}
	return []webuiRoute{
		{Pattern: "GET " + webuiaccountbrowserliveapi.BasePath, Handler: handler},
		{Pattern: "GET " + webuiaccountbrowserliveapi.BasePath + "/capabilities", Handler: handler},
		{Pattern: "GET " + webuiaccountbrowserliveapi.BasePath + "/sources", Handler: handler},
		{Pattern: "GET " + webuiaccountbrowserliveapi.BasePath + "/tabs", Handler: handler},
		{Pattern: "GET " + webuiaccountbrowserliveapi.BasePath + "/sessions", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/sessions/delete", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/proxy-probe", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/proxy-warm", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/resume", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/fingerprint", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/fingerprint/update", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/fingerprint/reset", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/import-file", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/import-tab", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/stream", Handler: handler},
		{Pattern: "POST " + webuiaccountbrowserliveapi.BasePath + "/command", Handler: handler},
	}, nil
}
