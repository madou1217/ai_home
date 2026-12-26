package aihserver

import (
	"context"
	"strings"
	"sync"
	"time"

	rd "github.com/madou1217/ai_home/internal/runtime/remotedesktop"
	"github.com/madou1217/ai_home/internal/transport/http/readview"
	"github.com/madou1217/ai_home/internal/transport/http/webuiclipboardapi"
)

type desktopStatusSample struct {
	local    rd.LocalHostInfo
	servers  []webuiclipboardapi.ServerProfileView
	healthy  bool
	hostname string
	mode     rd.MultipathMode
	lanes    int
	direct   bool
	relays   []rd.RelayNodeView
}

type desktopStatusView struct {
	mu   sync.Mutex
	key  [3]string
	view *readview.View[desktopStatusSample]
}

func (v *desktopStatusView) forBridge(b rd.BridgeStatus) *readview.View[desktopStatusSample] {
	v.mu.Lock()
	defer v.mu.Unlock()
	key := [3]string{b.State, b.SessionID, b.HostID}
	if v.view == nil || v.key != key {
		if v.view != nil {
			v.view.Clear()
		}
		v.key = key
		v.view = new(readview.View[desktopStatusSample])
	}
	return v.view
}

// Loopback serves either the local host or the active remote bridge. Never
// publish a probe across that boundary or cache live lane/session counters.
func (r *remoteDesktopRuntime) readDesktopStatus(ctx context.Context) (desktopStatusSample, rd.BridgeStatus, error) {
	for range 4 {
		before := r.bridge.LiveStatus()
		view := r.localStatus.forBridge(before)
		sample, err := view.Get(ctx, 750*time.Millisecond, 6*time.Second, func(probe context.Context) (desktopStatusSample, error) {
			var out desktopStatusSample
			servers, err := r.profiles.List(probe)
			if err != nil {
				return out, err
			}
			out.servers = servers
			out.loadRelayViews(r.home)
			connected := before.State == "connected"
			if connected {
				if si, ok := rd.ProbeServerInfo(probe, "http://127.0.0.1:47989/serverinfo"); ok {
					out.healthy, out.hostname = true, si.Hostname
				}
			}
			out.local = rd.InspectLocalWithBridge(probe, connected)
			return out, nil
		})
		bridge := r.bridge.LiveStatus()
		if bridge.MultipathMode == "" {
			bridge.MultipathMode = sample.mode
		}
		if ctx.Err() != nil || view == r.localStatus.forBridge(bridge) {
			return sample, bridge, err
		}
	}
	// A bridge flapping between error/connecting (background auto-reconnect) is
	// not a status failure: report the freshest bridge state so the panel can
	// show the retry instead of a 503 error toast.
	return desktopStatusSample{}, r.bridge.LiveStatus(), nil
}

func (sample *desktopStatusSample) loadRelayViews(home string) {
	mpCfg := rd.LoadMultipathConfig(home)
	relayViews := make([]rd.RelayNodeView, 0, len(mpCfg.Relays))
	for _, node := range mpCfg.Relays {
		relayViews = append(relayViews, rd.RelayNodeView{
			ID:                 node.ID,
			Name:               node.Name,
			URL:                node.URL,
			FallbackURL:        node.FallbackURL,
			SecretSet:          strings.TrimSpace(node.Secret) != "",
			Enabled:            node.Enabled,
			Lanes:              node.Lanes,
			InsecureSkipVerify: node.InsecureSkipVerify,
		})
	}
	sample.mode, sample.lanes = mpCfg.Mode, mpCfg.QUICP2PLanes
	sample.direct, sample.relays = mpCfg.EnableDirectTCPMux, relayViews
}
