//go:build darwin || linux

package remotefs

import (
	"errors"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"syscall"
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
func (m *Mutator) reserveQuarantine(id string, info os.FileInfo) (*os.File, error) {
	if !m.quarantineValid() {
		return nil, fs.ErrPermission
	}
	a, ok := info.Sys().(*syscall.Stat_t)
	b, ok2 := m.quarantineInfo.Sys().(*syscall.Stat_t)
	if !ok || !ok2 || a.Dev != b.Dev {
		return nil, fs.ErrPermission
	}
	if _, err := m.quarantine.Lstat(id); !errors.Is(err, fs.ErrNotExist) {
		return nil, fs.ErrPermission
	}
	d, err := m.quarantine.Open(".")
	if err != nil {
		return nil, err
	}
	entries, err := d.ReadDir(maxQuarantineEntries)
	if len(entries) >= maxQuarantineEntries {
		d.Close()
		return nil, fs.ErrPermission
	}
	if err != nil && !errors.Is(err, io.EOF) {
		d.Close()
		return nil, err
	}
	total := max(int64(0), info.Size())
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
		if v.Size() < 0 || v.Size() > maxQuarantineBytes-total {
			d.Close()
			return nil, fs.ErrPermission
		}
		total += v.Size()
	}
	if total > maxQuarantineBytes {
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
