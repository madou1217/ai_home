//go:build darwin || linux || windows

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
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

const (
	retainedRestore                 = "retained_restore"
	retainedPurge                   = "retained_purge"
	maxRetainedInspectionBytes      = int64(1 << 30)
	maxRetainedInspectionEntries    = 256
	quarantineCompactTriggerEntries = 224
	quarantineCompactTargetEntries  = 192
	quarantineCompactTriggerBytes   = (maxRetainedInspectionBytes * 7) / 8
	quarantineCompactTargetBytes    = (maxRetainedInspectionBytes * 3) / 4
)

func retainedMatchesExpected(md, expected p.MountMetadata) bool {
	return md.Identity == expected.Identity &&
		md.RemoteFSMetadata == expected.RemoteFSMetadata &&
		md.NativeACLVersion == expected.NativeACLVersion &&
		md.NativeACLModel == expected.NativeACLModel
}

// retainedCommittedExpected verifies that id belongs to a durably committed
// namespace operation in the journal that retained an object, returning the
// expected displaced metadata. Intent, ambiguous, rejected, unknown, or
// non-retaining operations are never eligible for online quarantine compaction.
func (m *Mutator) retainedCommittedExpected(ctx context.Context, id string) (p.MountMetadata, bool) {
	if !validUUID(id) || m.log == nil {
		return p.MountMetadata{}, false
	}
	original, err := m.log.Get(ctx, id)
	if err != nil || original.State != journal.Committed {
		return p.MountMetadata{}, false
	}
	var facts recoveryEvidence
	if err = json.Unmarshal(original.Evidence, &facts); err != nil {
		return p.MountMetadata{}, false
	}
	var expected *p.MountMetadata
	switch original.Operation {
	case p.MutationUnlink, p.MutationRmdir:
		expected = facts.Expected
	case p.MutationRename:
		expected = facts.DestinationExpected
	default:
		return p.MountMetadata{}, false
	}
	if expected == nil || expected.Identity == "" {
		return p.MountMetadata{}, false
	}
	return *expected, true
}

func (m *Mutator) identityUsedByActiveWriter(identity string) bool {
	if identity == "" {
		return false
	}
	for _, w := range m.writers {
		if w != nil && w.expected.Identity == identity {
			return true
		}
	}
	return false
}

type RetainedPlan struct {
	ID                        string          `json:"retainedId"`
	OriginalOperation         string          `json:"originalOperation"`
	OriginalState             journal.State   `json:"originalState"`
	OriginalPath              string          `json:"originalPath"`
	Metadata                  p.MountMetadata `json:"metadata"`
	ContentSHA256             string          `json:"contentSha256"`
	Destination               string          `json:"destination,omitempty"`
	DestinationParentIdentity string          `json:"destinationParentIdentity,omitempty"`
	ObservationSHA256         string          `json:"observationSha256"`
}

type RetainedRequest struct {
	ActionID          string `json:"actionId"`
	RetainedID        string `json:"retainedId"`
	Destination       string `json:"destination,omitempty"`
	ObservationSHA256 string `json:"observationSha256"`
	Note              string `json:"note"`
	AcceptPurge       bool   `json:"acceptPurge,omitempty"`
}

type RetainedResult struct {
	ActionID    string        `json:"actionId"`
	RetainedID  string        `json:"retainedId"`
	State       journal.State `json:"state"`
	Destination string        `json:"destination,omitempty"`
	Code        string        `json:"code,omitempty"`
}

func validUUID(id string) bool {
	u, err := uuid.Parse(id)
	return err == nil && u != uuid.Nil && u.String() == id
}

// All of these operations are authority-local. No network RPC or provider
// capability grants them; CLI obtains the same exclusive offline lease.
func (m *Mutator) retainedReady() error {
	if !m.rootValid() || !m.quarantineValid() || m.log == nil {
		return stale()
	}
	if m.poisoned || len(m.writers) != 0 {
		return errors.New("close active write plane before retained-object recovery")
	}
	return nil
}
func (m *Mutator) ListRetained(ctx context.Context) ([]string, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if err := m.retainedReady(); err != nil {
		return nil, err
	}
	return m.retainedNames()
}
func (m *Mutator) InspectRetained(ctx context.Context, id, destination string) (RetainedPlan, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.retainedReady(); err != nil {
		return RetainedPlan{}, err
	}
	return m.planRetained(ctx, id, destination)
}
func (m *Mutator) planRetained(ctx context.Context, id, destination string) (RetainedPlan, error) {
	var out RetainedPlan
	if !validUUID(id) || (destination != "" && (!validPath(destination) || destination == "." || len(destination) > 4096)) {
		return out, fs.ErrInvalid
	}
	original, err := m.log.Get(ctx, id)
	if err != nil {
		return out, err
	}
	// Only independently acknowledged uncertain mutations may be restored;
	// never purge uncertain evidence, even after acknowledgement.
	if original.State != journal.Committed {
		ack, e := m.log.IsAcknowledged(ctx, id)
		if e != nil {
			return out, e
		}
		if !ack || destination == "" {
			return out, errors.New("original operation is not committed; reconcile and explicitly restore, never purge uncertain evidence")
		}
	}
	var facts recoveryEvidence
	if err = json.Unmarshal(original.Evidence, &facts); err != nil {
		return out, err
	}
	var expected *p.MountMetadata
	originalPath := facts.Path
	switch original.Operation {
	case p.MutationUnlink, p.MutationRmdir:
		expected = facts.Expected
	case p.MutationRename:
		expected = facts.DestinationExpected
		originalPath = facts.Destination
	default:
		return out, errors.New("operation did not retain a namespace object")
	}
	if expected == nil || !validPath(originalPath) || originalPath == "." {
		return out, errors.New("retained provenance unavailable")
	}
	md, digest, err := m.readRetained(ctx, id)
	if err != nil {
		return out, err
	}
	// A rename changes ctime. Everything else must still match the recorded
	// object; changed or orphaned evidence needs independent manual review.
	if !retainedMatchesExpected(md, *expected) {
		return out, errors.New("retained object differs from recorded identity/content metadata")
	}
	out = RetainedPlan{ID: id, OriginalOperation: original.Operation, OriginalState: original.State, OriginalPath: originalPath, Metadata: md, ContentSHA256: digest, Destination: destination}
	if destination != "" {
		out.DestinationParentIdentity, err = m.retainedDestination(destination)
		if err != nil {
			return RetainedPlan{}, err
		}
	}
	raw, err := json.Marshal(out)
	if err != nil {
		return RetainedPlan{}, err
	}
	sum := sha256.Sum256(raw)
	out.ObservationSHA256 = hex.EncodeToString(sum[:])
	return out, nil
}

