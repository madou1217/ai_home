package aihserver

import (
	"context"
	"net"
	"os/exec"
	"path/filepath"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	nt "github.com/madou1217/ai_home/internal/adapters/networktransport"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
	"github.com/madou1217/ai_home/internal/runtime/pluginhost"
)

type fabricConnector struct {
	InstanceID       string `json:"instanceId"`
	Contribution     string `json:"contributionId"`
	Generation       int64  `json:"generation"`
	Transport        string `json:"transport"`
	AdapterSupported bool   `json:"adapterSupported"`
}

// Catalog is a read-only projection of the active plugin generation, not
// daemon reachability or a permission grant. Never invoke plugin code here.
func (f *fabricRuntime) connectors() []fabricConnector {
	result := make([]fabricConnector, 0)
	if f.plugins == nil || f.plugins.Runtime() == nil {
		return result
	}
	lease := f.plugins.Runtime().Acquire()
	if lease == nil {
		return result
	}
	defer lease.Release()
	for _, item := range lease.Snapshot.Projection.ByCapability(pluginhost.NetworkConnectorCapability) {
		v := fabricConnector{InstanceID: item.InstanceID, Contribution: item.ID, Generation: lease.Generation}
		switch item.ID {
		case "network.tailscale.connector":
			v.Transport = "tailscale"
			v.AdapterSupported = nt.OverlaySupported(v.Transport)
		case "network.wireguard.connector":
			v.Transport = "wireguard"
			v.AdapterSupported = nt.OverlaySupported(v.Transport)
		}
		result = append(result, v)
	}
	return result
}
func (f *fabricRuntime) connectorCurrent(c fabricConnector) bool {
	for _, v := range f.connectors() {
		if v == c {
			return true
		}
	}
	return false
}

// Resolver selectors are supplied by the authenticated local operator, never
// plugin status strings or untrusted discovery. The executable comes from
// the host PATH, never an HTTP argument. Keep the generation leased during
// this bounded probe, and reject a result if that generation ceased active.
func (f *fabricRuntime) probeConnector(ctx context.Context, path n.PathID, instance, contribution string, generation int64, selector, peer string) (time.Duration, error) {
	if f.plugins == nil || f.plugins.Runtime() == nil || generation <= 0 {
		return 0, n.ErrPath
	}
	lease := f.plugins.Runtime().Acquire()
	if lease == nil {
		return 0, n.ErrPath
	}
	defer lease.Release()
	if lease.Generation != generation {
		return 0, n.ErrEvidence
	}
	c, err := f.registry.Get(path)
	if err != nil {
		return 0, err
	}
	if c.Service != nf.ProbeService {
		return 0, n.ErrService
	}
	selected := fabricConnector{InstanceID: instance, Contribution: contribution, Generation: generation, Transport: c.Transport, AdapterSupported: true}
	if !f.connectorCurrent(selected) {
		return 0, n.ErrEvidence
	}
	binaryName := ""
	switch c.Transport {
	case "tailscale":
		binaryName = "tailscale"
	case "wireguard":
		binaryName = "wg"
	default:
		return 0, n.ErrPathMode
	}
	binary, err := exec.LookPath(binaryName)
	if err != nil || !filepath.IsAbs(binary) {
		return 0, n.ErrPath
	}
	var adapter nf.Transport
	switch c.Transport {
	case "tailscale":
		adapter = nt.Tailscale{Resolve: func(context.Context, n.Candidate) (nt.TailscaleConfig, error) {
			return nt.TailscaleConfig{Binary: binary, Socket: selector, PeerID: peer}, nil
		}}
	case "wireguard":
		if _, err = net.InterfaceByName(selector); err != nil {
			return 0, n.ErrEvidence
		}
		adapter = nt.WireGuard{Resolve: func(context.Context, n.Candidate) (nt.WireGuardConfig, error) {
			return nt.WireGuardConfig{Binary: binary, Interface: selector, PeerKey: peer}, nil
		}}
	}
	d, err := nf.NewDialer(f.manager, f.registry, map[string]nf.Transport{c.Transport: adapter})
	if err != nil {
		return 0, err
	}
	elapsed, err := d.ProbePath(ctx, n.Request{Source: f.manager.NodeID(), Target: c.Target, Service: c.Service, Path: c.ID, AllowedModes: map[n.Mode]bool{c.Mode: true}})
	if err != nil {
		return 0, err
	}
	if !f.connectorCurrent(selected) {
		return 0, n.ErrEvidence
	}
	return elapsed, nil
}
