package networkfabric

import (
	"sort"
	"sync"

	"github.com/madou1217/ai_home/core/network"
)

// Registry stores operator-provided immutable candidates. Discovery and
// measurements are separate; registered does not imply reachable or trusted.
type Registry struct {
	source network.NodeID
	mu     sync.RWMutex
	paths  map[network.PathID]network.Candidate
}

func NewRegistry(source network.NodeID) *Registry {
	return &Registry{source: source, paths: make(map[network.PathID]network.Candidate)}
}
func (r *Registry) Register(c network.Candidate) error {
	if err := c.Validate(); err != nil {
		return err
	}
	if c.Source != r.source {
		return network.ErrIdentity
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if existing, ok := r.paths[c.ID]; ok && existing != c {
		return network.ErrPath
	}
	r.paths[c.ID] = c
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
func (r *Registry) Remove(id network.PathID) { r.mu.Lock(); defer r.mu.Unlock(); delete(r.paths, id) }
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
