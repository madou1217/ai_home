//go:build linux

package remotefsmount

import (
	"context"
	"os"
	"path"
	"strings"
	"sync"
	"syscall"
	"time"

	"github.com/google/uuid"
	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type WriteClient interface {
	Client
	MountWrite(context.Context, string, string, any, any) error
}

func (n *node) currentPath() string {
	if n.v.writer == nil {
		return n.path
	}
	if n.IsRoot() {
		return "."
	}
	return n.Path(n.Root())
}
func validName(name string) bool {
	return name != "" && name != "." && name != ".." && path.Base(name) == name
}
func (v *volume) isWriteBlocked() bool {
	v.gateMu.Lock()
	b := v.writeBlocked
	v.gateMu.Unlock()
	return b
}

func (v *volume) registerOpenWriter(h *writeHandle) {
	if v == nil || h == nil {
		return
	}
	key := normalizeMetaPath(h.path)
	v.gateMu.Lock()
	if v.openWriters == nil {
		v.openWriters = make(map[string]map[*writeHandle]struct{})
	}
	set := v.openWriters[key]
	if set == nil {
		set = make(map[*writeHandle]struct{})
		v.openWriters[key] = set
	}
	set[h] = struct{}{}
	v.gateMu.Unlock()
}

func (v *volume) unregisterOpenWriter(h *writeHandle) {
	if v == nil || h == nil {
		return
	}
	key := normalizeMetaPath(h.path)
	v.gateMu.Lock()
	if set := v.openWriters[key]; set != nil {
		delete(set, h)
		if len(set) == 0 {
			delete(v.openWriters, key)
		}
	}
	v.gateMu.Unlock()
}

func (v *volume) flushOpenWritersForPath(ctx context.Context, rawPath string) {
	if v == nil || v.writer == nil {
		return
	}
	key := normalizeMetaPath(rawPath)
	v.gateMu.Lock()
	set := v.openWriters[key]
	if len(set) == 0 {
		v.gateMu.Unlock()
		return
	}
	handles := make([]*writeHandle, 0, len(set))
	for h := range set {
		handles = append(handles, h)
	}
	v.gateMu.Unlock()
	for _, h := range handles {
		_ = h.flushBuffered(ctx)
	}
}

func (n *node) childMetadata(ctx context.Context, name string) (p.MountMetadata, syscall.Errno) {
	md, e, _ := n.childMetadataCached(ctx, name, true)
	return md, e
}

func (n *node) childMetadataCached(ctx context.Context, name string, allowCache bool) (p.MountMetadata, syscall.Errno, bool) {
	var out p.MountMetadata
	if !validName(name) {
		return out, syscall.EINVAL, false
	}
	childPath := path.Join(n.currentPath(), name)
	n.v.flushOpenWritersForPath(ctx, childPath)
	if allowCache && n.v.metaCache != nil {
		if hit, neg, ok := n.v.metaCache.Get(childPath, n.identity, ""); ok {
			if neg {
				return out, syscall.ENOENT, true
			}
			return hit, 0, true
		}
	}
	e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: childPath, ParentIdentity: n.identity}, &out)
	if n.v.metaCache != nil {
		if e == 0 {
			n.v.metaCache.Put(childPath, n.identity, out)
		} else if e == syscall.ENOENT {
			n.v.metaCache.PutNegative(childPath, n.identity)
		}
	}
	return out, e, false
}

func (n *node) newChild(ctx context.Context, name string, md p.MountMetadata, out *fuse.EntryOut) *fs.Inode {
	childPath := path.Join(n.currentPath(), name)
	fillAttr(&out.Attr, md)
	childNode := &node{v: n.v, path: childPath, identity: md.Identity}
	childNode.storeWriteVersion(md)
	inode := n.NewInode(ctx, childNode, stableAttr(childPath, md.Identity, kindMode(md.Kind)))
	if existing, ok := inode.Operations().(*node); ok && existing != childNode {
		existing.storeWriteVersion(md)
	}
	return inode
}
func (v *volume) poisonWriteBlockedLocked() {
	v.writeBlocked = true
	v.writeBlockedPermanent = true
	v.unresolvedMutationIDs = nil
}

func (v *volume) trackUnresolvedMutationLocked(id string) {
	v.writeBlocked = true
	if id == "" || v.writeBlockedPermanent {
		return
	}
	for _, existing := range v.unresolvedMutationIDs {
		if existing == id {
			return
		}
	}
	v.unresolvedMutationIDs = append(v.unresolvedMutationIDs, id)
}

// tryRecoverWriteGateLocked re-queries tracked timed-out mutation IDs after a
// >15s outage. Only when EVERY tracked ID is durably confirmed "committed" does
// it clear writeBlocked. Permanent poison, "intent", "ambiguous", "unknown",
// mismatched IDs, or unreachable authorities remain strictly fail-closed.
func (v *volume) tryRecoverWriteGateLocked(ctx context.Context) bool {
	if !v.writeBlocked {
		return true
	}
	if v.writeBlockedPermanent || len(v.unresolvedMutationIDs) == 0 || v.writer == nil {
		return false
	}
	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	remaining := make([]string, 0, len(v.unresolvedMutationIDs))
	for i, id := range v.unresolvedMutationIDs {
		var status p.MutationResult
		err := v.writer.MountWrite(rpcCtx, v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: id}, &status)
		if err != nil {
			remaining = append(remaining, v.unresolvedMutationIDs[i:]...)
			v.unresolvedMutationIDs = remaining
			return false
		}
		if status.ID != id {
			v.poisonWriteBlockedLocked()
			return false
		}
		switch status.State {
		case "committed":
		case "intent":
			remaining = append(remaining, v.unresolvedMutationIDs[i:]...)
			v.unresolvedMutationIDs = remaining
			return false
		case "ambiguous", "unknown":
			v.poisonWriteBlockedLocked()
			return false
		default:
			v.poisonWriteBlockedLocked()
			return false
		}
	}
	v.unresolvedMutationIDs = nil
	v.writeBlocked = false
	return true
}

func (v *volume) mutation(ctx context.Context, op string, in any, id string) (p.MutationResult, syscall.Errno) {
	v.mutationMu.Lock()
	defer v.mutationMu.Unlock()
	return v.mutationLocked(ctx, op, in, id)
}

