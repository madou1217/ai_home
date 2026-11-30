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
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Mutator is an opt-in authority-local write plane. It has no transport or
// writable FUSE registration. Its private journal must be outside the root.
// It serializes its own mutations, not independent Mac processes.
type Mutator struct {
	mu             sync.Mutex
	root           *os.Root
	rootInfo       os.FileInfo
	lease          *os.File
	quarantine     *os.Root
	quarantineInfo os.FileInfo
	log            *journal.Journal
	poisoned       bool
	writers        map[string]*writeDescriptor
}

func NewMutator(ctx context.Context, rootPath, stateDir, workspaceID string) (*Mutator, error) {
	rootPath, err := filepath.EvalSymlinks(rootPath)
	if err != nil {
		return nil, err
	}
	rootPath, err = filepath.Abs(rootPath)
	if err != nil {
		return nil, err
	}
	if !filepath.IsAbs(stateDir) {
		return nil, fs.ErrInvalid
	}
	// Require a pre-created private state directory; resolve aliases before
	// opening the database, and never store a journal in the exported tree.
	info, err := os.Lstat(stateDir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, fs.ErrPermission
	}
	stateDir, err = filepath.EvalSymlinks(stateDir)
	if err != nil {
		return nil, err
	}
	rel, err := filepath.Rel(rootPath, stateDir)
	if err != nil {
		return nil, err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return nil, fs.ErrPermission
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	rootInfo, err := root.Stat(".")
	if err != nil {
		root.Close()
		return nil, err
	}
	// APFS commonly uses case-insensitive names. Lexical Rel alone is
	// insufficient: an alternate spelling of the root can hide an ancestor.
	for ancestor := stateDir; ; ancestor = filepath.Dir(ancestor) {
		ancestorInfo, statErr := os.Stat(ancestor)
		if statErr != nil {
			root.Close()
			return nil, statErr
		}
		if os.SameFile(rootInfo, ancestorInfo) {
			root.Close()
			return nil, fs.ErrPermission
		}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	identity := fileIdentity(rootInfo)
	if identity == "" {
		root.Close()
		return nil, fs.ErrInvalid
	}
	lease, err := acquireAuthorityLease(root, rootInfo)
	if err != nil {
		root.Close()
		return nil, err
	}
	log, err := journal.Open(ctx, stateDir, workspaceID, identity)
	if err != nil {
		lease.Close()
		root.Close()
		return nil, err
	}
	q, qInfo, err := openQuarantine(stateDir)
	if err != nil {
		log.Close()
		lease.Close()
		root.Close()
		return nil, err
	}
	return &Mutator{root: root, rootInfo: rootInfo, lease: lease, quarantine: q, quarantineInfo: qInfo, log: log, writers: make(map[string]*writeDescriptor)}, nil
}
func (m *Mutator) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return nil
	}
	for _, w := range m.writers {
		_ = w.file.Close()
	}
	m.writers = nil
	err := errors.Join(m.root.Close(), m.quarantine.Close(), m.log.Close(), m.lease.Close())
	m.root = nil
	return err
}
func (m *Mutator) rootValid() bool {
	if m.root == nil {
		return false
	}
	info, err := os.Stat(m.root.Name())
	return err == nil && os.SameFile(info, m.rootInfo)
}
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
			if r.Expected.Kind != "file" && r.Expected.Kind != "directory" {
				return fs.ErrInvalid
			}
		} else if r.Operation == p.MutationUnlink && r.Expected.Kind != "file" {
			return fs.ErrInvalid
		} else if r.Operation == p.MutationRmdir && r.Expected.Kind != "directory" {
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
	case p.MutationWrite, p.MutationTruncate, p.MutationFsync:
		if r.Expected == nil || r.Expected.Identity == "" || len(r.Expected.Identity) > 256 || r.Expected.Kind != "file" || r.Mode != 0 {
			return fs.ErrInvalid
		}
		if r.Operation == p.MutationWrite {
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
	DestinationExpected       *p.MountMetadata `json:"destinationExpected,omitempty"`
	Destination               string           `json:"destination,omitempty"`
	DestinationParentIdentity string           `json:"destinationParentIdentity,omitempty"`
	Path                      string           `json:"path"`
	ParentIdentity            string           `json:"parentIdentity"`
	Expected                  *p.MountMetadata `json:"expected,omitempty"`
	Mode                      uint32           `json:"mode,omitempty"`
	Offset                    int64            `json:"offset,omitempty"`
	Size                      int64            `json:"size,omitempty"`
	Length                    int              `json:"length,omitempty"`
	DataSHA256                string           `json:"dataSha256,omitempty"`
}

func evidence(r p.MutationRequest) recoveryEvidence {
	e := recoveryEvidence{DestinationExpected: r.DestinationExpected, Destination: r.Destination, DestinationParentIdentity: r.DestinationParentIdentity, Path: r.Path, ParentIdentity: r.ParentIdentity, Expected: r.Expected, Mode: r.Mode, Offset: r.Offset, Size: r.Size, Length: len(r.Data)}
	if len(r.Data) > 0 {
		sum := sha256.Sum256(r.Data)
		e.DataSHA256 = hex.EncodeToString(sum[:])
	}
	return e
}
func result(r p.MutationRequest, state journal.State, code string) p.MutationResult {
	return p.MutationResult{ID: r.ID, State: string(state), Code: code}
}
func rejectionCode(err error) string {
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return p.CodePathNotFound
	case errors.Is(err, fs.ErrExist):
		return p.CodeVersionConflict
	case errors.Is(err, fs.ErrPermission), errors.Is(err, syscall.ELOOP):
		return p.CodePermissionDenied
	case errors.Is(err, syscall.ENOTDIR):
		return p.CodeNotADirectory
	default:
		return p.CodeInternal
	}
}

