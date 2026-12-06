package networkfabric

import (
	"context"
	"net/netip"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// AddressChangeEvent describes a detected local physical interface change or
// external NAT/STUN mapping change requiring socket rebinding and re-signaling.
type AddressChangeEvent struct {
	Reason           string              `json:"reason"` // "local-interface-changed" | "external-mapping-changed"
	PreviousOutbound PhysicalOutbound    `json:"previousOutbound"`
	CurrentOutbound  PhysicalOutbound    `json:"currentOutbound"`
	PreviousMappedV4 netip.AddrPort      `json:"previousMappedV4,omitempty"`
	CurrentMappedV4  netip.AddrPort      `json:"currentMappedV4,omitempty"`
	PreviousMappedV6 netip.AddrPort      `json:"previousMappedV6,omitempty"`
	CurrentMappedV6  netip.AddrPort      `json:"currentMappedV6,omitempty"`
	OccurredAt       time.Time           `json:"occurredAt"`
	Observation      network.Observation `json:"observation"`
}

// AddressChangeConfig configures AddressChangeWatcher.
type AddressChangeConfig struct {
	PollInterval time.Duration // default 5s
	STUNInterval time.Duration // default 30s
	// SelectOutbound overrides SelectPhysicalOutbound when non-nil.
	SelectOutbound func() (PhysicalOutbound, error)
	// ProbeSTUN queries the current external UDP mapping on the active socket(s).
	ProbeSTUN func(ctx context.Context) (v4, v6 netip.AddrPort, err error)
	// OnInvalidateCandidates is invoked synchronously before OnChange so stale
	// ICE/path candidates are invalidated immediately.
	OnInvalidateCandidates func()
	// OnChange triggers socket rebind and fresh signaling with the new observation.
	OnChange func(ctx context.Context, event AddressChangeEvent)
	// ObservationTemplate supplies Source/Target/Service/Path/Mode metadata for
	// the fresh Observation attached to change events.
	ObservationTemplate network.Observation
}

// AddressChangeWatcher monitors local physical interfaces and external STUN
// mappings to trigger fail-closed candidate invalidation, socket rebinding,
// and re-signaling when host connectivity shifts (Wi-Fi/cellular/NAT rebind).
type AddressChangeWatcher struct {
	cfg AddressChangeConfig

	mu          sync.Mutex
	initialized bool
	outbound    PhysicalOutbound
	mappedV4    netip.AddrPort
	mappedV6    netip.AddrPort
	lastSTUN    time.Time
}

// NewAddressChangeWatcher creates a new watcher with bounded polling defaults.
func NewAddressChangeWatcher(cfg AddressChangeConfig) *AddressChangeWatcher {
	if cfg.PollInterval < time.Second {
		cfg.PollInterval = 5 * time.Second
	}
	if cfg.STUNInterval < 5*time.Second {
		cfg.STUNInterval = 30 * time.Second
	}
	if cfg.SelectOutbound == nil {
		cfg.SelectOutbound = SelectPhysicalOutbound
	}
	return &AddressChangeWatcher{cfg: cfg}
}

// Run polls for local physical interface changes and external STUN mapping
// changes until ctx is canceled.
func (w *AddressChangeWatcher) Run(ctx context.Context) error {
	if w == nil {
		return nil
	}
	_, _ = w.CheckNow(ctx)
	ticker := time.NewTicker(w.cfg.PollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-ticker.C:
			if ev, changed := w.CheckNow(ctx); changed {
				if w.cfg.OnInvalidateCandidates != nil {
					w.cfg.OnInvalidateCandidates()
				}
				if w.cfg.OnChange != nil {
					w.cfg.OnChange(ctx, ev)
				}
			}
		}
	}
}

