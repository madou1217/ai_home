package aihserver

import (
	"context"
	"sort"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/application/clipboard"
	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const maxBulkJobs = 32
const bulkJobTimeout = 15 * time.Minute

type fabricBulkJobState struct {
	ID            string          `json:"id"`
	Target        n.NodeID        `json:"nodeId"`
	ItemID        string          `json:"itemId"`
	Schedule      cr.BulkSchedule `json:"schedule"`
	State         string          `json:"state"`
	StartedAt     time.Time       `json:"startedAt"`
	FinishedAt    *time.Time      `json:"finishedAt,omitempty"`
	Progress      cr.BulkProgress `json:"progress"`
	Result        *cr.BulkResult  `json:"result,omitempty"`
	Error         string          `json:"error,omitempty"`
	FailurePhase  string          `json:"failurePhase,omitempty"`
	FailureReason string          `json:"failureReason,omitempty"`
	Selection     *bulkSelection  `json:"selection,omitempty"`
}
type fabricBulkJob struct {
	state  fabricBulkJobState
	cancel context.CancelFunc
}

func (f *fabricRuntime) bulkJobStates() []fabricBulkJobState {
	p := f.p2p
	p.mu.Lock()
	defer p.mu.Unlock()
	out := make([]fabricBulkJobState, 0, len(p.bulkJobs))
	for _, j := range p.bulkJobs {
		out = append(out, j.state)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].StartedAt.After(out[j].StartedAt) })
	return out
}
func (f *fabricRuntime) bulkJobState(id string, cancel bool) (fabricBulkJobState, error) {
	var none fabricBulkJobState
	p := f.p2p
	if p == nil {
		return none, n.ErrService
	}
	if _, e := uuid.Parse(id); e != nil {
		return none, n.ErrPath
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	j := p.bulkJobs[id]
	if j == nil {
		return none, n.ErrPath
	}
	if cancel && j.state.FinishedAt == nil {
		j.state.State = "cancel-requested"
		j.cancel()
	}
	return j.state, nil
}
func (f *fabricRuntime) startBulkJob(ctx context.Context, itemID string, versions []n.PathVersion, schedule cr.BulkSchedule, coordinator n.NodeID) (fabricBulkJobState, error) {
	var none fabricBulkJobState
	versions = append([]n.PathVersion(nil), versions...)
	paths := make([]n.Candidate, len(versions))
	for i, v := range versions {
		paths[i] = v.Candidate
	}
	p := f.p2p
	if p == nil || f.clipboard == nil || f.clipboardListener == nil || len(paths) < 1 || len(paths) > 2 {
		return none, n.ErrService
	}
	if schedule == "" {
		schedule = cr.BulkScheduleFixed
	}
	if schedule != cr.BulkScheduleFixed && schedule != cr.BulkScheduleAdaptive && schedule != cr.BulkScheduleFailover && schedule != healthPreferred && schedule != cr.BulkScheduleWeighted {
		return none, n.ErrPathMode
	}
	item, e := f.clipboard.Get(ctx, itemID)
	if e != nil {
		return none, e
	}
	if item.Deleted || !item.Materialized || item.ByteSize <= 0 || item.ByteSize > int64(p.bulkMaxBytes) || (item.Kind != clipboard.KindFile && item.Kind != clipboard.KindImage) {
		return none, n.ErrService
	}
	d, pool, e := f.bulkDialer(ctx, paths, coordinator)
	if e != nil {
		return none, e
	}
	// Until admission succeeds the request owns the pool. Every early
	// rejection (including epoch, shutdown and capacity) releases it.
	admitted := false
	defer func() {
		if !admitted {
			pool.Close()
		}
	}()
	epoch, e := d.PinnedVersionsEpoch(ctx, versions, 0)
	if e != nil {
		return none, e
	}
	if schedule == cr.BulkScheduleWeighted {
		if e := cr.ValidateWeightedBulkPaths(paths); e != nil {
			return none, e
		}
	}
	requestedSchedule := schedule
	revision := f.bulkHistory.generation()
	selected, schedule, selection, e := f.chooseBulkPath(versions, epoch, schedule)
	if e != nil {
		return none, e
	}
	if _, e = d.PinnedVersionsEpoch(ctx, versions, epoch); e != nil {
		return none, e
	}
	// Admission is atomic with Fabric shutdown. A job is owned by the runtime,
	// not by the HTTP request; it never survives server shutdown/restart.
	f.mu.Lock()
	defer f.mu.Unlock()
	if f.stopping || ctx.Err() != nil {
		return none, n.ErrPath
	}
	select {
	case p.bulkSend <- struct{}{}:
	default:
		return none, nf.ErrCapacity
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if len(p.bulkJobs) >= maxBulkJobs {
		var oldest string
		var when time.Time
		for id, j := range p.bulkJobs {
			if j.state.FinishedAt != nil && (oldest == "" || j.state.StartedAt.Before(when)) {
				oldest = id
				when = j.state.StartedAt
			}
		}
		if oldest == "" {
			<-p.bulkSend
			return none, nf.ErrCapacity
		}
		delete(p.bulkJobs, oldest)
	}
	life, cancel := context.WithTimeout(f.ctx, bulkJobTimeout)
	j := &fabricBulkJob{state: fabricBulkJobState{ID: uuid.NewString(), Target: paths[0].Target, ItemID: itemID, Schedule: requestedSchedule, Selection: selection, State: "preparing", StartedAt: time.Now()}, cancel: cancel}
	p.bulkJobs[j.state.ID] = j
	p.wg.Add(1)
	admitted = true
	go func() {
		defer p.wg.Done()
		defer cancel()
		result, e := cr.SendFabricBulkVersioned(life, f.clipboard, d, &p.bulkGate, itemID, p.bulkRoot, p.bulkMaxBytes, p.bulkMinFree, selected, schedule, epoch, item.SHA256, func(progress cr.BulkProgress) {
			p.mu.Lock()
			defer p.mu.Unlock()
			j.state.Progress = progress
			if j.state.State != "cancel-requested" {
				j.state.State = "sending"
			}
		})
		result.MuxConnections, result.MuxStreams = pool.Stats()
		result.MuxReusedConnections = pool.Reused()
		pool.Finish(e == nil && life.Err() == nil)
		if e == nil && life.Err() == nil {
			f.recordBulkEvidence(life, selected, epoch, revision, result)
		}
		p.mu.Lock()
		defer p.mu.Unlock()
		now := time.Now()
		j.state.FinishedAt = &now
		j.state.Result = &result
		j.state.FailurePhase, j.state.FailureReason = cr.BulkFailureDetails(e)
		switch {
		case e == nil:
			j.state.State = "received"
		case life.Err() == context.DeadlineExceeded:
			j.state.State = "timed-out"
			j.state.Error = "receipt_not_confirmed"
		case life.Err() != nil:
			j.state.State = "cancelled"
			j.state.Error = "receipt_not_confirmed"
		default:
			j.state.State = "failed"
			j.state.Error = "receipt_not_confirmed"
		}
		<-p.bulkSend
	}()
	return j.state, nil
}
