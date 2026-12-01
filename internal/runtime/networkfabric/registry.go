package networkfabric

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/network"
)

// Registry stores operator-provided immutable candidates. Discovery and
// measurements are separate; registered does not imply reachable or trusted.
type PathStore interface {
	LoadPaths(context.Context) ([]network.Candidate, error)
	SavePath(context.Context, network.Candidate) error
	DeletePath(context.Context, network.PathID) error
}

type Registry struct {
	store   PathStore
	source  network.NodeID
	mu      sync.RWMutex
	writers registryWriteGate
	paths   map[network.PathID]network.Candidate
}

func NewRegistry(source network.NodeID) *Registry {
	return &Registry{source: source, writers: newRegistryWriteGate(), paths: make(map[network.PathID]network.Candidate)}
}

// OpenRegistry restores only validated candidates for this installation.
func OpenRegistry(ctx context.Context, source network.NodeID, store PathStore) (*Registry, error) {
	if store == nil {
		return nil, network.ErrPath
	}
	paths, err := store.LoadPaths(ctx)
	if err != nil {
		return nil, err
	}
	r := NewRegistry(source)
	for _, c := range paths {
		if err = r.Register(c); err != nil {
			return nil, err
		}
	}
	r.store = store
	return r, nil
}
func (r *Registry) Register(c network.Candidate) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.RegisterContext(ctx, c)
}
func (r *Registry) RegisterContext(ctx context.Context, c network.Candidate) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Source != r.source {
		return network.ErrIdentity
	}
	release, err := r.writers.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	r.mu.RLock()
	existing, ok := r.paths[c.ID]
	r.mu.RUnlock()
	if ok && existing != c {
		return network.ErrPath
	}
	if r.store != nil {
		if err := r.store.SavePath(ctx, c); err != nil {
			return err
		}
	}
	// Publish only after persistence succeeds. Readers continue to see
	// the previous committed snapshot while storage is blocked.
	r.mu.Lock()
	r.paths[c.ID] = c
	r.mu.Unlock()
	return nil
}
func (r *Registry) Get(id network.PathID) (network.Candidate, error) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	c, ok := r.paths[id]
	if !ok {
		return c, network.ErrPath
	}
	return c, nil
}
func (r *Registry) Remove(id network.PathID) error {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return r.RemoveContext(ctx, id)
}
func (r *Registry) RemoveContext(ctx context.Context, id network.PathID) error {
	release, err := r.writers.acquire(ctx)
	if err != nil {
		return err
	}
	defer release()
	if r.store != nil {
		if err := r.store.DeletePath(ctx, id); err != nil {
			return err
		}
	}
	r.mu.Lock()
	delete(r.paths, id)
	r.mu.Unlock()
	return nil
}
func (r *Registry) List(target network.NodeID, service network.ServiceID) []network.Candidate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]network.Candidate, 0)
	for _, c := range r.paths {
		if c.Target == target && c.Service == service {
			result = append(result, c)
		}
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}

// Snapshot returns registered candidates, never inferred connectivity.
func (r *Registry) Snapshot() []network.Candidate {
	r.mu.RLock()
	defer r.mu.RUnlock()
	result := make([]network.Candidate, 0, len(r.paths))
	for _, c := range r.paths {
		result = append(result, c)
	}
	sort.Slice(result, func(i, j int) bool { return result[i].ID < result[j].ID })
	return result
}
