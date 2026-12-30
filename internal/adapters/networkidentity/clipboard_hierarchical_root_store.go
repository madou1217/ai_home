package networkidentity

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"io"
	"os"
	"strings"

	"github.com/google/uuid"
	"github.com/madou1217/ai_home/internal/adapters/diskspace"
)

const hierarchicalRootCandidateFormat = "aih-clipboard-hierarchical-root-candidate/1"
const hierarchicalRootIdentityName = "root-identity.json"
const hierarchicalRootSealName = "root-candidate.json"

type hierarchicalRootIdentity struct {
	Format  string `json:"format"`
	Binding string `json:"binding"`
	Role    string `json:"role"`
	CopyID  string `json:"copyID"`
}

type hierarchicalRootCandidateSeal struct {
	Format      string                     `json:"format"`
	Purpose     string                     `json:"purpose"`
	Binding     string                     `json:"binding"`
	OriginSeal  string                     `json:"originSeal"`
	Root        ClipboardHierarchicalRef   `json:"root"`
	Objects     []ClipboardHierarchicalRef `json:"objects"`
	ObjectBytes int64                      `json:"objectBytes,string"`
}

func encodeHierarchicalRootCandidateSeal(s hierarchicalRootCandidateSeal) ([]byte, error) {
	if s.Format != hierarchicalRootCandidateFormat || s.Purpose != "initial-root-before-import" || !clipboardHierarchicalHex(s.Binding, 64, true) || !clipboardHierarchicalHex(s.OriginSeal, 64, true) || !clipboardHierarchicalValidRef(s.Root, "root") || len(s.Objects) == 0 || len(s.Objects) > hierarchicalStageObjectLimit {
		return nil, ErrClipboardHierarchicalFormat
	}
	var total int64
	found := false
	for i, ref := range s.Objects {
		if !clipboardHierarchicalValidRef(ref, ref.Kind) || i > 0 && !hierarchicalStageRefLess(s.Objects[i-1], ref) || ref.ByteLength > s.ObjectBytes-total {
			return nil, ErrClipboardHierarchicalFormat
		}
		total += ref.ByteLength
		found = found || ref == s.Root
	}
	if !found || total != s.ObjectBytes {
		return nil, ErrClipboardHierarchicalFormat
	}
	raw, e := json.Marshal(s)
	raw = append(raw, '\n')
	if e != nil || len(raw) > hierarchicalStageSealLimit || hierarchicalStageJSON(raw) != nil {
		return nil, ErrClipboardHierarchicalFormat
	}
	return raw, nil
}

type hierarchicalRootStore struct {
	dirs       [2]*archiveDirectory
	identities [2]hierarchicalRootIdentity
	objects    map[ClipboardHierarchicalRef]bool
	want       map[ClipboardHierarchicalRef]bool
	bytes      int64
	policy     ClipboardHierarchicalRootPolicy
	reopen     bool
	sealBytes  []byte
}

func openHierarchicalRootStore(ctx context.Context, root, witness, binding, expectedRoot string, paths [2]string, policy ClipboardHierarchicalRootPolicy) (result *hierarchicalRootStore, err error) {
	s := &hierarchicalRootStore{objects: make(map[ClipboardHierarchicalRef]bool), policy: policy, reopen: expectedRoot != ""}
	defer func() {
		if err != nil {
			err = errors.Join(err, s.close())
		}
	}()
	for side, path := range paths {
		if e := ctx.Err(); e != nil {
			return nil, e
		}
		var e error
		if s.reopen {
			s.dirs[side], e = openArchiveDirectory(root, witness, path)
		} else {
			s.dirs[side], e = hierarchicalStageCreateRoot(path)
		}
		if e != nil {
			return nil, e
		}
		if side > 0 && os.SameFile(s.dirs[0].info, s.dirs[1].info) {
			return nil, ErrClipboardHierarchicalRoot
		}
		role := "primary"
		if side == 1 {
			role = "replica"
		}
		identity := hierarchicalRootIdentity{Format: hierarchicalRootCandidateFormat, Binding: binding, Role: role}
		if s.reopen {
			raw, e := hierarchicalStageRead(ctx, s.dirs[side].lease, nil, hierarchicalRootIdentityName, 4096)
			if e != nil || clipboardHierarchicalJSON(raw) != nil || clipboardHierarchicalDecode(raw, &identity) != nil || identity.Format != hierarchicalRootCandidateFormat || identity.Binding != binding || identity.Role != role || !hierarchicalStageUUID(identity.CopyID) {
				return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
			}
			canonical, e := json.Marshal(identity)
			if e != nil || !bytes.Equal(raw, append(canonical, '\n')) {
				return nil, ErrClipboardHierarchicalRoot
			}
			raw, e = hierarchicalStageRead(ctx, s.dirs[side].lease, nil, hierarchicalRootSealName, hierarchicalStageSealLimit)
			var seal hierarchicalRootCandidateSeal
			if e != nil || hierarchicalStageJSON(raw) != nil || clipboardHierarchicalDecode(raw, &seal) != nil {
				return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
			}
			canonical, e = encodeHierarchicalRootCandidateSeal(seal)
			if e != nil || !bytes.Equal(raw, canonical) || seal.Binding != binding || seal.Root.ObjectDigest != expectedRoot || side > 0 && !bytes.Equal(raw, s.sealBytes) {
				return nil, errors.Join(ErrClipboardHierarchicalRoot, e)
			}
			s.sealBytes = raw
			s.want = make(map[ClipboardHierarchicalRef]bool, len(seal.Objects))
			for _, ref := range seal.Objects {
				s.want[ref] = true
			}
		} else {
			id, e := uuid.NewRandom()
			if e != nil {
				return nil, e
			}
			identity.CopyID = id.String()
			raw, e := json.Marshal(identity)
			if e != nil {
				return nil, e
			}
			if e = hierarchicalStageWrite(ctx, s.dirs[side].lease, nil, hierarchicalRootIdentityName, append(raw, '\n')); e != nil {
				return nil, e
			}
		}
		s.identities[side] = identity
	}
	if s.identities[0].CopyID == s.identities[1].CopyID {
		return nil, ErrClipboardHierarchicalRoot
	}
	return s, nil
}

