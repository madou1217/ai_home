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
	mutationMu            sync.RWMutex
	gateMu                sync.Mutex                       // guards writeBlocked*, unresolvedMutationIDs, witnesses, openWriters
	appendWitnesses       map[*writeHandle]p.MountMetadata // protected by mutationMu (exclusive) / gateMu
	writeWitnesses        map[*writeHandle]p.MountMetadata // protected by gateMu
	openWriters           map[string]map[*writeHandle]struct{}
	writeBlocked          bool
	writeBlockedPermanent bool     // permanent poison cannot auto-recover
	unresolvedMutationIDs []string // timed-out IDs checked before clearing writeBlocked
	recoverHandles        bool
	rootIdentity          string
	writeFeatures         map[string]bool
	allowStagedReplace    bool
	allowNativeACLInherit bool
	metaCache             *watchMetaCache
	releasePool           *releasePool
	raBytes               atomic.Int64
	dataEpoch             atomic.Uint64
}

func (v *volume) currentDataEpoch(rawPath string) uint64 {
	if v == nil {
		return 0
	}
	if v.metaCache != nil {
		return v.metaCache.PathEpoch(rawPath)
	}
	return v.dataEpoch.Load()
}

func (v *volume) bumpDataEpoch(rawPath string) {
	if v == nil {
		return
	}
	if v.metaCache != nil {
		v.metaCache.BumpPathEpoch(rawPath)
		return
	}
	v.dataEpoch.Add(1)
}

func (v *volume) drainReleases() {
	if v == nil || v.releasePool == nil {
		return
	}
	v.releasePool.Drain()
}

func (v *volume) dropReadCacheHandle(handleID string) {
	if v == nil || handleID == "" {
		return
	}
	if lc, ok := v.client.(*leasedClient); ok && lc.cache != nil {
		lc.cache.dropHandle(handleID)
	}
}

// fuseRPCContext shields in-flight RemoteFS RPCs from Linux FUSE_INTERRUPT
// cancellations caused by Go's 10ms SIGURG async preemption in client binaries
// (e.g. aih bench fs, go build, agent harnesses). Aborting an HTTP RPC mid-call
// would otherwise turn close()/fsync() into unrecoverable EINTR or falsely
// poison the mutation write gate. Unmount and lease shutdown still cancel all
// active RPCs immediately via leasedClient.lifetime.
func fuseRPCContext(ctx context.Context) (context.Context, context.CancelFunc) {
	if ctx == nil {
		return context.WithTimeout(context.Background(), 35*time.Second)
	}
	if _, isFUSE := ctx.(*fuse.Context); isFUSE {
		return context.WithTimeout(context.WithoutCancel(ctx), 35*time.Second)
	}
	return ctx, func() {}
}

