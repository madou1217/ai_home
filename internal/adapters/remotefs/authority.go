//go:build !windows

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
	"sort"
	"sync"

	"github.com/google/uuid"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
)

// Authority pins the enrolled directory and owns session-local open descriptors.
// A connector disconnect closes every handle; reconnect never silently reopens
// a path for an old handle. No content is persisted on the agent host.
type Authority struct {
	mu       sync.RWMutex
	root     *os.Root
	rootInfo os.FileInfo
	handles  map[string]*os.File
}

func NewAuthority(rootPath string) (*Authority, error) {
	if !MountSupported() {
		return nil, errors.New("mount authority not supported on this platform")
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		return nil, err
	}
	info, err := root.Stat(".")
	if err != nil || fileIdentity(info) == "" {
		root.Close()
		if err != nil {
			return nil, err
		}
		return nil, errors.New("filesystem identity unavailable")
	}
	return &Authority{root: root, rootInfo: info, handles: make(map[string]*os.File)}, nil
}

// NewAuthorityWithState is equivalent to NewAuthority on Unix; the state
// argument is used by the Windows authority to validate internal retained links.
func NewAuthorityWithState(rootPath, stateDir string) (*Authority, error) {
	return NewAuthority(rootPath)
}

func (a *Authority) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.root == nil {
		return
	}
	for _, file := range a.handles {
		file.Close()
	}
	a.handles = nil
	a.root.Close()
	a.root = nil
}

func (a *Authority) validateRoot(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if a.root == nil {
		return stale()
	}
	info, err := os.Stat(a.root.Name())
	if err != nil || !os.SameFile(info, a.rootInfo) {
		return stale()
	}
	return nil
}
func (a *Authority) lookup(req p.MountPathRequest) (os.FileInfo, error) {
	if !validPath(req.Path) {
		return nil, fs.ErrInvalid
	}
	var info os.FileInfo
	var err error
	if req.ParentIdentity != "" && req.Path != "." {
		parent, openErr := a.root.OpenRoot(path.Dir(req.Path))
		if openErr != nil {
			return nil, openErr
		}
		defer parent.Close()
		parentInfo, statErr := parent.Stat(".")
		if statErr != nil {
			return nil, statErr
		}
		if fileIdentity(parentInfo) != req.ParentIdentity {
			return nil, stale()
		}
		info, err = parent.Lstat(path.Base(req.Path))
	} else {
		info, err = a.root.Lstat(req.Path)
	}
	if err != nil {
		return nil, err
	}
	if req.Identity != "" && req.Identity != fileIdentity(info) {
		return nil, stale()
	}
	return info, nil
}
func (a *Authority) open(req p.MountPathRequest) (p.MountOpenResult, error) {
	var result p.MountOpenResult
	if len(a.handles) >= maxMountHandles {
		return result, p.NewProtocolError(p.CodeMountLimit, "too many open remote descriptors")
	}
	info, err := a.lookup(req)
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, p.NewProtocolError(p.CodeNotAFile, "not a regular file")
	}
	f, err := openRegular(a.root, req.Path)
	if err != nil {
		return result, err
	}
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(info, actual) {
		f.Close()
		if err != nil {
			return result, err
		}
		return result, stale()
	}
	var inlineData []byte
	var inlineEOF bool
	if req.InlineReadBytes > 0 && actual.Size() >= 0 && actual.Size() <= int64(min(req.InlineReadBytes, p.MountInlineReadMaxBytes)) {
		if actual.Size() == 0 {
			inlineEOF = true
		} else {
			buf := make([]byte, actual.Size())
			n, rErr := f.ReadAt(buf, 0)
			if rErr == nil || errors.Is(rErr, io.EOF) {
				after, sErr := f.Stat()
				if sErr == nil && os.SameFile(actual, after) && mountMetadata(actual) == mountMetadata(after) && int64(n) == after.Size() {
					inlineData = buf[:n]
					inlineEOF = true
				}
			}
		}
	}
	id := uuid.NewString()
	a.handles[id] = f
	return p.MountOpenResult{Handle: id, Metadata: mountAttributes(actual), InlineData: inlineData, InlineEOF: inlineEOF}, nil
}