// mutationLocked keeps receipt admission and local witness advancement ordered.
func (v *volume) mutationLocked(ctx context.Context, op string, in any, id string) (p.MutationResult, syscall.Errno) {
	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	var out p.MutationResult
	if v.writer == nil {
		return out, syscall.EROFS
	}
	if v.writeBlocked && !v.tryRecoverWriteGateLocked(rpcCtx) {
		return out, syscall.EIO
	}
	// Never replay a mutation. If its response was lost, query the original
	// operation ID; a persisted terminal result is the only recovery proof.
	err := v.writer.MountWrite(rpcCtx, v.workspace, op, in, &out)
	if err != nil {
		// These explicit codes guarantee the underlying mutation was
		// never dispatched. Do not poison the mount for a known outage.
		switch p.ErrorCode(err) {
		case p.CodeMountNotDispatched, p.CodeMountLeaseExpired:
			return out, errnoFor(err)
		}
		if v.recoverHandles && op == p.OperationMountWriteHandle && errnoFor(err) == syscall.ESTALE {
			return out, syscall.ESTALE
		}
		if resolved, ok, timedOut := v.resolveMutation(ctx, id); ok {
			out = resolved
		} else {
			if timedOut {
				v.trackUnresolvedMutationLocked(id)
			} else {
				v.poisonWriteBlockedLocked()
			}
			return out, errnoFor(err)
		}
	}
	if out.ID != id {
		v.poisonWriteBlockedLocked()
		return out, syscall.EIO
	}
	switch out.State {
	case "committed":
		return out, 0
	case "rejected":
		if out.Code == "directory_not_empty" {
			return out, syscall.ENOTEMPTY
		}
		return out, errnoFor(p.NewProtocolError(out.Code, "mutation rejected"))
	default:
		v.poisonWriteBlockedLocked()
		return out, syscall.EIO
	}
}
func (v *volume) mutate(ctx context.Context, r p.MutationRequest) (p.MutationResult, syscall.Errno) {
	v.mutationMu.Lock()
	defer v.mutationMu.Unlock()
	return v.mutateLocked(ctx, r)
}
func (v *volume) mutateLocked(ctx context.Context, r p.MutationRequest) (p.MutationResult, syscall.Errno) {
	r.ID = uuid.NewString()
	if r.Expected != nil {
		md := r.Expected.Version()
		r.Expected = &md
	}
	if r.DestinationExpected != nil {
		md := r.DestinationExpected.Version()
		r.DestinationExpected = &md
	}
	return v.mutationLocked(ctx, p.OperationMountMutate, r, r.ID)
}
func (n *node) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.v.writer == nil {
		return nil, nil, 0, syscall.EROFS
	}
	appendMode := flags&uint32(syscall.O_APPEND) != 0
	if !validName(name) || (appendMode && !n.v.writeFeatures[p.WriteFeatureAppend]) {
		return nil, nil, 0, syscall.ENOTSUP
	}
	if mode&07000 != 0 {
		return nil, nil, 0, syscall.ENOTSUP
	}
	targetMode := mode & 0777
	openReadOnly := flags&uint32(syscall.O_ACCMODE) == uint32(syscall.O_RDONLY) && flags&uint32(syscall.O_TRUNC) == 0 && targetMode&0400 != 0
	// POSIX open(O_RDWR|O_CREAT, 0444) (used e.g. by Git loose objects) yields
	// a writable FD on a read-only file. When the authority supports POSIX chmod
	// and targetMode lacks owner read/write bits required for OpenWritable,
	// create with temporary 0600 bits, open the writable descriptor, and
	// immediately fchmod to targetMode while holding mutationMu.
	needTempPerm := !openReadOnly && n.v.writeFeatures[p.WriteFeatureChmod] && targetMode&0600 != 0600
	createPerm := targetMode
	if needTempPerm {
		createPerm |= 0600
	}
	createMode, ok := n.v.createPermissionMode(false, createPerm)
	if !ok {
		return nil, nil, 0, syscall.ENOTSUP
	}
	childPath := path.Join(n.currentPath(), name)
	r := p.MutationRequest{Operation: p.MutationCreate, Path: childPath, ParentIdentity: n.identity, Mode: createPerm, CreatePermissionMode: createMode}
	n.v.mutationMu.Lock()
	res, e := n.v.mutateLocked(ctx, r)
	if e != 0 {
		n.v.mutationMu.Unlock()
		if e == syscall.EAGAIN {
			e = syscall.EEXIST
		}
		return nil, nil, 0, e
	}
	if res.Metadata == nil {
		n.v.mutationMu.Unlock()
		return nil, nil, 0, syscall.EIO
	}
	md := *res.Metadata
	if n.v.metaCache != nil {
		n.v.metaCache.Put(childPath, n.identity, md)
		n.v.metaCache.InvalidateParentDir(childPath)
		n.v.metaCache.EvictSmallContent(childPath)
	}
	n.v.bumpDataEpoch(childPath)
	if openReadOnly {
		n.v.mutationMu.Unlock()
		var opened p.MountOpenResult
		if oe := n.v.call(ctx, p.OperationMountOpen, p.MountPathRequest{Path: childPath, Identity: md.Identity, ParentIdentity: n.identity}, &opened); oe != 0 {
			return nil, nil, 0, oe
		}
		if opened.Handle == "" || opened.Metadata.Identity != md.Identity {
			if opened.Handle != "" {
				_ = n.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: opened.Handle}, nil)
			}
			return nil, nil, 0, syscall.ESTALE
		}
		child := n.newChild(ctx, name, md, out)
		return child, &handle{v: n.v, id: opened.Handle, path: childPath, expected: opened.Metadata.Version(), cachedMeta: opened.Metadata, inlineEpoch: n.v.currentDataEpoch(childPath), ra: newHandleReadAhead(n.v.currentDataEpoch(childPath))}, fuse.FOPEN_DIRECT_IO, 0
	}
	// MutationCreate just returned the exact authoritative version under mutationMu;
	// open the write descriptor directly without an extra Lookup RTT.
	h, e, code := n.v.requestWriteOpen(ctx, r.Path, n.identity, md, appendMode)
	if e == 0 {
		n.v.rememberNewWriteLocked(h)
	} else if code == p.CodeStaleHandle || code == p.CodeVersionConflict {
		h, e = n.v.openFreshWriteLocked(ctx, r.Path, md.Identity, n.identity, appendMode)
	}
	if e != 0 {
		if needTempPerm && !n.v.writeBlocked {
			_, _ = n.v.mutateLocked(ctx, p.MutationRequest{Operation: p.MutationChmod, Path: childPath, ParentIdentity: n.identity, Expected: &md, Mode: targetMode})
		}
		n.v.mutationMu.Unlock()
		return nil, nil, 0, e
	}
	if needTempPerm {
		chRes, chErr := h.mutateModeLocked(ctx, p.MutationChmod, 0, 0, nil, targetMode, nil)
		if chErr != 0 || chRes.Metadata == nil {
			delete(n.v.appendWitnesses, h)
			delete(n.v.writeWitnesses, h)
			n.v.unregisterOpenWriter(h)
			n.v.mutationMu.Unlock()
			_ = h.Release(ctx)
			if chErr != 0 {
				return nil, nil, 0, chErr
			}
			return nil, nil, 0, syscall.EIO
		}
		md = *chRes.Metadata
		if n.v.metaCache != nil {
			n.v.metaCache.Put(childPath, n.identity, md)
		}
	}
	n.v.mutationMu.Unlock()
	child := n.newChild(ctx, name, md, out)
	return child, h, fuse.FOPEN_DIRECT_IO, 0
}
func (n *node) Mkdir(ctx context.Context, name string, mode uint32, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.v.writer == nil {
		return nil, syscall.EROFS
	}
	if !validName(name) {
		return nil, syscall.EINVAL
	}
	if mode&07000 != 0 {
		return nil, syscall.ENOTSUP
	}
	createMode, ok := n.v.createPermissionMode(true, mode&0777)
	if !ok {
		return nil, syscall.ENOTSUP
	}
	res, e := n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationMkdir, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, Mode: mode & 0777, CreatePermissionMode: createMode})
	if e != 0 {
		if e == syscall.EAGAIN {
			e = syscall.EEXIST
		}
		return nil, e
	}
	if res.Metadata == nil {
		return nil, syscall.EIO
	}
	childPath := path.Join(n.currentPath(), name)
	if n.v.metaCache != nil {
		n.v.metaCache.Put(childPath, n.identity, *res.Metadata)
		n.v.metaCache.InvalidateParentDir(childPath)
	}
	return n.newChild(ctx, name, *res.Metadata, out), 0
}
func (n *node) remove(ctx context.Context, name, op string) syscall.Errno {
	if n.v.writer == nil {
		return syscall.EROFS
	}
	childPath := path.Join(n.currentPath(), name)
	for attempt := 0; attempt < 2; attempt++ {
		md, e, fromCache := n.childMetadataCached(ctx, name, attempt == 0)
		if e != 0 {
			return e
		}
		if op == p.MutationUnlink && md.Kind != "file" && !(md.Kind == "symlink" && n.v.writeFeatures[p.WriteFeatureSymlink]) {
			return syscall.ENOTSUP
		}
		if op == p.MutationRmdir && md.Kind != "directory" {
			return syscall.ENOTDIR
		}
		_, e = n.v.mutate(ctx, p.MutationRequest{Operation: op, Path: childPath, ParentIdentity: n.identity, Expected: &md})
		if e == 0 {
			if n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(childPath, false)
				n.v.metaCache.PutNegative(childPath, n.identity)
				n.v.metaCache.InvalidateParentDir(childPath)
			}
			n.v.bumpDataEpoch(childPath)
			return 0
		}
		if fromCache && (e == syscall.EAGAIN || e == syscall.ESTALE) {
			if n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(childPath, false)
			}
			continue
		}
		return e
	}
	return syscall.EAGAIN
}
func (n *node) Unlink(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, p.MutationUnlink)
}
func (n *node) Rmdir(ctx context.Context, name string) syscall.Errno {
	return n.remove(ctx, name, p.MutationRmdir)
}
func (n *node) Rename(ctx context.Context, name string, newParent fs.InodeEmbedder, newName string, flags uint32) syscall.Errno {
	if n.v.writer == nil {
		return syscall.EROFS
	}
	dest, ok := newParent.(*node)
	if !ok || dest.v != n.v {
		return syscall.EXDEV
	}
	if !validName(name) || !validName(newName) || flags > 1 {
		return syscall.ENOTSUP
	}
	srcPath, dstPath := path.Join(n.currentPath(), name), path.Join(dest.currentPath(), newName)
	if srcPath == dstPath {
		return 0
	}
	for attempt := 0; attempt < 2; attempt++ {
		allowCache := attempt == 0
		md, e, srcCached := n.childMetadataCached(ctx, name, allowCache)
		if e != 0 {
			return e
		}
		if md.Kind == "symlink" && !n.v.writeFeatures[p.WriteFeatureSymlink] {
			return syscall.ENOTSUP
		}
		var target *p.MountMetadata
		var replaceMode p.ReplaceMode
		dstCached := false
		if existing, err, c := dest.childMetadataCached(ctx, newName, allowCache); err == 0 {
			dstCached = c
			if flags != 0 {
				return syscall.EEXIST
			}
			if existing.Identity == md.Identity {
				// Same-directory case-only rename on a case-insensitive authority
				// (such as macOS APFS) shares identity without being a hard link.
				// Dispatch with nil DestinationExpected so the authority proves the
				// on-disk spelling actually changed; reject cross-dir/non-case aliases.
				if dest.identity != n.identity || !strings.EqualFold(name, newName) {
					return syscall.ENOTSUP
				}
			} else {
				if md.Kind != "file" || existing.Kind != "file" {
					return syscall.ENOTSUP
				}
				var supported bool
				replaceMode, supported = selectReplaceMode(n.v.writeFeatures, n.v.allowStagedReplace)
				if !supported {
					return syscall.ENOTSUP
				}
				target = &existing
			}
		} else if err != syscall.ENOENT {
			return err
		} else {
			dstCached = c
		}
		res, e := n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationRename, Path: srcPath, ParentIdentity: n.identity, Expected: &md, Destination: dstPath, DestinationParentIdentity: dest.identity, DestinationExpected: target, ReplaceMode: replaceMode})
		if e == 0 {
			if n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(srcPath, false)
				n.v.metaCache.InvalidatePath(dstPath, false)
				if res.Metadata != nil {
					n.v.metaCache.Put(dstPath, dest.identity, *res.Metadata)
				}
			}
			n.v.bumpDataEpoch(srcPath)
			n.v.bumpDataEpoch(dstPath)
			return 0
		}
		if (srcCached || dstCached) && (e == syscall.EAGAIN || e == syscall.ESTALE) {
			if n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(srcPath, false)
				n.v.metaCache.InvalidatePath(dstPath, false)
			}
			continue
		}
		return e
	}
	return syscall.EAGAIN
}
func (v *volume) openWrite(ctx context.Context, name, parent string, md p.MountMetadata, appendMode bool) (*writeHandle, syscall.Errno) {
	h, e, _ := v.requestWriteOpen(ctx, name, parent, md, appendMode)
	return h, e
}

