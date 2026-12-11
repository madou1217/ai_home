package aihserver

import (
	"context"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	"github.com/madou1217/ai_home/internal/adapters/networktransport"

	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

// Plugin declarations select a local interface only. Every published address
// must belong to that live interface; Fabric mTLS still authorizes the peer and
// each service. The management HTTP listener remains on loopback.
type clipboardOverlay struct {
	interfaceName string
	cancel        context.CancelFunc
	address       netip.Addr
	listeners     map[string]net.Listener
}

func (o *clipboardOverlay) close() {
	if o.cancel != nil {
		o.cancel()
	}
	for _, listener := range o.listeners {
		_ = listener.Close()
	}
}

func (f *fabricRuntime) clipboardOverlayListeners(ctx context.Context) map[string]string {
	result := make(map[string]string)
	if f == nil || f.plugins == nil || f.clipboard == nil || f.p2p == nil || f.p2p.bulk == nil {
		return result
	}
	f.overlayMu.Lock()
	defer f.overlayMu.Unlock()
	if f.overlays == nil {
		f.overlays = make(map[string]*clipboardOverlay)
	}
	if !f.overlayRefreshing && time.Since(f.overlayChecked) >= 5*time.Second {
		f.mu.Lock()
		if !f.stopping {
			f.overlayRefreshing = true
			f.overlayWG.Add(1)
			go func() {
				defer f.overlayWG.Done()
				f.refreshClipboardOverlays()
			}()
		}
		f.mu.Unlock()
	}
	for kind, overlay := range f.overlays {
		iface, err := net.InterfaceByName(overlay.interfaceName)
		if err != nil || iface.Flags&net.FlagUp == 0 {
			overlay.close()
			delete(f.overlays, kind)
			continue
		}
		for service, listener := range overlay.listeners {
			_, port, err := net.SplitHostPort(listener.Addr().String())
			if err == nil {
				if p, e := strconv.Atoi(port); e == nil && p > 0 {
					result[kind+"-"+service] = listener.Addr().String()
				}
			}
		}
	}
	return result
}

// Connector status can invoke several platform tools. Refresh asynchronously
// with a runtime-owned budget so one slow sibling or cancelled peer-info HTTP
// request cannot prevent a healthy plugin from publishing business listeners.
func (f *fabricRuntime) refreshClipboardOverlays() {
	probe, cancel := context.WithTimeout(f.ctx, 20*time.Second)
	defer cancel()
	views, err := f.plugins.ListNetworkConnectors(probe)
	f.overlayMu.Lock()
	defer f.overlayMu.Unlock()
	defer func() {
		f.overlayRefreshing = false
		f.overlayChecked = time.Now()
	}()
	if err != nil || probe.Err() != nil {
		return
	}
	desired := make(map[string]netip.Addr)
	names := make(map[string]string)
	for _, view := range views {
		if view.Connector.Transport != "wireguard" || view.Status == nil || !view.Status.Running || view.Status.Interface == nil {
			continue
		}
		declaration := view.Status.Interface
		iface, err := net.InterfaceByName(declaration.Name)
		if err != nil || iface.Flags&net.FlagUp == 0 || iface.Flags&net.FlagLoopback != 0 {
			continue
		}
		address, err := netip.ParseAddr(strings.Split(declaration.Address, "/")[0])
		if err != nil || !address.Is4() || !address.IsPrivate() {
			continue
		}
		addrs, err := iface.Addrs()
		if err != nil {
			continue
		}
		matched := false
		for _, raw := range addrs {
			if p, e := netip.ParsePrefix(raw.String()); e == nil && p.Addr() == address {
				matched = true
			}
		}
		if matched {
			desired[view.Connector.ID] = address
			names[view.Connector.ID] = iface.Name
		}
	}
	for kind, overlay := range f.overlays {
		if desired[kind] != overlay.address || names[kind] != overlay.interfaceName {
			overlay.close()
			delete(f.overlays, kind)
		}
	}
	for kind, address := range desired {
		if f.overlays[kind] != nil {
			continue
		}
		life, cancel := context.WithCancel(f.ctx)
		overlay := &clipboardOverlay{cancel: cancel, interfaceName: names[kind], address: address, listeners: make(map[string]net.Listener)}
		complete := true
		for _, service := range []string{"probe", "text", "bulk"} {
			listener, err := net.Listen("tcp4", net.JoinHostPort(address.String(), "0"))
			if err != nil {
				complete = false
				break
			}
			overlay.listeners[service] = listener
		}
		if !complete {
			overlay.close()
			continue
		}
		f.mu.Lock()
		if f.stopping {
			f.mu.Unlock()
			overlay.close()
			continue
		}
		f.overlays[kind] = overlay
		for service, listener := range overlay.listeners {
			service, listener := service, listener
			f.overlayWG.Add(1)
			go func() {
				defer f.overlayWG.Done()
				switch service {
				case "probe":
					_ = f.manager.ServeProbe(life, listener)
				case "text":
					_ = cr.ServeFabricText(life, listener, f.manager, f.clipboard)
				case "bulk":
					_ = cr.ServeBulkTCP(life, listener, f.manager, f.clipboard, f.p2p.bulk)
				}
			}()
		}
		f.mu.Unlock()
	}
}

func (f *fabricRuntime) closeClipboardOverlays() {
	f.overlayMu.Lock()
	for kind, overlay := range f.overlays {
		overlay.close()
		delete(f.overlays, kind)
	}
	f.overlayMu.Unlock()
	f.overlayWG.Wait()
}

// The adapter snapshots only a validated plugin interface and pins the actual
// socket to it. A route label alone cannot select the system default interface.
type clipboardOverlayTCP struct{ fabric *fabricRuntime }

func (t clipboardOverlayTCP) Dial(ctx context.Context, c n.Candidate) (net.Conn, n.Observation, error) {
	var none n.Observation
	if t.fabric == nil || c.Transport != "tcp-wireguard" || c.Mode != n.TCP {
		return nil, none, n.ErrPathMode
	}
	t.fabric.overlayMu.Lock()
	overlay := t.fabric.overlays["wireguard"]
	var address netip.Addr
	var name string
	if overlay != nil {
		address, name = overlay.address, overlay.interfaceName
	}
	t.fabric.overlayMu.Unlock()
	remote, err := netip.ParseAddrPort(c.Endpoint)
	if err != nil || !remote.Addr().IsPrivate() || !remote.Addr().Is4() || name == "" || remote.Addr() == address {
		return nil, none, n.ErrPath
	}
	c.Transport = "tcp"
	return (networktransport.TCP{InterfaceName: name, LocalIP: address}).Dial(ctx, c)
}
