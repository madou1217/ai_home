package clipboardstore

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/application/clipboard"
)

const streamQuarantinePrefix = ".fabric-quarantine-v1-"

var errStreamQuarantineConflict = errors.New("clipboard_stream_quarantine_conflict")

// The quarantine directory name is the durable state of an atomic namespace
// move. The original owner and intent records remain in the parent. No
// automatic sweep removes or moves quarantined packages.
func streamQuarantinePath(root, digest string) string {
	return filepath.Join(root, streamQuarantinePrefix+digest)
}
func validQuarantineDigest(digest string) bool {
	return digest == strings.ToLower(digest) && isValidSHA256Hex(digest)
}
func quarantineExists(root, digest string) (bool, error) {
	_, err := os.Lstat(streamQuarantinePath(root, digest))
	if errors.Is(err, os.ErrNotExist) {
		return false, nil
	}
	return err == nil, err
}

func quarantineOwner(ctx context.Context, root, digest string) (streamOwnerRecord, string, error) {
	var zero streamOwnerRecord
	if !validQuarantineDigest(digest) {
		return zero, "", errStreamQuarantineConflict
	}
	marker, err := os.Lstat(filepath.Join(root, streamIntentPrefix+digest))
	if err != nil || !validStreamIntent(filepath.Join(root, streamIntentPrefix+digest), marker) {
		return zero, "", errStreamQuarantineConflict
	}
	var name string
	if err := walkStreamDirectory(ctx, root, func(e os.DirEntry) error {
		if streamOwnerDigest(e.Name()) != digest {
			return nil
		}
		if name != "" {
			return errStreamQuarantineConflict
		}
		name = e.Name()
		return nil
	}); err != nil {
		return zero, "", err
	}
	if name == "" {
		return zero, "", errStreamQuarantineConflict
	}
	r, err := readStreamOwner(filepath.Join(root, name))
	if err != nil {
		return zero, "", err
	}
	return r, name, nil
}

