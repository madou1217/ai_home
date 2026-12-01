package networkfabric

import (
	"context"
	"errors"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type ProbeSample struct {
	Path                 network.PathID `json:"pathId"`
	Mode                 network.Mode   `json:"mode"`
	Outcome              string         `json:"outcome"`
	FailureReason        string         `json:"failureReason,omitempty"`
	ObservedAt           time.Time      `json:"observedAt"`
	ConnectionAndProbeMs int64          `json:"connectionAndProbeMs,omitempty"`
}

// WatchProbes runs only for an explicitly approved, immutable candidate set,
// within the caller's lifecycle. It never installs a daemon or discovers new
// targets. Only TCP dial failures are repeatable; a security or post-handshake
// application failure terminates the watch. No overlapping cycles.
func (d *Dialer) WatchProbes(ctx context.Context, req network.Request, ids []network.PathID, interval time.Duration, cycles int, emit func(ProbeSample) error) error {
	if req.Service != ProbeService || req.Path != "" || len(ids) == 0 || len(ids) > 8 || interval < 5*time.Second || interval > 10*time.Minute || cycles < 1 || cycles > 1000 || emit == nil {
		return network.ErrPath
	}
	if req.Source != d.manager.NodeID() {
		return network.ErrIdentity
	}
	if req.RequiredEgress != "" {
		return network.ErrEgress
	}
	if _, err := d.manager.authorize(ctx, req.Target, req.Service); err != nil {
		return err
	}
	candidates := make([]network.Candidate, 0, len(ids))
	seen := map[network.PathID]bool{}
	for _, id := range ids {
		if seen[id] {
			return network.ErrPath
		}
		seen[id] = true
		c, err := d.registry.Get(id)
		if err != nil {
			return err
		}
		if c.Source != req.Source || c.Target != req.Target {
			return network.ErrIdentity
		}
		if c.Service != req.Service {
			return network.ErrService
		}
		if !req.AllowedModes[c.Mode] {
			return network.ErrPathMode
		}
		if _, ok := d.adapters[c.Transport]; !ok {
			return network.ErrPath
		}
		candidates = append(candidates, c)
	}
	for i := 0; i < cycles; i++ {
		if err := ctx.Err(); err != nil {
			return err
		}
		// Revalidate the whole set before the next cycle; do not silently adopt
		// newly registered candidates or send challenges under stale trust.
		if _, err := d.manager.authorize(ctx, req.Target, req.Service); err != nil {
			return err
		}
		for _, c := range candidates {
			current, err := d.registry.Get(c.ID)
			if err != nil || current != c {
				return network.ErrPath
			}
		}
		for _, c := range candidates {
			current, err := d.registry.Get(c.ID)
			if err != nil || current != c {
				return network.ErrPath
			}
			req.Path = c.ID
			attempt, cancel := context.WithTimeout(ctx, 18*time.Second)
			elapsed, err := d.ProbePath(attempt, req)
			cancel()
			if ctx.Err() != nil {
				return ctx.Err()
			}
			sample := ProbeSample{Path: c.ID, Mode: c.Mode, ObservedAt: time.Now(), Outcome: "reachable"}
			if err == nil {
				sample.ConnectionAndProbeMs = elapsed.Milliseconds()
			} else {
				sample.FailureReason = TransportFailureReason(err)
				var unavailable *pathUnavailable
				if errors.As(err, &unavailable) {
					sample.Outcome = "unavailable"
				} else {
					sample.Outcome = "rejected"
				}
			}
			if e := emit(sample); e != nil {
				return e
			}
			if err != nil && sample.Outcome != "unavailable" {
				return err
			}
		}
		if i+1 == cycles {
			break
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return ctx.Err()
		case <-timer.C:
		}
	}
	return nil
}