// Keep the authority error code for new opens. Lease expiry and stale path
// preconditions both map to ESTALE, but only the latter can try fresh metadata.
func (v *volume) requestWriteOpen(ctx context.Context, name, parent string, md p.MountMetadata, appendMode bool) (*writeHandle, syscall.Errno, string) {
	if v.writer == nil {
		return nil, syscall.EROFS, ""
	}
	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	var r p.MountOpenResult
	input := p.MountWriteOpenRequest{MountPathRequest: p.MountPathRequest{Path: name, Identity: md.Identity, ParentIdentity: parent}, Expected: md.Version(), Append: appendMode}
	if err := v.writer.MountWrite(rpcCtx, v.workspace, p.OperationMountWriteOpen, input, &r); err != nil {
		return nil, errnoFor(err), p.ErrorCode(err)
	}
	if r.Handle == "" || r.Metadata.Version() != md.Version() {
		if r.Handle != "" {
			_ = v.call(ctx, p.OperationMountWriteRelease, p.MountHandleRequest{Handle: r.Handle}, nil)
		}
		return nil, syscall.EIO, ""
	}
	return &writeHandle{v: v, id: r.Handle, path: name, parent: parent, expected: md.Version(), appendMode: appendMode}, 0, ""
}

func (v *volume) rememberNewWriteLocked(h *writeHandle) {
	if v.writeWitnesses == nil {
		v.writeWitnesses = make(map[*writeHandle]p.MountMetadata)
	}
	v.writeWitnesses[h] = h.expected
	if h.appendMode {
		if v.appendWitnesses == nil {
			v.appendWitnesses = make(map[*writeHandle]p.MountMetadata)
		}
		v.appendWitnesses[h] = h.expected
	}
	v.registerOpenWriter(h)
}

