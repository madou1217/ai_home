//go:build darwin || linux || windows

package remotefs

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

func atomicFixture() (PendingMutation, recoveryEvidence, p.MountMetadata, p.MountMetadata) {
	source := p.MountMetadata{Identity: "source-id", NativeACLVersion: "sha256:" + strings.Repeat("a", 64), NativeACLModel: "native-opaque", ChangedNS: 10, RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0666, Size: 4, ModifiedNS: 20}}
	dest := p.MountMetadata{Identity: "dest-id", NativeACLVersion: "sha256:" + strings.Repeat("b", 64), NativeACLModel: "native-opaque", ChangedNS: 11, RemoteFSMetadata: p.RemoteFSMetadata{Kind: "file", Mode: 0666, Size: 3, ModifiedNS: 21}}
	e := recoveryEvidence{ReplaceMode: p.ReplaceAtomicDestination, Path: "source.txt", ParentIdentity: "root-id", Destination: "target.txt", DestinationParentIdentity: "root-id", Expected: &source, DestinationExpected: &dest}
	ob := PendingMutation{Outcome: journal.Outcome{ID: uuid.NewString(), Operation: p.MutationRename, State: journal.Intent}, Source: Observation{Path: e.Path, ParentMatches: true, Status: "present", Metadata: &source, LinkCount: 1}, Destination: &Observation{Path: e.Destination, ParentMatches: true, Status: "present", Metadata: &dest, LinkCount: 1}, Quarantine: &Observation{Path: "retained", Status: "missing"}}
	return ob, e, source, dest
}

func phase(t *testing.T, sequence int, name journal.NamespacePhaseName, metadata p.MountMetadata) journal.NamespacePhase {
	t.Helper()
	raw, err := json.Marshal(metadata)
	if err != nil {
		t.Fatal(err)
	}
	return journal.NamespacePhase{Sequence: sequence, Phase: name, Observation: raw, RecordedNS: int64(sequence)}
}

func TestAtomicReplacementRecoveryClassification(t *testing.T) {
	ob, evidence, source, dest := atomicFixture()
	if got := atomicReplacementState(ob, evidence); got != "pre_backup_observed" {
		t.Fatalf("pre-backup state=%q", got)
	}
	phaseOne, phaseOneEvidence, _, phaseOneDest := atomicFixture()
	phaseOne.Phases = []journal.NamespacePhase{phase(t, 1, journal.PhaseRetainStarted, phaseOneDest)}
	if got := atomicReplacementState(phaseOne, phaseOneEvidence); got != "pre_backup_observed" {
		t.Fatalf("retain-started without a link state=%q", got)
	}
	backup := dest
	backup.ChangedNS = 30 // NTFS ChangeTime advances when the hard link is created.
	ob.Phases = []journal.NamespacePhase{phase(t, 1, journal.PhaseRetainStarted, dest), phase(t, 2, journal.PhaseRetained, backup)}
	ob.Destination.Metadata = &backup
	ob.Destination.LinkCount = 2
	ob.Quarantine = &Observation{Path: "retained", Status: "present", Metadata: &backup, LinkCount: 2}
	if got := atomicReplacementState(ob, evidence); got != "backup_linked_destination_present" {
		t.Fatalf("backup state=%q", got)
	}
	ob.Phases = append(ob.Phases, phase(t, 3, journal.PhasePublishStarted, source))
	ob.Source.Status, ob.Source.Metadata, ob.Source.LinkCount = "missing", nil, 0
	ob.Destination.Metadata, ob.Destination.LinkCount = &source, 1
	ob.Quarantine.Metadata, ob.Quarantine.LinkCount = &backup, 1
	if got := atomicReplacementState(ob, evidence); got != "atomic_publication_observed_unconfirmed" {
		t.Fatalf("unconfirmed publication state=%q", got)
	}
	ob.Phases = append(ob.Phases, phase(t, 4, journal.PhasePublished, source))
	if got := atomicReplacementState(ob, evidence); got != atomicPublishedFinalizable {
		t.Fatalf("finalizable state=%q", got)
	}
	ob.Destination.LinkCount = 2
	if got := atomicReplacementState(ob, evidence); got == atomicPublishedFinalizable {
		t.Fatal("multiply linked destination was finalized")
	}
	discarded, discardEvidence, discardSource, discardDest := atomicFixture()
	backup = discardDest
	backup.ChangedNS = 30
	discarded.Phases = []journal.NamespacePhase{phase(t, 1, journal.PhaseRetainStarted, discardDest), phase(t, 2, journal.PhaseRetained, backup)}
	discarded.Source = Observation{Path: "source.txt", ParentMatches: true, Status: "present", Metadata: &discardSource, LinkCount: 1}
	discarded.Destination = &Observation{Path: "target.txt", ParentMatches: true, Status: "present", Metadata: &backup, LinkCount: 1}
	discarded.Quarantine = &Observation{Path: "retained", Status: "missing"}
	if got := atomicReplacementState(discarded, discardEvidence); got != "backup_discarded_destination_unchanged" {
		t.Fatalf("discarded backup state=%q", got)
	}
}

func TestAtomicReplacementRecoveryRejectsContradictoryVersions(t *testing.T) {
	ob, e, src, dst := atomicFixture()
	// A crash after cleanup, before retained receipt, legitimately changes ctime.
	changed := dst
	changed.ChangedNS++
	ob.Phases = []journal.NamespacePhase{phase(t, 1, journal.PhaseRetainStarted, dst)}
	ob.Destination.Metadata = &changed
	if got := atomicReplacementState(ob, e); got != "backup_discarded_destination_unchanged" {
		t.Fatalf("phase-one cleanup=%q", got)
	}
	ob.Source.LinkCount = 2
	if got := atomicReplacementState(ob, e); got != "conflicting_or_unavailable_evidence" {
		t.Fatalf("multiply linked source=%q", got)
	}
	ob.Source.LinkCount = 1
	ob.Phases = append(ob.Phases, phase(t, 2, journal.PhaseRetained, changed), phase(t, 3, journal.PhasePublishStarted, src), phase(t, 4, journal.PhasePublished, src))
	if got := atomicReplacementState(ob, e); got != "conflicting_or_unavailable_evidence" {
		t.Fatalf("published receipt contradicted by old layout=%q", got)
	}
	ob.Source.Status, ob.Source.Metadata, ob.Source.LinkCount = "missing", nil, 0
	modified := src
	modified.ChangedNS++
	ob.Destination.Metadata = &modified
	ob.Quarantine = &Observation{Status: "present", Metadata: &changed, LinkCount: 1}
	if got := atomicReplacementState(ob, e); got != "conflicting_or_unavailable_evidence" {
		t.Fatalf("changed publication version=%q", got)
	}
	ob.Destination.Metadata = &src
	if got := atomicReplacementState(ob, e); got != atomicPublishedFinalizable {
		t.Fatalf("exact published receipt=%q", got)
	}
}
