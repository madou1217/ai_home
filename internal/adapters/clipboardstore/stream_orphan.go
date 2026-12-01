package clipboardstore

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"time"
)

// This is a reporting-only grace period. Even a candidate is not authorized
// for movement or deletion: external aliases, open handles and old writers
// are not covered by the clipboard history audit.
const streamOrphanGrace = 24 * time.Hour

// classifyStreamOrphan is called only after a matching content audit and
// absence of a same-digest history row, under the exclusive stage lease.
func (s *Store) classifyStreamOrphan(ctx context.Context, root, target string, marker os.FileInfo, owners []string, refs **streamReferences, metadataLeft *int) (string, error) {
	if ctx.Err() != nil {
		return "blocked", nil
	}
	now := time.Now()
	cutoff := now.Add(-streamOrphanGrace)
	if marker.ModTime().After(cutoff) {
		return "grace", nil
	}
	if len(owners) != 1 {
		return "blocked", nil
	}
	r, err := readStreamOwner(filepath.Join(root, owners[0]))
	if err != nil {
		return "blocked", nil
	}
	if time.UnixMilli(r.CreatedAtMS).After(cutoff) {
		return "grace", nil
	}
	if r.Files <= 0 || r.Files > *metadataLeft {
		return "blocked", nil
	}
	if *refs == nil {
		scan, err := s.scanStreamReferences(ctx, root)
		if err != nil {
			*refs = &streamReferences{Incomplete: true}
			return "blocked", err
		}
		*refs = &scan
	}
	if (*refs).Incomplete {
		return "blocked", nil
	}
	if (*refs).blocksMissing(r.Digest) {
		return "referenced", nil
	}
	*metadataLeft -= r.Files
	if err := privateStreamDir(target); err != nil {
		return "blocked", nil
	}
	initial, err := os.Lstat(target)
	if err != nil {
		return "blocked", nil
	}
	if initial.ModTime().After(cutoff) {
		return "grace", nil
	}
	confined, err := os.OpenRoot(target)
	if err != nil {
		return "blocked", nil
	}
	defer confined.Close()
	dir, err := confined.Open(".")
	if err != nil {
		return "blocked", nil
	}
	defer dir.Close()
	opened, err := dir.Stat()
	if err != nil || !sameManifestFile(initial, opened) {
		return "blocked", nil
	}
	id, err := streamDirectoryIdentity(dir)
	if err != nil || id != r.DirectoryID {
		return "blocked", nil
	}
	entries, err := dir.ReadDir(r.Files + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return "blocked", nil
	}
	if len(entries) != r.Files {
		return "blocked", nil
	}
	var total int64
	for _, entry := range entries {
		if ctx.Err() != nil {
			return "blocked", nil
		}
		name := entry.Name()
		if !streamName(name) {
			return "blocked", nil
		}
		info, err := confined.Lstat(name)
		if err != nil || !streamPrivateObject(filepath.Join(target, name), info, false) || !streamSingleLink(filepath.Join(target, name), info) || info.Size() < 0 || info.Size() > r.Bytes-total {
			return "blocked", nil
		}
		if info.ModTime().After(cutoff) {
			return "grace", nil
		}
		total += info.Size()
	}
	if total != r.Bytes {
		return "blocked", nil
	}
	after, err := dir.Stat()
	if err != nil || !sameManifestFile(initial, after) {
		return "blocked", nil
	}
	pathInfo, err := os.Lstat(target)
	if err != nil || !sameManifestFile(initial, pathInfo) || ctx.Err() != nil {
		return "blocked", nil
	}
	// Point-in-time observation only. In particular it is not a persisted
	// capability and must not be used to authorize a later namespace change.
	return "candidate", nil
}