// openFreshWrite is for new opens only. Serialize the lookup/open handshake
// against mutations from this mount, and retry only explicit version conflicts
// from an independent client. Never use it to rebind an existing descriptor
// or retry a mutation whose execution is uncertain.
func (v *volume) openFreshWrite(ctx context.Context, name, identity, parent string, appendMode bool) (*writeHandle, syscall.Errno) {
	v.mutationMu.Lock()
	defer v.mutationMu.Unlock()
	return v.openFreshWriteLocked(ctx, name, identity, parent, appendMode)
}

func (v *volume) openFreshWriteLocked(ctx context.Context, name, identity, parent string, appendMode bool) (*writeHandle, syscall.Errno) {
	if v.writeBlocked && !v.tryRecoverWriteGateLocked(ctx) {
		return nil, syscall.EIO
	}
	if parent == "" {
		var md p.MountMetadata
		if e := v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: path.Dir(name)}, &md); e != 0 {
			return nil, e
		}
		if md.Kind != "directory" || md.Identity == "" {
			return nil, syscall.ESTALE
		}
		parent = md.Identity
	}
	for attempt := 0; attempt < 4; attempt++ {
		var md p.MountMetadata
		if e := v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: name, Identity: identity, ParentIdentity: parent}, &md); e != 0 {
			return nil, e
		}
		if identity == "" || md.Identity != identity || md.Kind != "file" {
			return nil, syscall.ESTALE
		}
		h, e := v.openWrite(ctx, name, parent, md, appendMode)
		if e != syscall.EAGAIN {
			if e == 0 {
				v.rememberNewWriteLocked(h)
			}
			return h, e
		}
		if ctx.Err() != nil {
			return nil, errnoFor(ctx.Err())
		}
	}
	return nil, syscall.EAGAIN
}

func (n *node) parentMetadata(ctx context.Context) (p.MountMetadata, syscall.Errno) {
	var m p.MountMetadata
	e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: path.Dir(n.currentPath())}, &m)
	return m, e
}

// Try the exact version from Getattr against the authority first. The
// authority validates the current parent, file identity, version and access
// before it returns a descriptor. O_TRUNC and all other mutations come later.
func (n *node) openNewWriterLocked(ctx context.Context, appendMode bool) (*writeHandle, syscall.Errno) {
	name := n.currentPath()
	version := n.writeVersion.Load()
	if version != nil && version.Identity != "" && version.Identity == n.identity && version.Mode&0222 != 0 && !n.v.writeBlocked {
		_, parent := n.Parent()
		if parent != nil {
			if directory, ok := parent.Operations().(*node); ok && directory.identity != "" {
				h, e, code := n.v.requestWriteOpen(ctx, name, directory.identity, *version, appendMode)
				if e == 0 {
					n.v.rememberNewWriteLocked(h)
					return h, 0
				}
				if code != p.CodeStaleHandle && code != p.CodeVersionConflict {
					return nil, e
				}
			}
		}
	}
	return n.v.openFreshWriteLocked(ctx, name, n.identity, "", appendMode)
}

