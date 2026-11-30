package persistent

import (
	"os"
	"path/filepath"
)

// A receipt is an empty rendezvous file, never a transcript. Clients open it
// before attaching; the pane unlinks it before writing the final result. Open
// handles survive detach/reattach and an exit before the first attach returns.
func (r *Registry) CreateTmuxReceipt(socket, name string) (*os.File, error) {
	path := r.entryPath(socket, name)
	if path == "" {
		return nil, ErrInvalidRegistry
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return nil, err
	}
	return os.OpenFile(path+".exit", os.O_CREATE|os.O_EXCL|os.O_RDWR, 0600)
}

func (r *Registry) OpenTmuxReceipt(socket, name string, write bool) (*os.File, error) {
	path := r.entryPath(socket, name)
	if path == "" {
		return nil, ErrInvalidRegistry
	}
	flags := os.O_RDONLY
	if write {
		flags = os.O_WRONLY
	}
	path += ".exit"
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !before.Mode().IsRegular() || before.Mode().Perm()&0077 != 0 || before.Size() != 0 {
		return nil, ErrInvalidRegistry
	}
	f, err := os.OpenFile(path, flags, 0)
	if err != nil {
		return nil, err
	}
	if after, err := f.Stat(); err != nil || !os.SameFile(before, after) {
		_ = f.Close()
		return nil, ErrInvalidRegistry
	}
	return f, nil
}
