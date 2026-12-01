//go:build windows

package remotefs

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"io"
	"io/fs"
	"os"
	"path"

	p "github.com/madou1217/ai_home/internal/remoteconnector"
	"golang.org/x/sys/windows"
)

// Recovery metadata must retain the same single-link boundary as mutation
// admission. Recheck actual handles rather than trusting path metadata alone.
func winRecoveryLookupAt(parent *os.File, name string) (p.MountMetadata, error) {
	f, err := winOpenAt(parent, name, winAttrAccess, winShareAll, windows.FILE_OPEN, 0)
	if err != nil {
		return p.MountMetadata{}, err
	}
	md, links, err := winMeta(f)
	err = errors.Join(err, f.Close())
	if err == nil && md.Kind == "file" && links != 1 {
		err = stale()
	}
	return md, err
}

func (m *Mutator) observeRetained(id string) Observation {
	out := Observation{Path: id, Status: "unavailable"}
	if m.quarantineValid() {
		md, e := winRecoveryLookupAt(m.quarantine.file, id)
		if e == nil && m.quarantineValid() {
			out.Metadata = &md
			out.Status = "present"
		} else if errors.Is(e, fs.ErrNotExist) && m.quarantineValid() {
			out.Status = "missing"
		}
	}
	return out
}
func (m *Mutator) observe(name, parentIdentity string, offset int64, length int, observeTimes bool) Observation {
	out := Observation{Path: name, Status: "unavailable"}
	if !validPath(name) || name == "." || parentIdentity == "" || offset < 0 || length < 0 || length > p.MaxMutationData || offset > p.MaxMutationFileSize-int64(length) {
		out.Status = "invalid_evidence"
		return out
	}
	parent, e := m.root.parent(name)
	if e != nil {
		out.Status = "parent_unavailable"
		return out
	}
	defer parent.close()
	pm, _, e := winMeta(parent.parent)
	if e != nil {
		return out
	}
	out.ParentMatches = pm.Identity == parentIdentity
	if !out.ParentMatches {
		out.Status = "parent_changed"
		return out
	}
	base := path.Base(name)
	current := func(expected p.MountMetadata) bool {
		latest, err := winRecoveryLookupAt(parent.parent, base)
		pinned, _, parentErr := winMeta(parent.parent)
		return err == nil && latest == expected && parentErr == nil && pinned.Identity == parentIdentity && m.rootValid()
	}
	md, e := winRecoveryLookupAt(parent.parent, base)
	if errors.Is(e, fs.ErrNotExist) {
		_, again := winRecoveryLookupAt(parent.parent, base)
		pinned, _, parentErr := winMeta(parent.parent)
		if errors.Is(again, fs.ErrNotExist) && parentErr == nil && pinned.Identity == parentIdentity && m.rootValid() {
			out.Status = "missing"
		} else {
			out.Status = "changed"
		}
		return out
	}
	if e != nil {
		return out
	}
	out.Metadata = &md
	out.Status = "present"
	if length == 0 {
		if observeTimes {
			attr, err := winLookupAttributesAt(parent.parent, path.Base(name))
			if err != nil || attr.Version() != md || !m.rootValid() {
				out.Status = "changed"
				return out
			}
			if attr.AccessTimeKnown {
				access := attr.AccessedNS
				out.AccessedNS = &access
			} else {
				out.Status = "access_time_unavailable"
			}
		}
		if !current(md) {
			out.Status = "changed"
		}
		return out
	}
	if md.Kind != "file" {
		out.Status = "not_regular"
		return out
	}
	f, e := winOpenAt(parent.parent, path.Base(name), windows.FILE_GENERIC_READ, windows.FILE_SHARE_READ, windows.FILE_OPEN, windows.FILE_NON_DIRECTORY_FILE)
	if e != nil {
		out.Status = "unavailable"
		return out
	}
	defer f.Close()
	before, links, e := winMeta(f)
	if e != nil || links != 1 || before != md {
		out.Status = "changed"
		return out
	}
	b := make([]byte, length)
	n, e := f.ReadAt(b, offset)
	if e != nil && !errors.Is(e, io.EOF) {
		out.Status = "unavailable"
		return out
	}
	after, afterLinks, e := winMeta(f)
	closeErr := f.Close()
	if e != nil || after != before || afterLinks != 1 || closeErr != nil || !current(md) {
		out.Status = "changed"
		return out
	}
	hash := sha256.Sum256(b[:n])
	out.RangeSHA256 = hex.EncodeToString(hash[:])
	out.RangeBytes = n
	return out
}
