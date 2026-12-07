//go:build darwin || linux || windows

package remotefs

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"io/fs"
	"time"
)

func validateMutation(r p.MutationRequest) error {
	id, err := uuid.Parse(r.ID)
	if err != nil || id == uuid.Nil || id.String() != r.ID {
		return fs.ErrInvalid
	}
	if !validPath(r.Path) || r.Path == "." || r.ParentIdentity == "" || len(r.Path) > 4096 || len(r.ParentIdentity) > 256 {
		return fs.ErrInvalid
	}
	if r.Operation != p.MutationRename && (r.Destination != "" || r.DestinationParentIdentity != "" || r.DestinationExpected != nil) {
		return fs.ErrInvalid
	}
	if r.CreatePermissionMode != "" && ((r.Operation != p.MutationCreate && r.Operation != p.MutationMkdir) || (r.CreatePermissionMode != p.CreateInheritNativeACL && r.CreatePermissionMode != p.CreatePrivateNativeACL)) {
		return fs.ErrInvalid
	}
	if r.ReplaceMode != "" && (r.Operation != p.MutationRename || r.DestinationExpected == nil || (r.ReplaceMode != p.ReplaceAtomicDestination && r.ReplaceMode != p.ReplaceRetainedStaged)) {
		return fs.ErrInvalid
	}
	if (r.Operation != p.MutationTimes && r.Times != nil) || (r.Operation == p.MutationTimes && !r.Times.Valid()) {
		return fs.ErrInvalid
	}
	if r.Operation != p.MutationSymlink && r.LinkTarget != "" {
		return fs.ErrInvalid
	}
	switch r.Operation {
	case p.MutationRename, p.MutationUnlink, p.MutationRmdir:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 || r.Mode != 0 || r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
		if r.Operation == p.MutationRename {
			if !validPath(r.Destination) || r.Destination == "." || r.Destination == r.Path || len(r.Destination) > 4096 || r.DestinationParentIdentity == "" || len(r.DestinationParentIdentity) > 256 {
				return fs.ErrInvalid
			}
			if r.DestinationExpected != nil && (r.Expected.Kind != "file" || r.DestinationExpected.Kind != "file" || r.DestinationExpected.Identity == "" || len(r.DestinationExpected.Identity) > 256 || r.DestinationExpected.Identity == r.Expected.Identity) {
				return fs.ErrInvalid
			}
			if r.Expected.Kind != "file" && r.Expected.Kind != "directory" && r.Expected.Kind != "symlink" {
				return fs.ErrInvalid
			}
		} else if r.Operation == p.MutationUnlink && r.Expected.Kind != "file" && r.Expected.Kind != "symlink" {
			return fs.ErrInvalid
		} else if r.Operation == p.MutationRmdir && r.Expected.Kind != "directory" {
			return fs.ErrInvalid
		}
	case p.MutationSymlink:
		if r.Expected != nil || r.Mode != 0 || r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 || !p.SafeRelativeLinkTarget(r.Path, r.LinkTarget) {
			return fs.ErrInvalid
		}
	case p.MutationCreate, p.MutationMkdir:
		if r.Expected != nil || r.Mode > 0777 || r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
		// Directory must be openable for its durability barrier.
		if r.Operation == p.MutationMkdir && r.Mode&0700 != 0700 {
			return fs.ErrInvalid
		}
	case p.MutationTimes:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 || (r.Expected.Kind != "file" && r.Expected.Kind != "directory") || r.Mode != 0 || r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
	case p.MutationPrivateACL:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 ||
			len(r.Expected.NativeACLVersion) != 71 || r.Expected.NativeACLVersion[:7] != "sha256:" || (r.Expected.NativeACLModel != "native-opaque" && r.Expected.NativeACLModel != "private-protected") ||
			!((r.Expected.Kind == "file" && r.Mode == 0600) || (r.Expected.Kind == "directory" && r.Mode == 0700)) ||
			r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
	case p.MutationChmod:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 || (r.Expected.Kind != "file" && r.Expected.Kind != "directory") || r.Mode > 0777 || r.Offset != 0 || r.Size != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
	case p.MutationWrite, p.MutationAppend, p.MutationTruncate, p.MutationFsync:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 || r.Expected.Kind != "file" || r.Mode != 0 {
			return fs.ErrInvalid
		}
		if r.Operation == p.MutationWrite || r.Operation == p.MutationAppend {
			if r.Size != 0 || len(r.Data) == 0 || len(r.Data) > p.MaxMutationData || r.Offset < 0 || r.Offset > p.MaxMutationFileSize-int64(len(r.Data)) {
				return fs.ErrInvalid
			}
		} else if r.Operation == p.MutationTruncate {
			if r.Size < 0 || r.Size > p.MaxMutationFileSize || r.Offset != 0 || len(r.Data) != 0 {
				return fs.ErrInvalid
			}
		} else if r.Size != 0 || r.Offset != 0 || len(r.Data) != 0 {
			return fs.ErrInvalid
		}
	default:
		return fs.ErrInvalid
	}
	return nil
}