// QuarantineStreamPublication is an explicit offline maintenance operation.
// Callers must stop other clients/old binaries and check external references.
// It never deletes content and is not called by the recovery worker.
func (s *Store) QuarantineStreamPublication(ctx context.Context, digest string) error {
	if !validQuarantineDigest(digest) {
		return errStreamQuarantineConflict
	}
	ctx, cancel := context.WithTimeout(ctx, streamMaintenanceTimeout)
	defer cancel()
	root := filepath.Join(s.blobs.aiHomeDir, "clipboard", "materialized")
	if err := validateStageRoot(root); err != nil {
		return err
	}
	lease, err := acquireStageLease(ctx, root, true)
	if err != nil {
		return err
	}
	defer lease.release()
	exists, err := quarantineExists(root, digest)
	if err != nil {
		return err
	}
	if exists {
		return errStreamQuarantineConflict
	}
	target := filepath.Join(root, digest)
	r, name, err := quarantineOwner(ctx, root, digest)
	if err != nil {
		return err
	}
	budget := streamMaintenanceManifestBudget()
	if status := verifyStreamManifest(ctx, target, r, &budget); status != "matching" {
		return fmt.Errorf("clipboard_stream_quarantine_manifest_%s", status)
	}
	// BEGIN IMMEDIATE blocks all other SQLite history writers through the
	// final reference audit and rename. No history mutations are made.
	tx, err := s.db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	var found int
	err = tx.QueryRowContext(ctx, "SELECT 1 FROM clipboard_items WHERE sha256 = ?", digest).Scan(&found)
	if err == nil {
		return errStreamQuarantineConflict
	}
	if !errors.Is(err, sql.ErrNoRows) {
		return err
	}
	scan, err := scanStreamReferencesWith(ctx, root, tx)
	if err != nil {
		return err
	}
	refs := &scan
	marker, err := os.Lstat(filepath.Join(root, streamIntentPrefix+digest))
	if err != nil || !validStreamIntent(filepath.Join(root, streamIntentPrefix+digest), marker) {
		return errStreamQuarantineConflict
	}
	left := streamManifestSweepFiles
	state, err := s.classifyStreamOrphan(ctx, root, target, marker, []string{name}, &refs, &left)
	if err != nil {
		return err
	}
	if state != "candidate" {
		return fmt.Errorf("clipboard_stream_quarantine_%s", state)
	}
	// Reverify after the reference scan before moving; no earlier success
	// verdict authorizes a namespace change. Rehash continuously under the
	// maintenance deadline and full-package limit.
	budget = streamMaintenanceManifestBudget()
	if status := verifyStreamManifest(ctx, target, r, &budget); status != "matching" {
		return fmt.Errorf("clipboard_stream_quarantine_manifest_%s", status)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	return moveStreamQuarantine(ctx, root, target, streamQuarantinePath(root, digest))
}

// RestoreStreamPublication restores a named quarantine explicitly, with no
// overwrite. References to the original path do not prevent restoration.
func (s *Store) RestoreStreamPublication(ctx context.Context, digest string) error {
	if !validQuarantineDigest(digest) {
		return errStreamQuarantineConflict
	}
	ctx, cancel := context.WithTimeout(ctx, streamMaintenanceTimeout)
	defer cancel()
	root := filepath.Join(s.blobs.aiHomeDir, "clipboard", "materialized")
	if err := validateStageRoot(root); err != nil {
		return err
	}
	lease, err := acquireStageLease(ctx, root, true)
	if err != nil {
		return err
	}
	defer lease.release()
	restored, err := restoreStreamQuarantine(ctx, root, filepath.Join(root, digest), nil, nil, nil)
	if err != nil {
		return err
	}
	if !restored {
		return errStreamQuarantineConflict
	}
	return nil
}

// restoreStreamQuarantine is also called by the prepared publication path,
// under its existing shared/exclusive lease. For a retry, verify the incoming
// member manifest against the actual quarantined bytes before moving.
func restoreStreamQuarantine(ctx context.Context, root, target string, members []clipboard.StreamMember, hashes []string, buf []byte) (bool, error) {
	digest := filepath.Base(target)
	if filepath.Dir(target) != root || !validQuarantineDigest(digest) {
		return false, errStreamQuarantineConflict
	}
	exists, err := quarantineExists(root, digest)
	if err != nil || !exists {
		return false, err
	}
	ctx, cancel := context.WithTimeout(ctx, streamMaintenanceTimeout)
	defer cancel()
	if _, err = os.Lstat(target); !errors.Is(err, os.ErrNotExist) {
		return false, errStreamQuarantineConflict
	}
	r, _, err := quarantineOwner(ctx, root, digest)
	if err != nil {
		return false, err
	}
	q := streamQuarantinePath(root, digest)
	budget := streamMaintenanceManifestBudget()
	if status := verifyStreamManifest(ctx, q, r, &budget); status != "matching" {
		return false, fmt.Errorf("clipboard_stream_quarantine_manifest_%s", status)
	}
	if members != nil {
		if err := verifyExistingStream(ctx, q, members, hashes, buf); err != nil {
			return false, err
		}
	}
	if err := ctx.Err(); err != nil {
		return false, err
	}
	if err := moveStreamQuarantine(ctx, root, q, target); err != nil {
		return false, err
	}
	return true, nil
}

// Both names are siblings; a post-rename sync failure is explicitly
// ambiguous durability, not permission to undo or remove either directory.
func moveStreamQuarantine(ctx context.Context, root, from, to string) error {
	if err := syncStreamDirectory(from); err != nil {
		return err
	}
	if err := syncStreamDirectory(root); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if err := renameStreamNoReplace(from, to); err != nil {
		return err
	}
	if err := syncStreamDirectory(root); err != nil {
		return fmt.Errorf("clipboard_stream_namespace_moved_sync_unconfirmed: %w", err)
	}
	return nil
}