func (a *Authority) list(ctx context.Context, req p.MountListRequest) (p.MountListResult, error) {
	var result p.MountListResult
	if req.Offset < 0 || req.Offset > p.RemoteFSMaxEntries || (req.Offset > 0 && req.Revision == "") {
		return result, fs.ErrInvalid
	}
	info, err := a.lookup(req.MountPathRequest)
	if err != nil {
		return result, err
	}
	if !info.IsDir() {
		return result, p.NewProtocolError(p.CodeNotADirectory, "not a directory")
	}
	dir, err := openRegular(a.root, req.Path)
	if err != nil {
		return result, err
	}
	defer dir.Close()
	before, err := dir.Stat()
	if err != nil {
		return result, err
	}
	if !os.SameFile(info, before) || !before.IsDir() {
		return result, stale()
	}
	entries, err := dir.ReadDir(p.RemoteFSMaxEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return result, err
	}
	if len(entries) > p.RemoteFSMaxEntries {
		return result, p.NewProtocolError(p.CodeMountLimit, "directory exceeds mount listing limit")
	}
	if err := ctx.Err(); err != nil {
		return result, err
	}
	after, err := dir.Stat()
	if err != nil {
		return result, err
	}
	if mountMetadata(before) != mountMetadata(after) {
		return result, p.NewProtocolError(p.CodeVersionConflict, "directory changed during enumeration")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	all := make([]p.MountDirEntry, 0, len(entries))
	hash := sha256.New()
	for _, e := range entries {
		if !validPath(e.Name()) || e.Name() == "." {
			return result, p.NewProtocolError(p.CodeInvalidPath, "unsupported filename in directory")
		}
		kind := "other"
		switch {
		case e.IsDir():
			kind = "directory"
		case e.Type().IsRegular():
			kind = "file"
		case e.Type()&os.ModeSymlink != 0:
			kind = "symlink"
		}
		all = append(all, p.MountDirEntry{Name: e.Name(), Kind: kind})
		io.WriteString(hash, e.Name())
		hash.Write([]byte{0})
		io.WriteString(hash, kind)
		hash.Write([]byte{0})
	}
	revision := hex.EncodeToString(hash.Sum(nil))
	if req.Revision != "" && req.Revision != revision {
		return result, p.NewProtocolError(p.CodeVersionConflict, "directory changed between pages")
	}
	if req.Offset > len(all) {
		return result, fs.ErrInvalid
	}
	end := min(req.Offset+p.RemoteFSPageSize, len(all))
	if req.IncludeMetadata {
		for i := req.Offset; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return result, err
			}
			entry := &all[i]
			// Resolve through the pinned root; never follow a final symlink.
			child, err := a.lookup(p.MountPathRequest{Path: path.Join(req.Path, entry.Name), ParentIdentity: fileIdentity(before)})
			if err != nil {
				return result, err
			}
			md := mountAttributes(child)
			if md.Kind != entry.Kind {
				return result, p.NewProtocolError(p.CodeVersionConflict, "directory entry changed during metadata enumeration")
			}
			entry.Metadata = &md
		}
		latest, err := dir.Stat()
		if err != nil || mountMetadata(latest) != mountMetadata(before) {
			return result, p.NewProtocolError(p.CodeVersionConflict, "directory changed during metadata enumeration")
		}
	}
	return p.MountListResult{Entries: all[req.Offset:end], Next: end, EOF: end == len(all), Revision: revision}, nil
}
func (a *Authority) readlink(req p.MountPathRequest) (string, error) {
	info, err := a.lookup(req)
	if err != nil {
		return "", err
	}
	if info.Mode()&os.ModeSymlink == 0 {
		return "", fs.ErrInvalid
	}
	target, err := a.root.Readlink(req.Path)
	if err != nil {
		return "", err
	}
	if !p.SafeRelativeLinkTarget(req.Path, target) {
		return "", p.NewProtocolError(p.CodePathOutsideWorkspace, "unsafe symlink target")
	}
	after, err := a.root.Lstat(req.Path)
	if err != nil {
		return "", err
	}
	if !os.SameFile(info, after) || metadata(info) != metadata(after) {
		return "", stale()
	}
	return target, nil
}

// Execute serializes handle creation/removal and shutdown, while allowing reads
// on independent descriptors in parallel. The root identity is verified on
// every operation, including requests arriving after a local root replacement.
func (a *Authority) Execute(ctx context.Context, op string, raw json.RawMessage) (any, error) {
	if op == p.OperationMountOpen || op == p.OperationMountRelease {
		a.mu.Lock()
		defer a.mu.Unlock()
	} else {
		a.mu.RLock()
		defer a.mu.RUnlock()
	}
	if err := a.validateRoot(ctx); err != nil {
		return nil, err
	}
	switch op {
	case p.OperationMountLookup:
		var req p.MountPathRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		info, err := a.lookup(req)
		if err != nil {
			return nil, err
		}
		return mountAttributes(info), nil
	case p.OperationMountList:
		var req p.MountListRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return a.list(ctx, req)
	case p.OperationMountReadlink:
		var req p.MountPathRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return a.readlink(req)
	case p.OperationMountOpen:
		var req p.MountPathRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return a.open(req)
	case p.OperationMountFstat, p.OperationMountRelease:
		var req p.MountHandleRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		f := a.handles[req.Handle]
		if f == nil {
			return nil, stale()
		}
		if op == p.OperationMountRelease {
			delete(a.handles, req.Handle)
			return struct{}{}, f.Close()
		}
		info, err := f.Stat()
		if err != nil {
			return nil, err
		}
		return mountAttributes(info), nil
	case p.OperationMountRead:
		var req p.MountReadRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		if req.Offset < 0 || req.Length <= 0 || req.Length > p.RemoteFSMaxRead {
			return nil, fs.ErrInvalid
		}
		f := a.handles[req.Handle]
		if f == nil {
			return nil, stale()
		}
		before, err := f.Stat()
		if err != nil {
			return nil, err
		}
		buf := make([]byte, req.Length)
		n, err := f.ReadAt(buf, req.Offset)
		if err != nil && !errors.Is(err, io.EOF) {
			return nil, err
		}
		after, err := f.Stat()
		if err != nil {
			return nil, err
		}
		if mountMetadata(before) != mountMetadata(after) {
			return nil, p.NewProtocolError(p.CodeVersionConflict, "file changed during read")
		}
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return p.RemoteFSReadResult{Data: buf[:n], EOF: n < req.Length || req.Offset >= after.Size() || int64(n) >= after.Size()-req.Offset, Metadata: metadata(after)}, nil
	default:
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "unsupported mount operation")
	}
}

// ReleaseOwnedHandle is for the connector's authenticated mount lease
// reaper. It closes only an exact tracked descriptor, even if the root
// has gone stale; no pathname is reopened or mutated during cleanup.
func (a *Authority) ReleaseOwnedHandle(id string) error {
	a.mu.Lock()
	defer a.mu.Unlock()
	f := a.handles[id]
	if f == nil {
		return nil
	}
	delete(a.handles, id)
	return f.Close()
}