func (n *node) openWriter(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	appendMode := flags&uint32(syscall.O_APPEND) != 0
	if flags&uint32(syscall.O_CREAT) != 0 || (appendMode && !n.v.writeFeatures[p.WriteFeatureAppend]) {
		return nil, 0, syscall.ENOTSUP
	}
	// Hold mutationMu atomically across open and initial O_TRUNC so no
	// concurrent peer append on this mount can race between them.
	n.v.mutationMu.Lock()
	h, e := n.openNewWriterLocked(ctx, appendMode)
	if e != 0 {
		n.v.mutationMu.Unlock()
		return nil, 0, e
	}
	if flags&uint32(syscall.O_TRUNC) != 0 {
		trRes, e := h.mutateModeLocked(ctx, p.MutationTruncate, 0, 0, nil, 0, nil)
		if e != 0 {
			delete(n.v.appendWitnesses, h)
			delete(n.v.writeWitnesses, h)
			n.v.unregisterOpenWriter(h)
			n.v.mutationMu.Unlock()
			_ = h.Release(ctx)
			return nil, 0, e
		}
		if trRes.Metadata != nil && n.v.metaCache != nil {
			n.v.metaCache.Put(h.path, h.parent, *trRes.Metadata)
			n.v.metaCache.EvictSmallContent(h.path)
		}
		n.v.bumpDataEpoch(h.path)
	}
	n.v.mutationMu.Unlock()
	return h, fuse.FOPEN_DIRECT_IO, 0
}
func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if n.v.writer == nil {
		return syscall.EROFS
	}
	if n.IsRoot() {
		return syscall.ENOTSUP
	}
	if h, ok := f.(*writeHandle); ok {
		return h.Setattr(ctx, in, out)
	}
	nodePath := n.currentPath()
	n.v.flushOpenWritersForPath(ctx, nodePath)
	parentID := n.parentIdentity()
	for attempt := 0; attempt < 2; attempt++ {
		var md p.MountMetadata
		fromCache := false
		if attempt == 0 && n.v.metaCache != nil {
			if hit, neg, ok := n.v.metaCache.Get(nodePath, parentID, n.identity); ok && !neg {
				md = hit
				fromCache = true
			}
		}
		if !fromCache {
			if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &md); e != 0 {
				return e
			}
		}
		steps, noOp, e := n.v.setattrOperations(in, md.Kind)
		if e != 0 {
			return e
		}
		if noOp {
			fillAttr(&out.Attr, md)
			return 0
		}
		pid := parentID
		if pid == "" {
			parent, pe := n.parentMetadata(ctx)
			if pe != 0 {
				return pe
			}
			pid = parent.Identity
		}
		n.v.mutationMu.Lock()
		current := md
		retry := false
		var lastErr syscall.Errno
		for idx, step := range steps {
			previous := current.Version()
			r, se := n.v.mutateLocked(ctx, p.MutationRequest{
				Operation:      step.op,
				Path:           nodePath,
				ParentIdentity: pid,
				Expected:       &current,
				Size:           step.size,
				Mode:           step.mode,
				Times:          step.times,
			})
			if se != 0 {
				if idx == 0 && fromCache && (se == syscall.EAGAIN || se == syscall.ESTALE) {
					retry = true
				}
				lastErr = se
				break
			}
			if r.Metadata == nil {
				lastErr = syscall.EIO
				break
			}
			next := r.Metadata.Version()
			if step.op == p.MutationChmod || step.op == p.MutationTimes || step.op == p.MutationPrivateACL {
				n.v.acceptMetadataWitness(nodePath, pid, previous, next)
			}
			current = *r.Metadata
		}
		n.v.mutationMu.Unlock()
		if retry {
			if n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(nodePath, false)
			}
			continue
		}
		if lastErr != 0 {
			return lastErr
		}
		if n.v.metaCache != nil {
			n.v.metaCache.Put(nodePath, pid, current)
			n.v.metaCache.EvictSmallContent(nodePath)
		}
		n.storeWriteVersion(current)
		n.v.bumpDataEpoch(nodePath)
		fillAttr(&out.Attr, current)
		return 0
	}
	return syscall.EAGAIN
}

type writeHandle struct {
	v                     *volume
	id                    string
	path                  string
	parent                string
	expected              p.MountMetadata
	appendMode            bool
	appendRecoveryBlocked bool // protected by mu; a rejected stale descriptor is not revived
	buf                   []byte
	bufOffset             int64
	syncedVersion         p.MountMetadata
	syncedEpoch           uint64
	hasSynced             bool
	mu                    sync.Mutex
}

func (h *writeHandle) blockAppendRecovery() {
	h.v.mutationMu.Lock()
	h.appendRecoveryBlocked = true
	delete(h.v.appendWitnesses, h)
	delete(h.v.writeWitnesses, h)
	h.v.mutationMu.Unlock()
}

func (h *writeHandle) mutate(ctx context.Context, op string, offset, size int64, data []byte) (p.MutationResult, syscall.Errno) {
	return h.mutateMode(ctx, op, offset, size, data, 0, nil)
}
func (h *writeHandle) mutateMode(ctx context.Context, op string, offset, size int64, data []byte, mode uint32, times *p.FileTimes) (p.MutationResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	return h.mutateModeLocked(ctx, op, offset, size, data, mode, times)
}

// mutateModeLocked requires the caller to hold v.mutationMu and either hold
// h.mu or exclusively own an unpublished writeHandle.
func (h *writeHandle) mutateModeLocked(ctx context.Context, op string, offset, size int64, data []byte, mode uint32, times *p.FileTimes) (p.MutationResult, syscall.Errno) {
	var out p.MutationResult
	if h.appendRecoveryBlocked {
		return out, syscall.EAGAIN
	}
	r := p.MountWriteHandleRequest{ID: uuid.NewString(), Handle: h.id, Operation: op, Offset: offset, Size: size, Data: data, Mode: mode, Times: times}
	out, e := h.v.mutationLocked(ctx, p.OperationMountWriteHandle, r, r.ID)
	if e == syscall.ESTALE && h.v.recoverHandles {
		// ESTALE is returned before mutation admission by the authority.
		// Confirm no durable operation exists before rebinding.
		rpcCtx, cancel := fuseRPCContext(ctx)
		var status p.MutationResult
		err := h.v.writer.MountWrite(rpcCtx, h.v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: r.ID}, &status)
		cancel()
		if err != nil {
			if p.ErrorCode(err) != p.CodeMountNotDispatched {
				h.v.poisonWriteBlockedLocked()
			}
			return out, syscall.EIO
		}
		if status.ID != r.ID || status.State != "unknown" {
			h.v.poisonWriteBlockedLocked()
			return out, syscall.EIO
		}
		if e = h.reopenLocked(ctx); e != 0 {
			return out, e
		}
		r.Handle = h.id
		out, e = h.v.mutationLocked(ctx, p.OperationMountWriteHandle, r, r.ID)
	}
	if e == 0 && out.Metadata != nil {
		prev := h.expected
		if witness, ok := h.v.writeWitnesses[h]; ok {
			prev = witness
		}
		next := out.Metadata.Version()
		if h.appendMode {
			h.v.acceptAppendWitness(h, op, len(data), out)
		}
		if op == p.MutationChmod || op == p.MutationTimes || op == p.MutationPrivateACL {
			h.v.acceptMetadataWitness(h.path, h.parent, prev, next)
		}
		h.expected = next
		if _, ok := h.v.writeWitnesses[h]; ok {
			h.v.writeWitnesses[h] = next
		}
		if op == p.MutationWrite || op == p.MutationAppend || op == p.MutationTruncate || op == p.MutationFsync {
			h.syncedVersion = next
			h.syncedEpoch = h.v.currentDataEpoch(h.path)
			h.hasSynced = true
		}
		if h.v.metaCache != nil {
			h.v.metaCache.Put(h.path, h.parent, *out.Metadata)
			if op == p.MutationWrite && offset == 0 && int64(len(data)) == out.Metadata.Size && out.Metadata.Size <= p.MountInlineReadMaxBytes {
				h.v.metaCache.PutSmallContent(h.path, *out.Metadata, data)
			} else if op == p.MutationWrite || op == p.MutationAppend || op == p.MutationTruncate {
				h.v.metaCache.EvictSmallContent(h.path)
			}
		}
		if op == p.MutationWrite || op == p.MutationAppend || op == p.MutationTruncate {
			h.v.bumpDataEpoch(h.path)
			h.syncedEpoch = h.v.currentDataEpoch(h.path)
		}
	} else if e == syscall.EAGAIN || h.v.writeBlocked {
		delete(h.v.writeWitnesses, h)
		if h.appendMode {
			h.appendRecoveryBlocked = true
			delete(h.v.appendWitnesses, h)
		}
		if h.v.metaCache != nil {
			h.v.metaCache.InvalidatePath(h.path, false)
		}
	}
	return out, e
}

