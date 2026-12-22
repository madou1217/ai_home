package egress

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"slices"
)

// A loopback proxy URL may outlive both the account's binding and the core.
// A selector can change nodes, but its port must never change owners. Only
// keep digests, not another copy of the accounts, policy or node membership.
type laneReservations struct {
	Base   int            `json:"base"`
	Ports  []int          `json:"ports"`
	Owners map[int]string `json:"owners"`
}

var errLaneRegistry = errors.New("egress_pool_lane_registry_invalid")
var errLaneRebind = errors.New("egress_pool_lane_ports_changed")

func laneOwner(spec LanePlanSpec) string {
	refs := slices.Clone(spec.Accounts)
	slices.Sort(refs)
	key, _ := json.Marshal([]any{refs, spec.SessionSlot})
	sum := sha256.Sum256(key)
	return hex.EncodeToString(sum[:])
}

func readLaneReservations(home string) (*laneReservations, error) {
	raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", "lane-owners.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, nil
	}
	var r laneReservations
	if err != nil || json.Unmarshal(raw, &r) != nil || r.Owners == nil {
		return nil, errLaneRegistry
	}
	// A disabled engine may retain only the archived owners from a prior config.
	if len(r.Ports) == 0 && (len(r.Owners) == 0 || r.Base != 0) ||
		len(r.Ports) > 0 && (r.Base <= 0 || r.Base > 65535) {
		return nil, errLaneRegistry
	}
	seen := make(map[int]bool, len(r.Ports))
	for _, p := range r.Ports {
		if p <= 0 || p > 65535 || seen[p] {
			return nil, errLaneRegistry
		}
		seen[p] = true
	}
	for p, owner := range r.Owners {
		if p <= 0 || p > 65535 || owner == "" {
			return nil, errLaneRegistry
		}
	}
	return &r, nil
}

func (r *laneReservations) save(home string) error {
	raw, err := json.Marshal(r)
	if err != nil || writePoolFileAtomic(home, "lane-owners.json", raw) != nil {
		return errors.New("egress_pool_lane_registry_write_failed")
	}
	return nil
}

// Grant fresh loopback ports only when all original slots have been used.
// Keep retired port numbers across restarts. The engine binds the returned
// ports itself and fails startup if another process won the bind race.
func (r *laneReservations) replacePort(slot int, s *PoolSupervisor) error {
	for attempt := 0; attempt < 64; attempt++ {
		l, err := net.Listen("tcp4", "127.0.0.1:0")
		if err != nil {
			break
		}
		port := l.Addr().(*net.TCPAddr).Port
		_ = l.Close()
		if r.Owners[port] == "" && !slices.Contains(r.Ports, port) && !s.isControlPort(port) {
			r.Owners[r.Ports[slot]] = "retired"
			r.Ports[slot] = port
			return nil
		}
	}
	return errors.New("egress_pool_lane_port_unavailable")
}

func (s *PoolSupervisor) isControlPort(port int) bool {
	return port == s.mixedPort || port == s.controllerPort || port == s.probePort
}

func (s *PoolSupervisor) listenerPorts() ([]int, error) {
	r, err := readLaneReservations(s.aiHomeDir)
	if err != nil {
		return nil, err
	}
	if r == nil {
		r = &laneReservations{Owners: make(map[int]string)}
		// A pre-upgrade config has no history of who previously used each port.
		// Never infer a grant from the most recent (possibly already empty) state.
		for _, read := range []func(string) (*PoolRuntimeConfig, bool){readMihomoPoolRuntimeConfig, readSingBoxPoolRuntimeConfig} {
			if previous, ok := read(s.aiHomeDir); ok {
				for _, p := range previous.LanePorts {
					r.Owners[p] = "legacy"
				}
			}
		}
	}
	// A new base must never turn an old account URL into a global proxy.
	for _, port := range []int{s.mixedPort, s.controllerPort, s.probePort} {
		if port > 0 && (r.Owners[port] != "" || slices.Contains(r.Ports, port)) {
			return nil, errors.New("egress_pool_lane_port_conflict")
		}
	}
	if len(s.lanePorts) == 0 {
		if len(r.Ports) == 0 && len(r.Owners) > 0 {
			return nil, r.save(s.aiHomeDir)
		}
		return nil, nil
	}
	if r.Base == s.lanePorts[0] && len(r.Ports) == len(s.lanePorts) {
		return r.Ports, nil
	}
	r.Base = s.lanePorts[0]
	r.Ports = slices.Clone(s.lanePorts)
	for i, p := range r.Ports {
		if s.isControlPort(p) {
			return nil, errors.New("egress_pool_lane_port_conflict")
		}
		if r.Owners[p] != "" {
			if err := r.replacePort(i, s); err != nil {
				return nil, err
			}
		}
	}
	return r.Ports, r.save(s.aiHomeDir)
}

