package clipboardstore

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/clipboard"
)

const streamOwnerPrefix = ".fabric-owner-v1-"
const maxStreamOwnerBytes = 4096
const maxStreamOwnerCandidates = 8

// A record describes a creation attempt and binds it to the staged directory
// identity before rename. It is provenance, not an exclusive ownership proof
// or a deletion permit: legacy programs, aliases, and open handles may still
// reference the target, and filesystem identifiers can be recycled.
type streamOwnerRecord struct {
	Version        int    `json:"version"`
	Digest         string `json:"digest"`
	Stage          string `json:"stage"`
	DirectoryID    string `json:"directory_id"`
	ManifestSHA256 string `json:"manifest_sha256"`
	Files          int    `json:"files"`
	Bytes          int64  `json:"bytes"`
	CreatedAtMS    int64  `json:"created_at_ms"`
}

type streamOwnerMember struct {
	Name string `json:"name"`
	Size int64  `json:"size"`
	Hash string `json:"blake3"`
}

func ownerRecordName(digest, stage string) string {
	return streamOwnerPrefix + digest + "-" + strings.TrimPrefix(stage, streamStageV2Prefix) + ".json"
}

func streamOwnerDigest(name string) string {
	if !strings.HasPrefix(name, streamOwnerPrefix) || !strings.HasSuffix(name, ".json") {
		return ""
	}
	tail := strings.TrimSuffix(strings.TrimPrefix(name, streamOwnerPrefix), ".json")
	digest, suffix, ok := strings.Cut(tail, "-")
	if !ok || digest != strings.ToLower(digest) || !isValidSHA256Hex(digest) || !streamStageV2Pattern.MatchString(streamStageV2Prefix+suffix) {
		return ""
	}
	return digest
}

// Open only a private real directory and bind its identity to the handle.
func readStreamDirectoryID(path string) (string, error) {
	if err := privateStreamDir(path); err != nil {
		return "", err
	}
	before, err := os.Lstat(path)
	if err != nil {
		return "", err
	}
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return "", err
	}
	if !actual.IsDir() || actual.Mode().Perm()&0077 != 0 || !os.SameFile(before, actual) {
		return "", errStageRootUnsafe
	}
	return streamDirectoryIdentity(f)
}

// recordStreamOwner writes a private, immutable per-attempt record before
// the no-replace rename. Separate names avoid one racing creator replacing
// another creator's evidence. Never create such a record for a reused target.
func recordStreamOwner(ctx context.Context, root, stage, target string, members []clipboard.StreamMember, hashes []string) (string, string, error) {
	if err := ctx.Err(); err != nil {
		return "", "", err
	}
	digest, stageName := filepath.Base(target), filepath.Base(stage)
	if filepath.Dir(target) != root || filepath.Dir(stage) != root || digest != strings.ToLower(digest) || !isValidSHA256Hex(digest) || !streamStageV2Pattern.MatchString(stageName) || len(members) == 0 || len(members) != len(hashes) {
		return "", "", errStageRootUnsafe
	}
	id, err := readStreamDirectoryID(stage)
	if err != nil {
		return "", "", err
	}
	manifest := make([]streamOwnerMember, len(members))
	var total int64
	for i, m := range members {
		if err := ctx.Err(); err != nil {
			return "", "", err
		}
		if !streamName(m.Name) || m.Size < 0 || m.Size > maxLegacyStreamBytes-total || !isValidSHA256Hex(hashes[i]) {
			return "", "", clipboard.ErrInvalidInput
		}
		total += m.Size
		manifest[i] = streamOwnerMember{m.Name, m.Size, hashes[i]}
	}
	sort.Slice(manifest, func(i, j int) bool { return manifest[i].Name < manifest[j].Name })
	encoded, err := json.Marshal(manifest)
	if err != nil {
		return "", "", err
	}
	sum := sha256.Sum256(encoded)
	record := streamOwnerRecord{1, digest, stageName, id, hex.EncodeToString(sum[:]), len(members), total, time.Now().UnixMilli()}
	data, err := json.Marshal(record)
	if err != nil {
		return "", "", err
	}
	if len(data) > maxStreamOwnerBytes {
		return "", "", clipboard.ErrInvalidInput
	}
	path := filepath.Join(root, ownerRecordName(digest, stageName))
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return "", "", err
	}
	_, err = f.Write(data)
	if err == nil {
		err = f.Sync()
	}
	err = errors.Join(err, f.Close())
	if err != nil {
		// Do not unlink an incomplete record: preserve evidence and fail closed.
		return "", "", err
	}
	return path, id, nil
}

func readStreamOwner(path string) (streamOwnerRecord, error) {
	var r streamOwnerRecord
	info, err := os.Lstat(path)
	if err != nil {
		return r, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0077 != 0 || info.Size() <= 0 || info.Size() > maxStreamOwnerBytes {
		return r, errStageLockUnsafe
	}
	f, err := os.Open(path)
	if err != nil {
		return r, err
	}
	defer f.Close()
	actual, err := f.Stat()
	if err != nil {
		return r, err
	}
	if !actual.Mode().IsRegular() || actual.Mode().Perm()&0077 != 0 || actual.Size() <= 0 || actual.Size() > maxStreamOwnerBytes || !os.SameFile(info, actual) {
		return r, errStageLockUnsafe
	}
	data, err := io.ReadAll(io.LimitReader(f, maxStreamOwnerBytes+1))
	if err != nil {
		return r, err
	}
	if len(data) > maxStreamOwnerBytes {
		return r, errStageLockUnsafe
	}
	if err = json.Unmarshal(data, &r); err != nil {
		return r, err
	}
	if r.Version != 1 || r.Digest != streamOwnerDigest(filepath.Base(path)) || !streamStageV2Pattern.MatchString(r.Stage) || ownerRecordName(r.Digest, r.Stage) != filepath.Base(path) || r.DirectoryID == "" || len(r.DirectoryID) > 256 || !isValidSHA256Hex(r.ManifestSHA256) || r.Files <= 0 || r.Bytes < 0 || r.Bytes > maxLegacyStreamBytes || r.CreatedAtMS <= 0 {
		return r, errStageLockUnsafe
	}
	return r, nil
}

// Remove only the record of our failed rename attempt, not any final content.
func discardStreamOwnerAttempt(path string) {
	if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
		slog.Warn("clipboard_stream_owner_attempt_cleanup_failed", "error", err)
	}
}

// auditStreamOwner compares provenance and a bounded content manifest.
// A match is not an authorization to delete or proof against external writers.
func auditStreamOwner(ctx context.Context, root, target string, names []string, budget *streamManifestBudget, progress *streamManifestProgress) string {
	if len(names) == 0 {
		return "unknown"
	}
	if ctx.Err() != nil {
		return "deferred"
	}
	if len(names) > maxStreamOwnerCandidates {
		return "conflict"
	}
	id, err := readStreamDirectoryID(target)
	if err != nil {
		return "conflict"
	}
	matched := 0
	var candidate streamOwnerRecord
	for _, name := range names {
		if ctx.Err() != nil {
			return "deferred"
		}
		r, err := readStreamOwner(filepath.Join(root, name))
		if err != nil {
			return "conflict"
		}
		if r.DirectoryID == id {
			matched++
			candidate = r
		}
	}
	if matched == 1 {
		return progress.verify(ctx, target, candidate, budget)
	}
	if matched > 1 {
		return "conflict"
	}
	return "unknown"
}
