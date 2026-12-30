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

// Preparation metadata only: independent of v10's capacities and never an
// executable Q4 policy. Keep the old 256-object ceiling and <=1MiB of metadata.
const hierarchicalOriginBytes int64 = 1 << 20
const hierarchicalOriginIdentityName = "origin-identity.json"
const hierarchicalOriginSealName = "origin-seal.json"

type hierarchicalOriginObjects struct {
	raw   map[ClipboardHierarchicalRef][]byte
	bytes int64
}

func hierarchicalOriginObjectKind(kind string) bool {
	switch kind {
	case "source-anchor", "copy-set", "provenance-item", "legacy-catalog-record", "page":
		return true
	}
	return false
}
func (s *hierarchicalOriginObjects) add(raw []byte, ref ClipboardHierarchicalRef) error {
	if !hierarchicalOriginObjectKind(ref.Kind) || !clipboardHierarchicalValidRef(ref, ref.Kind) || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return ErrClipboardHierarchicalIntegrity
	}
	if old, ok := s.raw[ref]; ok {
		if !bytes.Equal(old, raw) {
			return ErrClipboardHierarchicalIntegrity
		}
		return nil
	}
	if len(s.raw) >= hierarchicalStageObjectLimit || ref.ByteLength > hierarchicalOriginBytes-s.bytes {
		return ErrClipboardHierarchicalLimit
	}
	s.raw[ref] = append([]byte(nil), raw...)
	s.bytes += ref.ByteLength
	return nil
}

type hierarchicalOriginIdentity struct {
	Format    string `json:"format"`
	StageSeal string `json:"stageSeal"`
	Role      string `json:"role"`
	CopyID    string `json:"copyID"`
}

func persistHierarchicalOrigin(ctx context.Context, root, witness string, stage *hierarchicalStageStore, copies [2]string, paths [2]string, seal hierarchicalOriginSeal, raw []byte, objects *hierarchicalOriginObjects, reopen bool) (err error) {
	// No promotion/rename-overwrite, deletion, resumptive write or implicit retry.
	// Unknown write/fsync/close keeps both the partial control roots and originals.
	var dirs [2]*archiveDirectory
	defer func() {
		for _, d := range dirs {
			if d != nil {
				err = errors.Join(err, d.lease.Close())
			}
		}
	}()
	identities := [2][]byte{}
	for side := range dirs {
		var d *archiveDirectory
		var e error
		if reopen {
			d, e = openArchiveDirectory(root, witness, paths[side])
		} else {
			d, e = hierarchicalStageCreateRoot(paths[side])
		}
		if e != nil {
			return e
		}
		dirs[side] = d
		for _, original := range stage.dirs {
			if os.SameFile(d.info, original.info) {
				return ErrClipboardHierarchicalOrigin
			}
		}
		if side > 0 && os.SameFile(d.info, dirs[0].info) {
			return ErrClipboardHierarchicalOrigin
		}
		role := "primary"
		if side == 1 {
			role = "replica"
		}
		identity := hierarchicalOriginIdentity{hierarchicalOriginFormat, seal.StageSeal, role, copies[side]}
		identities[side], e = json.Marshal(identity)
		if e != nil {
			return e
		}
		identities[side] = append(identities[side], '\n')
		if !reopen {
			if e = hierarchicalStageWrite(ctx, d.lease, nil, hierarchicalOriginIdentityName, identities[side]); e != nil {
				return e
			}
			for _, ref := range seal.Objects {
				parts, name := hierarchicalStageObjectPath(ref)
				if e = hierarchicalStageWrite(ctx, d.lease, parts, name, objects.raw[ref]); e != nil {
					return e
				}
			}
			if e = hierarchicalStageWrite(ctx, d.lease, nil, hierarchicalOriginSealName, raw); e != nil {
				return e
			}
		}
	}
	for side, d := range dirs {
		if e := d.validate(); e != nil {
			return e
		}
		for name, want := range map[string][]byte{hierarchicalOriginIdentityName: identities[side], hierarchicalOriginSealName: raw} {
			got, e := hierarchicalStageRead(ctx, d.lease, nil, name, int64(len(want)))
			if e != nil || !bytes.Equal(got, want) {
				return errors.Join(ErrClipboardHierarchicalOrigin, e)
			}
		}
		for _, ref := range seal.Objects {
			parts, name := hierarchicalStageObjectPath(ref)
			got, e := hierarchicalStageRead(ctx, d.lease, parts, name, ref.ByteLength)
			if e != nil || !bytes.Equal(got, objects.raw[ref]) {
				return errors.Join(ErrClipboardHierarchicalIntegrity, e)
			}
		}
		if e := checkHierarchicalOriginTree(ctx, d, seal.Objects); e != nil {
			return e
		}
	}
	return errors.Join(ctx.Err(), dirs[0].validate(), dirs[1].validate())
}

func checkHierarchicalOriginTree(ctx context.Context, d *archiveDirectory, refs []ClipboardHierarchicalRef) (err error) {
	tree := map[string]map[string]bool{"": {hierarchicalOriginIdentityName: true, hierarchicalOriginSealName: true, "objects": true}}
	for _, ref := range refs {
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
	for path, names := range tree {
		if e := ctx.Err(); e != nil {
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
			return errors.Join(ErrClipboardHierarchicalIntegrity, readErr, closeErr)
		}
		for _, entry := range entries {
			if !names[entry] {
				return ErrClipboardHierarchicalIntegrity
			}
		}
	}
	return ctx.Err()
}
