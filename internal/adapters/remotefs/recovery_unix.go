//go:build darwin || linux

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"
	"syscall"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Observation contains only current metadata and an optional range digest.
// Matching expected bytes is evidence, never proof that this operation applied.
type Observation struct {
	Path          string           `json:"path"`
	ParentMatches bool             `json:"parentMatches"`
	Status        string           `json:"status"`
	Metadata      *p.MountMetadata `json:"metadata,omitempty"`
	RangeSHA256   string           `json:"rangeSha256,omitempty"`
	RangeBytes    int              `json:"rangeBytes,omitempty"`
}
type PendingMutation struct {
	Quarantine        *Observation    `json:"quarantine,omitempty"`
	Outcome           journal.Outcome `json:"outcome"`
	Source            Observation     `json:"source"`
	Destination       *Observation    `json:"destination,omitempty"`
	RangeMatches      bool            `json:"rangeMatches"`
	ObservationSHA256 string          `json:"observationSha256,omitempty"`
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
		var e recoveryEvidence
		if err := json.Unmarshal(item.Evidence, &e); err != nil || !validPath(e.Path) || e.Path == "." || e.ParentIdentity == "" {
			ob.Source.Status = "evidence_unavailable"
			ob.ObservationSHA256 = observationDigest(ob)
			out = append(out, ob)
			continue
		}
		ob.Source = m.observe(e.Path, e.ParentIdentity, e.Offset, e.Length)
		if item.Operation == p.MutationRename || item.Operation == p.MutationUnlink || item.Operation == p.MutationRmdir {
			q := Observation{Path: item.ID, Status: "unavailable"}
			if m.quarantineValid() {
				if info, err := m.quarantine.Lstat(item.ID); err == nil {
					md := mountMetadata(info)
					q.Metadata = &md
					q.Status = "present"
				} else if errors.Is(err, fs.ErrNotExist) {
					q.Status = "missing"
				}
			}
			ob.Quarantine = &q
		}
		if item.Operation == p.MutationWrite && e.DataSHA256 != "" && ob.Source.Status == "present" && ob.Source.RangeBytes == e.Length && ob.Source.RangeSHA256 == e.DataSHA256 {
			ob.RangeMatches = true
		}
		if item.Operation == p.MutationRename {
			dst := m.observe(e.Destination, e.DestinationParentIdentity, 0, 0)
			ob.Destination = &dst
		}
		ob.ObservationSHA256 = observationDigest(ob)
		out = append(out, ob)
	}
	return out, nil
}
func (m *Mutator) observe(name, parentIdentity string, offset int64, length int) Observation {
	out := Observation{Path: name, Status: "unavailable"}
	if !validPath(name) || name == "." || parentIdentity == "" || offset < 0 || length < 0 || length > p.MaxMutationData || offset > p.MaxMutationFileSize-int64(length) {
		out.Status = "invalid_evidence"
		return out
	}
	parent, err := m.root.OpenRoot(path.Dir(name))
	if err != nil {
		out.Status = "parent_unavailable"
		return out
	}
	defer parent.Close()
	parentInfo, err := parent.Stat(".")
	if err != nil {
		return out
	}
	out.ParentMatches = fileIdentity(parentInfo) == parentIdentity
	if !out.ParentMatches {
		out.Status = "parent_changed"
		return out
	}
	base := path.Base(name)
	info, err := parent.Lstat(base)
	if errors.Is(err, fs.ErrNotExist) {
		out.Status = "missing"
		return out
	}
	if err != nil {
		return out
	}
	md := mountMetadata(info)
	out.Metadata = &md
	out.Status = "present"
	if length == 0 {
		return out
	}
	if !info.Mode().IsRegular() {
		out.Status = "not_regular"
		return out
	}
	f, err := parent.OpenFile(base, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		out.Status = "unavailable"
		return out
	}
	defer f.Close()
	before, err := f.Stat()
	if err != nil || !os.SameFile(info, before) || mountMetadata(before) != md {
		out.Status = "changed"
		return out
	}
	buf := make([]byte, length)
	n, err := f.ReadAt(buf, offset)
	if err != nil && !errors.Is(err, io.EOF) {
		out.Status = "unavailable"
		return out
	}
	after, err := f.Stat()
	if err != nil || mountMetadata(after) != md {
		out.Status = "changed"
		return out
	}
	current, err := parent.Lstat(base)
	if err != nil || !os.SameFile(info, current) || mountMetadata(current) != md {
		out.Status = "changed"
		return out
	}
	currentParent, err := m.root.Stat(path.Dir(name))
	if err != nil || !os.SameFile(parentInfo, currentParent) || !m.rootValid() {
		out.Status = "changed"
		return out
	}
	sum := sha256.Sum256(buf[:n])
	out.RangeSHA256 = hex.EncodeToString(sum[:])
	out.RangeBytes = n
	return out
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
