package chatruntime

import (
	"bytes"
	"crypto/sha256"
	"hash"
	"io"

	"github.com/madou1217/ai_home/internal/runtime/codexrollout"
)

// A slow local write can fail after the native turn has already ended. This
// is NOT the missing-command path. Require every native item in order and
// the complete stream of exactly one failed draft. Never return its text.
type failedDraft struct {
	id                                           string
	order                                        []string
	report                                       [sha256.Size]byte
	digest                                       hash.Hash
	completedAt, reportAt, heldAt, last, created int64
	closed                                       bool
}

func (h StageHold) finishedPlan() bool {
	return h.Projection != nil && h.Projection.Plan != nil && h.Projection.CompletedAt < h.At
}

func newFailedDraft(p *codexrollout.ClosedProjection, heldAt int64) *failedDraft {
	plan := p.Plan
	order := plan.ItemOrder
	if len(order) < 2 || len(order) != len(p.Items) || p.Items[order[len(order)-1]] != "Plan" ||
		len(p.Commands) == 0 || len(p.Commands) != p.Calls || plan.Searches != 0 || plan.Denied != 0 ||
		plan.ReportAt < p.StartedAt || plan.ReportAt > p.CompletedAt || p.CompletedAt >= heldAt {
		return nil
	}
	return &failedDraft{id: order[len(order)-1], order: order[:len(order)-1], report: plan.Report, digest: sha256.New(),
		completedAt: p.CompletedAt, reportAt: plan.ReportAt, heldAt: heldAt}
}

func (d *failedDraft) observe(ev EventEnvelope) bool {
	if ev.At < d.last || ev.At > d.heldAt {
		return false
	}
	d.last = ev.At
	if d.closed {
		return ev.Type == "session.policy.changed" || ev.Type == "turn.failed"
	}
	if ev.Payload["stageSettlement"] == true {
		return d.created != 0 && ev.At >= d.completedAt
	}
	if d.created != 0 {
		return ev.Type == "timeline.item.delta" && ev.ItemID == d.id
	}
	if ev.Type == "timeline.item.completed" {
		if len(d.order) == 0 || d.order[0] != ev.ItemID {
			return false
		}
		d.order = d.order[1:]
	}
	return true
}

func (d *failedDraft) item(ev EventEnvelope, item, detail map[string]any, settled bool) bool {
	steps, ok := detail["steps"].([]any)
	created, _ := asSafeInt64(item["createdAt"])
	if len(d.order) != 0 || item["kind"] != "plan" || !ok || len(steps) != 0 || len(detail) != 2 || detail["state"] != "draft" || created <= 0 {
		return false
	}
	if !settled {
		if ev.Type != "timeline.item.started" || d.created != 0 || ev.At > d.reportAt || created > ev.At || item["status"] != "running" || item["content"] != "" {
			return false
		}
		d.created = created
		return true
	}
	text, _ := item["content"].(string)
	updated, _ := asSafeInt64(item["updatedAt"])
	d.closed = created == d.created && updated == ev.At && item["status"] == "failed" && text != "" &&
		sha256.Sum256([]byte(text)) == d.report && bytes.Equal(d.digest.Sum(nil), d.report[:])
	return d.closed
}

func (d *failedDraft) delta(ev EventEnvelope, detail map[string]any) bool {
	chunk, _ := ev.Payload["chunk"].(string)
	if d.created == 0 || ev.At > d.reportAt || len(detail) != 1 || detail["channel"] != "plan" || chunk == "" {
		return false
	}
	_, _ = io.WriteString(d.digest, chunk)
	return true
}
