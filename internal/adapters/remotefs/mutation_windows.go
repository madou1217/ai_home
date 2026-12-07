//go:build windows

package remotefs

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"math"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

var ErrAuthorityBusy = errors.New("remote filesystem authority already has a writer")

type Mutator struct {
	mu                      sync.Mutex
	root, state, quarantine *winRoot
	lease                   windows.Handle
	hierarchy               *winAuthorityLease
	binding                 string
	dbIdentity              string
	log                     *journal.Journal
	poisoned                bool
	recoveryRequired        bool
	// afterApplyForTest is an unexported crash-injection seam. It is nil in
	// production and is only set by package tests to stop before journal Finish.
	afterApplyForTest func()
	writers           map[string]*writeDescriptor
}

func NewMutator(ctx context.Context, rootPath, stateDir, workspaceID string) (*Mutator, error) {
	return newMutator(ctx, rootPath, stateDir, workspaceID, nil)
}
func newMutator(ctx context.Context, rootPath, stateDir, workspaceID string, review *bindingReview) (*Mutator, error) {
	if !filepath.IsAbs(stateDir) {
		return nil, fs.ErrInvalid
	}
	if err := journal.ValidatePrivateDirectory(stateDir); err != nil {
		return nil, err
	}
	root, err := openWinRootForMutation(rootPath)
	if err != nil {
		return nil, err
	}
	m := &Mutator{root: root, writers: make(map[string]*writeDescriptor)}
	success := false
	defer func() {
		if !success {
			_ = m.Close()
		}
	}()
	state, err := openWinRootForMutation(stateDir)
	if err != nil {
		return nil, err
	}
	m.state = state
	rel, err := filepath.Rel(root.name, state.name)
	if err != nil {
		return nil, err
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return nil, fs.ErrPermission
	}
	for dir := state.name; ; dir = filepath.Dir(dir) {
		f, e := winOpenAbsolute(dir, winAttrAccess, winShareAll)
		if e != nil {
			return nil, e
		}
		md, _, e := winMeta(f)
		f.Close()
		if e != nil {
			return nil, e
		}
		if md.Identity == root.identity {
			return nil, fs.ErrPermission
		}
		if filepath.Dir(dir) == dir {
			break
		}
	}
	if strings.SplitN(state.identity, ":", 2)[0] != strings.SplitN(root.identity, ":", 2)[0] {
		return nil, errors.New("NTFS journal and retained namespace must be on authority volume")
	}
	// All native writers must use the same hierarchy protocol. Refuse a
	// running previous-generation volume owner; preserve exact-root mutex.
	m.hierarchy, err = acquireWinAuthorityLease(root)
	if err != nil {
		return nil, err
	}
	m.lease, err = acquireWinWriterMutex(root.identity)
	if err != nil {
		return nil, err
	}
	existing, err := readWinRootBinding(root)
	if err != nil {
		return nil, err
	}
	dbPath := filepath.Join(state.name, "operations.sqlite3")
	if err = reviewAuthorityBinding(ctx, review, root.identity, state.identity, workspaceID, existing, state.name, winBindingIdentity); err != nil {
		return nil, err
	}
	m.log, err = journal.Open(ctx, state.name, workspaceID, root.identity)
	if err != nil {
		return nil, err
	}
	q := filepath.Join(state.name, "namespace-retained")
	if err = os.Mkdir(q, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, err
	}
	if err = journal.ValidatePrivateDirectory(q); err != nil {
		return nil, err
	}
	m.quarantine, err = openWinRootForMutation(q)
	if err != nil {
		return nil, err
	}
	if strings.SplitN(m.quarantine.identity, ":", 2)[0] != strings.SplitN(root.identity, ":", 2)[0] {
		return nil, fs.ErrPermission
	}
	m.dbIdentity, err = winJournalIdentity(dbPath)
	if err != nil {
		return nil, err
	}
	m.binding = authorityBinding(root.identity, state.identity, workspaceID, m.log.Instance(), m.dbIdentity, m.quarantine.identity)
	if existing != "" && existing != m.binding {
		return nil, ErrAuthorityBinding
	}
	if !root.valid() || !state.valid() {
		return nil, stale()
	}
	if review != nil {
		if err = m.log.RecordBindingAdoption(ctx, review.digest, review.note, m.binding); err != nil {
			return nil, err
		}
	}
	// The SQLite transaction is synchronous FULL; additionally flush
	// the file and pinned containing directory before publishing the ADS.
	if err = syncWinBindingState(state, dbPath); err != nil {
		return nil, err
	}
	if existing == "" {
		if err = installWinRootBinding(root, m.binding); err != nil {
			return nil, errors.Join(ErrAuthorityBinding, err)
		}
	} else if err = flushWinDir(root.file); err != nil {
		return nil, errors.Join(ErrAuthorityBinding, err)
	}
	if !m.rootValid() || !m.quarantineValid() {
		return nil, stale()
	}
	m.recoveryRequired, err = m.log.HasWriterGuards(ctx)
	if err != nil {
		return nil, err
	}
	success = true
	return m, nil
}
func (m *Mutator) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return nil
	}
	err := m.closeAllWritersLocked()
	m.writers = nil
	if m.log != nil {
		err = errors.Join(err, m.log.Close())
	}
	if m.quarantine != nil {
		err = errors.Join(err, m.quarantine.close())
	}
	if m.state != nil {
		err = errors.Join(err, m.state.close())
	}
	err = errors.Join(err, m.root.close())
	m.root = nil
	if m.lease != 0 {
		err = errors.Join(err, windows.CloseHandle(m.lease))
		m.lease = 0
	}
	if m.hierarchy != nil {
		err = errors.Join(err, m.hierarchy.Close())
		m.hierarchy = nil
	}
	return err
}
func (m *Mutator) rootValid() bool {
	if m.root == nil || !m.root.valid() || m.state == nil || !m.state.valid() || m.lease == 0 || m.hierarchy == nil || !m.hierarchy.valid(m.root) {
		return false
	}
	id, err := winJournalIdentity(filepath.Join(m.state.name, "operations.sqlite3"))
	if err != nil || id != m.dbIdentity {
		return false
	}
	binding, err := readWinRootBinding(m.root)
	return err == nil && binding == m.binding && m.quarantineValid()
}
func (m *Mutator) quarantineValid() bool { return m.quarantine != nil && m.quarantine.valid() }
func rejectionCode(err error) string {
	var protocol *p.ProtocolError
	if errors.As(err, &protocol) {
		return protocol.Code
	}
	switch {
	case errors.Is(err, fs.ErrNotExist):
		return p.CodePathNotFound
	case errors.Is(err, fs.ErrExist):
		return p.CodeVersionConflict
	case errors.Is(err, fs.ErrPermission):
		return p.CodePermissionDenied
	default:
		return p.CodeInternal
	}
}
func (m *Mutator) parent(name, expected string) (*winParents, error) {
	c, e := m.root.parent(name)
	if e != nil {
		return nil, e
	}
	md, _, e := winMeta(c.parent)
	if e != nil || md.Identity != expected || md.Kind != "directory" {
		c.close()
		return nil, stale()
	}
	return c, nil
}
func (m *Mutator) apply(ctx context.Context, r p.MutationRequest) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	ambiguous := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	parent, e := m.parent(r.Path, r.ParentIdentity)
	if e != nil {
		return reject(rejectionCode(e))
	}
	defer parent.close()
	name := path.Base(r.Path)
	if r.Operation == p.MutationRename && r.DestinationExpected != nil && r.ReplaceMode != p.ReplaceRetainedStaged && r.ReplaceMode != p.ReplaceAtomicDestination {
		return reject(p.CodeUnsupportedOperation)
	}
	if r.Operation == p.MutationRename && r.DestinationExpected != nil && r.ReplaceMode == p.ReplaceAtomicDestination && !winAtomicReplaceSupported() {
		return reject(p.CodeUnsupportedOperation)
	}
	if r.Operation == p.MutationSymlink || (r.Expected != nil && r.Expected.Kind == "symlink") {
		return reject(p.CodeUnsupportedOperation)
	}
	// Preflight the namespace durability primitive before any irreversible
	// change. A filesystem/driver that cannot flush this directory must
	// fail without first creating or retaining an object.
	switch r.Operation {
	case p.MutationCreate, p.MutationMkdir, p.MutationRename, p.MutationUnlink, p.MutationRmdir, p.MutationPrivateACL:
		if e = flushWinDir(parent.parent); e != nil {
			return reject(p.CodePermissionDenied)
		}
	}
	switch r.Operation {
	case p.MutationChmod:
		return m.changeWinReadonly(ctx, r, parent, name)
	case p.MutationPrivateACL:
		return m.changeWinPrivateACL(ctx, r, parent, name)
	case p.MutationTimes:
		return m.changeWinTimes(ctx, r, parent, name)
	case p.MutationCreate, p.MutationMkdir:
		return m.createWin(r, parent, name)
	case p.MutationRename, p.MutationUnlink, p.MutationRmdir:
		return m.namespaceWin(ctx, r, parent, name)
	}
	if r.Expected != nil && r.Expected.Mode&0222 == 0 && (r.Operation == p.MutationWrite || r.Operation == p.MutationTruncate) {
		return reject(p.CodePermissionDenied)
	}
	f, e := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
	if e != nil {
		return reject(rejectionCode(e))
	}
	defer f.Close()
	md, links, e := winMeta(f)
	if e != nil || links != 1 || md != *r.Expected {
		return reject(p.CodeVersionConflict)
	}
	out := applyWinBytes(r, f)
	if out.State != "committed" {
		return out
	}
	if e = f.Close(); e != nil {
		return ambiguous()
	}
	// NTFS may defer timestamps until close: verify fresh metadata after the
	// exclusive descriptor closes rather than returning a stale expected version.
	fresh, e := winLookupAt(parent.parent, name)
	if e != nil || out.Metadata == nil || fresh.Identity != out.Metadata.Identity || fresh.Size != out.Metadata.Size || !winSameACL(fresh, *out.Metadata) || !m.rootValid() {
		return ambiguous()
	}
	if r.Operation == p.MutationWrite {
		check, e := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
		if e != nil {
			return ambiguous()
		}
		actual, links, e := winMeta(check)
		b := make([]byte, len(r.Data))
		n, re := check.ReadAt(b, r.Offset)
		after, _, ae := winMeta(check)
		ce := check.Close()
		if e != nil || links != 1 || actual != fresh || ae != nil || after != actual || ce != nil || (re != nil && !errors.Is(re, io.EOF)) || n != len(b) || sha256.Sum256(b) != sha256.Sum256(r.Data) {
			return ambiguous()
		}
	}
	attr, e := winLookupAttributesAt(parent.parent, name)
	if e != nil || attr.Version() != fresh {
		return ambiguous()
	}
	out.Metadata = &attr
	return out
}
func applyWinBytes(r p.MutationRequest, f *os.File) p.MutationResult {
	uncertain := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	out := result(r, journal.Committed, "")
	switch r.Operation {
	case p.MutationWrite, p.MutationAppend:
		n, e := f.WriteAt(r.Data, r.Offset)
		if e != nil || n != len(r.Data) {
			return uncertain()
		}
		out.Written = n
	case p.MutationTruncate:
		if e := f.Truncate(r.Size); e != nil {
			return uncertain()
		}
	case p.MutationFsync:
	default:
		return result(r, journal.Rejected, p.CodeInvalidPayload)
	}
	if e := f.Sync(); e != nil {
		return uncertain()
	}
	md, links, e := winMeta(f)
	if e != nil || links != 1 || r.Expected == nil || !winSameACL(md, *r.Expected) {
		return uncertain()
	}
	if r.Operation == p.MutationTruncate && md.Size != r.Size {
		return uncertain()
	}
	if r.Operation == p.MutationAppend && md.Size != r.Offset+int64(len(r.Data)) {
		return uncertain()
	}
	if r.Operation == p.MutationWrite || r.Operation == p.MutationAppend {
		b := make([]byte, len(r.Data))
		n, e := f.ReadAt(b, r.Offset)
		if (e != nil && !errors.Is(e, io.EOF)) || n != len(b) || sha256.Sum256(b) != sha256.Sum256(r.Data) {
			return uncertain()
		}
	}
	out.Metadata = &md
	return out
}

