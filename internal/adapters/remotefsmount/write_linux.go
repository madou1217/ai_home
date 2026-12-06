//go:build linux

package remotefsmount

import (
	"context"
	"path"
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
func (n *node) childMetadata(ctx context.Context, name string) (p.MountMetadata, syscall.Errno) {
	var out p.MountMetadata
	if !validName(name) {
		return out, syscall.EINVAL
	}
	e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity}, &out)
	return out, e
}
func (n *node) newChild(ctx context.Context, name string, md p.MountMetadata, out *fuse.EntryOut) *fs.Inode {
	childPath := path.Join(n.currentPath(), name)
	fillAttr(&out.Attr, md)
	return n.NewInode(ctx, &node{v: n.v, path: childPath, identity: md.Identity}, stableAttr(childPath, md.Identity, kindMode(md.Kind)))
}
func (v *volume) mutation(ctx context.Context, op string, in any, id string) (p.MutationResult, syscall.Errno) {
	v.mutationMu.Lock()
	defer v.mutationMu.Unlock()
	return v.mutationLocked(ctx, op, in, id)
}

// mutationLocked keeps receipt admission and local witness advancement ordered.
func (v *volume) mutationLocked(ctx context.Context, op string, in any, id string) (p.MutationResult, syscall.Errno) {
	var out p.MutationResult
	if v.writer == nil {
		return out, syscall.EROFS
	}
	if v.writeBlocked {
		return out, syscall.EIO
	}
	// Never replay a mutation. If its response was lost, query the original
	// operation ID; a persisted terminal result is the only recovery proof.
	err := v.writer.MountWrite(ctx, v.workspace, op, in, &out)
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
		if resolved, ok := v.resolveMutation(ctx, id); ok {
			out = resolved
		} else {
			v.writeBlocked = true
			return out, errnoFor(err)
		}
	}
	if out.ID != id {
		v.writeBlocked = true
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
		v.writeBlocked = true
		return out, syscall.EIO
	}
}
func (v *volume) mutate(ctx context.Context, r p.MutationRequest) (p.MutationResult, syscall.Errno) {
	r.ID = uuid.NewString()
	if r.Expected != nil {
		md := r.Expected.Version()
		r.Expected = &md
	}
	if r.DestinationExpected != nil {
		md := r.DestinationExpected.Version()
		r.DestinationExpected = &md
	}
	return v.mutation(ctx, p.OperationMountMutate, r, r.ID)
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
	createMode, ok := n.v.createPermissionMode(false, mode&0777)
	if !ok {
		return nil, nil, 0, syscall.ENOTSUP
	}
	r := p.MutationRequest{Operation: p.MutationCreate, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, Mode: mode & 0777, CreatePermissionMode: createMode}
	res, e := n.v.mutate(ctx, r)
	if e != 0 {
		if e == syscall.EAGAIN {
			e = syscall.EEXIST
		}
		return nil, nil, 0, e
	}
	if res.Metadata == nil {
		return nil, nil, 0, syscall.EIO
	}
	md := *res.Metadata
	child := n.newChild(ctx, name, md, out)
	h, e := n.v.openFreshWrite(ctx, r.Path, md.Identity, n.identity, appendMode)
	if e != 0 {
		return nil, nil, 0, e
	}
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
	return n.newChild(ctx, name, *res.Metadata, out), 0
}
func (n *node) remove(ctx context.Context, name, op string) syscall.Errno {
	if n.v.writer == nil {
		return syscall.EROFS
	}
	md, e := n.childMetadata(ctx, name)
	if e != 0 {
		return e
	}
	if op == p.MutationUnlink && md.Kind != "file" && !(md.Kind == "symlink" && n.v.writeFeatures[p.WriteFeatureSymlink]) {
		return syscall.ENOTSUP
	}
	if op == p.MutationRmdir && md.Kind != "directory" {
		return syscall.ENOTDIR
	}
	_, e = n.v.mutate(ctx, p.MutationRequest{Operation: op, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, Expected: &md})
	return e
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
	md, e := n.childMetadata(ctx, name)
	if e != 0 {
		return e
	}
	if md.Kind == "symlink" && !n.v.writeFeatures[p.WriteFeatureSymlink] {
		return syscall.ENOTSUP
	}
	var target *p.MountMetadata
	var replaceMode p.ReplaceMode
	if existing, err := dest.childMetadata(ctx, newName); err == 0 {
		if flags != 0 {
			return syscall.EEXIST
		}
		if md.Kind != "file" || existing.Kind != "file" {
			return syscall.ENOTSUP
		}
		if existing.Identity == md.Identity {
			// An identity match can also be a case-only rename on a
			// case-insensitive volume, not necessarily a hard-link no-op.
			// Never report success without proving the spelling changed.
			return syscall.ENOTSUP
		}
		var supported bool
		replaceMode, supported = selectReplaceMode(n.v.writeFeatures, n.v.allowStagedReplace)
		if !supported {
			return syscall.ENOTSUP
		}
		target = &existing
	} else if err != syscall.ENOENT {
		return err
	}
	_, e = n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationRename, Path: srcPath, ParentIdentity: n.identity, Expected: &md, Destination: dstPath, DestinationParentIdentity: dest.identity, DestinationExpected: target, ReplaceMode: replaceMode})
	return e
}
func (v *volume) openWrite(ctx context.Context, name, parent string, md p.MountMetadata, appendMode bool) (*writeHandle, syscall.Errno) {
	var r p.MountOpenResult
	e := v.call(ctx, p.OperationMountWriteOpen, p.MountWriteOpenRequest{MountPathRequest: p.MountPathRequest{Path: name, Identity: md.Identity, ParentIdentity: parent}, Expected: md.Version(), Append: appendMode}, &r)
	if e != 0 {
		return nil, e
	}
	if r.Handle == "" || r.Metadata.Version() != md.Version() {
		if r.Handle != "" {
			_ = v.call(ctx, p.OperationMountWriteRelease, p.MountHandleRequest{Handle: r.Handle}, nil)
		}
		return nil, syscall.EIO
	}
	return &writeHandle{v: v, id: r.Handle, path: name, parent: parent, expected: md.Version(), appendMode: appendMode}, 0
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
	if v.writeBlocked {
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
			if e == 0 && h.appendMode {
				if v.appendWitnesses == nil {
					v.appendWitnesses = make(map[*writeHandle]p.MountMetadata)
				}
				v.appendWitnesses[h] = h.expected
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
func (n *node) openWriter(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	appendMode := flags&uint32(syscall.O_APPEND) != 0
	if flags&uint32(syscall.O_CREAT) != 0 || (appendMode && !n.v.writeFeatures[p.WriteFeatureAppend]) {
		return nil, 0, syscall.ENOTSUP
	}
	// Hold mutationMu atomically across open and initial O_TRUNC so no
	// concurrent peer append on this mount can race between them.
	n.v.mutationMu.Lock()
	h, e := n.v.openFreshWriteLocked(ctx, n.currentPath(), n.identity, "", appendMode)
	if e != 0 {
		n.v.mutationMu.Unlock()
		return nil, 0, e
	}
	if flags&uint32(syscall.O_TRUNC) != 0 {
		_, e = h.mutateModeLocked(ctx, p.MutationTruncate, 0, 0, nil, 0, nil)
		if e != 0 {
			delete(n.v.appendWitnesses, h)
			n.v.mutationMu.Unlock()
			_ = h.Release(ctx)
			return nil, 0, e
		}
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
	var md p.MountMetadata
	if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &md); e != 0 {
		return e
	}
	op, mode, size, times, e := n.v.setattrOperation(in, md.Kind)
	if e != 0 {
		return e
	}
	parent, e := n.parentMetadata(ctx)
	if e != 0 {
		return e
	}
	r, e := n.v.mutate(ctx, p.MutationRequest{Operation: op, Path: n.currentPath(), ParentIdentity: parent.Identity, Expected: &md, Size: size, Mode: mode, Times: times})
	if e != 0 {
		return e
	}
	if r.Metadata == nil {
		return syscall.EIO
	}
	fillAttr(&out.Attr, *r.Metadata)
	return 0
}

type writeHandle struct {
	v                     *volume
	id                    string
	path                  string
	parent                string
	expected              p.MountMetadata
	appendMode            bool
	appendRecoveryBlocked bool // protected by mu; a rejected stale descriptor is not revived
	mu                    sync.Mutex
}

func (h *writeHandle) blockAppendRecovery() {
	h.v.mutationMu.Lock()
	h.appendRecoveryBlocked = true
	delete(h.v.appendWitnesses, h)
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
		var status p.MutationResult
		err := h.v.writer.MountWrite(ctx, h.v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: r.ID}, &status)
		if err != nil {
			if p.ErrorCode(err) != p.CodeMountNotDispatched {
				h.v.writeBlocked = true
			}
			return out, syscall.EIO
		}
		if status.ID != r.ID || status.State != "unknown" {
			h.v.writeBlocked = true
			return out, syscall.EIO
		}
		if e = h.reopenLocked(ctx); e != 0 {
			return out, e
		}
		r.Handle = h.id
		out, e = h.v.mutationLocked(ctx, p.OperationMountWriteHandle, r, r.ID)
	}
	if e == 0 && out.Metadata != nil {
		if h.appendMode {
			h.v.acceptAppendWitness(h, op, len(data), out)
		}
		h.expected = out.Metadata.Version()
	} else if h.appendMode && e == syscall.EAGAIN {
		h.appendRecoveryBlocked = true
		delete(h.v.appendWitnesses, h)
	}
	return out, e
}
func (h *writeHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	if len(data) == 0 {
		return 0, 0
	}
	op := p.MutationWrite
	if h.appendMode {
		op = p.MutationAppend
		off = 0
	}
	r, e := h.mutate(ctx, op, off, 0, data)
	if e != 0 {
		return 0, e
	}
	if r.Written != len(data) {
		return 0, syscall.EIO
	}
	return uint32(r.Written), 0
}
func (h *writeHandle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if len(dest) == 0 {
		return fuse.ReadResultData(nil), 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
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
	op, mode, size, times, e := h.v.setattrOperation(in, "file")
	if e != 0 {
		return e
	}
	r, e := h.mutateMode(ctx, op, 0, size, nil, mode, times)
	if e != 0 {
		return e
	}
	if r.Metadata == nil {
		return syscall.EIO
	}
	fillAttr(&out.Attr, *r.Metadata)
	return 0
}
func (h *writeHandle) Fsync(ctx context.Context, flags uint32) syscall.Errno {
	_, e := h.mutate(ctx, p.MutationFsync, 0, 0, nil)
	return e
}
func (h *writeHandle) Flush(ctx context.Context) syscall.Errno {
	// Every write is synchronized before returning. Flush is not a second mutation.
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	if h.v.writeBlocked {
		return syscall.EIO
	}
	return 0
}
func (h *writeHandle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	h.v.mutationMu.Lock()
	defer h.v.mutationMu.Unlock()
	delete(h.v.appendWitnesses, h)
	return h.v.call(ctx, p.OperationMountWriteRelease, p.MountHandleRequest{Handle: h.id}, nil)
}

// Bounded outcome recovery does not wait indefinitely for a dead connector.
// Even a confirmed result never makes a stale file descriptor usable again.
func (v *volume) resolveMutation(ctx context.Context, id string) (p.MutationResult, bool) {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 15*time.Second)
	defer cancel()
	for {
		var out p.MutationResult
		err := v.writer.MountWrite(recovery, v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: id}, &out)
		if err == nil && out.ID == id {
			switch out.State {
			case "committed", "rejected", "ambiguous":
				return out, true
			case "unknown":
				return out, false
			}
		}
		select {
		case <-recovery.Done():
			return p.MutationResult{}, false
		case <-time.After(200 * time.Millisecond):
		}
	}
}

