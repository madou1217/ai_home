package networkidentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"
)

// Preparation does NOT increase any v10 capacity. Its per-copy payload is
// conservatively smaller than the original 64MiB cap, reserving the seal and
// identity. Full Q4 policy/reservation and platform barriers remain separate.
func hierarchicalStageDataLimit() int64 {
	return segmentAppendTotalBytes - hierarchicalStageSealLimit - 4096
}

type hierarchicalStageStore struct {
	dirs    [2]*archiveDirectory
	objects map[ClipboardHierarchicalRef]bool
	want    map[ClipboardHierarchicalRef]bool
	bytes   int64
}

func (s *hierarchicalStageStore) close() (err error) {
	for _, d := range s.dirs {
		if d != nil {
			err = errors.Join(err, d.lease.Close())
		}
	}
	return err
}

func hierarchicalStageRead(ctx context.Context, root *os.File, parts []string, name string, limit int64) (raw []byte, err error) {
	if e := ctx.Err(); e != nil {
		return nil, e
	}
	dir, e := hierarchicalStageOpenDir(root, parts, false)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, dir.Close(), ctx.Err())
		if err != nil {
			raw = nil
		}
	}()
	f, e := hierarchicalStageOpenFile(dir, name, false)
	if e != nil {
		return nil, e
	}
	defer func() {
		err = errors.Join(err, f.Close())
		if err != nil {
			raw = nil
		}
	}()
	before, e := f.Stat()
	if e != nil || before.Size() <= 0 || before.Size() > limit {
		return nil, ErrClipboardHierarchicalStage
	}
	raw = make([]byte, int(before.Size()))
	if e = clipboardHierarchicalReadFull(ctx, f, raw); e != nil {
		return nil, e
	}
	var extra [1]byte
	if n, e := f.Read(extra[:]); n != 0 || e != io.EOF {
		return nil, ErrClipboardHierarchicalStage
	}
	after, e := f.Stat()
	if e != nil || !os.SameFile(before, after) || before.Size() != after.Size() || !before.ModTime().Equal(after.ModTime()) {
		return nil, ErrClipboardHierarchicalStage
	}
	// Reopen through the SAME retained parent, checking entry identity as well
	// as the handle. This is operation-local pinning, not persistent Q3 admission.
	again, e := hierarchicalStageOpenFile(dir, name, false)
	if e != nil {
		return nil, e
	}
	i, statErr := again.Stat()
	closeErr := again.Close()
	if statErr != nil || closeErr != nil || !os.SameFile(before, i) || i.Size() != before.Size() || !i.ModTime().Equal(before.ModTime()) {
		return nil, errors.Join(ErrClipboardHierarchicalStage, statErr, closeErr)
	}
	return raw, nil
}

func hierarchicalStageWrite(ctx context.Context, root *os.File, parts []string, name string, raw []byte) (err error) {
	if e := ctx.Err(); e != nil {
		return e
	}
	dir, e := hierarchicalStageOpenDir(root, parts, true)
	if e != nil {
		return e
	}
	defer func() { err = errors.Join(err, dir.Close(), ctx.Err()) }()
	f, e := hierarchicalStageOpenFile(dir, name, true)
	if e != nil {
		return e
	}
	n, writeErr := f.Write(raw)
	if writeErr == nil && n != len(raw) {
		writeErr = io.ErrShortWrite
	}
	err = errors.Join(writeErr, f.Sync(), validateArchiveFileHandle(f), f.Close())
	if err != nil {
		return err
	}
	return dir.Sync()
}

func hierarchicalStageObjectPath(ref ClipboardHierarchicalRef) ([]string, string) {
	return []string{"objects", ref.Kind, ref.ObjectDigest[:2]}, ref.ObjectDigest + ".obj"
}