func flushWinDir(dir *os.File) error {
	if dir == nil {
		return fs.ErrInvalid
	}
	// Mutation roots and parent handles are opened with FILE_GENERIC_WRITE.
	// Flush the pinned handle directly; reopening the same directory performs
	// a second NTFS share/ACL check and fails on valid workspace ACLs.
	if err := windows.FlushFileBuffers(windows.Handle(dir.Fd())); err != nil {
		return fmt.Errorf("flush NTFS directory: %w", err)
	}
	return nil
}

func (m *Mutator) changeWinPrivateACL(ctx context.Context, r p.MutationRequest, parent *winParents, name string) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	unknown := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if r.Expected == nil || r.Expected.NativeACLVersion == "" ||
		!((r.Expected.Kind == "file" && r.Mode == 0600) || (r.Expected.Kind == "directory" && r.Mode == 0700)) {
		return reject(p.CodeUnsupportedOperation)
	}
	if ctx.Err() != nil {
		return reject(p.CodeRequestTimeout)
	}
	if !m.rootValid() {
		return reject(p.CodeStaleHandle)
	}
	options := uint32(windows.FILE_WRITE_THROUGH | windows.FILE_NON_DIRECTORY_FILE)
	if r.Expected.Kind == "directory" {
		options = windows.FILE_WRITE_THROUGH | windows.FILE_DIRECTORY_FILE
	}
	f, err := winOpenAt(parent.parent, name, winAttrAccess|windows.WRITE_DAC|windows.FILE_WRITE_ATTRIBUTES, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
	if err != nil {
		return reject(rejectionCode(err))
	}
	md, links, err := winMeta(f)
	if err != nil || md != *r.Expected || (md.Kind == "file" && links != 1) {
		_ = f.Close()
		return reject(p.CodeVersionConflict)
	}
	if ctx.Err() != nil || !m.rootValid() {
		_ = f.Close()
		return reject(p.CodeRequestTimeout)
	}
	updated, attempted, err := applyWinPrivateACL(f, md.Kind == "directory", r.Mode, md)
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		if attempted {
			return unknown()
		}
		return reject(rejectionCode(errors.Join(err, closeErr)))
	}
	if attempted {
		// Reopen with data-write rights only after the READONLY attribute has
		// been cleared. This is also the durability barrier for directories.
		checkShare := uint32(windows.FILE_SHARE_READ)
		if r.Expected.Kind == "directory" {
			checkShare = winShareAll
		}
		check, openErr := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, checkShare, windows.FILE_OPEN, options)
		if openErr != nil {
			return unknown()
		}
		var syncErr error
		if r.Expected.Kind == "directory" {
			syncErr = flushWinDir(check)
		} else {
			syncErr = check.Sync()
		}
		if syncErr != nil {
			_ = check.Close()
			return unknown()
		}
		fresh, freshLinks, metaErr := winMeta(check)
		checkCloseErr := check.Close()
		if metaErr != nil || checkCloseErr != nil || (fresh.Kind == "file" && freshLinks != 1) || fresh.NativeACLModel != "private-protected" || fresh.Mode&0777 != r.Mode || fresh.NativeACLVersion == "" || fresh.Identity != updated.Identity || fresh.Kind != updated.Kind || fresh.Size != updated.Size || fresh.ModifiedNS != updated.ModifiedNS {
			return unknown()
		}
	}
	if err = flushWinDir(parent.parent); err != nil {
		return unknown()
	}
	fresh, err := winLookupAt(parent.parent, name)
	if err != nil || fresh.Identity != updated.Identity || fresh.NativeACLVersion != updated.NativeACLVersion || fresh.NativeACLModel != "private-protected" || fresh.Mode&0777 != r.Mode || fresh.Kind != updated.Kind || fresh.Size != updated.Size || fresh.ModifiedNS != updated.ModifiedNS || !m.rootValid() {
		return unknown()
	}
	attrFile, err := winOpenAt(parent.parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, options)
	if err != nil {
		return unknown()
	}
	finalHandle, finalLinks, finalErr := winMeta(attrFile)
	if finalErr != nil || finalHandle != fresh || (fresh.Kind == "file" && finalLinks != 1) {
		_ = attrFile.Close()
		return unknown()
	}
	attr, attrErr := winMountAttributes(attrFile, finalHandle)
	attrCloseErr := attrFile.Close()
	if attrErr != nil || attrCloseErr != nil {
		return unknown()
	}
	pathFinal, pathErr := winLookupAt(parent.parent, name)
	if pathErr != nil || pathFinal != finalHandle || !m.rootValid() {
		return unknown()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &attr
	return out
}

