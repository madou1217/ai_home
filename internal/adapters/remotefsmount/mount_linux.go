//go:build linux

// Package remotefsmount exposes an authority-backed, read-only Linux FUSE
// mount. It deliberately avoids content caching until change invalidation exists.
package remotefsmount

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"errors"
	"fmt"
	"os"
	"path"
	"sync"
	"sync/atomic"
	"syscall"
	"time"

	"github.com/hanwen/go-fuse/v2/fs"
	"github.com/hanwen/go-fuse/v2/fuse"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

type Client interface {
	MountRead(context.Context, string, string, any, any) error
}

type volume struct {
	client                Client
	workspace             string
	writer                WriteClient
	mutationMu            sync.Mutex
	appendWitnesses       map[*writeHandle]p.MountMetadata // protected by mutationMu; live local handles only
	writeWitnesses        map[*writeHandle]p.MountMetadata // protected by mutationMu; live local handles for reconnect witness
	writeBlocked          bool
	writeBlockedPermanent bool     // protected by mutationMu; permanent poison cannot auto-recover
	unresolvedMutationIDs []string // protected by mutationMu; timed-out IDs checked before clearing writeBlocked
	recoverHandles        bool
	rootIdentity          string
	writeFeatures         map[string]bool
	allowStagedReplace    bool
	allowNativeACLInherit bool
}

func (v *volume) call(ctx context.Context, op string, in, out any) syscall.Errno {
	var err error
	if p.IsMountWriteOperation(op) {
		if v.writer == nil {
			return syscall.EROFS
		}
		err = v.writer.MountWrite(ctx, v.workspace, op, in, out)
	} else {
		err = v.client.MountRead(ctx, v.workspace, op, in, out)
	}
	return errnoFor(err)
}

func errnoFor(err error) syscall.Errno {
	if err == nil {
		return 0
	}
	if errors.Is(err, context.Canceled) {
		return syscall.EINTR
	}
	if errors.Is(err, context.DeadlineExceeded) {
		return syscall.ETIMEDOUT
	}
	var remote *p.ProtocolError
	if errors.As(err, &remote) {
		switch remote.Code {
		case p.CodePathNotFound:
			return syscall.ENOENT
		case p.CodePermissionDenied, p.CodeCapabilityNotAllowed, p.CodePathOutsideWorkspace, p.CodeWorkspaceRevoked:
			return syscall.EACCES
		case p.CodeNotADirectory:
			return syscall.ENOTDIR
		case p.CodeNotAFile, p.CodeInvalidPath, p.CodeInvalidPayload:
			return syscall.EINVAL
		case p.CodeUnsupportedOperation:
			return syscall.ENOTSUP
		case p.CodeMutationUnresolved:
			return syscall.EIO
		case p.CodeStaleHandle, p.CodeMountLeaseExpired:
			return syscall.ESTALE
		case p.CodeVersionConflict:
			return syscall.EAGAIN
		case p.CodeMountLimit:
			return syscall.EMFILE
		case p.CodeRequestTimeout:
			return syscall.ETIMEDOUT
		case p.CodeMountNotDispatched, p.CodeWorkspaceOffline, p.CodeConnectorDisconnected:
			return syscall.ENOTCONN
		}
	}
	return syscall.EIO
}

func stableAttr(path, identity string, mode uint32) fs.StableAttr {
	sum := sha256.Sum256([]byte(path + "\x00" + identity))
	ino := binary.BigEndian.Uint64(sum[:8]) & ((1 << 63) - 1)
	if ino < 2 {
		ino += 2
	}
	return fs.StableAttr{Mode: mode, Ino: ino, Gen: binary.BigEndian.Uint64(sum[8:16])}
}