// Execute returns a persisted terminal result, or an error when admission or
// outcome persistence failed. The caller must never retry with a fresh UUID.
func (m *Mutator) Execute(ctx context.Context, r p.MutationRequest) (p.MutationResult, error) {
	if err := validateMutation(r); err != nil {
		return p.MutationResult{}, err
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.poisoned {
		return p.MutationResult{}, journal.ErrUnresolved
	}
	if !m.rootValid() {
		return p.MutationResult{}, stale()
	}
	return m.runMutation(ctx, r, r, evidence(r), func() p.MutationResult { return m.apply(ctx, r) })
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
func (m *Mutator) apply(ctx context.Context, r p.MutationRequest) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, "mutation_outcome_uncertain") }
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	parent, err := m.root.OpenRoot(path.Dir(r.Path))
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer parent.Close()
	info, err := parent.Stat(".")
	if err != nil {
		return reject(rejectionCode(err))
	}
	if fileIdentity(info) != r.ParentIdentity {
		return reject(p.CodeStaleHandle)
	}
	// Before and after barriers, detect a parent moved/replaced by a local
	// process. No path-based protocol can exclude all same-user local races.
	parentStillCurrent := func() bool {
		now, err := m.root.Stat(path.Dir(r.Path))
		return m.rootValid() && err == nil && os.SameFile(info, now)
	}
	if !parentStillCurrent() {
		return reject(p.CodeStaleHandle)
	}
	name := path.Base(r.Path)
	if r.Operation == p.MutationRename || r.Operation == p.MutationUnlink || r.Operation == p.MutationRmdir {
		return m.namespace(r, parent, name, parentStillCurrent)
	}
	if r.Operation == p.MutationCreate || r.Operation == p.MutationMkdir {
		return m.create(r, parent, name, parentStillCurrent)
	}
	before, err := parent.Lstat(name)
	if err != nil {
		return reject(rejectionCode(err))
	}
	if !before.Mode().IsRegular() {
		return reject(p.CodeNotAFile)
	}
	if mountMetadata(before) != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	// Reject hardlinks on the initial write plane: an alias outside the
	// enrolled tree could otherwise receive the same byte changes.
	stat, ok := before.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return reject(p.CodePermissionDenied)
	}
	f, err := parent.OpenFile(name, os.O_RDWR|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, 0)
	if err != nil {
		return reject(rejectionCode(err))
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return reject(rejectionCode(err))
	}
	actualStat, ok := actual.Sys().(*syscall.Stat_t)
	if !actual.Mode().IsRegular() || !os.SameFile(before, actual) || mountMetadata(actual) != *r.Expected || !ok || actualStat.Nlink != 1 || !parentStillCurrent() {
		return reject(p.CodeVersionConflict)
	}
	out := result(r, journal.Committed, "")
	switch r.Operation {
	case p.MutationWrite:
		n, err := f.WriteAt(r.Data, r.Offset)
		if err != nil || n != len(r.Data) {
			return ambiguous()
		}
		out.Written = n
	case p.MutationTruncate:
		if err = f.Truncate(r.Size); err != nil {
			return ambiguous()
		}
	case p.MutationFsync:
	}
	if err = f.Sync(); err != nil {
		return ambiguous()
	}
	after, err := f.Stat()
	if err != nil {
		return ambiguous()
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(after, current) || !parentStillCurrent() {
		return ambiguous()
	}
	if r.Operation == p.MutationTruncate && after.Size() != r.Size {
		return ambiguous()
	}
	if r.Operation == p.MutationWrite {
		buf := make([]byte, len(r.Data))
		n, err := f.ReadAt(buf, r.Offset)
		if (err != nil && !errors.Is(err, io.EOF)) || n != len(buf) || sha256.Sum256(buf) != sha256.Sum256(r.Data) {
			return ambiguous()
		}
	}
	md := mountMetadata(after)
	out.Metadata = &md
	if err = f.Close(); err != nil {
		return ambiguous()
	}
	return out
}
func (m *Mutator) create(r p.MutationRequest, parent *os.Root, name string, parentStillCurrent func() bool) p.MutationResult {
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, "mutation_outcome_uncertain") }
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	var f *os.File
	var err error
	if r.Operation == p.MutationMkdir {
		err = parent.Mkdir(name, os.FileMode(r.Mode))
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return ambiguous()
		}
		f, err = parent.OpenFile(name, os.O_RDONLY|syscall.O_NOFOLLOW|syscall.O_NONBLOCK|syscall.O_DIRECTORY, 0)
		if err != nil {
			return ambiguous()
		}
	} else {
		f, err = parent.OpenFile(name, os.O_RDWR|os.O_CREATE|os.O_EXCL|syscall.O_NOFOLLOW|syscall.O_NONBLOCK, os.FileMode(r.Mode))
		if errors.Is(err, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		if err != nil {
			return ambiguous()
		}
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return ambiguous()
	}
	if (r.Operation == p.MutationMkdir && !info.IsDir()) || (r.Operation == p.MutationCreate && !info.Mode().IsRegular()) {
		return ambiguous()
	}
	if err = f.Sync(); err != nil {
		return ambiguous()
	}
	dir, err := parent.Open(".")
	if err != nil {
		return ambiguous()
	}
	err = errors.Join(dir.Sync(), dir.Close())
	if err != nil {
		return ambiguous()
	}
	current, err := parent.Lstat(name)
	if err != nil || !os.SameFile(info, current) || !parentStillCurrent() {
		return ambiguous()
	}
	if err = f.Close(); err != nil {
		return ambiguous()
	}
	md := mountMetadata(current)
	out := result(r, journal.Committed, "")
	out.Metadata = &md
	return out
}