// Setattr requests containing multiple independent changes are not partially
// applied. Only one typed durable operation is admitted.
func (v *volume) setattrOperation(in *fuse.SetAttrIn, kind string) (string, uint32, int64, *p.FileTimes, syscall.Errno) {
	size, hasSize := in.GetSize()
	mode, hasMode := in.GetMode()
	hasAtime := in.Valid&fuse.FATTR_ATIME != 0
	hasMtime := in.Valid&fuse.FATTR_MTIME != 0
	hasTimes := hasAtime || hasMtime
	n := 0
	for _, has := range []bool{hasSize, hasMode, hasTimes} {
		if has {
			n++
		}
	}
	if in.Valid&uint32(fuse.FATTR_UID|fuse.FATTR_GID) != 0 || n != 1 || (in.Valid&fuse.FATTR_ATIME_NOW != 0 && !hasAtime) || (in.Valid&fuse.FATTR_MTIME_NOW != 0 && !hasMtime) {
		return "", 0, 0, nil, syscall.ENOTSUP
	}
	if hasTimes {
		if !v.writeFeatures[p.WriteFeatureTimes] || ((!hasAtime || !hasMtime) && !v.writeFeatures[p.WriteFeatureTimesPartial]) {
			return "", 0, 0, nil, syscall.ENOTSUP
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
				return "", 0, 0, nil, syscall.EINVAL
			}
		}
		if hasMtime {
			var ok bool
			t.Modified, ok = makeTime(in.Mtime, in.Mtimensec, in.Valid&fuse.FATTR_MTIME_NOW != 0)
			if !ok {
				return "", 0, 0, nil, syscall.EINVAL
			}
		}
		return p.MutationTimes, 0, 0, t, 0
	}
	if hasMode {
		if mode&^uint32(0777) != 0 {
			return "", 0, 0, nil, syscall.ENOTSUP
		}
		if v.writeFeatures[p.WriteFeatureChmod] {
			return p.MutationChmod, mode, 0, nil, 0
		}
		if ((kind == "file" && mode == 0600) || (kind == "directory" && mode == 0700)) && v.writeFeatures[p.WriteFeaturePrivateACLChange] && v.writeFeatures[p.WriteFeaturePrivateACL] && v.writeFeatures[p.WriteFeatureNativeACLVersion] {
			return p.MutationPrivateACL, mode, 0, nil, 0
		}
		if kind == "file" && v.writeFeatures[p.WriteFeatureChmodReadonly] && p.NativeReadonlyMode(mode) {
			return p.MutationChmod, mode, 0, nil, 0
		}
		return "", 0, 0, nil, syscall.ENOTSUP
	}
	if size > uint64(p.MaxMutationFileSize) {
		return "", 0, 0, nil, syscall.EFBIG
	}
	return p.MutationTruncate, 0, int64(size), nil, 0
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
	return n.newChild(ctx, name, *r.Metadata, out), 0
}