// Match existing owners before allocating anything. Plan order determines
// capacity, not the listener index. Only reconciliation can persist grants.
func (snap *runtimeSnapshot) assignLaneSlots(home string) error {
	plan := snap.plan.Plan
	snap.laneSlots = make([]int, len(plan))
	for i := range plan {
		snap.laneSlots[i] = i
		if len(plan[i].Allowed) == 0 {
			// An explicit denial has no listener and is not capacity overflow.
			snap.laneSlots[i] = DefaultLaneSlots
			if snap.cfg != nil {
				snap.laneSlots[i] = len(snap.cfg.LanePorts)
			}
		}
	}
	if snap.cfg == nil {
		return nil
	}
	if len(snap.cfg.LanePorts) == 0 {
		snap.prioritizeGrants(nil, 0)
		return nil
	}
	r, err := readLaneReservations(home)
	if err != nil || r == nil || len(r.Ports) != len(snap.cfg.LanePorts) {
		return errLaneRegistry
	}
	byOwner := make(map[string]int, len(r.Ports))
	var free []int
	for i, p := range r.Ports {
		if snap.cfg.LanePorts[i] != p {
			return errPoolGenerationChanged
		}
		if owner := r.Owners[p]; owner != "" {
			byOwner[owner] = i
		} else {
			free = append(free, i)
		}
	}
	count := snap.prioritizeGrants(byOwner, len(r.Ports))
	used := make([]bool, len(r.Ports))
	for i, spec := range plan[:count] {
		snap.laneSlots[i] = -1
		if slot, ok := byOwner[laneOwner(spec)]; ok && !used[slot] {
			snap.laneSlots[i] = slot
			used[slot] = true
		}
	}
	for slot, p := range r.Ports {
		if !used[slot] && r.Owners[p] != "" {
			free = append(free, slot)
		}
	}
	for i, slot := range snap.laneSlots {
		if slot >= 0 {
			continue
		}
		slot, free = free[0], free[1:]
		snap.laneSlots[i] = slot
		snap.pendingLanes = r
	}
	return nil
}

// Reserve before enabling the selector. If no unclaimed listener remains,
// replace only retired ports and rebuild the core before any new grant.
func (m *Manager) reserveLaneSlots(snap *runtimeSnapshot) error {
	r := snap.pendingLanes
	if r == nil {
		return nil
	}
	rebind := false
	for i, slot := range snap.laneSlots {
		if slot >= len(r.Ports) {
			continue
		}
		owner := laneOwner(snap.plan.Plan[i])
		if existing := r.Owners[r.Ports[slot]]; existing == owner {
			continue
		} else if existing != "" {
			if err := r.replacePort(slot, m.supervisor); err != nil {
				return err
			}
			rebind = true
		}
		r.Owners[r.Ports[slot]] = owner
	}
	m.generationMu.Lock()
	defer m.generationMu.Unlock()
	if snap.state.OwnerPID != m.ownerPID {
		return errPoolGenerationChanged
	}
	if err := m.checkPoolGenerationLocked(snap.state); err != nil {
		return err
	}
	if err := r.save(m.aiHomeDir); err != nil {
		return err
	}
	if rebind {
		return errLaneRebind
	}
	return nil
}

// The whole grant, not just one member of a shared group, must be current.
func (snap *runtimeSnapshot) grantedLane(spec LanePlanSpec, slot int) string {
	state := snap.state
	if state == nil || snap.cfg == nil || snap.cfg.LanePorts[slot] <= 0 || len(spec.Accounts) == 0 || (state.SourceRevision != "" && state.SourceRevision != snap.stamps.String()) {
		return ""
	}
	port := snap.cfg.LanePorts[slot]
	if r := snap.pendingLanes; r != nil && r.Owners[port] != laneOwner(spec) {
		return ""
	}
	expected := fmt.Sprintf("http://127.0.0.1:%d", port)
	for _, ref := range spec.Accounts {
		if spec.SessionSlot <= 0 && state.Lanes[ref] != expected {
			return ""
		}
		if idx := spec.SessionSlot; idx >= 0 && (len(state.SessionLanes[ref]) <= idx || state.SessionLanes[ref][idx] != expected) {
			return ""
		}
	}
	return expected
}

// A later explicit Stop always wins over a requested restart.
func (m *Manager) restartReservedLanes(ctx context.Context, previous *PoolStateFile) error {
	s := m.supervisor
	s.mu.Lock()
	active, ready, gen := s.publishedState, s.started, s.generation
	s.mu.Unlock()
	if !ready || !samePoolGeneration(previous, active) {
		return errPoolGenerationChanged
	}
	if !s.stopGeneration(active.CorePID, 0, active, false) {
		return errPoolGenerationChanged
	}
	m.EmitChanged("pool-stopped")
	gen++
	if result := s.start(ctx, &gen); !result.OK {
		return errors.New(result.Error)
	}
	return nil
}
