package aihserver

import (
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
)

// A recommendation is not an admission token or a measured bandwidth
// guarantee. The executor must independently validate all paths and epochs.
type bulkLaneWeight struct {
	Path           n.PathID          `json:"pathId"`
	Transport      string            `json:"transport"`
	Weight         int               `json:"weightPercent"`
	Evidence       string            `json:"evidence"`
	Sample         *bulkPathEvidence `json:"sample,omitempty"`
	PreviewIndices []int             `json:"previewIndices"`
}
type bulkWeightPlan struct {
	Node                n.NodeID         `json:"nodeId"`
	Epoch               uint64           `json:"epoch"`
	ObservedAt          time.Time        `json:"observedAt"`
	ExpiresAt           time.Time        `json:"expiresAt"`
	Reason              string           `json:"reason"`
	AdvisoryOnly        bool             `json:"advisoryOnly"`
	PreviewWindowChunks int              `json:"previewWindowChunks"`
	Lanes               []bulkLaneWeight `json:"lanes"`
}

const weightPlanTTL = 5 * time.Second

// Snapshot both samples under the same history lock. Unknown paths are
// explored equally; do not invent a speed for a missing observation.
func (f *fabricRuntime) planBulkWeights(paths []n.PathVersion, epoch uint64) (bulkWeightPlan, error) {
	var plan bulkWeightPlan
	if len(paths) != 2 || paths[0].Candidate.Mode == paths[1].Candidate.Mode || paths[0].Candidate.Target != paths[1].Candidate.Target || !bulkEvidenceEligible(paths[0].Candidate) || !bulkEvidenceEligible(paths[1].Candidate) {
		return plan, n.ErrPathMode
	}
	now := time.Now().UTC()
	plan = bulkWeightPlan{Node: paths[0].Candidate.Target, Epoch: epoch, ObservedAt: now, ExpiresAt: now.Add(weightPlanTTL), Reason: "insufficient-payload-evidence", AdvisoryOnly: true, Lanes: make([]bulkLaneWeight, 2)}
	h := &f.bulkHistory
	h.mu.Lock()
	defer h.mu.Unlock()
	for i, v := range paths {
		c := v.Candidate
		lane := bulkLaneWeight{Path: c.ID, Transport: c.Transport, Weight: 50, Evidence: "unknown"}
		if sample, ok := h.rows[v]; ok && sample.Epoch == epoch && now.Sub(sample.ObservedAt) <= bulkEvidenceTTL {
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
		if w, ok := cr.RelativeBulkWeights(cr.BulkPayloadCost{Bytes: a.Sample.PayloadBytes, OperationMs: a.Sample.OperationMs}, cr.BulkPayloadCost{Bytes: b.Sample.PayloadBytes, OperationMs: b.Sample.OperationMs}); ok {
			a.Weight, b.Weight = w[0], w[1]
			plan.Reason = "relative-confirmed-payload-cost"
		}
	}
	// A concrete bounded index preview is distinct from actual execution.
	// Both-unavailable deliberately produces no assignments.
	a.PreviewIndices, b.PreviewIndices = []int{}, []int{}
	if a.Weight+b.Weight == 100 {
		lanes, e := cr.AllocateBulkWindow(0, cr.BulkWeightWindow, [2]int{a.Weight, b.Weight})
		if e != nil {
			return bulkWeightPlan{}, e
		}
		plan.PreviewWindowChunks = cr.BulkWeightWindow
		a.PreviewIndices, b.PreviewIndices = lanes[0], lanes[1]
	}
	return plan, nil
}