func kindMode(kind string) uint32 {
	switch kind {
	case "directory":
		return syscall.S_IFDIR
	case "file":
		return syscall.S_IFREG
	case "symlink":
		return syscall.S_IFLNK
	default:
		return 0
	}
}
func fillAttr(out *fuse.Attr, m p.MountMetadata) {
	out.Mode = kindMode(m.Kind) | m.Mode&0777
	if m.Size >= 0 {
		out.Size = uint64(m.Size)
	}
	out.Atime = uint64(max(0, m.AccessedNS/int64(time.Second)))
	out.Atimensec = uint32(max(0, m.AccessedNS%int64(time.Second)))
	out.Mtime = uint64(max(0, m.ModifiedNS/int64(time.Second)))
	out.Mtimensec = uint32(max(0, m.ModifiedNS%int64(time.Second)))
	out.Ctime = out.Mtime
	out.Ctimensec = out.Mtimensec
	if m.ChangedNS != 0 {
		out.Ctime = uint64(max(0, m.ChangedNS/int64(time.Second)))
		out.Ctimensec = uint32(max(0, m.ChangedNS%int64(time.Second)))
	}
	out.Nlink = 1
	if m.Kind == "directory" {
		out.Nlink = 2
	}
	out.Owner.Uid = uint32(os.Getuid())
	out.Owner.Gid = uint32(os.Getgid())
}

type node struct {
	fs.Inode
	v        *volume
	path     string
	identity string
	// A fresh stat can supply a precondition for an authority-checked writable open.
	// Lookup, Getattr and reads never serve this value.
	writeVersion atomic.Pointer[p.MountMetadata]
}

func (n *node) request() p.MountPathRequest {
	return p.MountPathRequest{Path: n.currentPath(), Identity: n.identity}
}
func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if name == "" || name == "." || name == ".." || path.Base(name) != name {
		return nil, syscall.EINVAL
	}
	childPath := path.Join(n.currentPath(), name)
	var m p.MountMetadata
	if e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: childPath, ParentIdentity: n.identity}, &m); e != 0 {
		return nil, e
	}
	mode := kindMode(m.Kind)
	if mode == 0 || m.Identity == "" {
		return nil, syscall.ENOTSUP
	}
	fillAttr(&out.Attr, m)
	// Stable for repeated lookup of the same path and authority identity.
	// Different hardlink paths intentionally remain distinct in this phase.
	child := n.NewInode(ctx, &node{v: n.v, path: childPath, identity: m.Identity}, stableAttr(childPath, m.Identity, mode))
	return child, 0
}
func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*writeHandle); ok {
		return h.Getattr(ctx, out)
	}
	if h, ok := f.(*handle); ok {
		return h.Getattr(ctx, out)
	}
	var m p.MountMetadata
	if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &m); e != 0 {
		return e
	}
	if n.v.writer != nil && m.Kind == "file" && m.Identity == n.identity {
		version := m.Version()
		n.writeVersion.Store(&version)
	}
	fillAttr(&out.Attr, m)
	return 0
}
func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	req := p.MountListRequest{MountPathRequest: n.request()}
	entries := make([]fuse.DirEntry, 0)
	for {
		var r p.MountListResult
		if e := n.v.call(ctx, p.OperationMountList, req, &r); e != 0 {
			return nil, e
		}
		if r.Revision == "" || (req.Revision != "" && req.Revision != r.Revision) || r.Next != req.Offset+len(r.Entries) || r.Next > p.RemoteFSMaxEntries || (!r.EOF && r.Next <= req.Offset) {
			return nil, syscall.EIO
		}
		for _, entry := range r.Entries {
			if entry.Name == "" || entry.Name == "." || entry.Name == ".." || path.Base(entry.Name) != entry.Name {
				return nil, syscall.EIO
			}
			entries = append(entries, fuse.DirEntry{Name: entry.Name, Mode: kindMode(entry.Kind)})
		}
		if r.EOF {
			break
		}
		req.Offset, req.Revision = r.Next, r.Revision
	}
	return fs.NewListDirStream(entries), 0
}
func (n *node) Readlink(ctx context.Context) ([]byte, syscall.Errno) {
	var target string
	if e := n.v.call(ctx, p.OperationMountReadlink, n.request(), &target); e != 0 {
		return nil, e
	}
	return []byte(target), 0
}
func (n *node) Open(ctx context.Context, flags uint32) (fs.FileHandle, uint32, syscall.Errno) {
	if n.v.writer != nil && (flags&uint32(syscall.O_ACCMODE) != uint32(syscall.O_RDONLY) || flags&uint32(syscall.O_TRUNC) != 0) {
		return n.openWriter(ctx, flags)
	}
	if flags&uint32(syscall.O_ACCMODE) != uint32(syscall.O_RDONLY) || flags&uint32(syscall.O_TRUNC|syscall.O_CREAT|syscall.O_APPEND) != 0 {
		return nil, 0, syscall.EROFS
	}
	var r p.MountOpenResult
	if e := n.v.call(ctx, p.OperationMountOpen, n.request(), &r); e != 0 {
		return nil, 0, e
	}
	if r.Handle == "" || r.Metadata.Identity != n.identity {
		return nil, 0, syscall.ESTALE
	}
	return &handle{v: n.v, id: r.Handle, path: n.currentPath(), expected: r.Metadata.Version()}, fuse.FOPEN_DIRECT_IO, 0
}