func (v *volume) call(ctx context.Context, op string, in, out any) syscall.Errno {
	rpcCtx, cancel := fuseRPCContext(ctx)
	defer cancel()
	var err error
	if p.IsMountWriteOperation(op) {
		if v.writer == nil {
			return syscall.EROFS
		}
		err = v.writer.MountWrite(rpcCtx, v.workspace, op, in, out)
	} else {
		err = v.client.MountRead(rpcCtx, v.workspace, op, in, out)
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
func (n *node) parentIdentity() string {
	if n.IsRoot() {
		return ""
	}
	_, parent := n.Parent()
	if parent != nil {
		if dir, ok := parent.Operations().(*node); ok {
			return dir.identity
		}
	}
	return ""
}

func (n *node) storeWriteVersion(m p.MountMetadata) {
	if n.v.writer != nil && m.Kind == "file" && m.Identity != "" && m.Identity == n.identity {
		version := m.Version()
		n.writeVersion.Store(&version)
	}
}

func (n *node) Lookup(ctx context.Context, name string, out *fuse.EntryOut) (*fs.Inode, syscall.Errno) {
	if name == "" || name == "." || name == ".." || path.Base(name) != name {
		return nil, syscall.EINVAL
	}
	childPath := path.Join(n.currentPath(), name)
	n.v.flushOpenWritersForPath(ctx, childPath)
	var m p.MountMetadata
	cached := false
	if n.v.metaCache != nil {
		if hit, neg, ok := n.v.metaCache.Get(childPath, n.identity, ""); ok {
			if neg {
				return nil, syscall.ENOENT
			}
			m = hit
			cached = true
		}
	}
	if !cached {
		if e := n.v.call(ctx, p.OperationMountLookup, p.MountPathRequest{Path: childPath, ParentIdentity: n.identity}, &m); e != 0 {
			if e == syscall.ENOENT && n.v.metaCache != nil {
				n.v.metaCache.PutNegative(childPath, n.identity)
			}
			return nil, e
		}
		if n.v.metaCache != nil {
			n.v.metaCache.Put(childPath, n.identity, m)
		}
	}
	mode := kindMode(m.Kind)
	if mode == 0 || m.Identity == "" {
		return nil, syscall.ENOTSUP
	}
	fillAttr(&out.Attr, m)
	// Stable for repeated lookup of the same path and authority identity.
	// Different hardlink paths intentionally remain distinct in this phase.
	childNode := &node{v: n.v, path: childPath, identity: m.Identity}
	childNode.storeWriteVersion(m)
	child := n.NewInode(ctx, childNode, stableAttr(childPath, m.Identity, mode))
	if existing, ok := child.Operations().(*node); ok && existing != childNode {
		existing.storeWriteVersion(m)
	}
	return child, 0
}
func (n *node) Getattr(ctx context.Context, f fs.FileHandle, out *fuse.AttrOut) syscall.Errno {
	if h, ok := f.(*writeHandle); ok {
		return h.Getattr(ctx, out)
	}
	if h, ok := f.(*handle); ok {
		return h.Getattr(ctx, out)
	}
	curPath := n.currentPath()
	n.v.flushOpenWritersForPath(ctx, curPath)
	parentID := n.parentIdentity()
	var m p.MountMetadata
	cached := false
	if n.v.metaCache != nil {
		if hit, neg, ok := n.v.metaCache.Get(curPath, parentID, n.identity); ok && !neg {
			m = hit
			cached = true
		}
	}
	if !cached {
		if e := n.v.call(ctx, p.OperationMountLookup, n.request(), &m); e != 0 {
			if (e == syscall.ENOENT || e == syscall.ESTALE) && n.v.metaCache != nil {
				n.v.metaCache.InvalidatePath(curPath, false)
			}
			return e
		}
		if n.v.metaCache != nil {
			n.v.metaCache.Put(curPath, parentID, m)
		}
	}
	n.storeWriteVersion(m)
	fillAttr(&out.Attr, m)
	return 0
}
func (n *node) Readdir(ctx context.Context) (fs.DirStream, syscall.Errno) {
	dirPath := n.currentPath()
	if n.v.metaCache != nil {
		if cached, ok := n.v.metaCache.GetDir(dirPath, n.identity); ok {
			return fs.NewListDirStream(cached), 0
		}
	}
	includeMeta := n.v.metaCache != nil && n.v.metaCache.Online()
	req := p.MountListRequest{IncludeMetadata: includeMeta, MountPathRequest: n.request()}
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
			if includeMeta && entry.Metadata != nil && n.v.metaCache != nil {
				n.v.metaCache.Put(path.Join(dirPath, entry.Name), n.identity, *entry.Metadata)
			}
			entries = append(entries, fuse.DirEntry{Name: entry.Name, Mode: kindMode(entry.Kind)})
		}
		if r.EOF {
			break
		}
		req.Offset, req.Revision = r.Next, r.Revision
	}
	if n.v.metaCache != nil {
		n.v.metaCache.PutDir(dirPath, n.identity, entries)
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
	curPath := n.currentPath()
	n.v.flushOpenWritersForPath(ctx, curPath)
	if n.v.writer != nil && (flags&uint32(syscall.O_ACCMODE) != uint32(syscall.O_RDONLY) || flags&uint32(syscall.O_TRUNC) != 0) {
		return n.openWriter(ctx, flags)
	}
	if flags&uint32(syscall.O_ACCMODE) != uint32(syscall.O_RDONLY) || flags&uint32(syscall.O_TRUNC|syscall.O_CREAT|syscall.O_APPEND) != 0 {
		return nil, 0, syscall.EROFS
	}
	if n.v.metaCache != nil {
		if data, md, epoch, ok := n.v.metaCache.GetSmallContent(curPath, n.identity); ok {
			return &handle{
				v:           n.v,
				path:        curPath,
				expected:    md.Version(),
				inlineData:  data,
				inlineEOF:   true,
				inlineEpoch: epoch,
				cachedMeta:  md,
				cachedOnly:  true,
			}, fuse.FOPEN_DIRECT_IO, 0
		}
	}
	openReq := n.request()
	openReq.InlineReadBytes = p.MountInlineReadMaxBytes
	var r p.MountOpenResult
	if e := n.v.call(ctx, p.OperationMountOpen, openReq, &r); e != 0 {
		if (e == syscall.ESTALE || e == syscall.ENOENT) && n.v.metaCache != nil {
			n.v.metaCache.InvalidatePath(curPath, false)
		}
		return nil, 0, e
	}
	if r.Handle == "" || r.Metadata.Identity != n.identity {
		if r.Handle != "" {
			_ = n.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: r.Handle}, nil)
		}
		if n.v.metaCache != nil {
			n.v.metaCache.InvalidatePath(curPath, false)
		}
		return nil, 0, syscall.ESTALE
	}
	if lc, ok := n.v.client.(*leasedClient); ok && lc.cache != nil {
		lc.cache.BindHandlePath(r.Handle, curPath)
	}
	if n.v.metaCache != nil {
		n.v.metaCache.Put(curPath, n.parentIdentity(), r.Metadata)
		if r.InlineEOF {
			n.v.metaCache.PutSmallContent(curPath, r.Metadata, r.InlineData)
		}
	}
	h := &handle{
		v:          n.v,
		id:         r.Handle,
		path:       curPath,
		expected:   r.Metadata.Version(),
		cachedMeta: r.Metadata,
	}
	if r.InlineEOF {
		h.inlineData = r.InlineData
		h.inlineEOF = true
		h.inlineEpoch = n.v.currentDataEpoch(curPath)
	} else {
		h.inlineEpoch = n.v.currentDataEpoch(curPath)
		h.ra = newHandleReadAhead(n.v.currentDataEpoch(curPath))
	}
	return h, fuse.FOPEN_DIRECT_IO, 0
}