func (m *Mutator) createWin(r p.MutationRequest, parent *winParents, name string) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	uncertain := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	options := uint32(windows.FILE_NON_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH)
	if r.Operation == p.MutationMkdir {
		options = windows.FILE_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH
	}
	// Inheriting a native ACL is not POSIX mode creation. Require an
	// explicit wire contract; never silently inherit for private modes.
	// The trusted mount owner controls shared-mode opt-in on the client.
	directory := r.Operation == p.MutationMkdir
	var sd *windows.SECURITY_DESCRIPTOR
	private := r.CreatePermissionMode == p.CreatePrivateNativeACL
	if private {
		if !p.NativeACLPrivateCreateAllowed(directory, r.Mode) {
			return reject(p.CodeUnsupportedOperation)
		}
		var err error
		sd, err = winPrivateSecurityDescriptor(directory)
		if err != nil {
			return reject(rejectionCode(err))
		}
	} else if r.CreatePermissionMode != p.CreateInheritNativeACL || !p.NativeACLCreateAllowed(directory, r.Mode, true) {
		return reject(p.CodeUnsupportedOperation)
	}
	f, e := winOpenAtSecurity(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE, windows.FILE_SHARE_READ, windows.FILE_CREATE, options, sd)
	if errors.Is(e, fs.ErrExist) {
		return reject(p.CodeVersionConflict)
	}
	if e != nil {
		return uncertain()
	}
	defer f.Close()
	md, links, e := winMeta(f)
	if e != nil || links != 1 || (r.Operation == p.MutationMkdir && md.Kind != "directory") || (r.Operation == p.MutationCreate && md.Kind != "file") {
		return uncertain()
	}
	if private && md.Mode&0777 != r.Mode {
		return uncertain()
	}
	if e = f.Sync(); e != nil {
		return uncertain()
	}
	if e = flushWinDir(parent.parent); e != nil {
		return uncertain()
	}
	if e = f.Close(); e != nil {
		return uncertain()
	}
	current, e := winLookupAttributesAt(parent.parent, name)
	if e != nil || current.Identity != md.Identity || !winSameACL(current, md) || (private && current.Mode&0777 != r.Mode) || !m.rootValid() {
		return uncertain()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &current
	return out
}
type winQuarantineCandidate struct {
	name      string
	size      int64
	changedNS int64
}

