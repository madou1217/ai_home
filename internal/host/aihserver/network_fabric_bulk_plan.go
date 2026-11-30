package aihserver

import (
	"math"
	"time"

	n "github.com/madou1217/ai_home/core/network"
)

// A recommendation is not an admission token or a measured bandwidth
// guarantee. The executor must independently validate all paths and epochs.
type bulkLaneWeight struct {
	Path      n.PathID          `json:"pathId"`
	Transport string            `json:"transport"`
	Weight    int               `json:"weightPercent"`
	Evidence  string            `json:"evidence"`
	Sample    *bulkPathEvidence `json:"sample,omitempty"`
}
type bulkWeightPlan struct {
	Node         n.NodeID         `json:"nodeId"`
	Epoch        uint64           `json:"epoch"`
	ObservedAt   time.Time        `json:"observedAt"`
	ExpiresAt    time.Time        `json:"expiresAt"`
	Reason       string           `json:"reason"`
	AdvisoryOnly bool             `json:"advisoryOnly"`
	Lanes        []bulkLaneWeight `json:"lanes"`
}

const weightPlanTTL = 5 * time.Second

// Snapshot both samples under the same history lock. Unknown paths are
// explored equally; do not invent a speed for a missing observation.
func (f *fabricRuntime) planBulkWeights(paths []n.Candidate, epoch uint64) (bulkWeightPlan, error) {
	var plan bulkWeightPlan
	if len(paths) != 2 || paths[0].Mode == paths[1].Mode || paths[0].Target != paths[1].Target || !bulkEvidenceEligible(paths[0]) || !bulkEvidenceEligible(paths[1]) {
		return plan, n.ErrPathMode
	}
	now := time.Now().UTC()
	plan = bulkWeightPlan{Node: paths[0].Target, Epoch: epoch, ObservedAt: now, ExpiresAt: now.Add(weightPlanTTL), Reason: "insufficient-payload-evidence", AdvisoryOnly: true, Lanes: make([]bulkLaneWeight, 2)}
	h := &f.bulkHistory
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, c := range paths {
		lane := bulkLaneWeight{Path: c.ID, Transport: c.Transport, Weight: 50, Evidence: "unknown"}
		if sample, ok := h.rows[c]; ok && sample.Epoch == epoch && now.Sub(sample.ObservedAt) <= bulkEvidenceTTL {
			lane.Sample = &sample
			lane.Evidence = sample.Outcome
			if until := sample.ObservedAt.Add(bulkEvidenceTTL); until.Before(plan.ExpiresAt) {
				plan.ExpiresAt = until
			}
		}
		plan.Lanes[i] = lane
	}
	a, b := &plan.Lanes[0], &plan.Lanes[1]
	switch {
	case a.Evidence == "dial-unavailable" && b.Evidence == "dial-unavailable":
		a.Weight, b.Weight = 0, 0
		plan.Reason = "both-recently-unavailable"
	case a.Evidence == "dial-unavailable":
		a.Weight, b.Weight = 0, 100
		plan.Reason = "recent-dial-unavailable"
	case b.Evidence == "dial-unavailable":
		a.Weight, b.Weight = 100, 0
		plan.Reason = "recent-dial-unavailable"
	case a.Evidence == "payload-confirmed" && b.Evidence == "payload-confirmed":
		// Payload per millisecond of acknowledged operation, not link bitrate.
		// A floor keeps a successful slower lane available for exploration.
		ra := float64(a.Sample.PayloadBytes) / float64(max(a.Sample.OperationMs, 1))
		rb := float64(b.Sample.PayloadBytes) / float64(max(b.Sample.OperationMs, 1))
		if ra > 0 && rb > 0 {
			a.Weight = max(10, min(90, int(math.Round(100*ra/(ra+rb)))))
			b.Weight = 100 - a.Weight
			plan.Reason = "relative-confirmed-payload-cost"
		}
	}
	return plan, nil
}
