//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type Observation struct {
	AccessedNS       *int64           `json:"accessedNs,omitempty"`
	Path             string           `json:"path"`
	ParentMatches    bool             `json:"parentMatches"`
	Status           string           `json:"status"`
	Metadata         *p.MountMetadata `json:"metadata,omitempty"`
	RangeSHA256      string           `json:"rangeSha256,omitempty"`
	LinkTargetSHA256 string           `json:"linkTargetSha256,omitempty"`
	RangeBytes       int              `json:"rangeBytes,omitempty"`
}
type PendingMutation struct {
	Quarantine        *Observation             `json:"quarantine,omitempty"`
	Phases            []journal.NamespacePhase `json:"phases,omitempty"`
	Outcome           journal.Outcome          `json:"outcome"`
	Source            Observation              `json:"source"`
	Destination       *Observation             `json:"destination,omitempty"`
	LinkTargetMatches bool                     `json:"linkTargetMatches,omitempty"`
	RangeMatches      bool                     `json:"rangeMatches"`
	ObservationSHA256 string                   `json:"observationSha256,omitempty"`
	// A failed inspection or matching observation never opens the write gate.
	RequiresReconciliation bool `json:"requiresReconciliation"`
}

// InspectUnresolved is read-only. It neither retries a mutation nor changes
// its journal state. An operator must establish causality independently.
func (m *Mutator) InspectUnresolved(ctx context.Context) ([]PendingMutation, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.inspectUnresolvedLocked(ctx)
}
func (m *Mutator) inspectUnresolvedLocked(ctx context.Context) ([]PendingMutation, error) {
	if !m.rootValid() {
		return nil, stale()
	}
	pending, err := m.log.Pending(ctx)
	if err != nil {
		return nil, err
	}
	out := make([]PendingMutation, 0, len(pending))
	for _, item := range pending {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		ob := PendingMutation{Outcome: item, RequiresReconciliation: true}
		if item.Operation == p.MutationRename {
			phases, e := m.log.NamespacePhases(ctx, item.ID)
			if e != nil {
				return nil, e
			}
			ob.Phases = phases
		}
		var e recoveryEvidence
		if (item.Operation == retainedRestore || item.Operation == retainedPurge) && json.Unmarshal(item.Evidence, &e) == nil && validUUID(e.RetainedID) {
			ob.Source = m.observeRetained(e.RetainedID)
			if item.Operation == retainedRestore {
				dst := m.observe(e.Destination, e.DestinationParentIdentity, 0, 0, false)
				ob.Destination = &dst
			}
			ob.ObservationSHA256 = observationDigest(ob)
			out = append(out, ob)
			continue
		}
		if err := json.Unmarshal(item.Evidence, &e); err != nil || !validPath(e.Path) || e.Path == "." || e.ParentIdentity == "" {
			ob.Source.Status = "evidence_unavailable"
			ob.ObservationSHA256 = observationDigest(ob)
			out = append(out, ob)
			continue
		}
		ob.Source = m.observe(e.Path, e.ParentIdentity, e.Offset, e.Length, item.Operation == p.MutationTimes)
		if item.Operation == p.MutationSymlink && e.LinkTargetSHA256 != "" && ob.Source.Status == "present" && ob.Source.LinkTargetSHA256 == e.LinkTargetSHA256 {
			ob.LinkTargetMatches = true
		}
		if item.Operation == p.MutationRename || item.Operation == p.MutationUnlink || item.Operation == p.MutationRmdir {
			q := m.observeRetained(item.ID)
			ob.Quarantine = &q
		}
		if (item.Operation == p.MutationWrite || item.Operation == p.MutationAppend) && e.DataSHA256 != "" && ob.Source.Status == "present" && ob.Source.RangeBytes == e.Length && ob.Source.RangeSHA256 == e.DataSHA256 {
			ob.RangeMatches = true
		}
		if item.Operation == p.MutationRename {
			dst := m.observe(e.Destination, e.DestinationParentIdentity, 0, 0, false)
			ob.Destination = &dst
		}
		ob.ObservationSHA256 = observationDigest(ob)
		out = append(out, ob)
	}
	return out, nil
}
func observationDigest(item PendingMutation) string {
	item.ObservationSHA256 = ""
	raw, _ := json.Marshal(item)
	sum := sha256.Sum256(raw)
	return hex.EncodeToString(sum[:])
}

// AcknowledgeUnresolved never mutates project bytes or asserts causality.
// Use only from an offline operator process with the exclusive root lease.
// A changed observation or any open write descriptor forces another review.
func (m *Mutator) AcknowledgeUnresolved(ctx context.Context, id, digest, note string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.poisoned || len(m.writers) != 0 {
		return errors.New("close the active write plane and reopen offline for reconciliation")
	}
	items, err := m.inspectUnresolvedLocked(ctx)
	if err != nil {
		return err
	}
	for _, item := range items {
		if item.Outcome.ID != id {
			continue
		}
		if item.ObservationSHA256 != digest {
			return errors.New("observation changed; inspect again")
		}
		return m.log.AcknowledgeUncertain(ctx, id, digest, note)
	}
	return errors.New("operation is not pending reconciliation")
}

// InspectReconciliations exposes only durable operator records, separately
// from live observations. The caller still needs the exclusive offline lease.
func (m *Mutator) InspectReconciliations(ctx context.Context, after string, limit int) (journal.ReconciliationPage, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() || m.log == nil {
		return journal.ReconciliationPage{}, stale()
	}
	if len(m.writers) != 0 {
		return journal.ReconciliationPage{}, errors.New("close write descriptors before reconciliation audit")
	}
	return m.log.Reconciliations(ctx, after, limit)
}

// InspectNamespacePhases reads immutable phase evidence for both terminal
// and unresolved mutations. It never asserts that a crash-side effect
// occurred just because a "started" marker is present.
func (m *Mutator) InspectNamespacePhases(ctx context.Context, id string) (journal.NamespaceAudit, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if !m.rootValid() || m.log == nil {
		return journal.NamespaceAudit{}, stale()
	}
	if len(m.writers) != 0 {
		return journal.NamespaceAudit{}, errors.New("close active descriptors before namespace audit")
	}
	if !validUUID(id) {
		return journal.NamespaceAudit{}, errors.New("invalid operation UUID")
	}
	out, err := m.log.Get(ctx, id)
	if err != nil {
		return journal.NamespaceAudit{}, err
	}
	phases, err := m.log.NamespacePhases(ctx, id)
	if err != nil {
		return journal.NamespaceAudit{}, err
	}
	return journal.NamespaceAudit{Outcome: out, Phases: phases}, nil
}