func (m *Mutator) reserveWinQuarantine(ctx context.Context, id string, md p.MountMetadata) error {
	if !m.quarantineValid() {
		return fs.ErrPermission
	}
	need := max(int64(0), md.Size)
	if need > maxRetainedInspectionBytes {
		return fs.ErrPermission
	}
	if _, e := winLookupAt(m.quarantine.file, id); !errors.Is(e, fs.ErrNotExist) {
		return fs.ErrPermission
	}
	d, c, e := m.quarantine.open(".", winDirAccess, winShareAll, windows.FILE_DIRECTORY_FILE)
	if e != nil {
		return e
	}
	defer d.Close()
	defer c.close()
	entries, e := d.ReadDir(maxRetainedInspectionEntries + 1)
	if e != nil && !errors.Is(e, io.EOF) {
		return e
	}
	if len(entries) > maxRetainedInspectionEntries {
		return fs.ErrPermission
	}
	candidates := make([]winQuarantineCandidate, 0, len(entries))
	var usedBytes int64
	for _, entry := range entries {
		x, e := winLookupAt(m.quarantine.file, entry.Name())
		if e != nil {
			return e
		}
		if x.Kind == "directory" {
			f, e := winOpenAt(m.quarantine.file, entry.Name(), winDirAccess, winShareAll, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
			if e != nil {
				return e
			}
			n, re := f.Readdirnames(1)
			f.Close()
			if len(n) != 0 || (re != nil && !errors.Is(re, io.EOF)) {
				return fs.ErrPermission
			}
		}
		if x.Size < 0 || x.Size > math.MaxInt64-usedBytes {
			return fs.ErrPermission
		}
		usedBytes += x.Size
		candidates = append(candidates, winQuarantineCandidate{
			name:      entry.Name(),
			size:      x.Size,
			changedNS: x.ChangedNS,
		})
	}
	entryCount := len(candidates)
	if entryCount >= quarantineCompactTriggerEntries || need > maxRetainedInspectionBytes-usedBytes || usedBytes+need > quarantineCompactTriggerBytes {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].changedNS != candidates[j].changedNS {
				return candidates[i].changedNS < candidates[j].changedNS
			}
			return candidates[i].name < candidates[j].name
		})
		purgedAny := false
		for _, cand := range candidates {
			if entryCount <= quarantineCompactTargetEntries && entryCount < maxRetainedInspectionEntries &&
				need <= maxRetainedInspectionBytes-usedBytes && usedBytes+need <= quarantineCompactTargetBytes {
				break
			}
			if ctx.Err() != nil {
				break
			}
			if cand.name == id {
				continue
			}
			if m.purgeCommittedWinQuarantineEntry(ctx, cand.name) {
				entryCount--
				usedBytes -= cand.size
				purgedAny = true
			}
		}
		if purgedAny {
			if err := flushWinDir(m.quarantine.file); err != nil || !m.quarantineValid() {
				return fs.ErrPermission
			}
		}
	}
	if entryCount >= maxRetainedInspectionEntries || need > maxRetainedInspectionBytes-usedBytes || usedBytes+need > maxRetainedInspectionBytes {
		return fs.ErrPermission
	}
	return nil
}
func winSameACL(a, b p.MountMetadata) bool {
	return a.NativeACLVersion != "" && a.NativeACLVersion == b.NativeACLVersion && a.NativeACLModel == b.NativeACLModel
}
func winSameContent(a, b p.MountMetadata) bool {
	return winSameACL(a, b) && a.Identity == b.Identity && a.Kind == b.Kind && a.Size == b.Size && a.Mode == b.Mode && a.ModifiedNS == b.ModifiedNS
}
func (m *Mutator) retainWin(id string, source, parent *os.File, expected p.MountMetadata) error {
	if !m.quarantineValid() {
		return fs.ErrPermission
	}
	if e := winRename(source, m.quarantine.file, id); e != nil {
		return e
	}
	if e := errors.Join(source.Sync(), flushWinDir(parent), flushWinDir(m.quarantine.file)); e != nil {
		return e
	}
	md, e := winLookupAt(m.quarantine.file, id)
	if e != nil || !winSameContent(md, expected) {
		return errors.New("retained NTFS object changed")
	}
	return nil
}
func (m *Mutator) namespaceWin(ctx context.Context, r p.MutationRequest, parent *winParents, name string) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	uncertain := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	options := uint32(windows.FILE_NON_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH)
	if r.Expected.Kind == "directory" {
		options = windows.FILE_DIRECTORY_FILE | windows.FILE_WRITE_THROUGH
	}
	// Exclude other normal writers/deleters while the exact object is checked
	// and moved. A reparse point or multiple hard links is never writable.
	source, e := winOpenAt(parent.parent, name, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN, options)
	if e != nil {
		return reject(rejectionCode(e))
	}
	defer source.Close()
	md, links, e := winMeta(source)
	if e != nil || md != *r.Expected || links != 1 {
		return reject(p.CodeVersionConflict)
	}
	if r.Operation == p.MutationRmdir {
		names, re := source.Readdirnames(1)
		if len(names) > 0 {
			return reject("directory_not_empty")
		}
		if re != nil && !errors.Is(re, io.EOF) {
			return reject(p.CodeInternal)
		}
	}
	if r.Operation != p.MutationRename {
		if !m.quarantineValid() || flushWinDir(m.quarantine.file) != nil {
			return reject(p.CodePermissionDenied)
		}
		if e = m.reserveWinQuarantine(ctx, r.ID, md); e != nil {
			return reject(rejectionCode(e))
		}
		if e = m.retainWin(r.ID, source, parent.parent, md); e != nil {
			return uncertain()
		}
		if _, e = winLookupAt(parent.parent, name); !errors.Is(e, fs.ErrNotExist) {
			return uncertain()
		}
		if r.Operation == p.MutationRmdir {
			d, e := winOpenAt(m.quarantine.file, r.ID, winDirAccess, winShareAll, windows.FILE_OPEN, windows.FILE_DIRECTORY_FILE)
			if e != nil {
				return uncertain()
			}
			names, re := d.Readdirnames(1)
			d.Close()
			if len(names) > 0 || (re != nil && !errors.Is(re, io.EOF)) {
				return uncertain()
			}
		}
		if e = source.Close(); e != nil {
			return uncertain()
		}
		retained, e := winLookupAt(m.quarantine.file, r.ID)
		if e != nil || !winSameContent(retained, md) || !m.rootValid() {
			return uncertain()
		}
		if _, e = winLookupAt(parent.parent, name); !errors.Is(e, fs.ErrNotExist) {
			return uncertain()
		}
		return result(r, journal.Committed, "")
	}
	dest, e := m.parent(r.Destination, r.DestinationParentIdentity)
	if e != nil {
		return reject(rejectionCode(e))
	}
	defer dest.close()
	dn := path.Base(r.Destination)
	if e = flushWinDir(dest.parent); e != nil {
		return reject(p.CodePermissionDenied)
	}
	if r.DestinationExpected != nil && r.ReplaceMode == p.ReplaceAtomicDestination {
		return m.atomicReplaceWin(ctx, r, source, parent, name, dest, dn, md)
	}
	if r.DestinationExpected != nil {
		if !m.quarantineValid() || flushWinDir(m.quarantine.file) != nil {
			return reject(p.CodePermissionDenied)
		}
		old, e := winOpenAt(dest.parent, dn, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
		if e != nil {
			return reject(rejectionCode(e))
		}
		defer old.Close()
		oldMD, n, e := winMeta(old)
		if e != nil || n != 1 || oldMD != *r.DestinationExpected || oldMD.Identity == md.Identity {
			return reject(p.CodeVersionConflict)
		}
		if e = m.reserveWinQuarantine(ctx, r.ID, oldMD); e != nil {
			return reject(rejectionCode(e))
		}
		// NTFS does not provide a compare-and-swap atomic exchange. Retain
		// the old object, then publish without replacement. Persist each
		// stage separately; a crash does not authorize replay or rollback.
		if ctx.Err() != nil {
			return reject(p.CodeRequestTimeout)
		}
		if e = m.recordWinNamespacePhase(ctx, r.ID, journal.PhaseRetainStarted, oldMD); e != nil {
			return reject(p.CodeInternal)
		}
		if ctx.Err() != nil {
			return reject(p.CodeRequestTimeout)
		}
		if e = m.retainWin(r.ID, old, dest.parent, oldMD); e != nil {
			return uncertain()
		}
		retained, links, err := winMeta(old)
		if err != nil || links != 1 || !winSameContent(retained, oldMD) || !m.rootValid() {
			return uncertain()
		}
		if _, err = winLookupAt(dest.parent, dn); !errors.Is(err, fs.ErrNotExist) {
			return uncertain()
		}
		if e = old.Close(); e != nil {
			return uncertain()
		}
		retained, err = winLookupAt(m.quarantine.file, r.ID)
		if err != nil || !winSameContent(retained, oldMD) || !m.rootValid() {
			return uncertain()
		}
		if e = m.recordWinNamespacePhase(ctx, r.ID, journal.PhaseRetained, retained); e != nil {
			return uncertain()
		}
		// Recheck the original source and destination before recording the
		// publish barrier. A competing publisher is never replaced.
		src, links, err := winMeta(source)
		if err != nil || links != 1 || src != md || ctx.Err() != nil || !m.rootValid() {
			return uncertain()
		}
		if e = m.recordWinNamespacePhase(ctx, r.ID, journal.PhasePublishStarted, src); e != nil {
			return uncertain()
		}
	} else {
		if _, e = winLookupAt(dest.parent, dn); e == nil {
			return reject(p.CodeVersionConflict)
		} else if !errors.Is(e, fs.ErrNotExist) {
			return reject(rejectionCode(e))
		}
	}
	if ctx.Err() != nil || !m.rootValid() {
		if r.DestinationExpected != nil {
			return uncertain()
		}
		return reject(p.CodeRequestTimeout)
	}
	if e = winRename(source, dest.parent, dn); e != nil {
		if r.DestinationExpected == nil && errors.Is(e, fs.ErrExist) {
			return reject(p.CodeVersionConflict)
		}
		return uncertain()
	}
	if e = errors.Join(source.Sync(), flushWinDir(parent.parent), flushWinDir(dest.parent)); e != nil {
		return uncertain()
	}
	if e = source.Close(); e != nil {
		return uncertain()
	}
	if _, e = winLookupAt(parent.parent, name); !errors.Is(e, fs.ErrNotExist) {
		return uncertain()
	}
	current, e := winLookupAt(dest.parent, dn)
	if e != nil || !winSameContent(current, md) || !m.rootValid() {
		return uncertain()
	}
	if r.DestinationExpected != nil {
		retained, e := winLookupAt(m.quarantine.file, r.ID)
		if e != nil || !winSameContent(retained, *r.DestinationExpected) {
			return uncertain()
		}
		if e = m.recordWinNamespacePhase(ctx, r.ID, journal.PhasePublished, current); e != nil {
			return uncertain()
		}
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &current
	return out
}

// atomicReplaceWin preserves the old destination with a handle-relative NTFS
// hard link in the private quarantine, then publishes the source with one
// FileRenameInfoEx(REPLACE_IF_EXISTS|POSIX_SEMANTICS) operation. The public
// destination is never unlinked or absent between these steps.
func (m *Mutator) atomicReplaceWin(ctx context.Context, r p.MutationRequest, source *os.File, sourceParent *winParents, sourceName string, dest *winParents, destName string, sourceExpected p.MountMetadata) p.MutationResult {
	reject := func(code string) p.MutationResult { return result(r, journal.Rejected, code) }
	uncertain := func() p.MutationResult { return result(r, journal.Ambiguous, p.CodeMutationUnresolved) }
	if r.Expected == nil || r.DestinationExpected == nil || r.ReplaceMode != p.ReplaceAtomicDestination ||
		r.Expected.Kind != "file" || r.DestinationExpected.Kind != "file" || sourceExpected != *r.Expected ||
		!m.quarantineValid() || ctx.Err() != nil || !m.rootValid() {
		return reject(p.CodeUnsupportedOperation)
	}
	if err := flushWinDir(dest.parent); err != nil {
		return reject(p.CodePermissionDenied)
	}
	// Existing readers may continue and the pinned old handle must share
	// delete so FileRenameInformationEx can atomically replace its pathname.
	// Omitting FILE_SHARE_WRITE still excludes concurrent writers.
	old, err := winOpenAt(dest.parent, destName, windows.FILE_GENERIC_READ|windows.FILE_GENERIC_WRITE|windows.DELETE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_DELETE, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE|windows.FILE_WRITE_THROUGH)
	if err != nil {
		return reject(rejectionCode(err))
	}
	oldOpen := true
	defer func() {
		if oldOpen {
			_ = old.Close()
		}
	}()
	oldMD, oldLinks, err := winMeta(old)
	if err != nil || oldLinks != 1 || oldMD != *r.DestinationExpected || oldMD.Identity == sourceExpected.Identity {
		return reject(p.CodeVersionConflict)
	}
	if oldMD.Mode&0222 == 0 {
		return reject(p.CodePermissionDenied)
	}
	if err = m.reserveWinQuarantine(ctx, r.ID, oldMD); err != nil {
		return reject(rejectionCode(err))
	}
	// Flush both objects before the first namespace side effect. The old
	// handle is write-capable but does not share write, excluding concurrent
	// writers while allowing the atomic replacement's delete disposition.
	if err = errors.Join(source.Sync(), old.Sync()); err != nil {
		return reject(p.CodeInternal)
	}
	if ctx.Err() != nil || !m.rootValid() {
		return reject(p.CodeRequestTimeout)
	}
	if err = m.recordWinNamespacePhase(ctx, r.ID, journal.PhaseRetainStarted, oldMD); err != nil {
		return reject(p.CodeInternal)
	}
	if ctx.Err() != nil || !m.rootValid() {
		return reject(p.CodeRequestTimeout)
	}
	// From this call onward, an error is ambiguous: the hard link may have
	// been created even if the native status or later observation is lost.
	if err = winLink(old, m.quarantine.file, r.ID); err != nil {
		return uncertain()
	}
	if err = errors.Join(old.Sync(), flushWinDir(dest.parent), flushWinDir(m.quarantine.file)); err != nil {
		return uncertain()
	}
	backup, err := winOpenAt(m.quarantine.file, r.ID, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	defer func() {
		if backup != nil {
			_ = backup.Close()
		}
	}()
	backupMD, backupLinks, backupMetaErr := winMeta(backup)
	if backupMetaErr != nil || backupLinks != 2 || !winSameContent(backupMD, oldMD) || !winQuarantineLinkMatches(m.quarantine, oldMD.Identity) {
		return uncertain()
	}
	currentOld, currentLinks, err := winMeta(old)
	if err != nil || currentLinks != 2 || !winSameContent(currentOld, oldMD) {
		return uncertain()
	}
	pathOld, err := winOpenAt(dest.parent, destName, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	pathOldMD, pathOldLinks, pathOldMetaErr := winMeta(pathOld)
	pathOldCloseErr := pathOld.Close()
	if pathOldMetaErr != nil || pathOldCloseErr != nil || pathOldLinks != 2 || pathOldMD.Identity != oldMD.Identity {
		return uncertain()
	}
	if err = m.recordWinNamespacePhase(ctx, r.ID, journal.PhaseRetained, backupMD); err != nil {
		return uncertain()
	}
	srcMD, srcLinks, err := winMeta(source)
	if err != nil || srcLinks != 1 || srcMD != sourceExpected || ctx.Err() != nil || !m.rootValid() {
		return uncertain()
	}
	if err = m.recordWinNamespacePhase(ctx, r.ID, journal.PhasePublishStarted, srcMD); err != nil {
		return uncertain()
	}
	if ctx.Err() != nil || !m.rootValid() {
		return uncertain()
	}
	// The retained hard link and its share-all handle now pin the displaced
	// object. Close the write/delete handle whose restrictive share mode would
	// otherwise make NTFS reject its own atomic replace with sharing_violation.
	if err = old.Close(); err != nil {
		return uncertain()
	}
	oldOpen = false
	// Recheck the public name after releasing the restrictive handle. A
	// competing publisher is ambiguous and must never be overwritten blindly.
	pathBeforePublish, pathBeforeErr := winOpenAt(dest.parent, destName, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if pathBeforeErr != nil {
		return uncertain()
	}
	pathBeforeMD, _, pathBeforeMetaErr := winMeta(pathBeforePublish)
	pathBeforeCloseErr := pathBeforePublish.Close()
	if pathBeforeMetaErr != nil || pathBeforeCloseErr != nil || !winSameContent(pathBeforeMD, oldMD) {
		return uncertain()
	}
	// One kernel namespace operation replaces the existing destination. Do
	// not fall back to unlink+rename or the retained staged sequence.
	if err = winRenameReplace(source, dest.parent, destName); err != nil {
		return uncertain()
	}
	if err = errors.Join(source.Sync(), flushWinDir(sourceParent.parent), flushWinDir(dest.parent), flushWinDir(m.quarantine.file)); err != nil {
		return uncertain()
	}
	newMD, newLinks, newErr := winMeta(source)
	oldAfter, oldAfterLinks, oldErr := winMeta(backup)
	if newErr != nil || oldErr != nil || newLinks != 1 || oldAfterLinks != 1 || !winSameContent(newMD, sourceExpected) || !winSameContent(oldAfter, oldMD) {
		return uncertain()
	}
	if err = errors.Join(source.Close(), backup.Close()); err != nil {
		return uncertain()
	}
	backup = nil
	if _, err = winLookupAt(sourceParent.parent, sourceName); !errors.Is(err, fs.ErrNotExist) {
		return uncertain()
	}
	published, err := winOpenAt(dest.parent, destName, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	publishedMD, publishedN, publishedMetaErr := winMeta(published)
	publishedCloseErr := published.Close()
	if publishedMetaErr != nil || publishedCloseErr != nil || publishedN != 1 || !winSameContent(publishedMD, sourceExpected) {
		return uncertain()
	}
	retained, err := winOpenAt(m.quarantine.file, r.ID, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	retainedMD, retainedN, retainedMetaErr := winMeta(retained)
	retainedCloseErr := retained.Close()
	if retainedMetaErr != nil || retainedCloseErr != nil || retainedN != 1 || !winSameContent(retainedMD, oldMD) {
		return uncertain()
	}
	if err = errors.Join(flushWinDir(sourceParent.parent), flushWinDir(dest.parent), flushWinDir(m.quarantine.file)); err != nil {
		return uncertain()
	}
	if _, err = winLookupAt(sourceParent.parent, sourceName); !errors.Is(err, fs.ErrNotExist) {
		return uncertain()
	}
	finalDestination, err := winOpenAt(dest.parent, destName, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	finalMD, finalLinks, finalMetaErr := winMeta(finalDestination)
	finalCloseErr := finalDestination.Close()
	if finalMetaErr != nil || finalCloseErr != nil || finalLinks != 1 || finalMD != publishedMD {
		return uncertain()
	}
	finalRetained, err := winOpenAt(m.quarantine.file, r.ID, winAttrAccess, winShareAll, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if err != nil {
		return uncertain()
	}
	finalRetainedMD, finalRetainedLinks, finalRetainedMetaErr := winMeta(finalRetained)
	finalRetainedCloseErr := finalRetained.Close()
	if finalRetainedMetaErr != nil || finalRetainedCloseErr != nil || finalRetainedLinks != 1 || !winSameContent(finalRetainedMD, oldMD) {
		return uncertain()
	}
	sourceParentMD, _, sourceParentErr := winMeta(sourceParent.parent)
	destParentMD, _, destParentErr := winMeta(dest.parent)
	if sourceParentErr != nil || destParentErr != nil || sourceParentMD.Identity != r.ParentIdentity || destParentMD.Identity != r.DestinationParentIdentity {
		return uncertain()
	}
	if !m.rootValid() {
		return uncertain()
	}
	if err = m.recordWinNamespacePhase(ctx, r.ID, journal.PhasePublished, publishedMD); err != nil {
		return uncertain()
	}
	out := result(r, journal.Committed, "")
	out.Metadata = &publishedMD
	return out
}

// ValidateAuthority checks the pinned mutation root against the separately
// negotiated read authority without changing write admission.
func (m *Mutator) ValidateAuthority(identity string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if identity == "" || !m.rootValid() || !m.quarantineValid() || m.root.identity != identity {
		return stale()
	}
	return nil
}

// ResetSession closes exclusive Windows writer handles and pinned parents
// while keeping the root mutex and mutation journal for the supervisor.
func (m *Mutator) ResetSession() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.root == nil {
		return fs.ErrClosed
	}
	err := m.closeAllWritersLocked()
	m.writers = make(map[string]*writeDescriptor)
	if err != nil {
		m.poisoned = true
	}
	return err
}

// Preserve a stage observation even after a request timeout, but never
// keep a cancelled request alive indefinitely. The enclosing intent
// remains the only authority to determine terminal outcome.
func (m *Mutator) recordWinNamespacePhase(ctx context.Context, id string, phase journal.NamespacePhaseName, md p.MountMetadata) error {
	budget, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
	defer cancel()
	return m.log.RecordNamespacePhase(budget, id, phase, md)
}
