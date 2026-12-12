package remotedesktop

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"
	"github.com/madou1217/ai_home/internal/remoteconnector"
)

// ExpectedHostHeader lets the receiving server reject a repointed tunnel before acting.
const ExpectedHostHeader = "X-Aih-Desktop-Host-Id"

// ManagementRoute is server-side only. Profiles are doors to a host, not its identity.
type ManagementRoute struct {
	HostID, ProfileID, ProfileName, Endpoint string
	legacy                                   bool
	ManagementKey                            string `json:"-"`
}

type DesktopHost struct {
	ID       string `json:"id"`
	Platform string `json:"platform"`
	Name     string `json:"name"`
	Online   bool   `json:"online"`
	routes   []ManagementRoute
}

// DiscoverHosts uses the same authenticated transport as session preparation.
// Do not group by a shared management key, OS, hostname or human-written label.
func DiscoverHosts(ctx context.Context, home, localID string, profiles []ManagementRoute) []DesktopHost {
	ctx, cancel := context.WithTimeout(ctx, 8*time.Second)
	defer cancel()
	client := networktransport.NewTailscaleHTTPClient(home, 4*time.Second)
	defer client.CloseIdleConnections()
	type result struct {
		host    DesktopHost
		route   ManagementRoute
		elapsed time.Duration
	}
	var wg sync.WaitGroup
	slots := make(chan struct{}, 8)
	results := make(chan result, len(profiles))
schedule:
	for _, route := range profiles {
		if route.ProfileID == "" || route.ProfileID == "local-default" || route.ManagementKey == "" || !canProbeRoute(route.Endpoint) {
			continue
		}
		select {
		case slots <- struct{}{}:
		case <-ctx.Done():
			break schedule
		}
		wg.Add(1)
		go func() {
			defer wg.Done()
			defer func() { <-slots }()
			probeCtx, stop := context.WithTimeout(ctx, 4*time.Second)
			defer stop()
			start := time.Now()
			host := probeHost(probeCtx, client, &route)
			if host.ID != "" && host.ID != localID {
				route.HostID = host.ID
				results <- result{host, route, time.Since(start)}
			}
		}()
	}
	wg.Wait()
	close(results)
	var verified []result
	for item := range results {
		verified = append(verified, item)
	}
	sort.Slice(verified, func(i, j int) bool {
		a, b := verified[i], verified[j]
		if a.host.ID != b.host.ID {
			return a.host.ID < b.host.ID
		}
		if a.host.Online != b.host.Online {
			return a.host.Online
		}
		return a.elapsed < b.elapsed
	})
	hosts := make([]DesktopHost, 0)
	for _, item := range verified {
		if len(hosts) == 0 || hosts[len(hosts)-1].ID != item.host.ID {
			hosts = append(hosts, item.host)
		}
		host := &hosts[len(hosts)-1]
		if item.host.Online {
			host.routes = append(host.routes, item.route)
		}
	}
	return hosts
}

func canProbeRoute(endpoint string) bool {
	if network.ValidateEndpoint(endpoint) == nil {
		return true
	}
	// The dedicated Tailnet dialer checks the online peer and never falls back
	// to ordinary TCP for these saved, overlay-only management addresses.
	u, err := url.Parse(endpoint)
	return err == nil && u.Scheme == "http" && u.User == nil && u.RawQuery == "" && u.Fragment == "" && networktransport.IsTailscaleHost(u.Hostname())
}

func (route ManagementRoute) get(ctx context.Context, client *http.Client, path string, dst any) bool {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, route.Endpoint+path, nil)
	if err != nil {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+route.ManagementKey)
	res, err := client.Do(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	return res.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(dst) == nil
}

// Older hosts expose their durable server identity on the connector listing,
// but not yet on host/info. Only decode its serverId.
func (route ManagementRoute) legacyID(ctx context.Context, client *http.Client) string {
	var identity struct {
		ServerID string `json:"serverId"`
	}
	if !route.get(ctx, client, remoteconnector.ManagementPath, &identity) {
		return ""
	}
	return strings.TrimSpace(identity.ServerID)
}

func probeHost(ctx context.Context, client *http.Client, route *ManagementRoute) DesktopHost {
	var info struct {
		ServerID string        `json:"serverId"`
		Local    LocalHostInfo `json:"local"`
	}
	if !route.get(ctx, client, "/v1/management/webui/remote-desktop/host/info", &info) || !info.Local.HostInstalled {
		return DesktopHost{}
	}
	if info.ServerID == "" {
		route.legacy = true
		info.ServerID = route.legacyID(ctx, client)
	}
	return DesktopHost{ID: strings.TrimSpace(info.ServerID), Platform: info.Local.Platform, Name: info.Local.HostName, Online: info.Local.HostOnline}
}

func RoutesForHost(hosts []DesktopHost, id string) ([]ManagementRoute, error) {
	for _, host := range hosts {
		if (host.ID == id || id == "" && len(hosts) == 1) && len(host.routes) > 0 {
			return host.routes, nil
		}
	}
	return nil, errors.New("远端主机不可用，请检查网络及 Apollo 或 Sunshine 是否正在运行")
}

// Recheck on the same authenticated client before use. A tunnel originally
// pointing at a modern host could now lead to a peer that ignores the header.
func (route ManagementRoute) authorize(ctx context.Context, client *http.Client, header http.Header) error {
	var identity struct {
		ServerID string `json:"serverId"`
	}
	if route.legacy {
		identity.ServerID = route.legacyID(ctx, client)
	} else if !route.get(ctx, client, "/v1/management/webui/remote-desktop/host/info", &identity) {
		return errors.New("无法核实远端主机身份")
	}
	if route.HostID == "" || identity.ServerID != route.HostID {
		return errors.New("远端主机身份校验失败")
	}
	header.Set(ExpectedHostHeader, route.HostID)
	header.Set("Authorization", "Bearer "+route.ManagementKey)
	return nil
}

func (route ManagementRoute) do(client *http.Client, req *http.Request) (*http.Response, error) {
	if err := route.authorize(req.Context(), client, req.Header); err != nil {
		return nil, err
	}
	return client.Do(req)
}

// Only fail over between routes verified for the selected server. Reuse one
// session ID/token: the host replaces, rather than duplicates, that session.
func prepareViaRoutes(ctx context.Context, home string, routes []ManagementRoute, payload PrepareRequest) (PrepareResponse, ManagementRoute, error) {
	ctx, cancel := context.WithTimeout(ctx, 22*time.Second)
	defer cancel()
	var err error
	for i, route := range routes {
		if ctx.Err() != nil {
			break
		}
		budget := 22 * time.Second
		if i+1 < len(routes) {
			budget = 8 * time.Second
		}
		attempt, stop := context.WithTimeout(ctx, budget)
		var resp PrepareResponse
		resp, err = callHostPrepare(attempt, home, route, payload)
		stop()
		if err == nil {
			return resp, route, nil
		}
	}
	if err == nil {
		err = errors.New("没有可用的远端主机连接")
	}
	return PrepareResponse{}, ManagementRoute{}, err
}
