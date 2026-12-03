package networkfabric

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// Registry stores operator-provided immutable candidates with an incarnation
// allocated on insertion. Persistent reads consult the store, not a stale
// Registry instance. Re-registering an extant identical candidate is idempotent.
type PathStore interface {
	LoadPathVersions(context.Context) ([]network.PathVersion, error)
	ReadPathVersions(context.Context, []network.PathID) ([]network.PathVersion, error)
	SavePathVersion(context.Context, network.Candidate) (network.PathVersion, error)
	DeletePathVersion(context.Context, network.PathVersion) error
}
type Registry struct {
	store   PathStore
	source  network.NodeID
	mu      sync.RWMutex
	writers registryWriteGate
	paths   map[network.PathID]network.PathVersion
	next    uint64
}

func NewRegistry(source network.NodeID) *Registry {
	return &Registry{source: source, writers: newRegistryWriteGate(), paths: make(map[network.PathID]network.PathVersion)}
}
func OpenRegistry(ctx context.Context, source network.NodeID, store PathStore) (*Registry, error) {
	if store == nil {
		return nil, network.ErrPath
	}
	vs, e := store.LoadPathVersions(ctx)
	if e != nil {
		return nil, e
	}
	r := NewRegistry(source)
	for _, v := range vs {
		if v.Revision == 0 || v.Candidate.Source != source {
			return nil, network.ErrPath
		}
		if e = v.Candidate.Validate(); e != nil {
			return nil, e
		}
		if _, ok := r.paths[v.Candidate.ID]; ok {
			return nil, network.ErrPath
		}
		r.paths[v.Candidate.ID] = v
	}
	r.store = store
	r.paths = nil
	return r, nil
}
func (r *Registry) Register(c network.Candidate) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.RegisterContext(ctx, c)
}
func (r *Registry) RegisterContext(ctx context.Context, c network.Candidate) error {
	if e := c.Validate(); e != nil {
		return e
	}
	if c.Source != r.source {
		return network.ErrIdentity
	}
	release, e := r.writers.acquire(ctx)
	if e != nil {
		return e
	}
	defer release()
	if r.store != nil {
		v, e := r.store.SavePathVersion(ctx, c)
		if e != nil {
			return e
		}
		if v.Revision == 0 || v.Candidate != c {
			return network.ErrPath
		}
		return nil
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if v, ok := r.paths[c.ID]; ok {
		if v.Candidate != c {
			return network.ErrPath
		}
		return nil
	}
	if r.next >= 1<<63-1 {
		return network.ErrPath
	}
	r.next++
	r.paths[c.ID] = network.PathVersion{Candidate: c, Revision: r.next}
	return nil
}

// Versions returns an ordered, coherent snapshot of the requested paths.
func (r *Registry) Versions(ctx context.Context, ids ...network.PathID) ([]network.PathVersion, error) {
	if len(ids) == 0 || len(ids) > 8 {
		return nil, network.ErrPath
	}
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	seen := map[network.PathID]bool{}
	for _, id := range ids {
		if seen[id] {
			return nil, network.ErrPath
		}
		seen[id] = true
	}
	out := make([]network.PathVersion, 0, len(ids))
	if r.store != nil {
		vs, e := r.store.ReadPathVersions(ctx, ids)
		if e != nil {
			return nil, e
		}
		if len(vs) != len(ids) {
			return nil, network.ErrPath
		}
		byID := make(map[network.PathID]network.PathVersion, len(vs))
		for _, v := range vs {
			if v.Revision == 0 || v.Candidate.Source != r.source {
				return nil, network.ErrPath
			}
			byID[v.Candidate.ID] = v
		}
		for _, id := range ids {
			v, ok := byID[id]
			if !ok {
				return nil, network.ErrPath
			}
			out = append(out, v)
			delete(byID, id)
		}
	} else {
		r.mu.RLock()
		defer r.mu.RUnlock()
		for _, id := range ids {
			v, ok := r.paths[id]
			if !ok {
				return nil, network.ErrPathMissing
			}
			out = append(out, v)
		}
	}
	return out, ctx.Err()
}
func (r *Registry) Version(ctx context.Context, id network.PathID) (network.PathVersion, error) {
	vs, e := r.Versions(ctx, id)
	if e != nil {
		return network.PathVersion{}, e
	}
	return vs[0], nil
}
func (r *Registry) CheckVersions(ctx context.Context, expected ...network.PathVersion) error {
	ids := make([]network.PathID, len(expected))
	for i, v := range expected {
		ids[i] = v.Candidate.ID
	}
	actual, e := r.Versions(ctx, ids...)
	if e != nil {
		return e
	}
	for i, v := range expected {
		if v.Revision == 0 || actual[i] != v {
			return network.ErrPath
		}
	}
	return nil
}
func (r *Registry) Get(id network.PathID) (network.Candidate, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	v, e := r.Version(ctx, id)
	return v.Candidate, e
}
func (r *Registry) Remove(id network.PathID) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.RemoveContext(ctx, id)
}
func (r *Registry) RemoveContext(ctx context.Context, id network.PathID) error {
	release, e := r.writers.acquire(ctx)
	if e != nil {
		return e
	}
	defer release()
	if r.store != nil {
		v, e := r.Version(ctx, id)
		if errors.Is(e, network.ErrPathMissing) {
			return nil
		}
		if e != nil {
			return e
		}
		return r.store.DeletePathVersion(ctx, v)
	}
	r.mu.Lock()
	delete(r.paths, id)
	r.mu.Unlock()
	return nil
}
func (r *Registry) List(target network.NodeID, service network.ServiceID) []network.Candidate {
	result := make([]network.Candidate, 0)
	for _, c := range r.Snapshot() {
		if c.Target == target && c.Service == service {
			result = append(result, c)
		}
	}
	return result
}

// Snapshot is informational, never authority for a connection. Persistent
// failures yield no candidates; actual admission uses Version/CheckVersions.
func (r *Registry) Snapshot() []network.Candidate {
	var vs []network.PathVersion
	if r.store != nil {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		var e error
		vs, e = r.store.LoadPathVersions(ctx)
		if e != nil {
			return nil
		}
	} else {
		r.mu.RLock()
		defer r.mu.RUnlock()
		for _, v := range r.paths {
			vs = append(vs, v)
		}
	}
	result := make([]network.Candidate, 0, len(vs))
	for _, v := range vs {
		if v.Candidate.Source != r.source || v.Revision == 0 {
			return nil
		}
		result = append(result, v.Candidate)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
