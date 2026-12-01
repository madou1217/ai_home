package clipboardstore

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
)

// streamReadDirBatch bounds how many directory entries are materialized per
// ReadDir call so a large stage directory is not read in one allocation.
const streamReadDirBatch = 256

// walkStreamDirectory visits every entry in a private stream directory without
// sorting or mutating it. The directory identity is verified before and after
// the walk, so a replaced directory is reported instead of silently walked.
//
// The caller owns change handling: the directory is not a snapshot and the
// visitor may remove a stage under an exclusive lease, which is why no
// post-walk entry assumptions are made here.
func walkStreamDirectory(ctx context.Context, path string, visit func(os.DirEntry) error) error {
	if err := privateStreamDir(path); err != nil {
		return err
	}

	before, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("clipboardstore: stat stream directory %q: %w", path, err)
	}
	if !before.IsDir() {
		return fmt.Errorf("clipboardstore: stream path %q is not a directory", path)
	}
	if !streamDirPrivatePerms(before.Mode()) {
		return fmt.Errorf("clipboardstore: stream directory %q has non-private permissions %v", path, before.Mode().Perm())
	}

	f, err := os.Open(path)
	if err != nil {
		return fmt.Errorf("clipboardstore: open stream directory %q: %w", path, err)
	}
	defer func() {
		_ = f.Close()
	}()

	opened, err := f.Stat()
	if err != nil {
		return fmt.Errorf("clipboardstore: stat opened stream directory %q: %w", path, err)
	}
	if !opened.IsDir() {
		return fmt.Errorf("clipboardstore: opened stream path %q is not a directory", path)
	}
	if !os.SameFile(before, opened) {
		return fmt.Errorf("clipboardstore: stream directory %q changed identity while opening", path)
	}
	if !streamDirPrivatePerms(opened.Mode()) {
		return fmt.Errorf("clipboardstore: opened stream directory %q has non-private permissions %v", path, opened.Mode().Perm())
	}

	for {
		if err := ctx.Err(); err != nil {
			return err
		}

		entries, readErr := f.ReadDir(streamReadDirBatch)
		for _, entry := range entries {
			if err := ctx.Err(); err != nil {
				return err
			}
			if err := visit(entry); err != nil {
				return err
			}
		}

		if readErr != nil {
			if errors.Is(readErr, io.EOF) {
				break
			}
			return fmt.Errorf("clipboardstore: read stream directory %q: %w", path, readErr)
		}
	}

	after, err := os.Lstat(path)
	if err != nil {
		return fmt.Errorf("clipboardstore: restat stream directory %q: %w", path, err)
	}
	if !after.IsDir() {
		return fmt.Errorf("clipboardstore: stream path %q is no longer a directory", path)
	}
	if !os.SameFile(opened, after) {
		return fmt.Errorf("clipboardstore: stream directory %q changed identity during walk", path)
	}
	if !streamDirPrivatePerms(after.Mode()) {
		return fmt.Errorf("clipboardstore: stream directory %q lost private permissions during walk", path)
	}

	return ctx.Err()
}

// streamDirPrivatePerms reports whether a directory mode grants no access to
// group or other, which is required for stream stage directories.
func streamDirPrivatePerms(mode os.FileMode) bool {
	return mode.IsDir() && mode.Perm()&0o077 == 0
}
