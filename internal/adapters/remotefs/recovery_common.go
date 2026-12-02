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
	"runtime"
	"time"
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
	LinkCount        uint32           `json:"linkCount,omitempty"`
}
type PendingMutation struct {
	Quarantine        *Observation             `json:"quarantine,omitempty"`
	Phases            []journal.NamespacePhase `json:"phases,omitempty"`
	Outcome           journal.Outcome          `json:"outcome"`
	Source            Observation              `json:"source"`
	Destination       *Observation             `json:"destination,omitempty"`
	LinkTargetMatches bool                     `json:"linkTargetMatches,omitempty"`
	RangeMatches      bool                     `json:"rangeMatches"`
	PrivateACLMatches bool                     `json:"privateAclMatches,omitempty"`
	StagedReplacement string                   `json:"stagedReplacement,omitempty"`
	AtomicReplacement string                   `json:"atomicReplacement,omitempty"`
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
		if item.Operation == p.MutationPrivateACL && e.Expected != nil && e.Expected.NativeACLVersion != "" && ob.Source.Status == "present" && ob.Source.Metadata != nil &&
			ob.Source.Metadata.NativeACLVersion != "" && ob.Source.Metadata.NativeACLModel == "private-protected" &&
			ob.Source.Metadata.Identity == e.Expected.Identity && ob.Source.Metadata.Kind == e.Expected.Kind &&
			ob.Source.Metadata.Size == e.Expected.Size && ob.Source.Metadata.ModifiedNS == e.Expected.ModifiedNS &&
			ob.Source.Metadata.Mode&0777 == e.Mode && ((e.Mode == 0600 && ob.Source.Metadata.Kind == "file") || (e.Mode == 0700 && ob.Source.Metadata.Kind == "directory")) {
			ob.PrivateACLMatches = true
		}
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
			switch e.ReplaceMode {
			case p.ReplaceRetainedStaged:
				ob.StagedReplacement = stagedReplacementState(ob, e)
			case p.ReplaceAtomicDestination:
				if runtime.GOOS == "windows" {
					ob.AtomicReplacement = atomicReplacementState(ob, e)
				}
			}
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
		if runtime.GOOS == "windows" && item.Outcome.Operation == p.MutationRename {
			var facts recoveryEvidence
			if err := json.Unmarshal(item.Outcome.Evidence, &facts); err != nil {
				return errors.New("rename evidence is unavailable; cannot acknowledge safely")
			}
			if facts.ReplaceMode == p.ReplaceAtomicDestination {
				return m.ackAtomicReplacementLocked(ctx, item, facts, note)
			}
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

const stagedPublishedFinalizable = "published_finalizable"

// Current observations alone never prove causality. A missing destination
// may be a retained intermediate state, not permission to publish or undo.
// Only all four durable receipts plus matching live identities can repair a
// lost final acknowledgement. Other states remain explicitly unresolved.
func stagedReplacementState(ob PendingMutation, e recoveryEvidence) string {
	const conflict = "conflicting_or_unavailable_evidence"
	if ob.Outcome.Operation != p.MutationRename || e.ReplaceMode != p.ReplaceRetainedStaged || e.Expected == nil || e.DestinationExpected == nil ||
		validateMutation(p.MutationRequest{ID: ob.Outcome.ID, Operation: p.MutationRename, Path: e.Path, ParentIdentity: e.ParentIdentity, Destination: e.Destination, DestinationParentIdentity: e.DestinationParentIdentity, Expected: e.Expected, DestinationExpected: e.DestinationExpected, ReplaceMode: e.ReplaceMode}) != nil ||
		ob.Destination == nil || ob.Quarantine == nil || !ob.Source.ParentMatches || !ob.Destination.ParentMatches || len(ob.Phases) > 4 {
		return conflict
	}
	exact := func(o *Observation, expected p.MountMetadata) bool {
		return o.Status == "present" && o.Metadata != nil && o.Metadata.Version() == expected.Version()
	}
	missing := func(o *Observation) bool { return o.Status == "missing" && o.Metadata == nil }
	sameContent := func(a, b p.MountMetadata) bool {
		return a.Identity == b.Identity && a.RemoteFSMetadata == b.RemoteFSMetadata && a.NativeACLVersion == b.NativeACLVersion && a.NativeACLModel == b.NativeACLModel
	}
	source, dest := e.Expected.Version(), e.DestinationExpected.Version()
	var stage [4]p.MountMetadata
	order := [4]journal.NamespacePhaseName{journal.PhaseRetainStarted, journal.PhaseRetained, journal.PhasePublishStarted, journal.PhasePublished}
	for i, phase := range ob.Phases {
		if phase.Sequence != i+1 || phase.Phase != order[i] || phase.RecordedNS <= 0 || json.Unmarshal(phase.Observation, &stage[i]) != nil || stage[i].Identity == "" || stage[i].Kind != "file" {
			return conflict
		}
		stage[i] = stage[i].Version()
		switch i {
		case 0:
			if stage[i] != dest {
				return conflict
			}
		case 1:
			if !sameContent(stage[i], dest) {
				return conflict
			}
		case 2:
			if stage[i] != source {
				return conflict
			}
		case 3:
			if !sameContent(stage[i], source) {
				return conflict
			}
		}
	}
	n := len(ob.Phases)
	if n <= 1 && exact(&ob.Source, source) && exact(ob.Destination, dest) && missing(ob.Quarantine) {
		return "pre_retain_observed"
	}
	if n >= 1 && n <= 3 && exact(&ob.Source, source) && missing(ob.Destination) && ob.Quarantine.Status == "present" && ob.Quarantine.Metadata != nil && sameContent(*ob.Quarantine.Metadata, dest) {
		if n >= 2 && !exact(ob.Quarantine, stage[1]) {
			return conflict
		}
		return "retained_destination_missing"
	}
	if n == 3 && missing(&ob.Source) && ob.Destination.Status == "present" && ob.Destination.Metadata != nil && sameContent(*ob.Destination.Metadata, source) && exact(ob.Quarantine, stage[1]) {
		return "publication_observed_unconfirmed"
	}
	if n == 4 && missing(&ob.Source) && exact(ob.Destination, stage[3]) && exact(ob.Quarantine, stage[1]) {
		if ob.Outcome.State == journal.Intent {
			return stagedPublishedFinalizable
		}
		return "published_receipt_requires_review"
	}
	return conflict
}

const atomicPublishedFinalizable = "published_finalizable"

// atomicReplacementState verifies the hard-link backup and one-step NTFS
// publication receipts. A matching live layout is observation only; only a
// complete four-phase receipt may repair a lost terminal journal write.
func atomicReplacementState(ob PendingMutation, e recoveryEvidence) string {
	const conflict = "conflicting_or_unavailable_evidence"
	if ob.Outcome.Operation != p.MutationRename || e.ReplaceMode != p.ReplaceAtomicDestination || e.Expected == nil || e.DestinationExpected == nil ||
		validateMutation(p.MutationRequest{ID: ob.Outcome.ID, Operation: p.MutationRename, Path: e.Path, ParentIdentity: e.ParentIdentity, Destination: e.Destination, DestinationParentIdentity: e.DestinationParentIdentity, Expected: e.Expected, DestinationExpected: e.DestinationExpected, ReplaceMode: e.ReplaceMode}) != nil ||
		ob.Destination == nil || ob.Quarantine == nil || !ob.Source.ParentMatches || !ob.Destination.ParentMatches || len(ob.Phases) > 4 {
		return conflict
	}
	exact := func(o *Observation, expected p.MountMetadata) bool {
		return o.Status == "present" && o.Metadata != nil && o.Metadata.Version() == expected.Version()
	}
	missing := func(o *Observation) bool { return o.Status == "missing" && o.Metadata == nil && o.LinkCount == 0 }
	sameContent := func(o *Observation, expected p.MountMetadata) bool {
		return o.Status == "present" && o.Metadata != nil && o.Metadata.Identity == expected.Identity &&
			o.Metadata.Kind == expected.Kind && o.Metadata.Size == expected.Size && o.Metadata.Mode == expected.Mode &&
			o.Metadata.ModifiedNS == expected.ModifiedNS && o.Metadata.NativeACLVersion == expected.NativeACLVersion &&
			o.Metadata.NativeACLModel == expected.NativeACLModel
	}
	source, dest := e.Expected.Version(), e.DestinationExpected.Version()
	var stage [4]p.MountMetadata
	order := [4]journal.NamespacePhaseName{journal.PhaseRetainStarted, journal.PhaseRetained, journal.PhasePublishStarted, journal.PhasePublished}
	for i, phase := range ob.Phases {
		if phase.Sequence != i+1 || phase.Phase != order[i] || phase.RecordedNS <= 0 || json.Unmarshal(phase.Observation, &stage[i]) != nil || stage[i].Identity == "" || stage[i].Kind != "file" {
			return conflict
		}
		stage[i] = stage[i].Version()
		switch i {
		case 0:
			if stage[i] != dest {
				return conflict
			}
		case 1:
			if stage[i].Identity != dest.Identity || stage[i].Kind != dest.Kind || stage[i].Size != dest.Size || stage[i].Mode != dest.Mode || stage[i].ModifiedNS != dest.ModifiedNS || stage[i].NativeACLVersion != dest.NativeACLVersion || stage[i].NativeACLModel != dest.NativeACLModel {
				return conflict
			}
		case 2:
			if stage[i] != source {
				return conflict
			}
		case 3:
			if stage[i].Identity != source.Identity || stage[i].Kind != source.Kind || stage[i].Size != source.Size || stage[i].Mode != source.Mode || stage[i].ModifiedNS != source.ModifiedNS || stage[i].NativeACLVersion != source.NativeACLVersion || stage[i].NativeACLModel != source.NativeACLModel {
				return conflict
			}
		}
	}
	n := len(ob.Phases)
	if n <= 1 && exact(&ob.Source, source) && ob.Source.LinkCount == 1 && exact(ob.Destination, dest) && ob.Destination.LinkCount == 1 && missing(ob.Quarantine) {
		return "pre_backup_observed"
	}
	// A crash after deleting the duplicate link can precede its retained
	// receipt (phase 1), and link removal changes NTFS ChangeTime. Do not
	// infer that a recorded publication was undone: phase 4 contradicts it.
	if n >= 1 && n <= 3 && exact(&ob.Source, source) && ob.Source.LinkCount == 1 && sameContent(ob.Destination, dest) && ob.Destination.LinkCount == 1 && missing(ob.Quarantine) {
		return "backup_discarded_destination_unchanged"
	}
	if n >= 1 && n <= 3 && exact(&ob.Source, source) && ob.Source.LinkCount == 1 && sameContent(ob.Destination, dest) && sameContent(ob.Quarantine, dest) && ob.Destination.LinkCount == 2 && ob.Quarantine.LinkCount == 2 {
		if n >= 2 && (stage[1].Identity != ob.Quarantine.Metadata.Identity || stage[1].Size != ob.Quarantine.Metadata.Size || stage[1].ModifiedNS != ob.Quarantine.Metadata.ModifiedNS) {
			return conflict
		}
		return "backup_linked_destination_present"
	}
	if n == 3 && missing(&ob.Source) && sameContent(ob.Destination, source) && sameContent(ob.Quarantine, dest) && ob.Destination.LinkCount == 1 && ob.Quarantine.LinkCount == 1 {
		return "atomic_publication_observed_unconfirmed"
	}
	if n == 4 && missing(&ob.Source) && exact(ob.Destination, stage[3]) && sameContent(ob.Quarantine, dest) && ob.Destination.LinkCount == 1 && ob.Quarantine.LinkCount == 1 {
		if ob.Outcome.State == journal.Intent {
			return atomicPublishedFinalizable
		}
		return "published_receipt_requires_review"
	}
	return conflict
}

// FinalizePublishedReplacement repairs the lost terminal journal write of a
// fully published Windows atomic or staged replacement. No filesystem
// mutation, replay, rollback, purge or ambiguous-to-committed conversion occurs.
func (m *Mutator) FinalizePublishedReplacement(ctx context.Context, id, digest string) (p.MutationResult, error) {
	var out p.MutationResult
	if runtime.GOOS != "windows" {
		return out, errors.New("retained replacement finalization is Windows-only")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if !validUUID(id) || m.poisoned || m.recoveryRequired || len(m.writers) != 0 {
		return out, journal.ErrUnresolved
	}
	if !m.rootValid() || !m.quarantineValid() {
		return out, stale()
	}
	items, err := m.inspectUnresolvedLocked(ctx)
	if err != nil {
		return out, err
	}
	for _, item := range items {
		if item.Outcome.ID != id {
			continue
		}
		if digest == "" || digest != item.ObservationSHA256 {
			return out, errors.New("observation changed; inspect again")
		}
		finalizable := item.StagedReplacement == stagedPublishedFinalizable || item.AtomicReplacement == atomicPublishedFinalizable
		if !finalizable || len(item.Phases) != 4 {
			return out, journal.ErrUnresolved
		}
		if err = ctx.Err(); err != nil {
			return out, err
		}
		if !m.rootValid() || !m.quarantineValid() {
			return out, stale()
		}
		var published p.MountMetadata
		if err = json.Unmarshal(item.Phases[3].Observation, &published); err != nil {
			return out, err
		}
		finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
		defer cancel()
		finalize := func() error { return m.log.FinalizePublishedRename(finish, id, item.Outcome.Evidence, item.Phases) }
		if item.AtomicReplacement == atomicPublishedFinalizable {
			var facts recoveryEvidence
			if err = json.Unmarshal(item.Outcome.Evidence, &facts); err != nil {
				return out, err
			}
			err = m.withAtomicRecoveryLayoutLocked(finish, item, facts, finalize)
		} else {
			err = finalize()
		}
		if err != nil {
			return out, errors.Join(journal.ErrUnresolved, err)
		}
		return p.MutationResult{ID: id, State: string(journal.Committed), Metadata: &published}, nil
	}
	return out, errors.New("operation is not pending finalization")
}