type handle struct {
	v           *volume
	id          string
	path        string
	expected    p.MountMetadata
	inlineData  []byte
	inlineEOF   bool
	inlineEpoch uint64
	cachedMeta  p.MountMetadata
	cachedOnly  bool
	ra          *handleReadAhead
	mu          sync.Mutex
}

func (h *handle) materializeLocked(ctx context.Context) syscall.Errno {
	if !h.cachedOnly && h.id != "" {
		return 0
	}
	var r p.MountOpenResult
	if e := h.v.call(ctx, p.OperationMountOpen, p.MountPathRequest{Path: h.path, Identity: h.expected.Identity}, &r); e != 0 {
		return e
	}
	if r.Handle == "" || r.Metadata.Identity != h.expected.Identity {
		if r.Handle != "" {
			_ = h.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: r.Handle}, nil)
		}
		return syscall.ESTALE
	}
	if lc, ok := h.v.client.(*leasedClient); ok && lc.cache != nil {
		lc.cache.BindHandlePath(r.Handle, h.path)
	}
	h.id = r.Handle
	h.expected = r.Metadata.Version()
	h.cachedMeta = r.Metadata
	h.cachedOnly = false
	h.inlineData = nil
	h.inlineEOF = false
	h.inlineEpoch = h.v.currentDataEpoch(h.path)
	if h.ra == nil {
		h.ra = newHandleReadAhead(h.v.currentDataEpoch(h.path))
	}
	return 0
}

