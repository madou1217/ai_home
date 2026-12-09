//go:build windows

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
	"sort"
	"strings"
	"sync"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/remotefs/journal"
	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

type Authority struct {
	mu         sync.RWMutex
	root       *winRoot
	quarantine *winRoot
	handles    map[string]*os.File
}

func NewAuthority(rootPath string) (*Authority, error) {
	root, err := openWinRoot(rootPath)
	if err != nil {
		return nil, err
	}
	return &Authority{root: root, handles: make(map[string]*os.File)}, nil
}

// NewAuthorityWithState additionally pins the private retained namespace so
// readers can distinguish the one temporary internal hard link used by an
// atomic NTFS replacement from arbitrary hard links outside the workspace.
func NewAuthorityWithState(rootPath, stateDir string) (*Authority, error) {
	a, err := NewAuthority(rootPath)
	if err != nil || stateDir == "" {
		return a, err
	}
	fail := func(e error) (*Authority, error) { a.Close(); return nil, e }
	if !filepath.IsAbs(stateDir) {
		return fail(fs.ErrInvalid)
	}
	if err = journal.ValidatePrivateDirectory(stateDir); err != nil {
		return fail(err)
	}
	state, err := openWinRoot(stateDir)
	if err != nil {
		return fail(err)
	}
	defer state.close()
	rel, err := filepath.Rel(a.root.name, state.name)
	if err != nil {
		return fail(err)
	}
	if rel == "." || (rel != ".." && !strings.HasPrefix(rel, ".."+string(os.PathSeparator))) {
		return fail(fs.ErrPermission)
	}
	for ancestor := state.name; ; ancestor = filepath.Dir(ancestor) {
		f, openErr := winOpenAbsolute(ancestor, winAttrAccess, winShareAll)
		if openErr != nil {
			return fail(openErr)
		}
		identity, metaErr := winStateAncestorIdentity(f)
		closeErr := f.Close()
		if metaErr != nil || closeErr != nil {
			return fail(errors.Join(metaErr, closeErr))
		}
		if identity == a.root.identity {
			return fail(fs.ErrPermission)
		}
		if filepath.Dir(ancestor) == ancestor {
			break
		}
	}
	if strings.SplitN(state.identity, ":", 2)[0] != strings.SplitN(a.root.identity, ":", 2)[0] {
		return fail(errors.New("workspace journal must share the NTFS authority volume"))
	}
	qPath := filepath.Join(state.name, "namespace-retained")
	if err = os.Mkdir(qPath, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return fail(err)
	}
	if err = journal.ValidatePrivateDirectory(qPath); err != nil {
		return fail(err)
	}
	a.quarantine, err = openWinRoot(qPath)
	if err != nil {
		return fail(err)
	}
	if strings.SplitN(a.quarantine.identity, ":", 2)[0] != strings.SplitN(a.root.identity, ":", 2)[0] {
		return fail(fs.ErrPermission)
	}
	return a, nil
}

func winStateAncestorIdentity(f *os.File) (string, error) {
	// A sibling entry can change a busy ancestor's timestamps during winMeta.
	// Require a complete, consistent observation on this same open handle.
	const maxAttempts = 8
	for attempt := 1; ; attempt++ {
		md, _, err := winMeta(f)
		if err == nil || attempt == maxAttempts || p.ErrorCode(err) != p.CodeStaleHandle {
			return md.Identity, err
		}
	}
}