func (s *hierarchicalRootStore) close() (err error) {
	for _, d := range s.dirs {
		if d != nil {
			err = errors.Join(err, d.lease.Close())
		}
	}
	return err
}

func (s *hierarchicalRootStore) put(ctx context.Context, raw []byte, ref ClipboardHierarchicalRef) error {
	if e := checkHierarchicalRootResident(s.policy.Caps.MaxResidentBytes); e != nil {
		return e
	}
	if !clipboardHierarchicalValidRef(ref, ref.Kind) || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest || s.want != nil && !s.want[ref] {
		return ErrClipboardHierarchicalIntegrity
	}
	if !s.objects[ref] {
		if int64(len(s.objects)) >= s.policy.Caps.MaxObjects || len(s.objects) >= hierarchicalStageObjectLimit || ref.ByteLength > s.policy.Caps.MaxPhysicalBytesPerCopy-hierarchicalStageSealLimit-4096-s.bytes {
			return ErrClipboardHierarchicalLimit
		}
		parts, name := hierarchicalStageObjectPath(ref)
		for _, d := range s.dirs {
			if !s.reopen {
				if e := diskspace.Require(d.path, ref.ByteLength, s.policy.Caps.MinFreeBytes); e != nil {
					return e
				}
				if e := hierarchicalStageWrite(ctx, d.lease, parts, name, raw); e != nil {
					return e
				}
			}
			got, e := hierarchicalStageRead(ctx, d.lease, parts, name, ref.ByteLength)
			if e != nil || !bytes.Equal(raw, got) {
				return errors.Join(ErrClipboardHierarchicalIntegrity, e)
			}
		}
		s.objects[ref] = true
		s.bytes += ref.ByteLength
	}
	return ctx.Err()
}

func (s *hierarchicalRootStore) readSide(ctx context.Context, ref ClipboardHierarchicalRef, side int) ([]byte, error) {
	if e := checkHierarchicalRootResident(s.policy.Caps.MaxResidentBytes); e != nil {
		return nil, e
	}
	if side < 0 || side > 1 || !s.objects[ref] {
		return nil, ErrClipboardHierarchicalIntegrity
	}
	parts, name := hierarchicalStageObjectPath(ref)
	raw, e := hierarchicalStageRead(ctx, s.dirs[side].lease, parts, name, ref.ByteLength)
	if e != nil || int64(len(raw)) != ref.ByteLength || clipboardHierarchicalDigest(ref.Kind, raw) != ref.ObjectDigest {
		return nil, errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	return raw, nil
}
func (s *hierarchicalRootStore) loader(side int) ClipboardHierarchicalOpen {
	return func(ctx context.Context, ref ClipboardHierarchicalRef) (io.ReadCloser, error) {
		raw, e := s.readSide(ctx, ref, side)
		if e != nil {
			return nil, e
		}
		return io.NopCloser(bytes.NewReader(raw)), nil
	}
}

func (s *hierarchicalRootStore) finish(ctx context.Context, binding, originSeal string, ref ClipboardHierarchicalRef) error {
	if s.want != nil && len(s.want) != len(s.objects) {
		return ErrClipboardHierarchicalIntegrity
	}
	record := hierarchicalRootCandidateSeal{hierarchicalRootCandidateFormat, "initial-root-before-import", binding, originSeal, ref, hierarchicalStageInventory(s.objects), s.bytes}
	raw, e := encodeHierarchicalRootCandidateSeal(record)
	if e != nil || s.reopen && !bytes.Equal(raw, s.sealBytes) {
		return errors.Join(ErrClipboardHierarchicalIntegrity, e)
	}
	for side, d := range s.dirs {
		// F5 never treats a successful earlier traversal as an end-of-operation
		// readback. Re-read every exact object after all joins and source SQL
		// reconciliation, before accepting the final inventory/close result.
		for _, object := range record.Objects {
			if _, e := s.readSide(ctx, object, side); e != nil {
				return e
			}
		}
		identity, e := json.Marshal(s.identities[side])
		if e != nil {
			return e
		}
		identity = append(identity, '\n')
		actualIdentity, e := hierarchicalStageRead(ctx, d.lease, nil, hierarchicalRootIdentityName, int64(len(identity)))
		if e != nil || !bytes.Equal(identity, actualIdentity) {
			return errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		if !s.reopen {
			if e = hierarchicalStageWrite(ctx, d.lease, nil, hierarchicalRootSealName, raw); e != nil {
				return e
			}
		}
		got, e := hierarchicalStageRead(ctx, d.lease, nil, hierarchicalRootSealName, int64(len(raw)))
		if e != nil || !bytes.Equal(got, raw) {
			return errors.Join(ErrClipboardHierarchicalIntegrity, e)
		}
		if e = checkHierarchicalRootTree(ctx, d, record.Objects); e != nil {
			return e
		}
	}
	return ctx.Err()
}

func checkHierarchicalRootTree(ctx context.Context, d *archiveDirectory, refs []ClipboardHierarchicalRef) error {
	tree := map[string]map[string]bool{"": {hierarchicalRootIdentityName: true, hierarchicalRootSealName: true, "objects": true}}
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
	return d.validate()
}