type recoveryEvidence struct {
	CreatePermissionMode      p.CreatePermissionMode `json:"createPermissionMode,omitempty"`
	ReplaceMode               p.ReplaceMode          `json:"replaceMode,omitempty"`
	Times                     *p.FileTimes           `json:"times,omitempty"`
	LinkTargetSHA256          string                 `json:"linkTargetSha256,omitempty"`
	RetainedID                string                 `json:"retainedId,omitempty"`
	OperatorNote              string                 `json:"operatorNote,omitempty"`
	ObservationSHA256         string                 `json:"observationSha256,omitempty"`
	DestinationExpected       *p.MountMetadata       `json:"destinationExpected,omitempty"`
	Destination               string                 `json:"destination,omitempty"`
	DestinationParentIdentity string                 `json:"destinationParentIdentity,omitempty"`
	Path                      string                 `json:"path"`
	ParentIdentity            string                 `json:"parentIdentity"`
	Expected                  *p.MountMetadata       `json:"expected,omitempty"`
	Mode                      uint32                 `json:"mode,omitempty"`
	Offset                    int64                  `json:"offset,omitempty"`
	Size                      int64                  `json:"size,omitempty"`
	Length                    int                    `json:"length,omitempty"`
	DataSHA256                string                 `json:"dataSha256,omitempty"`
}

func evidence(r p.MutationRequest) recoveryEvidence {
	e := recoveryEvidence{CreatePermissionMode: r.CreatePermissionMode, ReplaceMode: r.ReplaceMode, Times: r.Times, DestinationExpected: r.DestinationExpected, Destination: r.Destination, DestinationParentIdentity: r.DestinationParentIdentity, Path: r.Path, ParentIdentity: r.ParentIdentity, Expected: r.Expected, Mode: r.Mode, Offset: r.Offset, Size: r.Size, Length: len(r.Data)}
	if r.Operation == p.MutationSymlink {
		sum := sha256.Sum256([]byte(r.LinkTarget))
		e.LinkTargetSHA256 = hex.EncodeToString(sum[:])
	}
	if len(r.Data) > 0 {
		sum := sha256.Sum256(r.Data)
		e.DataSHA256 = hex.EncodeToString(sum[:])
	}
	return e
}
func result(r p.MutationRequest, state journal.State, code string) p.MutationResult {
	return p.MutationResult{ID: r.ID, State: string(state), Code: code}
}

// Execute returns a persisted terminal result, or an error when admission or
// outcome persistence failed. The caller must never retry with a fresh UUID.
func (m *Mutator) Execute(ctx context.Context, r p.MutationRequest) (p.MutationResult, error) {
	if r.Operation == p.MutationAppend {
		return p.MutationResult{}, fs.ErrInvalid
	}
	if err := validateMutation(r); err != nil {
		return p.MutationResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.poisoned || m.recoveryRequired {
		return p.MutationResult{}, journal.ErrUnresolved
	}
	if !m.rootValid() {
		return p.MutationResult{}, stale()
	}
	wire := r
	// Preserve the original request fingerprint, but atime must not
	// participate in the expected content version or retention evidence.
	if r.Expected != nil {
		v := r.Expected.Version()
		r.Expected = &v
	}
	if r.DestinationExpected != nil {
		v := r.DestinationExpected.Version()
		r.DestinationExpected = &v
	}
	applied := false
	out, err := m.runMutation(ctx, r, wire, evidence(r), func() p.MutationResult {
		applied = true
		return m.apply(ctx, r)
	})
	if applied && err == nil && out.State == string(journal.Committed) && out.Metadata != nil && r.Expected != nil &&
		(r.Operation == p.MutationChmod || r.Operation == p.MutationTimes || r.Operation == p.MutationPrivateACL) {
		m.advanceMetadataPeers(ctx, r.Path, r.ParentIdentity, r.Expected.Version(), out.Metadata.Version())
	}
	return out, err
}

func (m *Mutator) runMutation(ctx context.Context, r p.MutationRequest, fingerprint any, facts recoveryEvidence, apply func() p.MutationResult) (p.MutationResult, error) {
	d, err := m.log.BeginWithEvidence(ctx, r.ID, r.Operation, fingerprint, facts)
	if err != nil {
		return p.MutationResult{}, err
	}
	if !d.Execute {
		var out p.MutationResult
		if err := json.Unmarshal(d.Outcome.Result, &out); err != nil {
			return out, err
		}
		if out.ID != r.ID || out.State != string(d.Outcome.State) {
			return p.MutationResult{}, journal.ErrUnresolved
		}
		return out, nil
	}
	out := apply()
	if m.afterApplyForTest != nil {
		m.afterApplyForTest()
	}
	// A cancelled client cannot cancel recording an outcome after a syscall.
	finishCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 10*time.Second)
	defer cancel()
	if err := m.log.Finish(finishCtx, d.Ticket, journal.State(out.State), out); err != nil {
		m.poisoned = true
		return p.MutationResult{}, errors.Join(journal.ErrUnresolved, err)
	}
	return out, nil
}
func (m *Mutator) Outcome(ctx context.Context, id string) (journal.Outcome, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return journal.Outcome{}, fs.ErrClosed
	}
	return m.log.Get(ctx, id)
}

type writeScopeContextKey struct{}

// WithWriteScope binds an authenticated mount lease or caller scope to
// writable descriptor operations. Cooperative append peers are strictly
// isolated within identical non-empty scopes.
func WithWriteScope(ctx context.Context, scope string) context.Context {
	if scope == "" {
		return ctx
	}
	return context.WithValue(ctx, writeScopeContextKey{}, scope)
}

// WriteScope returns the caller scope bound to ctx, or empty if unscoped.
func WriteScope(ctx context.Context) string {
	if ctx == nil {
		return ""
	}
	scope, _ := ctx.Value(writeScopeContextKey{}).(string)
	return scope
}