func (a *Authority) Close() {
	a.mu.Lock()
	defer a.mu.Unlock()
	for _, f := range a.handles {
		_ = f.Close()
	}
	a.handles = nil
	if a.quarantine != nil {
		_ = a.quarantine.close()
		a.quarantine = nil
	}
	if a.root != nil {
		_ = a.root.close()
		a.root = nil
	}
}
func (a *Authority) open(req p.MountPathRequest, access, options uint32) (*os.File, p.MountMetadata, error) {
	var md p.MountMetadata
	f, c, err := a.root.open(req.Path, access, winShareAll, options)
	if err != nil {
		return nil, md, err
	}
	defer c.close()
	fail := func(e error) (*os.File, p.MountMetadata, error) { f.Close(); return nil, md, e }
	if req.ParentIdentity != "" && req.Path != "." {
		parent, _, e := winMeta(c.parent)
		if e != nil || parent.Identity != req.ParentIdentity {
			return fail(stale())
		}
	}
	var links uint32
	md, links, err = winMeta(f)
	if err != nil {
		return fail(err)
	}
	// A hard link can alias an NTFS object outside the selected workspace.
	// Reject it for reads and metadata too, not merely for mutations.
	if md.Kind == "file" && links != 1 && !(links == 2 && winQuarantineLinkMatches(a.quarantine, md.Identity)) {
		return fail(p.NewProtocolError(p.CodePathOutsideWorkspace, "hard-linked NTFS files are outside the native authority boundary"))
	}
	if req.Identity != "" && req.Identity != md.Identity {
		return fail(stale())
	}
	if !a.root.valid() {
		return fail(stale())
	}
	return f, md, nil
}
func (a *Authority) lookup(req p.MountPathRequest) (p.MountMetadata, error) {
	f, md, err := a.open(req, winAttrAccess, 0)
	if f != nil {
		if err == nil {
			md, err = winMountAttributes(f, md)
		}
		_ = f.Close()
	}
	return md, err
}
func (a *Authority) list(ctx context.Context, req p.MountListRequest) (p.MountListResult, error) {
	var out p.MountListResult
	if req.Offset < 0 || req.Offset > p.RemoteFSMaxEntries || (req.Offset > 0 && req.Revision == "") {
		return out, fs.ErrInvalid
	}
	d, initial, e := a.open(req.MountPathRequest, winDirAccess, windows.FILE_DIRECTORY_FILE)
	if e != nil {
		return out, e
	}
	defer d.Close()
	if initial.Kind != "directory" {
		return out, p.NewProtocolError(p.CodeNotADirectory, "not a directory")
	}
	entries, e := d.ReadDir(p.RemoteFSMaxEntries + 1)
	if e != nil && !errors.Is(e, io.EOF) {
		return out, e
	}
	if len(entries) > p.RemoteFSMaxEntries {
		return out, p.NewProtocolError(p.CodeMountLimit, "directory exceeds mount listing limit")
	}
	sort.Slice(entries, func(i, j int) bool { return entries[i].Name() < entries[j].Name() })
	all := make([]p.MountDirEntry, 0, len(entries))
	hash := sha256.New()
	for _, v := range entries {
		if err := ctx.Err(); err != nil {
			return out, err
		}
		if !validPath(v.Name()) || v.Name() == "." {
			return out, p.NewProtocolError(p.CodeInvalidPath, "unsupported Windows filename")
		}
		kind := "other"
		switch {
		case v.Type()&os.ModeSymlink != 0 || v.Type()&os.ModeIrregular != 0:
			kind = "other"
		case v.IsDir():
			kind = "directory"
		case v.Type().IsRegular():
			kind = "file"
		}
		all = append(all, p.MountDirEntry{Name: v.Name(), Kind: kind})
		io.WriteString(hash, v.Name())
		hash.Write([]byte{0})
		io.WriteString(hash, kind)
		hash.Write([]byte{0})
	}
	revision := hex.EncodeToString(hash.Sum(nil))
	if req.Revision != "" && req.Revision != revision {
		return out, p.NewProtocolError(p.CodeVersionConflict, "directory changed between pages")
	}
	if req.Offset > len(all) {
		return out, fs.ErrInvalid
	}
	end := min(req.Offset+p.RemoteFSPageSize, len(all))
	if req.IncludeMetadata {
		for i := req.Offset; i < end; i++ {
			if err := ctx.Err(); err != nil {
				return out, err
			}
			if all[i].Kind == "other" {
				// Reparse points, symlinks, and non-regular entries are
				// outside the Windows native authority boundary; keep the
				// directory listing usable while direct lookup/open/readlink
				// remain strictly fail-closed.
				continue
			}
			md, e := a.lookup(p.MountPathRequest{Path: path.Join(req.Path, all[i].Name), ParentIdentity: initial.Identity})
			if e != nil {
				if p.ErrorCode(e) == p.CodePathOutsideWorkspace {
					all[i].Kind = "other"
					all[i].Metadata = nil
					continue
				}
				return out, e
			}
			if md.Kind != all[i].Kind {
				return out, p.NewProtocolError(p.CodeVersionConflict, "directory changed during enumeration")
			}
			all[i].Metadata = &md
		}
	}
	latest, _, e := winMeta(d)
	if e != nil || latest != initial {
		return out, p.NewProtocolError(p.CodeVersionConflict, "directory changed during enumeration")
	}
	return p.MountListResult{Entries: all[req.Offset:end], Next: end, EOF: end == len(all), Revision: revision}, nil
}
func (a *Authority) Execute(ctx context.Context, op string, raw json.RawMessage) (any, error) {
	if op == p.OperationMountOpen || op == p.OperationMountRelease {
		a.mu.Lock()
		defer a.mu.Unlock()
	} else {
		a.mu.RLock()
		defer a.mu.RUnlock()
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if !a.root.valid() {
		return nil, stale()
	}
	switch op {
	case p.OperationMountLookup:
		var req p.MountPathRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return a.lookup(req)
	case p.OperationMountList:
		var req p.MountListRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		return a.list(ctx, req)
	case p.OperationMountReadlink:
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "Windows authority rejects reparse points")
	case p.OperationMountOpen:
		var req p.MountPathRequest
		if err := decode(raw, &req); err != nil {
			return nil, err
		}
		if len(a.handles) >= maxMountHandles {
			return nil, p.NewProtocolError(p.CodeMountLimit, "read descriptor limit")
		}
		f, md, e := a.open(req, windows.FILE_GENERIC_READ, windows.FILE_NON_DIRECTORY_FILE)
		if e != nil {
			return nil, e
		}
		if md.Kind != "file" {
			f.Close()
			return nil, p.NewProtocolError(p.CodeNotAFile, "not a regular file")
		}
		md, e = winMountAttributes(f, md)
		if e != nil {
			f.Close()
			return nil, e
		}
		var inlineData []byte
		var inlineEOF bool
		if req.InlineReadBytes > 0 && md.Size >= 0 && md.Size <= int64(min(req.InlineReadBytes, p.MountInlineReadMaxBytes)) {
			if md.Size == 0 {
				inlineEOF = true
			} else {
				buf := make([]byte, md.Size)
				n, rErr := f.ReadAt(buf, 0)
				if rErr == nil || errors.Is(rErr, io.EOF) {
					after, _, sErr := winMeta(f)
					if sErr == nil && after.Version() == md.Version() && int64(n) == after.Size {
						inlineData = buf[:n]
						inlineEOF = true
					}
				}
			}
		}
		id := uuid.NewString()
		a.handles[id] = f
		return p.MountOpenResult{Handle: id, Metadata: md, InlineData: inlineData, InlineEOF: inlineEOF}, nil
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
		md, _, e := winMeta(f)
		if e != nil {
			return nil, e
		}
		return winMountAttributes(f, md)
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
		before, _, e := winMeta(f)
		if e != nil {
			return nil, e
		}
		b := make([]byte, req.Length)
		n, e := f.ReadAt(b, req.Offset)
		if e != nil && !errors.Is(e, io.EOF) {
			return nil, e
		}
		after, _, e := winMeta(f)
		if e != nil {
			return nil, e
		}
		if before != after {
			return nil, p.NewProtocolError(p.CodeVersionConflict, "file changed during read")
		}
		if e = ctx.Err(); e != nil {
			return nil, e
		}
		return p.RemoteFSReadResult{Data: b[:n], Metadata: after.RemoteFSMetadata, EOF: n < req.Length || req.Offset >= after.Size || int64(n) >= after.Size-req.Offset}, nil
	default:
		return nil, p.NewProtocolError(p.CodeUnsupportedOperation, "unsupported NTFS mount operation")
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
