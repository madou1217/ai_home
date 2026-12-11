package clipboardruntime

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
	"github.com/madou1217/ai_home/core/network"
)

type syncHTTPRoute struct {
	kind, endpoint, managementKey string
	checkedAt                     time.Time
	profileID, peerNodeID         string
}

// HTTPTransportKind describes the actual endpoint carrier, independently of a
// preferred strategy. A Tailnet endpoint is never reported as an independent relay.
func HTTPTransportKind(endpoint string) string {
	u, err := url.Parse(endpoint)
	if err != nil {
		return "server-relay"
	}
	host := strings.ToLower(u.Hostname())
	if strings.HasSuffix(host, ".ts.net") {
		return "tailscale"
	}
	if ip, err := netip.ParseAddr(host); err == nil {
		if netip.MustParsePrefix("100.64.0.0/10").Contains(ip) || netip.MustParsePrefix("fd7a:115c:a1e0::/48").Contains(ip) {
			return "tailscale"
		}
		if ip.IsLoopback() && u.Port() != "" && u.Port() != "9527" && u.Port() != "9528" {
			return "ssh-tunnel"
		}
	}
	return "server-relay"
}

// Each route is authenticated with its own local Server profile. Before sending
// any clipboard content, compare its device and Fabric identity with the paired
// peer. A configured URL or an installed daemon is not reachability evidence.
func (s *Syncer) probeHTTPRoutes(ctx context.Context, settings clipboard.Settings, binding *FabricPeerBinding, primary, key string, paths []clipboard.TransportStatus) []clipboard.TransportStatus {
	s.fabricMu.RLock()
	revision := s.probeRevision
	s.fabricMu.RUnlock()
	routes := make(map[string]syncHTTPRoute)
	statuses := make(map[string]clipboard.TransportStatus)
	var mu sync.Mutex
	var wg sync.WaitGroup
	for _, kind := range []string{"tailscale", "ssh-tunnel", "server-relay"} {
		kind := kind
		wg.Add(1)
		go func() {
			defer wg.Done()
			status := clipboard.TransportStatus{Name: kind, Kind: kind, Label: TransportLabel(kind), Priority: TransportBasePriority(kind), State: "unavailable"}
			endpoint, managementKey := primary, key
			if id := settings.TransportProfiles[kind]; id != "" {
				var err error
				endpoint, managementKey, err = s.ResolveProfile(ctx, id)
				if err != nil {
					status.Detail = "配置的 Server 不可用"
					mu.Lock()
					statuses[kind] = status
					mu.Unlock()
					return
				}
			}
			endpoint = strings.TrimRight(strings.TrimSpace(endpoint), "/")
			status.Endpoint = endpoint
			switch {
			case network.ValidateEndpoint(endpoint) != nil || managementKey == "":
				status.Detail = "请绑定安全的 Server 配置"
			case kind != "server-relay" && HTTPTransportKind(endpoint) != kind:
				status.Detail = "请为该路径绑定对应的 Server 配置"
			case kind == "server-relay" && HTTPTransportKind(endpoint) != kind:
				status.Detail = "当前端点由 " + TransportLabel(HTTPTransportKind(endpoint)) + " 承载；请绑定独立 HTTPS Server"
			case binding == nil || !binding.Paired || binding.PeerDeviceID == "" || binding.PeerNodeID == "":
				status.Detail = "等待同步目标完成身份配对"
			default:
				probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				defer cancel()
				req, err := http.NewRequestWithContext(probeCtx, http.MethodGet, endpoint+syncPathPrefix+"/sync/peer-info", nil)
				if err == nil {
					req.Header.Set("Authorization", "Bearer "+managementKey)
					started := s.Clock()
					resp, callErr := s.HTTPClient.Do(req)
					if callErr == nil {
						defer resp.Body.Close()
						var remote PeerTransportInfo
						if resp.StatusCode == http.StatusOK && json.NewDecoder(io.LimitReader(resp.Body, 256<<10)).Decode(&remote) == nil && remote.DeviceID == binding.PeerDeviceID && remote.Fabric.NodeID == binding.PeerNodeID {
							status.Available, status.State, status.RTTMs = true, "ready", maxInt64Sync(1, s.Clock().Sub(started).Milliseconds())
							status.Detail = "已认证并验证为当前同步目标"
							mu.Lock()
							routes[kind] = syncHTTPRoute{kind: kind, endpoint: endpoint, managementKey: managementKey, checkedAt: s.Clock(), profileID: binding.ProfileID, peerNodeID: binding.PeerNodeID}
							mu.Unlock()
						} else {
							status.Detail = "端点认证或目标身份校验失败"
						}
					} else {
						status.Detail = "路径连接失败，请检查端点与网络"
					}
				}
			}
			mu.Lock()
			statuses[kind] = status
			mu.Unlock()
		}()
	}
	wg.Wait()
	for i := range paths {
		if status, ok := statuses[paths[i].Kind]; ok {
			paths[i] = status
		}
	}
	s.fabricMu.Lock()
	if s.probeRevision == revision {
		s.httpRoutes = routes
	}
	s.fabricMu.Unlock()
	return paths
}

// selectHTTPRoute returns a route that has actually passed peer identity checks.
// Only auto may fall back to the configured management endpoint without an
// alternate route; an explicit strategy cannot silently send through another one.
func (s *Syncer) selectHTTPRoute(primary, key, preferred string) (syncHTTPRoute, error) {
	if preferred == "" || preferred == "auto" {
		return syncHTTPRoute{kind: HTTPTransportKind(primary), endpoint: primary, managementKey: key, checkedAt: s.Clock()}, nil
	}
	switch preferred {
	case "tailscale", "ssh-tunnel", "server-relay":
		s.fabricMu.RLock()
		route, ok := s.httpRoutes[preferred]
		binding := s.peerBinding
		matchesPeer := binding != nil && binding.ProfileID == route.profileID && binding.PeerNodeID == route.peerNodeID
		s.fabricMu.RUnlock()
		if ok && matchesPeer && s.Clock().Sub(route.checkedAt) <= 90*time.Second {
			return route, nil
		}
		return syncHTTPRoute{}, fmt.Errorf("clipboard_transport_unavailable: %s", preferred)
	default:
		return syncHTTPRoute{}, errors.New("clipboard_selected_fabric_transport_failed")
	}
}

// InvalidateTransportRoutes expires local route evidence after a settings change.
func (s *Syncer) InvalidateTransportRoutes() {
	if s == nil {
		return
	}
	s.fabricMu.Lock()
	s.probeRevision++
	s.lastProbeAt = time.Time{}
	s.httpRoutes = nil
	s.fabricMu.Unlock()
}
