package egress

import (
	"context"
	"errors"
	"strings"
	"sync"
)

// Resolve the controller, tags and target IDs under a single binding. No
// network requests under syncMu. Never probe via a leftover config on disk.
type probeBatch struct {
	source  runtimeSnapshot
	ctrl    *ControllerClient
	entries []RuntimeNodeEntry
	timeout int
}

func (m *Manager) prepareProbes(ctx context.Context, target string, dueLimit int) (*probeBatch, error) {
	m.syncMu.Lock()
	defer m.syncMu.Unlock()
	batch := &probeBatch{}
	source := &batch.source
	if _, _, err := m.bindRuntimeSource(source); err != nil {
		return nil, err
	}
	if source.state == nil || source.cfg == nil {
		return nil, errors.New("egress_pool_not_ready")
	}
	policy, err := ReadNodePolicyStrict(ctx, m.aiHomeDir)
	if err != nil {
		return nil, err
	}
	batch.timeout = EffectiveProbeTimeoutMS(policy, m.probeTimeoutMS)
	batch.ctrl = NewControllerClient(source.state.ControllerPort, source.state.Secret, m.httpClient)
	if target != "" {
		entry, ok := m.health.NodeInfo(target)
		if !ok {
			return nil, errors.New("egress_pool_node_unknown")
		}
		batch.entries = []RuntimeNodeEntry{entry}
	} else if dueLimit > 0 {
		for _, name := range m.health.DueForProbe(dueLimit, &policy, m.nowMS()) {
			if entry, ok := m.health.NodeInfo(name); ok {
				batch.entries = append(batch.entries, entry)
			}
		}
	} else {
		batch.entries = m.health.Nodes()
	}
	return batch, m.checkSelectionSource(source)
}

func (m *Manager) runProbes(ctx context.Context, batch *probeBatch, concurrency int) ([]NodeProbeOutcome, error) {
	results := make([]NodeProbeOutcome, len(batch.entries))
	if len(results) == 0 {
		return results, nil
	}
	jobs := make(chan int, len(results))
	for i := range results {
		jobs <- i
	}
	close(jobs)
	var wg sync.WaitGroup
	for w := 0; w < min(concurrency, len(results)); w++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for idx := range jobs {
				if ctx.Err() != nil {
					return
				}
				entry := batch.entries[idx]
				out := NodeProbeOutcome{Name: entry.Name}
				delay, err := batch.ctrl.ProbeDelay(ctx, entry.Name, m.probeURL, batch.timeout)
				if err == nil && delay > 0 {
					out.OK, out.LatencyMS = true, delay
				} else {
					out.Error = "probe_unreachable"
				}
				results[idx] = out
			}
		}()
	}
	wg.Wait()
	if ctx.Err() != nil {
		return nil, errors.New("probe_cancelled")
	}
	// A stopped or replaced controller is not evidence against its nodes.
	// Validate once for the batch instead of rereading state for every node.
	for _, out := range results {
		if !out.OK {
			if ok, err := batch.ctrl.Version(ctx); err != nil || !ok {
				return nil, errors.New("egress_pool_controller_unavailable")
			}
			break
		}
	}
	if err := m.checkSelectionSource(&batch.source); err != nil {
		return nil, err
	}
	for i, out := range results {
		if !m.health.recordProbe(out.Name, &batch.entries[i], out.OK, out.LatencyMS, out.Error, m.health.IsCooling(out.Name, m.nowMS())) {
			return nil, errPoolGenerationChanged
		}
	}
	if err := m.health.Save(); err != nil {
		return nil, errors.New("egress_pool_health_write_failed")
	}
	return results, nil
}

// ProbePoolNodes probes one node or the entire current registry.
func (m *Manager) ProbePoolNodes(ctx context.Context, nodeName string) PoolActionResult {
	batch, err := m.prepareProbes(ctx, strings.TrimSpace(nodeName), 0)
	if err != nil {
		return PoolActionResult{Error: err.Error()}
	}
	results, err := m.runProbes(ctx, batch, DefaultProbeConcurrency)
	if err != nil {
		return PoolActionResult{Error: err.Error()}
	}
	if err := m.ReconcileLanes(ctx); err != nil {
		return PoolActionResult{Error: err.Error()}
	}
	m.EmitChanged("probe")
	return PoolActionResult{OK: true, Results: results}
}

// ProbeNode is also used as a neutral control in upstream probes.
func (m *Manager) ProbeNode(ctx context.Context, name string) NodeProbeOutcome {
	target := strings.TrimSpace(name)
	if target == "" {
		return NodeProbeOutcome{Error: "egress_pool_node_unknown"}
	}
	batch, err := m.prepareProbes(ctx, target, 0)
	if err != nil {
		return NodeProbeOutcome{Name: target, Error: err.Error()}
	}
	results, err := m.runProbes(ctx, batch, 1)
	if err != nil {
		return NodeProbeOutcome{Name: target, Error: err.Error()}
	}
	return results[0]
}
