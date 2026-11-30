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
	var out p.MutationResult
	v.mutationMu.Lock()
	defer v.mutationMu.Unlock()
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
	return v.mutation(ctx, p.OperationMountMutate, r, r.ID)
}
func (n *node) Create(ctx context.Context, name string, flags, mode uint32, out *fuse.EntryOut) (*fs.Inode, fs.FileHandle, uint32, syscall.Errno) {
	if n.v.writer == nil {
		return nil, nil, 0, syscall.EROFS
	}
	if !validName(name) || flags&uint32(syscall.O_APPEND) != 0 {
		return nil, nil, 0, syscall.ENOTSUP
	}
	r := p.MutationRequest{Operation: p.MutationCreate, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, Mode: mode & 0777}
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
	h, e := n.v.openWrite(ctx, r.Path, n.identity, md)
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
	res, e := n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationMkdir, Path: path.Join(n.currentPath(), name), ParentIdentity: n.identity, Mode: mode & 0777})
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
	if op == p.MutationUnlink && md.Kind != "file" {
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
	var target *p.MountMetadata
	if existing, err := dest.childMetadata(ctx, newName); err == 0 {
		if flags != 0 {
			return syscall.EEXIST
		}
		if md.Kind != "file" || existing.Kind != "file" {
			return syscall.ENOTSUP
		}
		target = &existing
	} else if err != syscall.ENOENT {
		return err
	}
	_, e = n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationRename, Path: srcPath, ParentIdentity: n.identity, Expected: &md, Destination: dstPath, DestinationParentIdentity: dest.identity, DestinationExpected: target})
	return e
}
func (v *volume) openWrite(ctx context.Context, name, parent string, md p.MountMetadata) (*writeHandle, syscall.Errno) {
	var r p.MountOpenResult
	e := v.call(ctx, p.OperationMountWriteOpen, p.MountWriteOpenRequest{MountPathRequest: p.MountPathRequest{Path: name, Identity: md.Identity, ParentIdentity: parent}, Expected: md}, &r)
	if e != 0 {
		return nil, e
	}
	if r.Handle == "" || r.Metadata != md {
		return nil, syscall.EIO
	}
	return &writeHandle{v: v, id: r.Handle, path: name, parent: parent, expected: md}, 0
}
func (n *node) parentMetadata(ctx context.Context) (p.MountMetadata, syscall.Errno) {
	var m p.MountMetadata
	e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: path.Dir(n.currentPath())}, &m)
	return m, e
}
func (n *node) openWriter(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if flags&uint32(syscall.O_APPEND|syscall.O_CREAT) != 0 {
		return nil, 0, syscall.ENOTSUP
	}
	var md p.MountMetadata
	if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &md); e != 0 {
		return nil, 0, e
	}
	parent, e := n.parentMetadata(ctx)
	if e != 0 {
		return nil, 0, e
	}
	h, e := n.v.openWrite(ctx, n.currentPath(), parent.Identity, md)
	if e != 0 {
		return nil, 0, e
	}
	if flags&uint32(syscall.O_TRUNC) != 0 {
		_, e = h.mutate(ctx, p.MutationTruncate, 0, 0, nil)
		if e != 0 {
			_ = h.Release(ctx)
			return nil, 0, e
		}
	}
	return h, fuse.FOPEN_DIRECT_IO, 0
}
func (n *node) Setattr(ctx context.Context, f fs.FileHandle, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	if n.v.writer == nil {
		return syscall.EROFS
	}
	size, ok := in.GetSize()
	if !ok || size > uint64(p.MaxMutationFileSize) || in.Valid&uint32(fuse.FATTR_MODE|fuse.FATTR_UID|fuse.FATTR_GID|fuse.FATTR_ATIME|fuse.FATTR_MTIME) != 0 {
		return syscall.ENOTSUP
	}
	if h, ok := f.(*writeHandle); ok {
		return h.Setattr(ctx, in, out)
	}
	var md p.MountMetadata
	if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &md); e != 0 {
		return e
	}
	parent, e := n.parentMetadata(ctx)
	if e != 0 {
		return e
	}
	r, e := n.v.mutate(ctx, p.MutationRequest{Operation: p.MutationTruncate, Path: n.currentPath(), ParentIdentity: parent.Identity, Expected: &md, Size: int64(size)})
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
	v        *volume
	id       string
	path     string
	parent   string
	expected p.MountMetadata
	mu       sync.Mutex
}

func (h *writeHandle) mutate(ctx context.Context, op string, offset, size int64, data []byte) (p.MutationResult, syscall.Errno) {
	h.mu.Lock()
	defer h.mu.Unlock()
	r := p.MountWriteHandleRequest{ID: uuid.NewString(), Handle: h.id, Operation: op, Offset: offset, Size: size, Data: data}
	out, e := h.v.mutation(ctx, p.OperationMountWriteHandle, r, r.ID)
	if e == syscall.ESTALE && h.v.recoverHandles {
		// ESTALE is returned before mutation admission by the authority.
		// Confirm no durable operation exists before rebinding.
		var status p.MutationResult
		if err := h.v.writer.MountWrite(ctx, h.v.workspace, p.OperationMountMutationOutcome, p.MountMutationOutcomeRequest{ID: r.ID}, &status); err != nil || status.ID != r.ID || status.State != "unknown" {
			return out, syscall.EIO
		}
		if e = h.reopen(ctx); e != 0 {
			return out, e
		}
		r.Handle = h.id
		out, e = h.v.mutation(ctx, p.OperationMountWriteHandle, r, r.ID)
	}
	if e == 0 && out.Metadata != nil {
		h.expected = *out.Metadata
	}
	return out, e
}
func (h *writeHandle) Write(ctx context.Context, data []byte, off int64) (uint32, syscall.Errno) {
	if len(data) == 0 {
		return 0, 0
	}
	r, e := h.mutate(ctx, p.MutationWrite, off, 0, data)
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
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return nil, e
		}
		if e = h.reopen(ctx); e != 0 {
			return nil, e
		}
		req.Handle = h.id
		if e = h.v.call(ctx, p.OperationMountWriteRead, req, &r); e != 0 {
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
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return e
		}
		if e = h.reopen(ctx); e != 0 {
			return e
		}
		if e = h.v.call(ctx, p.OperationMountWriteStat, p.MountHandleRequest{Handle: h.id}, &md); e != 0 {
			return e
		}
	}
	fillAttr(&out.Attr, md)
	return 0
}
func (h *writeHandle) Setattr(ctx context.Context, in *fuse.SetAttrIn, out *fuse.AttrOut) syscall.Errno {
	size, ok := in.GetSize()
	if !ok || size > uint64(p.MaxMutationFileSize) || in.Valid&uint32(fuse.FATTR_MODE|fuse.FATTR_UID|fuse.FATTR_GID|fuse.FATTR_ATIME|fuse.FATTR_MTIME) != 0 {
		return syscall.ENOTSUP
	}
	r, e := h.mutate(ctx, p.MutationTruncate, 0, int64(size), nil)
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
	return h.v.call(ctx, p.OperationMountWriteRelease, p.MountHandleRequest{Handle: h.id}, nil)
}

// Bounded outcome recovery does not wait indefinitely for a dead connector.
// Even a confirmed result never makes a stale file descriptor usable again.
func (v *volume) resolveMutation(ctx context.Context, id string) (p.MutationResult, bool) {
	recovery, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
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