func (s *hierarchicalStageStore) put(ctx context.Context, raw []byte, ref ClipboardHierarchicalRef) error {
	if !hierarchicalStageObject(ref) || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	if s.want != nil && !s.want[ref] {
		return ErrClipboardHierarchicalStage
	}
	exists := s.objects[ref]
	if !exists && (len(s.objects) >= hierarchicalStageObjectLimit || ref.ByteLength > hierarchicalStageDataLimit()-s.bytes) {
		return ErrClipboardHierarchicalLimit
	}
	parts, name := hierarchicalStageObjectPath(ref)
	for _, d := range s.dirs {
		if e := d.validate(); e != nil {
			return e
		}
		if !exists && s.want == nil {
			if e := hierarchicalStageWrite(ctx, d.lease, parts, name, raw); e != nil {
				return e
			}
		}
		stored, e := hierarchicalStageRead(ctx, d.lease, parts, name, ref.ByteLength)
		if e != nil || !bytes.Equal(stored, raw) {
			return errors.Join(ErrClipboardHierarchicalStage, e)
		}
	}
	if !exists {
		s.objects[ref] = true
		s.bytes += ref.ByteLength
	}
	return ctx.Err()
}

// Check exact names at every expected directory, with a bounded readdir and
// anchored opens. Extra entries, unknown kinds, symlinks and partial seals
// never become "the latest root". No unbounded recursive filesystem walk.
func (s *hierarchicalStageStore) checkTree(ctx context.Context, seal hierarchicalStageSeal, sealed bool) (err error) {
	tree := map[string]map[string]bool{"": {hierarchicalStageIdentityName: true, "objects": true}}
	if sealed {
		tree[""][hierarchicalStageSealName] = true
	}
	for _, ref := range seal.Objects {
		parts, name := hierarchicalStageObjectPath(ref)
		for i, part := range parts {
			parent := strings.Join(parts[:i], "/")
			if tree[parent] == nil {
				tree[parent] = make(map[string]bool)
			}
			tree[parent][part] = true
		}
		parent := strings.Join(parts, "/")
		if tree[parent] == nil {
			tree[parent] = make(map[string]bool)
		}
		tree[parent][name] = true
	}
	for side, d := range s.dirs {
		if e := d.validate(); e != nil {
			return e
		}
		want, e := json.Marshal(seal.identity(side))
		if e != nil {
			return e
		}
		actual, e := hierarchicalStageRead(ctx, d.lease, nil, hierarchicalStageIdentityName, 4096)
		if e != nil || !bytes.Equal(actual, append(want, '\n')) {
			return errors.Join(ErrClipboardHierarchicalStage, e)
		}
		for path, names := range tree {
			if e = ctx.Err(); e != nil {
				return e
			}
			var parts []string
			if path != "" {
				parts = strings.Split(path, "/")
			}
			f, e := hierarchicalStageOpenDir(d.lease, parts, false)
			if e != nil {
				return e
			}
			entries, readErr := f.Readdirnames(len(names) + 1)
			closeErr := f.Close()
			if readErr != nil && !errors.Is(readErr, io.EOF) || closeErr != nil || len(entries) != len(names) {
				return errors.Join(ErrClipboardHierarchicalStage, readErr, closeErr)
			}
			for _, entry := range entries {
				if !names[entry] {
					return ErrClipboardHierarchicalStage
				}
			}
		}
	}
	return ctx.Err()
}

// Re-read every object at the publication/reopen boundary. A previously valid
// put or an exact inventory is not proof that the payload stayed unchanged.
func (s *hierarchicalStageStore) checkPayloads(ctx context.Context, seal hierarchicalStageSeal) error {
	for _, ref := range seal.Objects {
		parts, name := hierarchicalStageObjectPath(ref)
		var primary []byte
		for side, d := range s.dirs {
			raw, e := hierarchicalStageRead(ctx, d.lease, parts, name, ref.ByteLength)
			if e != nil || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
				return errors.Join(ErrClipboardHierarchicalStage, e)
			}
			if side == 0 {
				primary = raw
			} else if !bytes.Equal(primary, raw) {
				return ErrClipboardHierarchicalStage
			}
		}
	}
	return ctx.Err()
}
