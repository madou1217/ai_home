package clipboardstore

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const streamIntentPrefix = ".fabric-publish-v1-"

func validStreamIntent(path string, info os.FileInfo) bool {
	return streamPrivateObject(path, info, false) && info.Size() == 0
}

// markStreamIntent records that publication may have reached the shared
// namespace. Its existence never establishes exclusive ownership of a target.
func markStreamIntent(root, target string) error {
	digest := filepath.Base(target)
	if !isValidSHA256Hex(digest) || filepath.Dir(target) != root {
		return errStageRootUnsafe
	}
	if err := privateStreamDir(root); err != nil {
		return err
	}
	path := filepath.Join(root, streamIntentPrefix+digest)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		info, e := os.Lstat(path)
		if e != nil {
			return e
		}
		if !validStreamIntent(path, info) {
			return errStageLockUnsafe
		}
		return nil
	}
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// settleStreamIntent removes only the marker, never the shared package.
func settleStreamIntent(root, digest string) error {
	if !isValidSHA256Hex(digest) {
		return errStageRootUnsafe
	}
	if err := privateStreamDir(root); err != nil {
		return err
	}
	path := filepath.Join(root, streamIntentPrefix+digest)
	info, err := os.Lstat(path)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if !validStreamIntent(path, info) {
		return errStageLockUnsafe
	}
	if err := os.Remove(path); err != nil {
		return err
	}
	return syncStreamDirectory(root)
}

