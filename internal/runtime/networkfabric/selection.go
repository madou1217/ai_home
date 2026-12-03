package networkfabric

import (
	"context"
	"errors"
	"sort"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type pathUnavailable struct{ cause error }

func (e *pathUnavailable) Error() string { return "network_transport_unavailable" }
func (e *pathUnavailable) Unwrap() error { return e.cause }

type PathHealth struct {
	Path           network.PathID
	Outcome        string
	FailureReason  string `json:",omitempty"`
	ObservedAt     time.Time
	ConnectionTime time.Duration
}

const healthTTL = 60 * time.Second
const maxHealthRecords = 256

// Health records authenticated connection setup, not RTT or service throughput.
// Policy rejections before dialing do not poison reachability measurements.
func (d *Dialer) recordHealth(c network.PathVersion, elapsed time.Duration, err error) {
	outcome := "authenticated"
	if err != nil {
		outcome = "rejected"
		var unavailable *pathUnavailable
		if errors.As(err, &unavailable) {
			outcome = "unavailable"
		}
	}
	now := time.Now()
	d.healthMu.Lock()
	defer d.healthMu.Unlock()
	for k, v := range d.health {
		if now.Sub(v.ObservedAt) > healthTTL {
			delete(d.health, k)
		}
	}
	if len(d.health) >= maxHealthRecords {
		var oldest network.PathVersion
		var when time.Time
		for k, v := range d.health {
			if when.IsZero() || v.ObservedAt.Before(when) {
				oldest = k
				when = v.ObservedAt
			}
		}
		delete(d.health, oldest)
	}
	d.health[c] = PathHealth{Path: c.Candidate.ID, Outcome: outcome, FailureReason: TransportFailureReason(err), ObservedAt: now, ConnectionTime: elapsed}
}
func (d *Dialer) Health(id network.PathID) (PathHealth, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, e := d.registry.Version(ctx, id)
	if e != nil {
		return PathHealth{}, false
	}
	return d.healthVersion(v)
}
func (d *Dialer) healthVersion(v network.PathVersion) (PathHealth, bool) {
	d.healthMu.Lock()
	defer d.healthMu.Unlock()
	h, ok := d.health[v]
	return h, ok && time.Since(h.ObservedAt) <= healthTTL
}

// DialAny selects only explicitly enumerated candidates for the same node
// and service. Validate the entire set before opening a socket. Never retry
// authentication or policy failures; never replay application bytes.
func (d *Dialer) DialAny(ctx context.Context, req network.Request, ids []network.PathID) (*Channel, network.PathID, error) {
	if req.Path != "" || len(ids) == 0 || len(ids) > 8 {
		return nil, "", network.ErrPath
	}
	if req.Source != d.manager.NodeID() {
		return nil, "", network.ErrIdentity
	}
	if req.RequiredEgress != "" {
		return nil, "", network.ErrEgress
	}
	if _, err := d.manager.authorize(ctx, req.Target, req.Service); err != nil {
		return nil, "", err
	}
	type choice struct {
		c       network.Candidate
		version network.PathVersion
		rank    int
		latency time.Duration
	}
	choices := make([]choice, 0, len(ids))
	versions, e := d.registry.Versions(ctx, ids...)
	if e != nil {
		return nil, "", e
	}
	for _, vrs := range versions {
		c := vrs.Candidate
		if c.Source != req.Source || c.Target != req.Target {
			return nil, "", network.ErrIdentity
		}
		if c.Service != req.Service {
			return nil, "", network.ErrService
		}
		if !req.AllowedModes[c.Mode] {
			return nil, "", network.ErrPathMode
		}
		if _, ok := d.adapters[c.Transport]; !ok {
			return nil, "", network.ErrPath
		}
		v := choice{c: c, version: vrs, rank: 1}
		if h, ok := d.healthVersion(vrs); ok {
			switch h.Outcome {
			case "authenticated":
				v.rank = 0
				v.latency = h.ConnectionTime
			case "unavailable":
				v.rank = 2
			}
		}
		choices = append(choices, v)
	}
	sort.SliceStable(choices, func(i, j int) bool {
		a, b := choices[i], choices[j]
		if a.rank != b.rank {
			return a.rank < b.rank
		}
		return a.rank == 0 && a.latency < b.latency
	})
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	var last error
	for _, v := range choices {
		if err := ctx.Err(); err != nil {
			return nil, "", err
		}
		if err := d.registry.CheckVersions(ctx, versions...); err != nil {
			return nil, "", network.ErrPath
		}
		req.Path = v.c.ID
		ch, err := d.DialPathVersion(ctx, req, v.version)
		if err == nil {
			if e := d.registry.CheckVersions(ctx, versions...); e != nil {
				ch.Close()
				return nil, "", e
			}
			return ch, v.c.ID, nil
		}
		var unavailable *pathUnavailable
		if !errors.As(err, &unavailable) {
			return nil, "", err
		}
		last = err
	}
	return nil, "", last
}

// IsPathUnavailable recognizes only the dial-stage connectivity failures
// classified by Fabric adapters. Callers must not use it for replaying an
// operation that has already opened an application channel.
func IsPathUnavailable(err error) bool {
	var unavailable *pathUnavailable
	return errors.As(err, &unavailable)
}

// CapturePathVersions captures an exact value-approved set at admission.
// Callers carrying an earlier approval must retain these versions.
func (d *Dialer) CapturePathVersions(ctx context.Context, paths []network.Candidate) ([]network.PathVersion, error) {
	ids := make([]network.PathID, len(paths))
	for i, c := range paths {
		ids[i] = c.ID
	}
	vs, e := d.registry.Versions(ctx, ids...)
	if e != nil {
		return nil, e
	}
	for i, v := range vs {
		if v.Candidate != paths[i] {
			return nil, network.ErrPath
		}
	}
	return vs, nil
}
func (d *Dialer) CapturePathVersion(ctx context.Context, id network.PathID) (network.PathVersion, error) {
	return d.registry.Version(ctx, id)
}

// PinnedVersionsEpoch checks the original set and the current durable trust,
// including a second coherent version check after trust I/O.
func (d *Dialer) PinnedVersionsEpoch(ctx context.Context, paths []network.PathVersion, expected uint64) (uint64, error) {
	if len(paths) == 0 || len(paths) > 8 {
		return 0, network.ErrPath
	}
	first := paths[0].Candidate
	if first.Source != d.manager.NodeID() {
		return 0, network.ErrIdentity
	}
	for _, v := range paths {
		c := v.Candidate
		if c.Source != first.Source || c.Target != first.Target {
			return 0, network.ErrIdentity
		}
		if c.Service != first.Service {
			return 0, network.ErrService
		}
		if d.adapters[c.Transport] == nil {
			return 0, network.ErrPath
		}
	}
	if e := d.registry.CheckVersions(ctx, paths...); e != nil {
		return 0, e
	}
	trust, e := d.manager.authorize(ctx, first.Target, first.Service)
	if e != nil {
		return 0, e
	}
	if expected != 0 && trust.Epoch != expected {
		return 0, network.ErrEpoch
	}
	if e = d.registry.CheckVersions(ctx, paths...); e != nil {
		return 0, e
	}
	return trust.Epoch, nil
}

// PinnedSetEpoch is a compatibility check of values at invocation only.
func (d *Dialer) PinnedSetEpoch(ctx context.Context, paths []network.Candidate, expected uint64) (uint64, error) {
	vs, e := d.CapturePathVersions(ctx, paths)
	if e != nil {
		return 0, e
	}
	return d.PinnedVersionsEpoch(ctx, vs, expected)
}
