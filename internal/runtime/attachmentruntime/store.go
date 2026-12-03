package attachmentruntime

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

// PersistImage publishes a validated image atomically in a caller-owned root.
// Persistent callers retain ownership of the returned path and its lifecycle.
func PersistImage(root, prefix string, img Image) (string, error) {
	if img.Size() == 0 || img.ext == "" {
		return "", ErrInvalidImage
	}
	if !filepath.IsAbs(root) || prefix == "" || strings.ContainsAny(prefix, "/\\\x00") {
		return "", errors.New("attachment_root_or_prefix_invalid")
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return "", err
	}
	var nonce [16]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return "", err
	}
	name := prefix + hex.EncodeToString(nonce[:]) + "." + img.ext
	path := filepath.Join(root, name)
	if err := WriteAtomic(path, img.data); err != nil {
		return "", err
	}
	return path, nil
}

// WriteAtomic is the shared private file materialization primitive. The caller
// chooses the authorized root and final filename and creates its directory.
// The temporary file is always private and adjacent to the final path.
func WriteAtomic(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".attachment-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	n, writeErr := f.Write(data)
	closeErr := f.Close()
	if writeErr != nil {
		return writeErr
	}
	if closeErr != nil {
		return closeErr
	}
	if n != len(data) {
		return io.ErrShortWrite
	}
	return os.Rename(f.Name(), path)
}

// SessionStore holds private temporary attachments for one live consumer.
// Content is deduplicated only within that consumer, never across accounts.
type SessionStore struct {
	mu     sync.Mutex
	prefix string
	dir    string
	lease  *os.File
	closed bool
	paths  map[[32]byte]string
}

func NewSessionStore(prefix string) *SessionStore {
	return &SessionStore{prefix: prefix, paths: make(map[[32]byte]string)}
}

func (s *SessionStore) PutImage(data []byte, mime string) (string, error) {
	img, err := ValidateImage(data, mime)
	if err != nil {
		return "", err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.closed {
		return "", ErrSessionClosed
	}
	if path := s.paths[img.digest]; path != "" {
		if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() {
			return path, nil
		}
		delete(s.paths, img.digest)
	}
	if s.dir == "" {
		dir, lease, err := createSessionDirectory(s.prefix)
		if err != nil {
			return "", err
		}
		s.dir, s.lease = dir, lease
	}
	path, err := PersistImage(s.dir, "image-", img)
	if err != nil {
		return "", err
	}
	s.paths[img.digest] = path
	return path, nil
}

// Close releases only this store's private temporary directory. It is safe to
// call repeatedly and rejects subsequent imports.
func (s *SessionStore) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	s.paths = nil
	if s.dir == "" {
		return nil
	}
	if err := releaseSessionDirectory(s.dir, s.lease); err != nil {
		return err
	}
	s.dir, s.lease = "", nil
	return nil
}