// writeChunkLocked commits one regular (non-append) write chunk. Independent
// files execute concurrently under mutationMu.RLock(); any write-gate recovery,
// ESTALE handle rebind, or ambiguous-outcome resolution escalates cleanly to
// exclusive mutationMu.Lock(). Caller must hold h.mu.
func (h *writeHandle) writeChunkLocked(ctx context.Context, off int64, data []byte) (int, syscall.Errno) {
	if len(data) == 0 {
		return 0, 0
	}
	if h.appendRecoveryBlocked {
		return 0, syscall.EAGAIN
	}
	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	h.v.mutationMu.RLock()
	if h.v.writer == nil {
		h.v.mutationMu.RUnlock()
		return 0, syscall.EROFS
	}
	if h.v.isWriteBlocked() {
		h.v.mutationMu.RUnlock()
		h.v.mutationMu.Lock()
		out, e := h.mutateModeLocked(rpcCtx, p.MutationWrite, off, 0, data, 0, nil)
		h.v.mutationMu.Unlock()
		return out.Written, e
	}
	r := p.MountWriteHandleRequest{
		ID:        uuid.NewString(),
		Handle:    h.id,
		Operation: p.MutationWrite,
		Offset:    off,
		Data:      data,
	}
	var out p.MutationResult
	err := h.v.writer.MountWrite(rpcCtx, h.v.workspace, p.OperationMountWriteHandle, r, &out)
	if err == nil && out.ID == r.ID {
		switch out.State {
		case "committed":
			if out.Metadata != nil {
				next := out.Metadata.Version()
				h.expected = next
				h.v.gateMu.Lock()
				if _, ok := h.v.writeWitnesses[h]; ok {
					h.v.writeWitnesses[h] = next
				}
				h.v.gateMu.Unlock()
				if h.v.metaCache != nil {
					h.v.metaCache.Put(h.path, h.parent, *out.Metadata)
					if off == 0 && int64(len(data)) == out.Metadata.Size && out.Metadata.Size <= p.MountInlineReadMaxBytes {
						h.v.metaCache.PutSmallContent(h.path, *out.Metadata, data)
					} else {
						h.v.metaCache.EvictSmallContent(h.path)
					}
				}
				h.v.bumpDataEpoch(h.path)
				h.syncedVersion = next
				h.syncedEpoch = h.v.currentDataEpoch(h.path)
				h.hasSynced = true
			}
			h.v.mutationMu.RUnlock()
			return out.Written, 0
		case "rejected":
			var e syscall.Errno
			if out.Code == "directory_not_empty" {
				e = syscall.ENOTEMPTY
			} else {
				e = errnoFor(p.NewProtocolError(out.Code, "mutation rejected"))
			}
			if e == syscall.EAGAIN {
				h.v.gateMu.Lock()
				delete(h.v.writeWitnesses, h)
				h.v.gateMu.Unlock()
			}
			if h.v.metaCache != nil {
				h.v.metaCache.InvalidatePath(h.path, false)
			}
			h.v.mutationMu.RUnlock()
			return 0, e
		}
	}
	if err != nil {
		switch p.ErrorCode(err) {
		case p.CodeMountNotDispatched, p.CodeMountLeaseExpired:
			h.v.mutationMu.RUnlock()
			return 0, errnoFor(err)
		}
	}
	h.v.mutationMu.RUnlock()

	// Escalate ESTALE rebind, lost-response outcome query, or malformed result
	// to exclusive mutationMu.Lock() so write-gate state transitions stay atomic.
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	if err != nil {
		if h.v.recoverHandles && errnoFor(err) == syscall.ESTALE {
			var status p.MutationResult
			oErr := h.v.writer.MountWrite(rpcCtx, h.v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: r.ID}, &status)
			if oErr != nil {
				if p.ErrorCode(oErr) != p.CodeMountNotDispatched {
					h.v.poisonWriteBlockedLocked()
				}
				return 0, syscall.EIO
			}
			if status.ID != r.ID || status.State != "unknown" {
				h.v.poisonWriteBlockedLocked()
				return 0, syscall.EIO
			}
			if e := h.reopenLocked(ctx); e != 0 {
				return 0, e
			}
			r.Handle = h.id
			res, e := h.v.mutationLocked(ctx, p.OperationMountWriteHandle, r, r.ID)
			if e == 0 && res.Metadata != nil {
				next := res.Metadata.Version()
				h.expected = next
				if _, ok := h.v.writeWitnesses[h]; ok {
					h.v.writeWitnesses[h] = next
				}
				if h.v.metaCache != nil {
					h.v.metaCache.Put(h.path, h.parent, *res.Metadata)
					h.v.metaCache.EvictSmallContent(h.path)
				}
				h.v.bumpDataEpoch(h.path)
				h.syncedVersion = next
				h.syncedEpoch = h.v.currentDataEpoch(h.path)
				h.hasSynced = true
			}
			return res.Written, e
		}
		if resolved, ok, timedOut := h.v.resolveMutation(ctx, r.ID); ok {
			out = resolved
		} else {
			if timedOut {
				h.v.trackUnresolvedMutationLocked(r.ID)
			} else {
				h.v.poisonWriteBlockedLocked()
			}
			delete(h.v.writeWitnesses, h)
			return 0, errnoFor(err)
		}
	}
	if out.ID != r.ID {
		h.v.poisonWriteBlockedLocked()
		delete(h.v.writeWitnesses, h)
		return 0, syscall.EIO
	}
	switch out.State {
	case "committed":
		if out.Metadata != nil {
			next := out.Metadata.Version()
			h.expected = next
			if _, ok := h.v.writeWitnesses[h]; ok {
				h.v.writeWitnesses[h] = next
			}
			if h.v.metaCache != nil {
				h.v.metaCache.Put(h.path, h.parent, *out.Metadata)
				h.v.metaCache.EvictSmallContent(h.path)
			}
			h.v.bumpDataEpoch(h.path)
			h.syncedVersion = next
			h.syncedEpoch = h.v.currentDataEpoch(h.path)
			h.hasSynced = true
		}
		return out.Written, 0
	case "rejected":
		var e syscall.Errno
		if out.Code == "directory_not_empty" {
			e = syscall.ENOTEMPTY
		} else {
			e = errnoFor(p.NewProtocolError(out.Code, "mutation rejected"))
		}
		if e == syscall.EAGAIN {
			delete(h.v.writeWitnesses, h)
		}
		return 0, e
	default:
		h.v.poisonWriteBlockedLocked()
		delete(h.v.writeWitnesses, h)
		return 0, syscall.EIO
	}
}