// CheckNow inspects local physical outbound addresses and (when STUNInterval
// has elapsed or local addresses changed) external STUN mappings. Returns
// (event, true) when a real change occurred after baseline capture.
func (w *AddressChangeWatcher) CheckNow(ctx context.Context) (AddressChangeEvent, bool) {
	var zero AddressChangeEvent
	if w == nil {
		return zero, false
	}
	current, err := w.cfg.SelectOutbound()
	if err != nil {
		current = PhysicalOutbound{}
	}

	now := time.Now().UTC()
	w.mu.Lock()
	if !w.initialized {
		w.initialized = true
		w.outbound = current
		w.mu.Unlock()
		if w.cfg.ProbeSTUN != nil {
			probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
			v4, v6, probeErr := w.cfg.ProbeSTUN(probeCtx)
			cancel()
			if probeErr == nil {
				w.mu.Lock()
				w.mappedV4 = sanitizeMapped(v4)
				w.mappedV6 = sanitizeMapped(v6)
				w.lastSTUN = now
				w.mu.Unlock()
			}
		}
		return zero, false
	}
	prevOutbound := w.outbound
	prevV4 := w.mappedV4
	prevV6 := w.mappedV6
	needSTUN := w.cfg.ProbeSTUN != nil && (w.lastSTUN.IsZero() || now.Sub(w.lastSTUN) >= w.cfg.STUNInterval)
	w.mu.Unlock()

	localChanged := !samePhysicalOutbound(prevOutbound, current)
	curV4, curV6 := prevV4, prevV6
	externalChanged := false

	if w.cfg.ProbeSTUN != nil && (localChanged || needSTUN) {
		probeCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
		v4, v6, probeErr := w.cfg.ProbeSTUN(probeCtx)
		cancel()
		if probeErr == nil {
			curV4 = sanitizeMapped(v4)
			curV6 = sanitizeMapped(v6)
			if (prevV4.IsValid() && curV4.IsValid() && prevV4 != curV4) ||
				(prevV6.IsValid() && curV6.IsValid() && prevV6 != curV6) ||
				(!prevV4.IsValid() && curV4.IsValid()) ||
				(!prevV6.IsValid() && curV6.IsValid()) {
				externalChanged = true
			}
			w.mu.Lock()
			w.lastSTUN = now
			w.mu.Unlock()
		}
	}

	if !localChanged && !externalChanged {
		return zero, false
	}

	reason := "local-interface-changed"
	if !localChanged && externalChanged {
		reason = "external-mapping-changed"
	}

	w.mu.Lock()
	w.outbound = current
	w.mappedV4 = curV4
	w.mappedV6 = curV6
	w.mu.Unlock()

	obs := w.cfg.ObservationTemplate
	obs.Observed = true
	obs.ObservedAt = now
	obs.ExpiresAt = now.Add(defaultCandidateTTL)
	obs.EvidenceSource = "address-change-rebind:" + reason

	return AddressChangeEvent{
		Reason:           reason,
		PreviousOutbound: prevOutbound,
		CurrentOutbound:  current,
		PreviousMappedV4: prevV4,
		CurrentMappedV4:  curV4,
		PreviousMappedV6: prevV6,
		CurrentMappedV6:  curV6,
		OccurredAt:       now,
		Observation:      obs,
	}, true
}

func sanitizeMapped(ap netip.AddrPort) netip.AddrPort {
	if !ap.IsValid() || ap.Port() == 0 {
		return netip.AddrPort{}
	}
	ip := ap.Addr().Unmap()
	if network.IsFakeIP(ip) || ip.IsUnspecified() || ip.IsLinkLocalUnicast() {
		return netip.AddrPort{}
	}
	return netip.AddrPortFrom(ip, ap.Port())
}

func samePhysicalOutbound(a, b PhysicalOutbound) bool {
	return samePhysicalEndpoint(a.IPv4, b.IPv4) && samePhysicalEndpoint(a.IPv6, b.IPv6)
}

func samePhysicalEndpoint(a, b *PhysicalEndpoint) bool {
	if a == nil && b == nil {
		return true
	}
	if a == nil || b == nil {
		return false
	}
	return a.Interface == b.Interface && a.IP == b.IP
}