// reconcileStreamIntents deliberately does not infer exclusive ownership from
// a missing history row. Legacy materializers and local file references may
// use the same directory. Leave unresolved packages and markers intact.
func (s *Store) reconcileStreamIntents(ctx context.Context) error {
	root := filepath.Join(s.blobs.aiHomeDir, "clipboard", "materialized")
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return err
	}
	if err := validateStageRoot(root); err != nil {
		return err
	}
	lease, err := tryAcquireStageLease(root, true)
	if errors.Is(err, errStageLockBusy) {
		return nil
	}
	if err != nil {
		return err
	}
	defer lease.release()
	before, err := os.Lstat(root)
	if err != nil {
		return err
	}
	pending := make(map[string]bool)
	if err := walkStreamDirectory(ctx, root, func(entry os.DirEntry) error {
		name := entry.Name()
		if strings.HasPrefix(name, streamIntentPrefix) {
			digest := strings.TrimPrefix(name, streamIntentPrefix)
			if isValidSHA256Hex(digest) {
				pending[digest] = true
			}
		}
		return nil
	}); err != nil {
		return err
	}
	if len(pending) == 0 {
		s.manifestProgress.prune(pending)
		s.intentSchedule.next(nil)
		return nil
	}
	owners := make(map[string][]string)
	// A second bounded-allocation traversal indexes only pending owners.
	// Do not reconcile from an incomplete or observably changed root.
	if err := walkStreamDirectory(ctx, root, func(entry os.DirEntry) error {
		name := entry.Name()
		if digest := streamOwnerDigest(name); pending[digest] && len(owners[digest]) <= maxStreamOwnerCandidates {
			owners[digest] = append(owners[digest], name)
		}
		return nil
	}); err != nil {
		return err
	}
	after, err := os.Lstat(root)
	if err != nil {
		return err
	}
	if !sameManifestFile(before, after) {
		return errStageRootUnsafe
	}
	if change, ok := streamManifestChange(before); ok {
		if later, ok := streamManifestChange(after); !ok || later != change {
			return errStageRootUnsafe
		}
	}
	s.manifestProgress.prune(pending)
	matchingOwners, unknownOwners, conflictingOwners, deferredOwners := 0, 0, 0, 0
	budget := streamManifestBudget{Bytes: streamManifestSweepBytes, Files: streamManifestSweepFiles}
	auditCtx, auditCancel := context.WithTimeout(ctx, time.Second)
	defer auditCancel()
	unresolved, referencedMissing, otherSHAMissing, softDeletedMissing, incompleteAudit := 0, 0, 0, 0, false
	var firstUnresolved string
	orphanCandidates, orphanGrace, orphanReferenced, orphanBlocked := 0, 0, 0, 0
	orphanMetadataLeft := streamManifestSweepFiles
	var firstOrphanCandidate string
	quarantinePending := 0

	// Lazily inspect all path references only when an absent target might
	// otherwise lose its last publication intent. No external paths are read.
	var refs *streamReferences
	for _, digest := range s.intentSchedule.next(pending) {
		if err := ctx.Err(); err != nil {
			return err
		}
		name := streamIntentPrefix + digest
		info, err := os.Lstat(filepath.Join(root, name))
		if err != nil {
			return err
		}
		if !validStreamIntent(filepath.Join(root, name), info) {
			continue
		}
		// A quarantined generation (even a malformed object at that exact
		// path) retains its intent and provenance. Never auto-settle it.
		quarantined, err := quarantineExists(root, digest)
		if err != nil {
			return err
		}
		if quarantined {
			s.manifestProgress.forget(digest)
			unresolved++
			if firstUnresolved == "" {
				firstUnresolved = digest
			}
			quarantinePending++
			continue
		}
		target := filepath.Join(root, digest)
		var kind, filesJSON string
		var materialized int
		var byteSize int64
		err = s.db.QueryRowContext(ctx, `SELECT kind, CASE WHEN length(CAST(files_json AS BLOB)) <= 8388608 THEN files_json ELSE 'null' END, materialized, byte_size FROM clipboard_items WHERE sha256 = ?`, digest).Scan(&kind, &filesJSON, &materialized, &byteSize)
		found := err == nil
		if err != nil && !errors.Is(err, sql.ErrNoRows) {
			return err
		}
		var paths []string
		validPaths := found && kind == "file" && materialized == 1 && json.Unmarshal([]byte(filesJSON), &paths) == nil && len(paths) > 0
		_, err = os.Lstat(target)
		missing := errors.Is(err, os.ErrNotExist)
		if err != nil && !missing {
			return err
		}
		settled := false
		if missing && !found {
			if refs == nil {
				scan, err := s.scanStreamReferences(ctx, root)
				if err != nil {
					return err
				}
				refs = &scan
			}
			incompleteAudit = refs.Incomplete
			settled = !refs.blocksMissing(digest)
			if !settled && (refs.AncestorRows > 0 || refs.ByDigest[digest].Rows > 0) {
				referencedMissing++
				if refs.ByDigest[digest].OtherSHA > 0 {
					otherSHAMissing++
				}
				if refs.ByDigest[digest].SoftDeleted > 0 {
					softDeletedMissing++
				}
			}
		} else if !missing && validPaths {
			settled = completeStreamHistory(ctx, target, paths, byteSize)
		}
		// Previously committed old directories without creation evidence keep
		// metadata-only reconciliation. A recorded generation must also pass
		// content verification before its pending intent can be settled.
		ownerState := "unknown"
		if !missing && (!settled || len(owners[digest]) > 0) {
			ownerState = auditStreamOwner(auditCtx, root, target, owners[digest], &budget, &s.manifestProgress)
			if len(owners[digest]) > 0 && ownerState != "matching" {
				settled = false
			}
		}
		if !found && !missing && ownerState == "matching" {
			eligibility, err := s.classifyStreamOrphan(auditCtx, root, target, info, owners[digest], &refs, &orphanMetadataLeft)
			if err != nil {
				// A reference scan error must not turn into eligibility.
				// Preserve the intent and continue other non-destructive checks.
				slog.Warn("clipboard_stream_orphan_audit_failed", "error", err)
			}
			switch eligibility {
			case "candidate":
				orphanCandidates++
				if firstOrphanCandidate == "" {
					firstOrphanCandidate = digest
				}
			case "grace":
				orphanGrace++
			case "referenced":
				orphanReferenced++
			default:
				orphanBlocked++
			}
		}
		if settled || ownerState != "deferred" {
			s.manifestProgress.forget(digest)
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if settled {
			if err := settleStreamIntent(root, digest); err != nil {
				return err
			}
		} else {
			unresolved++
			if !missing {
				switch ownerState {
				case "matching":
					matchingOwners++
				case "conflict":
					conflictingOwners++
				case "deferred":
					deferredOwners++
				default:
					unknownOwners++
				}
			}
			if firstUnresolved == "" {
				firstUnresolved = digest
			}
		}
	}
	if unresolved > 0 {
		slog.Warn("clipboard_stream_publication_unresolved", "count", unresolved, "first_digest", firstUnresolved, "referenced_missing", referencedMissing, "other_sha_missing", otherSHAMissing, "soft_deleted_missing", softDeletedMissing, "reference_audit_incomplete", incompleteAudit, "owner_matching", matchingOwners, "owner_unknown", unknownOwners, "owner_conflict", conflictingOwners, "owner_deferred", deferredOwners, "orphan_candidates", orphanCandidates, "first_orphan_candidate", firstOrphanCandidate, "orphan_grace", orphanGrace, "orphan_referenced", orphanReferenced, "orphan_blocked", orphanBlocked, "quarantine_pending", quarantinePending)
	}
	return nil
}

// A committed history row must account for the whole package, not just a
// subset of files. This is metadata reconciliation, not a payload rehash.
func completeStreamHistory(ctx context.Context, target string, paths []string, byteSize int64) bool {
	if privateStreamDir(target) != nil || len(paths) == 0 || byteSize < 0 {
		return false
	}
	names := make(map[string]bool)
	if err := walkStreamDirectory(ctx, target, func(entry os.DirEntry) error {
		if len(names) >= len(paths) {
			return errStageRootUnsafe
		}
		names[entry.Name()] = true
		return nil
	}); err != nil || len(names) != len(paths) {
		return false
	}
	var total int64
	for _, path := range paths {
		if ctx.Err() != nil {
			return false
		}
		if !filepath.IsAbs(path) || filepath.Clean(path) != path || filepath.Dir(path) != target || !names[filepath.Base(path)] {
			return false
		}
		delete(names, filepath.Base(path))
		info, err := os.Lstat(path)
		if err != nil || !streamPrivateObject(path, info, false) || info.Size() < 0 || info.Size() > byteSize-total {
			return false
		}
		total += info.Size()
	}
	return len(names) == 0 && total == byteSize
}
