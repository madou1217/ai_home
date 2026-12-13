package regularnativefile

import (
	"io"
	"os"
	"path/filepath"
)

// OpenReader is for provider files that can be shared via symlinks. Unlike
// executable inspection, this also supports ordinary files on other systems.
func OpenReader(path string) (*os.File, error) {
	if Supported() {
		absolute, err := filepath.Abs(path)
		if err != nil {
			return nil, err
		}
		return Open(absolute, Options{})
	}
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return nil, ErrInvalid
	}
	return os.Open(path)
}

// ReadLimited reads a small metadata file, never a device, symlink or pipe.
// Check the opened handle too: a writer can replace a file between listing
// and opening it. The extra byte detects growth without accepting a prefix.
func ReadLimited(path string, maxBytes int64) ([]byte, error) {
	before, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	options := Options{MaxBytes: maxBytes}
	if maxBytes <= 0 || !acceptable(before, options) {
		return nil, ErrInvalid
	}
	var f *os.File
	if Supported() {
		f, err = openNative(path)
	} else {
		f, err = os.Open(path)
	}
	if err != nil {
		return nil, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil || !acceptable(info, options) || !os.SameFile(before, info) {
		return nil, ErrInvalid
	}
	// Metadata is atomically replaced. Don't accept a prefix from a writer
	// growing or truncating an open file, even if it is still below the cap.
	data := make([]byte, info.Size()+1)
	n, err := io.ReadFull(f, data)
	if int64(n) != info.Size() || (err != io.ErrUnexpectedEOF && err != io.EOF) {
		return nil, ErrInvalid
	}
	return data[:n], nil
}
