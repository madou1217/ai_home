package networkfabric

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"errors"
	"io"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

type rendezvousMemoryStore struct {
	mu      sync.RWMutex
	key     ed25519.PrivateKey
	records map[network.NodeID]network.TrustRecord
}

func (s *rendezvousMemoryStore) AcquireManager() (func(), error) {
	return func() {}, nil
}
func (s *rendezvousMemoryStore) Identity(context.Context) (ed25519.PrivateKey, error) {
	return append(ed25519.PrivateKey(nil), s.key...), nil
}
func (s *rendezvousMemoryStore) Get(_ context.Context, id network.NodeID) (network.TrustRecord, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	record, ok := s.records[id]
	if !ok {
		return network.TrustRecord{}, errors.New("test peer is not trusted")
	}
	return network.CloneTrust(record), nil
}
func (s *rendezvousMemoryStore) Put(_ context.Context, record network.TrustRecord, _ uint64) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.records[record.Node] = network.CloneTrust(record)
	return nil
}

func newRendezvousMemoryStore(t *testing.T) (*rendezvousMemoryStore, ed25519.PublicKey) {
	t.Helper()
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	return &rendezvousMemoryStore{key: key, records: make(map[network.NodeID]network.TrustRecord)}, pub
}

func rendezvousTrustRecord(t *testing.T, key ed25519.PublicKey, services ...network.ServiceID) network.TrustRecord {
	t.Helper()
	id, err := network.DeriveNodeID(key)
	if err != nil {
		t.Fatal(err)
	}
	allowed := make(map[network.ServiceID]bool, len(services))
	for _, service := range services {
		allowed[service] = true
	}
	record := network.TrustRecord{Node: id, Key: append(ed25519.PublicKey(nil), key...), State: network.Trusted, Epoch: 1, AllowedServices: allowed}
	if err := network.ValidateTrustRecord(record); err != nil {
		t.Fatal(err)
	}
	return record
}

func TestRendezvousQUICIdentityAndDataPlaneIPv4IPv6(t *testing.T) {
	families := []struct {
		name  string
		local netip.Addr
		addr  netip.AddrPort
	}{
		{name: "ipv4", local: netip.MustParseAddr("127.0.0.1"), addr: netip.MustParseAddrPort("127.0.0.1:0")},
		{name: "ipv6", local: netip.MustParseAddr("::1"), addr: netip.MustParseAddrPort("[::1]:0")},
	}
	for _, family := range families {
		t.Run(family.name, func(t *testing.T) {
			ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()

			coordinatorStore, coordinatorPublic := newRendezvousMemoryStore(t)
			sourceStore, sourcePublic := newRendezvousMemoryStore(t)
			targetStore, targetPublic := newRendezvousMemoryStore(t)

			coordinatorID, _ := network.DeriveNodeID(coordinatorPublic)
			sourceID, _ := network.DeriveNodeID(sourcePublic)
			targetID, _ := network.DeriveNodeID(targetPublic)

			coordinatorStore.records[sourceID] = rendezvousTrustRecord(t, sourcePublic, RendezvousService)
			coordinatorStore.records[targetID] = rendezvousTrustRecord(t, targetPublic, RendezvousService)
			sourceStore.records[coordinatorID] = rendezvousTrustRecord(t, coordinatorPublic, RendezvousService)
			sourceStore.records[targetID] = rendezvousTrustRecord(t, targetPublic, ProbeService)
			targetStore.records[coordinatorID] = rendezvousTrustRecord(t, coordinatorPublic, RendezvousService)
			targetStore.records[sourceID] = rendezvousTrustRecord(t, sourcePublic, ProbeService)

			coordinator, err := New(ctx, coordinatorStore)
			if err != nil {
				t.Fatal(err)
			}
			defer coordinator.Close()
			source, err := New(ctx, sourceStore)
			if err != nil {
				t.Fatal(err)
			}
			defer source.Close()
			target, err := New(ctx, targetStore)
			if err != nil {
				t.Fatal(err)
			}
			defer target.Close()

			listener, err := OpenRendezvous(family.addr)
			if err != nil {
				if family.local.Is6() {
					t.Skipf("IPv6 loopback unavailable: %v", err)
				}
				t.Fatal(err)
			}
			serveCtx, stopServe := context.WithCancel(ctx)
			serveDone := make(chan error, 1)
			go func() { serveDone <- coordinator.ServeRendezvous(serveCtx, listener) }()
			defer func() {
				stopServe()
				select {
				case err := <-serveDone:
					if err != nil {
						t.Errorf("coordinator ServeRendezvous: %v", err)
					}
				case <-time.After(3 * time.Second):
					t.Error("coordinator did not stop")
				}
			}()

			endpoint := listener.Addr().String()
			receiveDone := make(chan error, 1)
			go func() {
				receiveDone <- target.ReceiveRendezvousProbe(ctx, coordinatorID, sourceID, endpoint, family.local)
			}()

			transport := RendezvousTransport{Manager: source, Coordinator: coordinatorID}
			if family.local.Is4() {
				transport.LocalIP = family.local
			} else {
				transport.LocalIPv6 = family.local
			}
			candidate := network.Candidate{
				ID:        "rendezvous-integration",
				Source:    sourceID,
				Target:    targetID,
				Service:   ProbeService,
				Transport: "rendezvous",
				Endpoint:  endpoint,
				Mode:      network.QUICRendezvous,
			}
			raw, observation, err := transport.Dial(ctx, candidate)
			if err != nil {
				t.Fatalf("RendezvousTransport.Dial: %v", err)
			}
			defer raw.Close()
			if !observation.Observed || observation.EvidenceSource != "coordinator-observed UDP endpoints, same socket peer QUIC" {
				t.Fatalf("unexpected path observation: %+v", observation)
			}

			channel, err := source.Dial(ctx, raw, targetID, ProbeService)
			if err != nil {
				t.Fatalf("authenticated Fabric handshake over peer QUIC: %v", err)
			}
			defer channel.Close()
			challenge := make([]byte, 32)
			if _, err := rand.Read(challenge); err != nil {
				t.Fatal(err)
			}
			if _, err := channel.Write(challenge); err != nil {
				t.Fatalf("write authenticated challenge: %v", err)
			}
			echo := make([]byte, len(challenge))
			if _, err := io.ReadFull(channel, echo); err != nil {
				t.Fatalf("read authenticated challenge echo: %v", err)
			}
			if string(echo) != string(challenge) {
				t.Fatal("peer returned a different authenticated challenge")
			}
			select {
			case err := <-receiveDone:
				if err != nil {
					t.Fatalf("target ReceiveRendezvousProbe: %v", err)
				}
			case <-time.After(3 * time.Second):
				t.Fatal("target did not complete the authenticated QUIC probe")
			}
		})
	}
}

[executed on device: modeldeMac-mini.local (878d2116-7bb1-476b-b8aa-b18f097567e4)]

[executed on device: modeldeMac-mini.local (878d2116-7bb1-476b-b8aa-b18f097567e4)]