//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"io/fs"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// MutationOutcome remains available on a newly connected session. It does not
// open a descriptor, reissue an operation or clear an unresolved write gate.
func (m *Mutator) MutationOutcome(ctx context.Context, r p.MountMutationOutcomeRequest) (p.MutationResult, error) {
	id, err := uuid.Parse(r.ID)
	if err != nil || id == uuid.Nil || id.String() != r.ID {
		return p.MutationResult{}, fs.ErrInvalid
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() {
		return p.MutationResult{}, stale()
	}
	item, err := m.log.Get(ctx, r.ID)
	if errors.Is(err, sql.ErrNoRows) {
		return p.MutationResult{ID: r.ID, State: "unknown"}, nil
	}
	if err != nil {
		return p.MutationResult{}, err
	}
	if item.State == journal.Intent {
		return p.MutationResult{ID: r.ID, State: string(item.State)}, nil
	}
	var out p.MutationResult
	if err = json.Unmarshal(item.Result, &out); err != nil {
		return out, err
	}
	if out.ID != r.ID || out.State != string(item.State) {
		return p.MutationResult{}, journal.ErrUnresolved
	}
	return out, nil
}
