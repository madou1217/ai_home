package clipboardruntime

import (
	"os/exec"

	"github.com/madou1217/ai_home/application/clipboard"
)

// Probe combines Capture, Syncer, and truthful local transport detection into clipboard.RuntimeProbe.
type Probe struct {
	capture *Capture
	syncer  *Syncer
}

// NewProbe creates a combined runtime probe for clipboard.Service.Status.
func NewProbe(capture *Capture, syncer *Syncer) *Probe {
	return &Probe{
		capture: capture,
		syncer:  syncer,
	}
}

// CaptureStatus reports local capture capability and run state.
func (p *Probe) CaptureStatus() clipboard.CaptureStatus {
	if p == nil || p.capture == nil {
		return clipboard.CaptureStatus{Supported: false, Reason: "capture runtime unavailable"}
	}
	return p.capture.Status()
}

// SyncStatus reports background sync status.
func (p *Probe) SyncStatus() clipboard.SyncStatus {
	if p == nil || p.syncer == nil {
		return clipboard.SyncStatus{}
	}
	return p.syncer.Status()
}

// Transports reports live ranked transport paths when Syncer has probed them,
// falling back to local executable detection otherwise.
func (p *Probe) Transports() []clipboard.TransportStatus {
	if p != nil && p.syncer != nil {
		return p.syncer.Transports()
	}
	return DetectTransports()
}

// TransferTelemetry reports live transport selection, throughput, and Fabric P2P status.
func (p *Probe) TransferTelemetry() *clipboard.TransferTelemetry {
	if p == nil || p.syncer == nil {
		return nil
	}
	return p.syncer.Telemetry()
}

// DetectTransports always includes server-relay and adds wireguard/tailscale only when
// real local executables are detected on PATH.
func DetectTransports() []clipboard.TransportStatus {
	transports := []clipboard.TransportStatus{
		{Name: "server-relay", Kind: "server-relay", Label: TransportLabel("server-relay"), Available: true, State: "standby", Priority: TransportBasePriority("server-relay")},
	}
	if path, ok := lookAnyPath("wg", "wireguard-go"); ok {
		transports = append(transports, clipboard.TransportStatus{
			Name:      "wireguard",
			Kind:      "wireguard",
			Label:     TransportLabel("wireguard"),
			Available: true,
			State:     "standby",
			Priority:  TransportBasePriority("wireguard"),
			Detail:    path,
		})
	}
	if path, ok := lookAnyPath("tailscale"); ok {
		transports = append(transports, clipboard.TransportStatus{
			Name:      "tailscale",
			Kind:      "tailscale",
			Label:     TransportLabel("tailscale"),
			Available: true,
			State:     "standby",
			Priority:  TransportBasePriority("tailscale"),
			Detail:    path,
		})
	}
	return transports
}

func lookAnyPath(names ...string) (string, bool) {
	for _, name := range names {
		if path, err := exec.LookPath(name); err == nil && path != "" {
			return path, true
		}
	}
	return "", false
}

var (
	_ clipboard.RuntimeProbe           = (*Probe)(nil)
	_ clipboard.TransferTelemetryProbe = (*Probe)(nil)
)
