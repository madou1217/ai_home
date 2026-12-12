package aihserver

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"time"

	n "github.com/madou1217/ai_home/core/network"
	cr "github.com/madou1217/ai_home/internal/runtime/clipboardruntime"
	nf "github.com/madou1217/ai_home/internal/runtime/networkfabric"
)

const maxCoordinatedReceivers = 12

type prepareTicket struct {
	intent  cr.FabricTransportPrepare
	epoch   uint64
	expires time.Time
}

func (b *clipboardFabricBridge) currentCoordinatorLocked(d *coordinatorDiscovery) bool {
	for _, current := range b.coordinators {
		if current == d {
			return d.checkedAt.IsZero() || time.Since(d.checkedAt) < coordinatorTTL
		}
	}
	return false
}

// Only the shared identity lookup continues between requests. No worker can
// admit a receiver on behalf of an absent sender. Each POST consumes its
// ticket under the slot lock, even when it has to return another one.
func (b *clipboardFabricBridge) takePrepareTicket(id string) (prepareTicket, *coordinatorDiscovery, error) {
	b.coordinatorMu.Lock()
	defer b.coordinatorMu.Unlock()
	for _, d := range b.coordinators {
		if ticket, ok := d.tickets[id]; ok {
			delete(d.tickets, id)
			if time.Now().Before(ticket.expires) {
				return ticket, d, nil
			}
		}
	}
	return prepareTicket{}, nil, n.ErrIdentity
}

func (b *clipboardFabricBridge) issuePrepareTicket(d *coordinatorDiscovery, ticket prepareTicket) (string, error) {
	var token [16]byte
	rand.Read(token[:])
	id := hex.EncodeToString(token[:])
	b.coordinatorMu.Lock()
	defer b.coordinatorMu.Unlock()
	if !b.currentCoordinatorLocked(d) || !time.Now().Before(ticket.expires) {
		return "", n.ErrIdentity
	}
	if len(d.tickets) >= maxCoordinatedReceivers {
		return "", nf.ErrCapacity
	}
	if d.tickets == nil {
		d.tickets = make(map[string]prepareTicket)
	}
	d.tickets[id] = ticket
	return id, nil
}

func (b *clipboardFabricBridge) startPrepare(ctx context.Context, in cr.FabricTransportPrepare) (prepareTicket, *coordinatorDiscovery, bool, error) {
	service := n.ServiceID(in.Service)
	if service != nf.ProbeService && service != cr.FabricTextService && service != cr.FabricBulkService {
		return prepareTicket{}, nil, false, n.ErrService
	}
	source := n.NodeID(in.SourceNodeID)
	if !n.ValidNodeID(source) || !n.ValidNodeID(n.NodeID(in.CoordinatorNodeID)) ||
		source == b.fabric.manager.NodeID() || in.SourceNodeID == in.CoordinatorNodeID ||
		in.Endpoint == "" || coordinatorListener(in.Endpoint) != in.Endpoint {
		return prepareTicket{}, nil, false, n.ErrIdentity
	}
	epoch, err := b.fabric.p2pTrustEpoch(ctx, source, service)
	if err != nil {
		return prepareTicket{}, nil, false, err
	}
	d, pending, err := b.startCoordinator(ctx, in.Transport)
	return prepareTicket{intent: in, epoch: epoch, expires: time.Now().Add(7 * time.Second)}, d, pending, err
}

// A continuation can only finish its original discovery. It cannot select
// another service, establish a new identity or follow a rotated profile.
func (b *clipboardFabricBridge) prepareCoordinatedTransport(ctx context.Context, req cr.FabricPrepareRequest, async bool) (string, error) {
	if b.fabric == nil || b.fabric.p2p == nil {
		return "", n.ErrService
	}
	var ticket prepareTicket
	var d *coordinatorDiscovery
	var err error
	wait := true
	if req.Continuation != "" {
		ticket, d, err = b.takePrepareTicket(req.Continuation)
	} else {
		ticket, d, wait, err = b.startPrepare(ctx, req.FabricTransportPrepare)
	}
	if err != nil {
		return "", err
	}
	if wait {
		var timeout <-chan time.Time
		if async {
			timer := time.NewTimer(110 * time.Millisecond)
			defer timer.Stop()
			timeout = timer.C
		}
		select {
		case <-ctx.Done():
			return "", ctx.Err()
		case <-timeout:
			return b.issuePrepareTicket(d, ticket)
		case <-d.done:
		}
	}
	in := ticket.intent
	coord, err := b.verifiedCoordinator(ctx, in.Transport, d, wait)
	if err != nil {
		return "", err
	}
	if in.CoordinatorNodeID != string(coord.node) || in.Endpoint != coord.endpoint {
		return "", n.ErrIdentity
	}
	epoch, err := b.fabric.p2pTrustEpoch(ctx, n.NodeID(in.SourceNodeID), n.ServiceID(in.Service))
	if err != nil || epoch != ticket.epoch {
		return "", n.ErrTrust
	}
	return "", b.admitCoordinatedTransport(ctx, ticket, coord)
}
