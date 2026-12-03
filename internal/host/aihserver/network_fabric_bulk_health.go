package aihserver

import (
	"context"
	"sort"
	"sync"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

const healthPreferred cr.BulkSchedule = "health-preferred"
const bulkEvidenceTTL = 60 * time.Second
const maxBulkEvidence = 64

type bulkPathEvidence struct {
	Version      n.PathVersion `json:"-"`
	Path         n.PathID      `json:"pathId"`
	Node         n.NodeID      `json:"nodeId"`
	Transport    string        `json:"transport"`
	Epoch        uint64        `json:"epoch"`
	ObservedAt   time.Time     `json:"observedAt"`
	Outcome      string        `json:"outcome"`
	PayloadBytes int           `json:"payloadBytes"`
	Chunks       int           `json:"chunks"`
	OperationMs  int64         `json:"operationMs"`
}
type bulkSelection struct {
	Path   n.PathID `json:"pathId"`
	Reason string   `json:"reason"`
}
type fabricBulkHistory struct {
	mu       sync.Mutex
	revision uint64
	rows     map[n.PathVersion]bulkPathEvidence
}

func (h *fabricBulkHistory) generation() uint64 { h.mu.Lock(); defer h.mu.Unlock(); return h.revision }
func (h *fabricBulkHistory) invalidate(id n.PathID) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.revision++
	for c := range h.rows {
		if c.Candidate.ID == id {
			delete(h.rows, c)
		}
	}
}
func (h *fabricBulkHistory) lookup(c n.PathVersion, epoch uint64) (bulkPathEvidence, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	v, ok := h.rows[c]
	return v, ok && v.Epoch == epoch && time.Since(v.ObservedAt) <= bulkEvidenceTTL
}
func bulkEvidenceEligible(c n.Candidate) bool {
	return c.Service == cr.FabricBulkService && (c.Mode == n.TCP || c.Mode == n.QUICEndpoint)
}

// Only a completed transfer supplies evidence. A typed unavailable lane
// from successful adaptive failover is negative evidence; generic failure,
// cancellation and cached receipt latency do not score the network.
func (f *fabricRuntime) recordBulkEvidence(ctx context.Context, paths []n.PathVersion, epoch, revision uint64, result cr.BulkResult) {
	if ctx.Err() != nil {
		return
	}
	h := &f.bulkHistory
	for _, version := range paths {
		c := version.Candidate
		if !bulkEvidenceEligible(c) {
			continue
		}
		stats, ok := result.PathStats[c.ID]
		if !ok {
			continue
		}
		outcome := "payload-confirmed"
		if stats.Unavailable {
			outcome = "dial-unavailable"
		} else if stats.PayloadBytes < 1<<20 || stats.ReusedChunks != 0 || stats.Chunks == 0 {
			continue
		}
		v := bulkPathEvidence{Version: version, Path: c.ID, Node: c.Target, Transport: c.Transport, Epoch: epoch, ObservedAt: time.Now().UTC(), Outcome: outcome, PayloadBytes: stats.PayloadBytes, Chunks: stats.Chunks, OperationMs: stats.OperationMs}
		if !f.bulkEvidenceValid(ctx, v) {
			continue
		}
		h.mu.Lock()
		if revision != h.revision {
			h.mu.Unlock()
			return
		}
		if h.rows == nil {
			h.rows = make(map[n.PathVersion]bulkPathEvidence)
		}
		for k, row := range h.rows {
			if time.Since(row.ObservedAt) > bulkEvidenceTTL {
				delete(h.rows, k)
			}
		}
		if _, exists := h.rows[version]; !exists && len(h.rows) >= maxBulkEvidence {
			var oldest n.PathVersion
			var when time.Time
			for k, row := range h.rows {
				if when.IsZero() || row.ObservedAt.Before(when) {
					oldest = k
					when = row.ObservedAt
				}
			}
			delete(h.rows, oldest)
		}
		h.rows[version] = v
		h.mu.Unlock()
	}
}
func (f *fabricRuntime) bulkEvidenceValid(ctx context.Context, v bulkPathEvidence) bool {
	c := v.Version.Candidate
	if e := f.registry.CheckVersions(ctx, v.Version); e != nil || time.Since(v.ObservedAt) > bulkEvidenceTTL {
		return false
	}
	peer, e := f.store.Get(ctx, c.Target)
	return e == nil && peer.State == n.Trusted && peer.Epoch == v.Epoch && peer.AllowedServices[c.Service]
}
func (f *fabricRuntime) bulkEvidenceSnapshot(ctx context.Context) []bulkPathEvidence {
	h := &f.bulkHistory
	h.mu.Lock()
	rows := make([]bulkPathEvidence, 0, len(h.rows))
	for _, v := range h.rows {
		rows = append(rows, v)
	}
	h.mu.Unlock()
	out := make([]bulkPathEvidence, 0, len(rows))
	for _, v := range rows {
		if f.bulkEvidenceValid(ctx, v) {
			out = append(out, v)
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path < out[j].Path })
	return out
}

// This opt-in policy chooses one path once, before any file bytes. No
// speculative dialing, automatic fallback, or switching during a task.
func (f *fabricRuntime) chooseBulkPath(paths []n.PathVersion, epoch uint64, schedule cr.BulkSchedule) ([]n.PathVersion, cr.BulkSchedule, *bulkSelection, error) {
	if schedule != healthPreferred {
		return paths, schedule, nil, nil
	}
	if len(paths) != 2 || paths[0].Candidate.Mode == paths[1].Candidate.Mode || !bulkEvidenceEligible(paths[0].Candidate) || !bulkEvidenceEligible(paths[1].Candidate) {
		return nil, "", nil, n.ErrPathMode
	}
	a, okA := f.bulkHistory.lookup(paths[0], epoch)
	b, okB := f.bulkHistory.lookup(paths[1], epoch)
	idx, reason := 0, "confirmed-order"
	rank := func(v bulkPathEvidence, ok bool) int {
		if !ok {
			return 1
		}
		if v.Outcome == "dial-unavailable" {
			return 2
		}
		return 0
	}
	ra, rb := rank(a, okA), rank(b, okB)
	if ra != rb {
		reason = "recent-path-evidence"
		if rb < ra {
			idx = 1
		}
	} else if ra == 0 {
		reason = "confirmed-payload-operation-cost"
		// Integer milliseconds are rounded down by the source. Use a 1ms
		// floor, not an infinite throughput claim for sub-ms operations.
		if float64(max(b.OperationMs, 1))/float64(b.PayloadBytes) < float64(max(a.OperationMs, 1))/float64(a.PayloadBytes) {
			idx = 1
		}
	}
	return []n.PathVersion{paths[idx]}, cr.BulkScheduleFixed, &bulkSelection{Path: paths[idx].Candidate.ID, Reason: reason}, nil
}