func (h *writeHandle) flushBufLocked(ctx context.Context) syscall.Errno {
	if len(h.buf) == 0 {
		return 0
	}
	data := h.buf
	off := h.bufOffset
	h.buf = nil
	h.bufOffset = 0
	written, e := h.writeChunkLocked(ctx, off, data)
	if e != 0 {
		return e
	}
	if written != len(data) {
		return syscall.EIO
	}
	return 0
}

func (h *writeHandle) flushBuffered(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.flushBufLocked(ctx)
}

func (h *writeHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	if len(data) == 0 {
		return 0, 0
	}
	if h.appendMode {
		r, e := h.mutate(ctx, p.MutationAppend, 0, 0, data)
		if e != 0 {
			return 0, e
		}
		if r.Written != len(data) {
			return 0, syscall.EIO
		}
		return uint32(r.Written), 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.appendRecoveryBlocked {
		return 0, syscall.EAGAIN
	}
	if h.v.isWriteBlocked() {
		h.v.mutationMu.Lock()
		recovered := h.v.tryRecoverWriteGateLocked(ctx)
		h.v.mutationMu.Unlock()
		if !recovered {
			return 0, syscall.EIO
		}
	}
	// Coalesce contiguous sequential writes up to p.MaxMutationData (1 MiB) so
	// 32/64/128 KiB FUSE chunks turn into full-size WAN mutations while still
	// flushing synchronously on Flush, Fsync, Read, Getattr, Setattr, Release,
	// or cross-handle access.
	if len(h.buf) > 0 && (off != h.bufOffset+int64(len(h.buf)) || len(h.buf)+len(data) > p.MaxMutationData) {
		if e := h.flushBufLocked(ctx); e != 0 {
			return 0, e
		}
	}
	if len(h.buf) == 0 && len(data) >= p.MaxMutationData {
		total := 0
		curOff := off
		for total < len(data) {
			rem := len(data) - total
			if rem < p.MaxMutationData {
				h.bufOffset = curOff
				h.buf = append(h.buf[:0], data[total:]...)
				total += rem
				break
			}
			chunk := data[total : total+p.MaxMutationData]
			written, e := h.writeChunkLocked(ctx, curOff, chunk)
			if e != 0 {
				return uint32(total), e
			}
			if written != len(chunk) {
				return uint32(total + written), syscall.EIO
			}
			total += written
			curOff += int64(written)
		}
		return uint32(total), 0
	}
	if len(h.buf) == 0 {
		h.bufOffset = off
	}
	h.buf = append(h.buf, data...)
	if len(h.buf) >= p.MaxMutationData {
		if e := h.flushBufLocked(ctx); e != 0 {
			return 0, e
		}
	}
	return uint32(len(data)), 0
}
func (h *writeHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if len(dest) == 0 {
		return fuse.ReadResultData(nil), 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.flushBufLocked(ctx); e != 0 {
		return nil, e
	}
	var r p.RemoteFSReadResult
	req := p.MountReadRequest{MountHandleRequest: p.MountHandleRequest{Handle: h.id}, Offset: off, Length: min(len(dest), p.RemoteFSMaxRead)}
	if e := h.v.call(ctx, p.OperationMountWriteRead, req, &r); e != 0 {
		if e == syscall.EAGAIN && h.appendMode {
			h.blockAppendRecovery()
			return nil, e
		}
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return nil, e
		}
		if e = h.reopen(ctx); e != 0 {
			return nil, e
		}
		req.Handle = h.id
		if e = h.v.call(ctx, p.OperationMountWriteRead, req, &r); e != 0 {
			if e == syscall.EAGAIN && h.appendMode {
				h.blockAppendRecovery()
			}
			return nil, e
		}
	}
	if len(r.Data) > req.Length || (len(r.Data) < req.Length && !r.EOF) {
		return nil, syscall.EIO
	}
	return fuse.ReadResultData(r.Data), 0
}
func (h *writeHandle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.flushBufLocked(ctx); e != 0 {
		return e
	}
	var md p.MountMetadata
	if e := h.v.call(ctx, p.OperationMountWriteStat, p.MountHandleRequest{Handle: h.id}, &md); e != 0 {
		if e == syscall.EAGAIN && h.appendMode {
			h.blockAppendRecovery()
			return e
		}
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return e
		}
		if e = h.reopen(ctx); e != 0 {
			return e
		}
		if e = h.v.call(ctx, p.OperationMountWriteStat, p.MountHandleRequest{Handle: h.id}, &md); e != 0 {
			if e == syscall.EAGAIN && h.appendMode {
				h.blockAppendRecovery()
			}
			return e
		}
	}
	fillAttr(&out.Attr, md)
	return 0
}
func (h *writeHandle) Setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	steps, noOp, e := h.v.setattrOperations(in, "file")
	if e != 0 {
		return e
	}
	if noOp {
		return h.Getattr(ctx, out)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if e := h.flushBufLocked(ctx); e != 0 {
		return e
	}
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	var latest p.MountMetadata
	for _, step := range steps {
		r, e := h.mutateModeLocked(ctx, step.op, 0, step.size, nil, step.mode, step.times)
		if e != 0 {
			return e
		}
		if r.Metadata == nil {
			return syscall.EIO
		}
		latest = *r.Metadata
	}
	fillAttr(&out.Attr, latest)
	return 0
}
func (h *writeHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.buf) > 0 {
		// Authority MutationWrite executes file.Sync(), SHA-256 readback, and
		// durable journal commit before returning; flushing dirty bytes satisfies
		// Fsync in a single RTT.
		return h.flushBufLocked(ctx)
	}
	if h.hasSynced && h.syncedVersion == h.expected && h.syncedEpoch == h.v.currentDataEpoch(h.path) && !h.v.isWriteBlocked() {
		return 0
	}
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	_, e := h.mutateModeLocked(ctx, p.MutationFsync, 0, 0, nil, 0, nil)
	return e
}
func (h *writeHandle) Flush(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	if e := h.flushBufLocked(ctx); e != 0 {
		h.mu.Unlock()
		return e
	}
	h.mu.Unlock()
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	if h.v.writeBlocked && !h.v.tryRecoverWriteGateLocked(ctx) {
		return syscall.EIO
	}
	return 0
}
func (h *writeHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	flushErr := h.flushBufLocked(ctx)
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	delete(h.v.appendWitnesses, h)
	delete(h.v.writeWitnesses, h)
	h.v.unregisterOpenWriter(h)
	relErr := h.v.call(ctx, p.OperationMountWriteRelease, p.MountHandleRequest{Handle: h.id}, nil)
	if flushErr != 0 {
		return flushErr
	}
	return relErr
}

