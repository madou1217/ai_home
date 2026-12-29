package aihserver

import (
	"context"
	"encoding/json"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	agyegress "github.com/madou1217/ai_home/internal/adapters/agy/egress"
	runtimeegress "github.com/madou1217/ai_home/internal/runtime/egress"
	"github.com/madou1217/ai_home/internal/runtime/nettrace"
)

const enricherCacheTTL = 5 * time.Second

type enricherSnapshot struct {
	loadedAt  time.Time
	nodeIDs   map[string]string
	nodeNames map[string]string
	nodeGeo   map[string]enricherGeo
}

type enricherGeo struct {
	ip     string
	region string
}

type serverNetTraceEnricher struct {
	aiHomeDir string
	manager   func() *runtimeegress.Manager
	store     *sqliteaccount.Store

	mu    sync.Mutex
	cache enricherSnapshot
}

func (e *serverNetTraceEnricher) EnrichAccount(accountRef string) string {
	ref := strings.TrimSpace(accountRef)
	if ref == "" || e.store == nil {
		return ""
	}
	parsed, err := accountcore.ParseAccountRef(ref)
	if err != nil {
		return ""
	}
	overview, err := e.store.GetAccountOverview(context.Background(), parsed)
	if err != nil {
		return ""
	}
	return overview.Account().ProviderID()
}

func (e *serverNetTraceEnricher) EnrichAccountEgress(accountRef, proxyURL string) nettrace.NodeEnrichment {
	_ = proxyURL
	out := nettrace.NodeEnrichment{
		Account:  strings.TrimSpace(accountRef),
		Provider: e.EnrichAccount(accountRef),
	}
	mgr := e.currentManager()
	if mgr == nil || out.Account == "" {
		return out
	}
	nodeName := mgr.CurrentAccountPoolNode(context.Background(), out.Account)
	if nodeName == "" {
		return out
	}
	info := e.EnrichNodeTag(nodeName)
	info.Account = out.Account
	info.Provider = out.Provider
	return info
}

func (e *serverNetTraceEnricher) EnrichNodeTag(nodeTag string) nettrace.NodeEnrichment {
	tag := strings.TrimSpace(nodeTag)
	out := nettrace.NodeEnrichment{NodeLabel: tag}
	if tag == "" {
		return out
	}
	snap := e.snapshot()
	nodeID := snap.nodeIDs[tag]
	out.NodeID = nodeID
	if nodeID != "" {
		if label := snap.nodeNames[nodeID]; label != "" {
			out.NodeLabel = label
		}
		if geo, ok := snap.nodeGeo[nodeID]; ok {
			out.ExitIP = geo.ip
			out.Region = geo.region
			return out
		}
	}
	if geo, ok := snap.nodeGeo[tag]; ok {
		out.ExitIP = geo.ip
		out.Region = geo.region
	}
	return out
}

func (e *serverNetTraceEnricher) snapshot() enricherSnapshot {
	e.mu.Lock()
	defer e.mu.Unlock()
	if !e.cache.loadedAt.IsZero() && time.Since(e.cache.loadedAt) < enricherCacheTTL {
		return e.cache
	}
	snap := enricherSnapshot{
		loadedAt:  time.Now(),
		nodeIDs:   map[string]string{},
		nodeNames: map[string]string{},
		nodeGeo:   map[string]enricherGeo{},
	}
	home := strings.TrimSpace(e.aiHomeDir)
	if home == "" {
		e.cache = snap
		return snap
	}
	if raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", "state.json")); err == nil {
		var st struct {
			NodeIDs map[string]string `json:"nodeIds"`
		}
		if json.Unmarshal(raw, &st) == nil && st.NodeIDs != nil {
			snap.nodeIDs = st.NodeIDs
		}
	}
	if raw, err := os.ReadFile(filepath.Join(home, "proxy-pool.json")); err == nil {
		var doc struct {
			Nodes []struct {
				ID   string `json:"id"`
				Name string `json:"name"`
			} `json:"nodes"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			for _, n := range doc.Nodes {
				if n.ID != "" && strings.TrimSpace(n.Name) != "" {
					snap.nodeNames[n.ID] = strings.TrimSpace(n.Name)
				}
			}
		}
	}
	if raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", "node-health.json")); err == nil {
		var doc struct {
			Nodes map[string]struct {
				NodeID string `json:"nodeId"`
				Name   string `json:"name"`
				Geo    *struct {
					Country string `json:"country"`
					City    string `json:"city"`
					IP      string `json:"ip"`
				} `json:"geo"`
			} `json:"nodes"`
		}
		if json.Unmarshal(raw, &doc) == nil {
			for k, n := range doc.Nodes {
				if n.Geo == nil {
					continue
				}
				g := enricherGeo{
					ip:     n.Geo.IP,
					region: strings.TrimSpace(n.Geo.Country + " " + n.Geo.City),
				}
				snap.nodeGeo[k] = g
				if n.NodeID != "" {
					snap.nodeGeo[n.NodeID] = g
				}
				if n.Name != "" {
					snap.nodeGeo[n.Name] = g
				}
			}
		}
	}
	e.cache = snap
	return snap
}

func (e *serverNetTraceEnricher) HostNetworkSummary(ctx context.Context) nettrace.HostNetworkSnapshot {
	snap := nettrace.HostNetworkSnapshot{}
	if mgr := e.currentManager(); mgr != nil {
		lc := mgr.PoolLifecycle(ctx)
		snap.PoolRunning = lc.Phase == "ready" || lc.Phase == "starting"
		snap.PoolNodesReady = lc.FreshHealthy
		if state, _ := runtimeegress.ReadLivePoolState(e.aiHomeDir, nil); state != nil {
			snap.PoolRunning = true
			snap.PoolCore = state.CoreKind
			snap.PoolCoreVersion = state.CoreVersion
		}
	}
	if runtime.GOOS == "darwin" {
		if sys, err := agyegress.DetectSystemProxy(ctx); err == nil {
			snap.SystemProxyEnabled = sys.Enabled
			snap.SystemProxySource = sys.Source
			px := sys.HTTPSProxy
			if px == "" {
				px = sys.HTTPProxy
			}
			if px == "" {
				px = sys.SOCKSProxy
			}
			snap.SystemProxyURL = nettrace.RedactProxyURL(px)
		}
		if tun, err := agyegress.DetectTUN(ctx); err == nil {
			snap.ExternalTUNState = tun.State
			snap.ExternalTUNOwner = tun.Owner
		}
	}
	return snap
}

func (e *serverNetTraceEnricher) currentManager() *runtimeegress.Manager {
	if e.manager == nil {
		return nil
	}
	return e.manager()
}