// Hash the entire retained file, not just the mutation's written range.
// An empty directory is represented by the SHA-256 of zero bytes.
func retainedContent(ctx context.Context, f *os.File, md p.MountMetadata) (string, error) {
	h := sha256.New()
	if md.Kind == "directory" {
		names, err := f.Readdirnames(1)
		if len(names) != 0 || (err != nil && !errors.Is(err, io.EOF)) {
			return "", errors.New("retained directory must be empty")
		}
	} else if md.Kind == "file" {
		if md.Size < 0 || md.Size > maxRetainedInspectionBytes {
			return "", errors.New("retained file exceeds inspection limit")
		}
		buf := make([]byte, 256*1024)
		var off int64
		for off < md.Size {
			if err := ctx.Err(); err != nil {
				return "", err
			}
			n, err := f.ReadAt(buf[:min(int64(len(buf)), md.Size-off)], off)
			if n <= 0 || (err != nil && !errors.Is(err, io.EOF)) {
				return "", errors.New("retained file read failed")
			}
			h.Write(buf[:n])
			off += int64(n)
		}
		var extra [1]byte
		if n, err := f.ReadAt(extra[:], md.Size); n != 0 || !errors.Is(err, io.EOF) {
			return "", errors.New("retained file size changed")
		}
	} else {
		return "", fs.ErrInvalid
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

func (m *Mutator) ResolveRetained(ctx context.Context, r RetainedRequest) (RetainedResult, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := RetainedResult{ActionID: r.ActionID, RetainedID: r.RetainedID, Destination: r.Destination}
	if err := m.retainedReady(); err != nil {
		return out, err
	}
	r.Note = strings.TrimSpace(r.Note)
	raw, err := hex.DecodeString(r.ObservationSHA256)
	if !validUUID(r.ActionID) || !validUUID(r.RetainedID) || r.ActionID == r.RetainedID || err != nil || len(raw) != 32 || strings.ToLower(r.ObservationSHA256) != r.ObservationSHA256 || len(r.Note) == 0 || len(r.Note) > 1024 || strings.ContainsRune(r.Note, 0) {
		return out, fs.ErrInvalid
	}
	op := retainedRestore
	if r.Destination == "" {
		if !r.AcceptPurge {
			return out, errors.New("purge requires explicit confirmation")
		}
		op = retainedPurge
	} else if r.AcceptPurge {
		return out, fs.ErrInvalid
	}
	// Replay of a terminal action reports its old outcome, even if the object
	// is now absent. Uncertain actions are never re-executed.
	if prior, found, err := m.log.Lookup(ctx, r.ActionID, op, r); err != nil {
		return out, err
	} else if found {
		if prior.State == journal.Intent || prior.State == journal.Ambiguous {
			return out, journal.ErrUnresolved
		}
		if err = json.Unmarshal(prior.Result, &out); err != nil || out.ActionID != r.ActionID || out.RetainedID != r.RetainedID || out.State != prior.State {
			return RetainedResult{}, journal.ErrUnresolved
		}
		return out, nil
	}
	plan, err := m.planRetained(ctx, r.RetainedID, r.Destination)
	if err != nil {
		return out, err
	}
	if plan.ObservationSHA256 != r.ObservationSHA256 {
		return out, errors.New("retained observation changed; inspect again")
	}
	evidence := recoveryEvidence{RetainedID: r.RetainedID, Path: plan.OriginalPath, Destination: r.Destination, DestinationParentIdentity: plan.DestinationParentIdentity, Expected: &plan.Metadata, DataSHA256: plan.ContentSHA256, OperatorNote: r.Note, ObservationSHA256: r.ObservationSHA256}
	if m.recoveryRequired {
		return out, journal.ErrUnresolved
	}
	decision, err := m.log.BeginWithEvidence(ctx, r.ActionID, op, r, evidence)
	if err != nil {
		return out, err
	}
	if !decision.Execute {
		return out, journal.ErrUnresolved
	}
	out.State, out.Code = m.applyRetained(ctx, plan)
	finish, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err = m.log.Finish(finish, decision.Ticket, out.State, out); err != nil {
		m.poisoned = true
		return RetainedResult{}, errors.Join(journal.ErrUnresolved, err)
	}
	return out, nil
}

func (m *Mutator) InspectRetainedAction(ctx context.Context, id string) (journal.Outcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.retainedReady(); err != nil {
		return journal.Outcome{}, err
	}
	if !validUUID(id) {
		return journal.Outcome{}, fs.ErrInvalid
	}
	out, err := m.log.Get(ctx, id)
	if err != nil {
		return out, err
	}
	if out.Operation != retainedRestore && out.Operation != retainedPurge {
		return journal.Outcome{}, errors.New("not a retained-object action")
	}
	return out, nil
}
