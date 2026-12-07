//go:build darwin || linux

package remotefs

import (
	"context"
	"errors"
	"io"
	"io/fs"
	"math"
	"os"
	"path/filepath"
	"sort"
	"syscall"

	"golang.org/x/sys/unix"
)

const maxQuarantineEntries = 256
const maxQuarantineBytes = int64(1 << 30)

func openQuarantine(state string) (*os.Root, os.FileInfo, error) {
	path := filepath.Join(state, "namespace-retained")
	if err := os.Mkdir(path, 0700); err != nil && !errors.Is(err, fs.ErrExist) {
		return nil, nil, err
	}
	info, err := os.Lstat(path)
	if err != nil {
		return nil, nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0077 != 0 {
		return nil, nil, fs.ErrPermission
	}
	root, err := os.OpenRoot(path)
	if err != nil {
		return nil, nil, err
	}
	actual, err := root.Stat(".")
	if err != nil || !os.SameFile(info, actual) {
		root.Close()
		return nil, nil, fs.ErrPermission
	}
	parent, err := os.Open(state)
	if err != nil {
		root.Close()
		return nil, nil, err
	}
	if err = errors.Join(parent.Sync(), parent.Close()); err != nil {
		root.Close()
		return nil, nil, err
	}
	return root, actual, nil
}
func (m *Mutator) quarantineValid() bool {
	if m.quarantine == nil {
		return false
	}
	info, err := os.Lstat(m.quarantine.Name())
	return err == nil && info.IsDir() && info.Mode().Perm()&0077 == 0 && os.SameFile(info, m.quarantineInfo)
}

type quarantineCandidate struct {
	name      string
	size      int64
	changedNS int64
}

func (m *Mutator) purgeCommittedQuarantineEntry(ctx context.Context, qDir *os.File, entryID string) bool {
	expected, ok := m.retainedCommittedExpected(ctx, entryID)
	if !ok || m.identityUsedByActiveWriter(expected.Identity) {
		return false
	}
	info, err := m.quarantine.Lstat(entryID)
	if err != nil {
		return false
	}
	if info.Mode()&os.ModeSymlink != 0 {
		actual, _, _, err := snapshotLink(m.quarantine, entryID)
		if err != nil {
			return false
		}
		md := mountMetadata(actual)
		if !retainedMatchesExpected(md, expected) || m.identityUsedByActiveWriter(md.Identity) {
			return false
		}
		if !m.quarantineValid() || !m.rootValid() {
			return false
		}
		return unix.Unlinkat(int(qDir.Fd()), entryID, 0) == nil
	}
	f, md, err := m.openRetained(entryID)
	if err != nil {
		return false
	}
	defer f.Close()
	if !retainedMatchesExpected(md, expected) || m.identityUsedByActiveWriter(md.Identity) {
		return false
	}
	flags := 0
	if md.Kind == "directory" {
		names, readErr := f.Readdirnames(1)
		if len(names) != 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
			return false
		}
		flags = unix.AT_REMOVEDIR
	}
	if !m.retainedCurrent(entryID, f, md) {
		return false
	}
	if err = unix.Unlinkat(int(qDir.Fd()), entryID, flags); err != nil {
		return false
	}
	if md.Kind == "file" {
		post, statErr := f.Stat()
		if statErr != nil {
			return false
		}
		st, stOK := post.Sys().(*syscall.Stat_t)
		if !stOK || st.Nlink != 0 {
			return false
		}
	}
	return true
}

func (m *Mutator) reserveQuarantine(ctx context.Context, id string, info os.FileInfo) (*os.File, error) {
	if !m.quarantineValid() {
		return nil, fs.ErrPermission
	}
	a, ok := info.Sys().(*syscall.Stat_t)
	b, ok2 := m.quarantineInfo.Sys().(*syscall.Stat_t)
	if !ok || !ok2 || a.Dev != b.Dev {
		return nil, fs.ErrPermission
	}
	need := max(int64(0), info.Size())
	if need > maxQuarantineBytes {
		return nil, fs.ErrPermission
	}
	if _, err := m.quarantine.Lstat(id); !errors.Is(err, fs.ErrNotExist) {
		return nil, fs.ErrPermission
	}
	d, err := m.quarantine.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := d.ReadDir(maxQuarantineEntries + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		d.Close()
		return nil, err
	}
	if len(entries) > maxQuarantineEntries {
		d.Close()
		return nil, fs.ErrPermission
	}
	candidates := make([]quarantineCandidate, 0, len(entries))
	var usedBytes int64
	for _, e := range entries {
		v, err := e.Info()
		if err != nil {
			d.Close()
			return nil, err
		}
		// Unexpected nonempty directory contents need operator inspection.
		if v.IsDir() {
			child, err := m.quarantine.Open(e.Name())
			if err != nil {
				d.Close()
				return nil, err
			}
			names, readErr := child.Readdirnames(1)
			child.Close()
			if len(names) > 0 || (readErr != nil && !errors.Is(readErr, io.EOF)) {
				d.Close()
				return nil, fs.ErrPermission
			}
		}
		sz := v.Size()
		if sz < 0 || sz > math.MaxInt64-usedBytes {
			d.Close()
			return nil, fs.ErrPermission
		}
		usedBytes += sz
		candidates = append(candidates, quarantineCandidate{
			name:      e.Name(),
			size:      sz,
			changedNS: changeTimeNS(v),
		})
	}
	entryCount := len(candidates)
	if entryCount >= quarantineCompactTriggerEntries || need > maxQuarantineBytes-usedBytes || usedBytes+need > quarantineCompactTriggerBytes {
		sort.Slice(candidates, func(i, j int) bool {
			if candidates[i].changedNS != candidates[j].changedNS {
				return candidates[i].changedNS < candidates[j].changedNS
			}
			return candidates[i].name < candidates[j].name
		})
		purgedAny := false
		for _, c := range candidates {
			if entryCount <= quarantineCompactTargetEntries && entryCount < maxQuarantineEntries &&
				need <= maxQuarantineBytes-usedBytes && usedBytes+need <= quarantineCompactTargetBytes {
				break
			}
			if ctx.Err() != nil {
				break
			}
			if c.name == id {
				continue
			}
			if m.purgeCommittedQuarantineEntry(ctx, d, c.name) {
				entryCount--
				usedBytes -= c.size
				purgedAny = true
			}
		}
		if purgedAny {
			if err = d.Sync(); err != nil || !m.quarantineValid() {
				d.Close()
				return nil, fs.ErrPermission
			}
		}
	}
	if entryCount >= maxQuarantineEntries || need > maxQuarantineBytes-usedBytes || usedBytes+need > maxQuarantineBytes {
		d.Close()
		return nil, fs.ErrPermission
	}
	return d, nil
}
func (m *Mutator) holdQuarantine(id string, source *os.File, name string, dest *os.File, expected os.FileInfo) error {
	if !m.quarantineValid() {
		return fs.ErrPermission
	}
	if err := renameExclusive(int(source.Fd()), name, int(dest.Fd()), id); err != nil {
		return err
	}
	if err := errors.Join(source.Sync(), dest.Sync()); err != nil {
		return err
	}
	actual, err := m.quarantine.Lstat(id)
	if err != nil || !os.SameFile(actual, expected) || metadata(actual) != metadata(expected) || !m.quarantineValid() {
		return errors.New("retained namespace object differs from expected")
	}
	return nil
}