func (h *handle) Read(ctx context.Context, dest []byte, off int64) (fuse.ReadResult, syscall.Errno) {
	if len(dest) == 0 {
		return fuse.ReadResultData(nil), 0
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.inlineEOF && h.inlineEpoch == h.v.currentDataEpoch(h.path) {
		if off < 0 {
			return nil, syscall.EINVAL
		}
		if off >= int64(len(h.inlineData)) {
			return fuse.ReadResultData(nil), 0
		}
		end := min(int64(len(h.inlineData)), off+int64(len(dest)))
		return fuse.ReadResultData(h.inlineData[off:end]), 0
	}
	if h.cachedOnly {
		if e := h.materializeLocked(ctx); e != 0 {
			return nil, e
		}
	}
	if h.ra != nil {
		data, _, e := h.readPipelined(ctx, len(dest), off)
		if e == 0 {
			return fuse.ReadResultData(data), 0
		}
		if e != syscall.ESTALE || !h.v.recoverHandles {
			return nil, e
		}
		h.ra.reset(h.v, h.v.currentDataEpoch(h.path))
		if e = h.reopen(ctx); e != 0 {
			return nil, e
		}
		data, _, e = h.readPipelined(ctx, len(dest), off)
		if e != 0 {
			return nil, e
		}
		return fuse.ReadResultData(data), 0
	}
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
	if h.cachedMeta.Identity != "" && (h.cachedOnly || h.inlineEOF || h.v.metaCache.Online()) && h.inlineEpoch == h.v.currentDataEpoch(h.path) {
		fillAttr(&out.Attr, h.cachedMeta)
		return 0
	}
	if h.cachedOnly {
		if e := h.materializeLocked(ctx); e != 0 {
			return e
		}
	}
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
	if h.ra != nil {
		h.ra.close(h.v)
	}
	id := h.id
	cachedOnly := h.cachedOnly
	h.id = ""
	h.mu.Unlock()
	if cachedOnly || id == "" {
		return 0
	}
	h.v.dropReadCacheHandle(id)
	if h.v.releasePool != nil {
		return h.v.releasePool.Enqueue(ctx, id)
	}
	return h.v.call(ctx, p.OperationMountRelease, p.MountHandleRequest{Handle: id}, nil)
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
	server, v, err := mountVolume(ctx, client, writer, workspace, mountpoint, watch, recoverHandles, allowExec)
	if err != nil {
		return nil, err
	}
	go func() {
		server.Wait()
		v.drainReleases()
	}()
	return server, nil
}

func mountVolume(ctx context.Context, client Client, writer WriteClient, workspace, mountpoint string, watch *WatchStatus, recoverHandles, allowExec bool) (*fuse.Server, *volume, error) {
	if client == nil || workspace == "" || mountpoint == "" {
		return nil, nil, errors.New("client, workspace and mountpoint required")
	}
	info, err := os.Lstat(mountpoint)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() {
		return nil, nil, errors.New("mountpoint must be an existing directory")
	}
	entries, err := os.ReadDir(mountpoint)
	if err != nil {
		return nil, nil, err
	}
	if len(entries) != 0 {
		return nil, nil, errors.New("mountpoint must be empty")
	}
	v := &volume{client: client, workspace: workspace, writer: writer, recoverHandles: recoverHandles, allowStagedReplace: stagedReplacementAllowed(ctx), allowNativeACLInherit: nativeACLInheritanceAllowed(ctx)}
	var m p.MountMetadata
	if err := client.MountRead(ctx, workspace, p.OperationMountLookup, p.MountPathRequest{Path: "."}, &m); err != nil {
		return nil, nil, fmt.Errorf("remote filesystem preflight: %w", err)
	}
	if m.Kind != "directory" || m.Identity == "" {
		return nil, nil, errors.New("invalid remote root metadata")
	}
	v.rootIdentity = m.Identity
	if writer != nil {
		var status p.MountWriteStatus
		if err := writer.MountWrite(ctx, workspace, p.OperationMountWriteStatus, struct{}{}, &status); err != nil {
			return nil, nil, err
		}
		if !status.Ready {
			return nil, nil, errors.New("write plane not ready")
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
			return nil, nil, err
		}
		if p.ValidateMountWatchResult(p.MountWatchRequest{}, cursor) != nil || !cursor.Reset {
			return nil, nil, errors.New("invalid initial watch cursor")
		}
		v.metaCache = newWatchMetaCache(isCaseInsensitiveWatchSource(cursor.Source))
		v.metaCache.Put(".", "", m)
	}
	v.releasePool = newReleasePool(v, 4, 64)
	// Keep O_TRUNC inside Open on the same remote descriptor. Without this
	// negotiated flag Linux may issue a separate pathname SETATTR after OPEN,
	// invalidating that descriptor's expected version before the first write.
	var extra uint64
	if writer != nil {
		extra = fuse.CAP_ATOMIC_O_TRUNC
	}
	server, err := fs.Mount(mountpoint, root, &fs.Options{
		MountOptions: fuse.MountOptions{Options: options, FsName: "aih:" + workspace, Name: "aih-remotefs", MaxWrite: p.RemoteFSMaxRead, MaxBackground: 64, DisableXAttrs: true, DisableReadDirPlus: true, DisableSplice: true, ExtraCapabilities: extra},
		EntryTimeout: &zero, AttrTimeout: &zero, NegativeTimeout: &zero, NullPermissions: true,
	})
	if err != nil {
		v.drainReleases()
		return nil, nil, err
	}
	if watch != nil {
		watchCtx, cancel := context.WithCancel(ctx)
		go func() { server.Wait(); cancel() }()
		go root.watchLoop(watchCtx, cursor, watch)
	}
	return server, v, nil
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