// Bounded outcome recovery does not wait indefinitely for a dead connector.
// Even a confirmed result never makes a stale file descriptor usable again.
func (v *volume) resolveMutation(ctx context.Context, id string) (p.MutationResult, bool, bool) {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	for {
		var out p.MutationResult
		err := v.writer.MountWrite(recovery, v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: id}, &out)
		if err == nil && out.ID == id {
			switch out.State {
			case "committed", "rejected", "ambiguous":
				return out, true, false
			case "unknown":
				return out, false, false
			}
		}
		select {
		case <-recovery.Done():
			return p.MutationResult{}, false, true
		case <-time.After(200 * time.Millisecond):
		}
	}
}

type setattrStep struct {
	op    string
	mode  uint32
	size  int64
	times *p.FileTimes
}

// setattrOperations validates all requested Setattr fields before any mutation
// is admitted, permitting no-op owner/group matches and emitting multi-field
// operations in deterministic order (truncate -> times -> chmod).
func (v *volume) setattrOperations(in *fuse.SetAttrIn, kind string) ([]setattrStep, bool, syscall.Errno) {
	hasOwner := false
	if uid, ok := in.GetUID(); ok {
		if uid != uint32(os.Getuid()) {
			return nil, false, syscall.ENOTSUP
		}
		hasOwner = true
	}
	if gid, ok := in.GetGID(); ok {
		if gid != uint32(os.Getgid()) {
			return nil, false, syscall.ENOTSUP
		}
		hasOwner = true
	}
	hasAtime := in.Valid&fuse.FATTR_ATIME != 0
	hasMtime := in.Valid&fuse.FATTR_MTIME != 0
	if (in.Valid&fuse.FATTR_ATIME_NOW != 0 && !hasAtime) || (in.Valid&fuse.FATTR_MTIME_NOW != 0 && !hasMtime) {
		return nil, false, syscall.ENOTSUP
	}
	size, hasSize := in.GetSize()
	mode, hasMode := in.GetMode()
	hasTimes := hasAtime || hasMtime

	steps := make([]setattrStep, 0, 3)
	if hasSize {
		if size > uint64(p.MaxMutationFileSize) {
			return nil, false, syscall.EFBIG
		}
		steps = append(steps, setattrStep{op: p.MutationTruncate, size: int64(size)})
	}
	if hasTimes {
		if !v.writeFeatures[p.WriteFeatureTimes] || ((!hasAtime || !hasMtime) && !v.writeFeatures[p.WriteFeatureTimesPartial]) {
			return nil, false, syscall.ENOTSUP
		}
		t := &p.FileTimes{}
		makeTime := func(sec uint64, ns uint32, now bool) (*p.FileTimestamp, bool) {
			if now {
				return &p.FileTimestamp{Now: true}, true
			}
			const maxNS = uint64(1<<63 - 1)
			if ns >= 1e9 || sec > (maxNS-uint64(ns))/1e9 {
				return nil, false
			}
			return &p.FileTimestamp{NS: int64(sec*1e9 + uint64(ns))}, true
		}
		if hasAtime {
			var ok bool
			t.Access, ok = makeTime(in.Atime, in.Atimensec, in.Valid&fuse.FATTR_ATIME_NOW != 0)
			if !ok {
				return nil, false, syscall.EINVAL
			}
		}
		if hasMtime {
			var ok bool
			t.Modified, ok = makeTime(in.Mtime, in.Mtimensec, in.Valid&fuse.FATTR_MTIME_NOW != 0)
			if !ok {
				return nil, false, syscall.EINVAL
			}
		}
		steps = append(steps, setattrStep{op: p.MutationTimes, times: t})
	}
	if hasMode {
		if mode&^uint32(0777) != 0 {
			return nil, false, syscall.ENOTSUP
		}
		switch {
		case v.writeFeatures[p.WriteFeatureChmod]:
			steps = append(steps, setattrStep{op: p.MutationChmod, mode: mode})
		case ((kind == "file" && mode == 0600) || (kind == "directory" && mode == 0700)) &&
			v.writeFeatures[p.WriteFeaturePrivateACLChange] && v.writeFeatures[p.WriteFeaturePrivateACL] && v.writeFeatures[p.WriteFeatureNativeACLVersion]:
			steps = append(steps, setattrStep{op: p.MutationPrivateACL, mode: mode})
		case kind == "file" && v.writeFeatures[p.WriteFeatureChmodReadonly] && p.NativeReadonlyMode(mode):
			steps = append(steps, setattrStep{op: p.MutationChmod, mode: mode})
		default:
			return nil, false, syscall.ENOTSUP
		}
	}
	if len(steps) == 0 {
		if hasOwner {
			return nil, true, 0
		}
		return nil, false, syscall.ENOTSUP
	}
	return steps, false, 0
}

func (v *volume) setattrOperation(in *fuse.SetAttrIn, kind string) (string, uint32, int64, *p.FileTimes, syscall.Errno) {
	steps, _, e := v.setattrOperations(in, kind)
	if e != 0 {
		return "", 0, 0, nil, e
	}
	if len(steps) != 1 {
		return "", 0, 0, nil, syscall.ENOTSUP
	}
	return steps[0].op, steps[0].mode, steps[0].size, steps[0].times, 0
}

func (n *node) Symlink(ctx context.Context, target, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if n.v.writer == nil {
		return nil, syscall.EROFS
	}
	if !n.v.writeFeatures[p.WriteFeatureSymlink] {
		return nil, syscall.ENOTSUP
	}
	if !validName(name) {
		return nil, syscall.EINVAL
	}
	if !p.SafeRelativeLinkTarget(path.Join(n.currentPath(), name), target) {
		return nil, syscall.EACCES
	}
	r, e := n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationSymlink, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, LinkTarget: target})
	if e == syscall.EAGAIN {
		return nil, syscall.EEXIST
	}
	if e != 0 {
		return nil, e
	}
	if r.Metadata == nil || r.Metadata.Kind != "symlink" {
		return nil, syscall.EIO
	}
	childPath := path.Join(n.currentPath(), name)
	if n.v.metaCache != nil {
		n.v.metaCache.Put(childPath, n.identity, *r.Metadata)
		n.v.metaCache.InvalidateParentDir(childPath)
	}
	return n.newChild(ctx, name, *r.Metadata, out), 0
}