type handle struct {
	v        *volume
	id       string
	path     string
	expected p.MountMetadata
	mu       sync.Mutex
}

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if len(dest) == 0 {
		return fuse.ReadResultData(nil), 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	var r p.RemoteFSReadResult
	req := p.MountReadRequest{MountHandleRequest: p.MountHandleRequest{Handle: h.id}, Offset: off, Length: min(len(dest), p.RemoteFSMaxRead)}
	if e := h.v.call(ctx, p.OperationMountRead, req, &r); e != 0 {
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return nil, e
		}
		if e = h.reopen(ctx); e != 0 {
			return nil, e
		}
		req.Handle = h.id
		if e = h.v.call(ctx, p.OperationMountRead, req, &r); e != 0 {
			return nil, e
		}
	}
	if len(r.Data) > req.Length || (len(r.Data) < req.Length && !r.EOF) {
		return nil, syscall.EIO
	}
	return fuse.ReadResultData(r.Data), 0
}
func (h *handle) Getattr(ctx context.Context, out *fuse.AttrOut) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	var m p.MountMetadata
	if e := h.v.call(ctx, p.OperationMountFstat, p.MountHandleRequest{Handle: h.id}, &m); e != 0 {
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return e
		}
		if e = h.reopen(ctx); e != 0 {
			return e
		}
		if e = h.v.call(ctx, p.OperationMountFstat, p.MountHandleRequest{Handle: h.id}, &m); e != 0 {
			return e
		}
	}
	fillAttr(&out.Attr, m)
	return 0
}
func (h *handle) Release(ctx context.Context) syscall.Errno {
	h.mu.Lock()
	defer h.mu.Unlock()
	return h.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: h.id}, nil)
}

// Mount starts a read-only mount only after verifying the workspace capability
// with a real root lookup. The caller owns unmount and signal handling.
func Mount(ctx context.Context, client Client, workspace, mountpoint string) (*fuse.Server, error) {
	return mount(ctx, client, nil, workspace, mountpoint, nil, false, false)
}

