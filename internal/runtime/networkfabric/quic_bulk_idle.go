package networkfabric

import (
	"context"
	"net"
	"time"

	"github.com/madou1217/ai_home/core/network"
	"github.com/quic-go/quic-go"
)

const maxQUICIdleChallenges = 96
const QUICBulkIdleInterval = 10 * time.Second

func supportsBulkIdle(conn *quic.Conn) bool {
	return conn.ConnectionState().TLS.NegotiatedProtocol == bulkMuxIdleALPN
}

// MaintainBulkIdle is strictly task-local. No dial, cache access, fallback,
// or business data is allowed here. The lane must own its inactive entry.
func (d *Dialer) MaintainBulkIdle(ctx context.Context, c network.Candidate, epoch uint64) (bool, error) {
	v, e := d.registry.Version(ctx, c.ID)
	if e != nil {
		return false, e
	}
	if v.Candidate != c {
		return false, network.ErrPath
	}
	return d.MaintainBulkIdleVersion(ctx, v, epoch)
}
func (d *Dialer) MaintainBulkIdleVersion(ctx context.Context, v network.PathVersion, epoch uint64) (bool, error) {
	c := v.Candidate
	if (c.Transport != "quic-mux-idle" && c.Transport != "quic-mux-shared") || epoch == 0 {
		return false, network.ErrPathMode
	}
	if _, e := d.PinnedVersionsEpoch(ctx, []network.PathVersion{v}, epoch); e != nil {
		return false, e
	}
	pool, ok := d.adapters[c.Transport].(*QUICBulkPool)
	if !ok {
		return false, network.ErrPathMode
	}
	confirmed, e := pool.maintainIdle(ctx, v, epoch)
	if e != nil {
		return confirmed, e
	}
	if _, e = d.PinnedVersionsEpoch(ctx, []network.PathVersion{v}, epoch); e != nil {
		return confirmed, e
	}
	return confirmed, nil
}
func (p *QUICBulkPool) maintainIdle(ctx context.Context, v network.PathVersion, epoch uint64) (bool, error) {
	c := v.Candidate
	ctx, stop := p.laneContext(ctx)
	defer stop()
	entry, release, e := p.reserveLane(c, true)
	if e != nil {
		return false, e
	}
	if entry == nil {
		return false, nil
	}
	defer release()
	if entry.version != v {
		return false, network.ErrPath
	}
	if entry.epoch != epoch {
		return false, network.ErrEpoch
	}
	combined := supportsBulkSharedIdle(entry.conn)
	if !combined {
		// A shared lane that negotiated an older protocol has nothing to
		// maintain; an explicitly idle lane with an incompatible protocol is
		// a path-mode failure.
		if c.Transport == "quic-mux-shared" {
			return false, nil
		}
		if !supportsBulkIdle(entry.conn) {
			return false, network.ErrEpoch
		}
	}
	if entry.active || entry.streams >= maxBulkMuxStreams || entry.idleChallenges >= maxQUICIdleChallenges {
		return false, ErrCapacity
	}
	if combined && entry.idleLifetime >= maxQUICSharedIdleLifetime {
		return false, ErrCapacity
	}
	if entry.conn.Context().Err() != nil {
		return false, net.ErrClosed
	}
	if entry.conn.RemoteAddr().String() != c.Endpoint {
		return false, network.ErrEvidence
	}
	kind := bulkStreamHealth
	if combined {
		kind = bulkStreamSharedIdle
	}
	if e := p.manager.bulkChallenge(ctx, c, entry, kind); e != nil {
		_ = entry.conn.CloseWithError(0, "")
		return false, e
	}
	entry.idleChallenges++
	if combined {
		entry.idleLifetime++
	}
	return true, nil
}