// MountExperimentalWritable is deliberately not registered by the production
// supervisor. Both peers need an explicit experimental grant.
func MountExperimentalWritable(ctx context.Context, client WriteClient, workspace, mountpoint string) (*fuse.Server, error) {
	if client == nil {
		return nil, errors.New("write client required")
	}
	var status struct {
		Ready bool `json:"ready"`
	}
	if err := client.MountWrite(ctx, workspace, p.OperationMountWriteStatus, struct{}{}, &status); err != nil {
		return nil, err
	}
	if !status.Ready {
		return nil, errors.New("experimental write plane not ready")
	}
	return mount(ctx, client, client, workspace, mountpoint, nil, false, false)
}
func mount(ctx context.Context, client Client, writer WriteClient, workspace, mountpoint string, watch *WatchStatus, recoverHandles, allowExec bool) (*fuse.Server, error) {
	if client == nil || workspace == "" || mountpoint == "" {
		return nil, errors.New("client, workspace and mountpoint required")
	}
	info, err := os.Lstat(mountpoint)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() {
		return nil, errors.New("mountpoint must be an existing directory")
	}
	entries, err := os.ReadDir(mountpoint)
	if err != nil {
		return nil, err
	}
	if len(entries) != 0 {
		return nil, errors.New("mountpoint must be empty")
	}
	v := &volume{client: client, workspace: workspace, writer: writer, recoverHandles: recoverHandles, allowStagedReplace: stagedReplacementAllowed(ctx), allowNativeACLInherit: nativeACLInheritanceAllowed(ctx)}
	var m p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &m); err != nil {
		return nil, fmt.Errorf("remote filesystem preflight: %w", err)
	}
	if m.Kind != "directory" || m.Identity == "" {
		return nil, errors.New("invalid remote root metadata")
	}
	v.rootIdentity = m.Identity
	if writer != nil {
		var status p.MountWriteStatus
		if err := writer.MountWrite(ctx, workspace, p.OperationMountWriteStatus, struct{}{}, &status); err != nil {
			return nil, err
		}
		if !status.Ready {
			return nil, errors.New("write plane not ready")
		}
		v.writeFeatures = make(map[string]bool)
		for _, feature := range status.Features {
			v.writeFeatures[feature] = true
		}
	}
	root := &node{v: v, path: ".", identity: m.Identity}
	zero := time.Duration(0)
	options := []string{"nosuid", "nodev", "default_permissions"}
	if !allowExec {
		options = append(options, "noexec")
	}
	if writer == nil {
		options = append(options, "ro")
	}
	var cursor p.MountWatchResult
	if watch != nil {
		if err := client.MountRead(ctx, workspace, p.OperationMountWatch, p.MountWatchRequest{}, &cursor); err != nil {
			return nil, err
		}
		if p.ValidateMountWatchResult(p.MountWatchRequest{}, cursor) != nil || !cursor.Reset {
			return nil, errors.New("invalid initial watch cursor")
		}
	}
	// Keep O_TRUNC inside Open on the same remote descriptor. Without this
	// negotiated flag Linux may issue a separate pathname SETATTR after OPEN,
	// invalidating that descriptor's expected version before the first write.
	var extra uint64
	if writer != nil {
		extra = fuse.CAP_ATOMIC_O_TRUNC
	}
	server, err := fs.Mount(mountpoint, root, &fs.Options{
		MountOptions: fuse.MountOptions{Options: options, FsName: "aih:" + workspace, Name: "aih-remotefs", MaxWrite: p.RemoteFSMaxRead, DisableXAttrs: true, DisableReadDirPlus: true, DisableSplice: true, ExtraCapabilities: extra},
		EntryTimeout: &zero, AttrTimeout: &zero, NegativeTimeout: &zero, NullPermissions: true,
	})
	if err != nil {
		return nil, err
	}
	if watch != nil {
		watchCtx, cancel := context.WithCancel(ctx)
		go func() { server.Wait(); cancel() }()
		go root.watchLoop(watchCtx, cursor, watch)
	}
	return server, nil
}

// Fsync provides the directory durability barrier for the FUSE namespace.
// Every namespace mutation acknowledged by the authority has already synced
// its affected parent directory before returning; file data and inode
// metadata mutations sync their own descriptors. Revalidate the directory
// identity here so a replaced path cannot be reported as successfully synced.
func (n *node) Fsync(ctx context.Context, file fs.FileHandle, flags uint32) syscall.Errno {
	// go-fuse dispatches NodeFsyncer before FileFsyncer. Delegate regular
	// file descriptors explicitly; otherwise installing a directory fsync
	// barrier here would bypass the durable file-handle mutation path.
	if fileSync, ok := file.(fs.FileFsyncer); ok {
		return fileSync.Fsync(ctx, flags)
	}
	var metadata p.MountMetadata
	if err := n.v.call(ctx, p.OperationMountLookup, n.request(), &metadata); err != 0 {
		return err
	}
	if metadata.Identity == "" || metadata.Identity != n.identity || (metadata.Kind != "directory" && metadata.Kind != "file") {
		return syscall.ESTALE
	}
	// Namespace mutations are synchronously committed with their affected
	// parent directory by the authority. For directory FsyncDir (and a
	// read-only file handle without FileFsyncer) an identity revalidation is
	// therefore the remaining barrier.
	return 0
}
