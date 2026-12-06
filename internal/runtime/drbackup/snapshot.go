// Package drbackup implements atomic, SHA-256 verified disaster-recovery
// snapshots and restores for an AIH_HOME directory.
package drbackup

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"time"
)

const (
	ManifestFileName      = "manifest.json"
	ManifestSchemaVersion = 1
)

// SnapshotFile describes one captured artifact inside a DR snapshot.
type SnapshotFile struct {
	LogicalPath  string `json:"logicalPath"`
	SnapshotPath string `json:"snapshotPath"`
	Kind         string `json:"kind"` // "sqlite" or "json"
	Size         int64  `json:"size"`
	SHA256       string `json:"sha256"`
	SQLiteSchema int64  `json:"sqliteSchemaVersion,omitempty"`
	SQLiteCheck  string `json:"sqliteQuickCheck,omitempty"`
}

// Manifest is the authoritative integrity manifest stored in snapshotDir/manifest.json.
type Manifest struct {
	SchemaVersion int            `json:"schemaVersion"`
	CreatedAt     time.Time      `json:"createdAt"`
	HostOS        string         `json:"hostOs"`
	HostArch      string         `json:"hostArch"`
	SourceAIHome  string         `json:"sourceAiHome"`
	Files         []SnapshotFile `json:"files"`
	Metadata      map[string]any `json:"metadata,omitempty"`
}

// VerifyResult reports the verification status of every file in a snapshot.
type VerifyResult struct {
	OK           bool     `json:"ok"`
	SnapshotDir  string   `json:"snapshotDir"`
	Manifest     Manifest `json:"manifest"`
	CheckedFiles int      `json:"checkedFiles"`
	Errors       []string `json:"errors,omitempty"`
}

// RestoreResult reports the outcome of an atomic DR snapshot restore.
type RestoreResult struct {
	OK                  bool     `json:"ok"`
	SnapshotDir         string   `json:"snapshotDir"`
	TargetAIHome        string   `json:"targetAiHome"`
	PreRestoreBackupDir string   `json:"preRestoreBackupDir"`
	RestoredFiles       []string `json:"restoredFiles"`
	Manifest            Manifest `json:"manifest"`
}

type targetSpec struct {
	logicalPath string
	kind        string
}

var snapshotTargets = []targetSpec{
	{logicalPath: "aih.db", kind: "sqlite"},
	{logicalPath: "network-fabric/identity.db", kind: "sqlite"},
	{logicalPath: "plugins/trusted-keys.json", kind: "json"},
	{logicalPath: "distribution-install.json", kind: "json"},
}

// CreateSnapshot atomically creates a verified DR snapshot of aiHome at outputDir.
// It uses SQLite VACUUM INTO for consistent online database copies, writes all
// SHA-256 digests and schema metadata to manifest.json, and renames the staging
// directory into place atomically.
func CreateSnapshot(ctx context.Context, aiHome, outputDir string) (Manifest, error) {
	homeAbs, err := resolveExistingDir(aiHome)
	if err != nil {
		return Manifest{}, fmt.Errorf("invalid aiHome: %w", err)
	}
	outTrim := strings.TrimSpace(outputDir)
	if outTrim == "" {
		return Manifest{}, errors.New("snapshot output directory is required")
	}
	outAbs, err := filepath.Abs(outTrim)
	if err != nil {
		return Manifest{}, err
	}
	outAbs = filepath.Clean(outAbs)
	if _, err := os.Lstat(outAbs); err == nil {
		return Manifest{}, fmt.Errorf("snapshot output directory already exists: %s", outAbs)
	} else if !errors.Is(err, os.ErrNotExist) {
		return Manifest{}, err
	}

	parent := filepath.Dir(outAbs)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return Manifest{}, fmt.Errorf("create snapshot parent directory: %w", err)
	}
	staging, err := os.MkdirTemp(parent, ".aih-dr-snapshot-*")
	if err != nil {
		return Manifest{}, fmt.Errorf("create snapshot staging directory: %w", err)
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(staging)
		}
	}()
	if err := os.Chmod(staging, 0o700); err != nil {
		return Manifest{}, err
	}

	manifest := Manifest{
		SchemaVersion: ManifestSchemaVersion,
		CreatedAt:     time.Now().UTC(),
		HostOS:        runtime.GOOS,
		HostArch:      runtime.GOARCH,
		SourceAIHome:  homeAbs,
		Files:         make([]SnapshotFile, 0, len(snapshotTargets)),
		Metadata: map[string]any{
			"sqliteCopyMode": "vacuum_into",
		},
	}

	for _, target := range snapshotTargets {
		if err := ctx.Err(); err != nil {
			return Manifest{}, err
		}
		src := filepath.Join(homeAbs, filepath.FromSlash(target.logicalPath))
		info, statErr := os.Stat(src)
		if errors.Is(statErr, os.ErrNotExist) {
			continue
		}
		if statErr != nil {
			return Manifest{}, fmt.Errorf("stat %s: %w", target.logicalPath, statErr)
		}
		if !info.Mode().IsRegular() {
			return Manifest{}, fmt.Errorf("expected regular file at %s", src)
		}

		snapRel := filepath.ToSlash(filepath.Join("files", filepath.FromSlash(target.logicalPath)))
		dst := filepath.Join(staging, filepath.FromSlash(snapRel))
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			return Manifest{}, err
		}

		entry := SnapshotFile{
			LogicalPath:  target.logicalPath,
			SnapshotPath: snapRel,
			Kind:         target.kind,
		}
		switch target.kind {
		case "sqlite":
			schemaVer, check, copyErr := copySQLiteConsistent(ctx, src, dst)
			if copyErr != nil {
				return Manifest{}, copyErr
			}
			entry.SQLiteSchema = schemaVer
			entry.SQLiteCheck = check
		case "json":
			raw, readErr := os.ReadFile(src)
			if readErr != nil {
				return Manifest{}, fmt.Errorf("read %s: %w", target.logicalPath, readErr)
			}
			if !json.Valid(raw) {
				return Manifest{}, fmt.Errorf("invalid JSON in %s", target.logicalPath)
			}
			if err := writeFileSynced(dst, raw, 0o600); err != nil {
				return Manifest{}, err
			}
		default:
			if err := copyFileSynced(src, dst, 0o600); err != nil {
				return Manifest{}, err
			}
		}

		size, digest, hashErr := fileSizeAndSHA256(dst)
		if hashErr != nil {
			return Manifest{}, hashErr
		}
		entry.Size = size
		entry.SHA256 = digest
		manifest.Files = append(manifest.Files, entry)
	}

	if len(manifest.Files) == 0 {
		return Manifest{}, fmt.Errorf("no snapshot artifacts found under %s", homeAbs)
	}

	encoded, err := json.MarshalIndent(manifest, "", "  ")
	if err != nil {
		return Manifest{}, err
	}
	encoded = append(encoded, '\n')
	if err := writeFileSynced(filepath.Join(staging, ManifestFileName), encoded, 0o600); err != nil {
		return Manifest{}, err
	}

	if err := os.Rename(staging, outAbs); err != nil {
		return Manifest{}, fmt.Errorf("commit snapshot directory: %w", err)
	}
	committed = true
	return manifest, nil
}

// VerifySnapshot validates manifest schema, path safety, exact SHA-256 hashes,
// JSON syntax, and SQLite PRAGMA quick_check for every file in snapshotDir.
func VerifySnapshot(snapshotDir string) (VerifyResult, error) {
	dirAbs, err := resolveExistingDir(snapshotDir)
	if err != nil {
		return VerifyResult{}, fmt.Errorf("invalid snapshot directory: %w", err)
	}
	result := VerifyResult{SnapshotDir: dirAbs}
	manifestPath := filepath.Join(dirAbs, ManifestFileName)
	raw, err := os.ReadFile(manifestPath)
	if err != nil {
		return result, fmt.Errorf("read snapshot manifest: %w", err)
	}
	var manifest Manifest
	if err := json.Unmarshal(raw, &manifest); err != nil {
		return result, fmt.Errorf("parse snapshot manifest: %w", err)
	}
	result.Manifest = manifest
	if manifest.SchemaVersion != ManifestSchemaVersion {
		return result, fmt.Errorf("unsupported snapshot schemaVersion: %d", manifest.SchemaVersion)
	}
	if len(manifest.Files) == 0 {
		return result, errors.New("snapshot manifest contains no files")
	}

	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()

	for _, entry := range manifest.Files {
		if !isSafeRelativePath(entry.LogicalPath) || !isSafeRelativePath(entry.SnapshotPath) {
			result.Errors = append(result.Errors, fmt.Sprintf("unsafe path in manifest: logical=%q snapshot=%q", entry.LogicalPath, entry.SnapshotPath))
			continue
		}
		if !isAllowedSnapshotLogicalPath(entry.LogicalPath, entry.Kind) {
			result.Errors = append(result.Errors, fmt.Sprintf("disallowed logical path in manifest: %q (kind=%q)", entry.LogicalPath, entry.Kind))
			continue
		}
		filePath := filepath.Join(dirAbs, filepath.FromSlash(entry.SnapshotPath))
		if err := ensureNoSymlinkPathWithin(dirAbs, filePath); err != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("unsafe snapshot file path %s: %v", entry.SnapshotPath, err))
			continue
		}
		info, statErr := os.Lstat(filePath)
		if statErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("missing snapshot file %s: %v", entry.SnapshotPath, statErr))
			continue
		}
		if info.Mode()&os.ModeSymlink != 0 || !info.Mode().IsRegular() {
			result.Errors = append(result.Errors, fmt.Sprintf("snapshot file is not a regular file: %s", entry.SnapshotPath))
			continue
		}
		size, digest, hashErr := fileSizeAndSHA256(filePath)
		if hashErr != nil {
			result.Errors = append(result.Errors, fmt.Sprintf("hash %s: %v", entry.SnapshotPath, hashErr))
			continue
		}
		if size != entry.Size {
			result.Errors = append(result.Errors, fmt.Sprintf("size mismatch for %s: got %d, want %d", entry.LogicalPath, size, entry.Size))
			continue
		}
		if !strings.EqualFold(digest, entry.SHA256) {
			result.Errors = append(result.Errors, fmt.Sprintf("sha256 mismatch for %s: got %s, want %s", entry.LogicalPath, digest, entry.SHA256))
			continue
		}
		switch entry.Kind {
		case "sqlite":
			check, checkErr := QuickCheckSQLite(ctx, filePath)
			if checkErr != nil || !strings.EqualFold(check, "ok") {
				result.Errors = append(result.Errors, fmt.Sprintf("sqlite integrity check failed for %s: %q (%v)", entry.LogicalPath, check, checkErr))
				continue
			}
		case "json":
			data, readErr := os.ReadFile(filePath)
			if readErr != nil || !json.Valid(data) {
				result.Errors = append(result.Errors, fmt.Sprintf("invalid JSON in snapshot file %s", entry.LogicalPath))
				continue
			}
		}
		result.CheckedFiles++
	}

	if len(result.Errors) > 0 {
		result.OK = false
		return result, fmt.Errorf("snapshot verification failed (%d error(s)): %s", len(result.Errors), strings.Join(result.Errors, "; "))
	}
	result.OK = true
	return result, nil
}

// RestoreSnapshot verifies every SHA-256 in snapshotDir before touching
// targetAIHome, saves pre-restore copies of existing files, and restores
// each artifact atomically via sibling temp files + rename.
func RestoreSnapshot(ctx context.Context, snapshotDir, targetAIHome string) (RestoreResult, error) {
	verified, err := VerifySnapshot(snapshotDir)
	if err != nil {
		return RestoreResult{}, err
	}
	targetTrim := strings.TrimSpace(targetAIHome)
	if targetTrim == "" {
		return RestoreResult{}, errors.New("target AIH home directory is required")
	}
	targetAbs, err := filepath.Abs(targetTrim)
	if err != nil {
		return RestoreResult{}, err
	}
	targetAbs = filepath.Clean(targetAbs)
	if err := os.MkdirAll(targetAbs, 0o700); err != nil {
		return RestoreResult{}, fmt.Errorf("create target AIH home: %w", err)
	}

	var nonce [4]byte
	_, _ = rand.Read(nonce[:])
	preBackup := filepath.Join(targetAbs, fmt.Sprintf(".pre-restore-%s-%s", time.Now().UTC().Format("20060102T150405Z"), hex.EncodeToString(nonce[:])))
	if err := os.MkdirAll(preBackup, 0o700); err != nil {
		return RestoreResult{}, fmt.Errorf("create pre-restore backup directory: %w", err)
	}

	// Step 1: Back up any existing files (including SQLite WAL/SHM/journal sidecars).
	type savedEntry struct {
		targetPath string
		backupPath string
		existed    bool
	}
	saved := make([]savedEntry, 0, len(verified.Manifest.Files)*2)
	backupOne := func(logicalRel string) error {
		dst := filepath.Join(targetAbs, filepath.FromSlash(logicalRel))
		if err := ensureNoSymlinkPathWithin(targetAbs, dst); err != nil {
			return fmt.Errorf("unsafe restore target path %s: %w", logicalRel, err)
		}
		info, statErr := os.Lstat(dst)
		if errors.Is(statErr, os.ErrNotExist) {
			saved = append(saved, savedEntry{targetPath: dst, existed: false})
			return nil
		}
		if statErr != nil {
			return statErr
		}
		if !info.Mode().IsRegular() {
			return fmt.Errorf("refusing to overwrite non-regular target file: %s", dst)
		}
		bak := filepath.Join(preBackup, filepath.FromSlash(logicalRel))
		if err := os.MkdirAll(filepath.Dir(bak), 0o700); err != nil {
			return err
		}
		if err := copyFileSynced(dst, bak, 0o600); err != nil {
			return fmt.Errorf("backup pre-restore file %s: %w", logicalRel, err)
		}
		saved = append(saved, savedEntry{targetPath: dst, backupPath: bak, existed: true})
		return nil
	}
	for _, entry := range verified.Manifest.Files {
		if err := ctx.Err(); err != nil {
			return RestoreResult{}, err
		}
		if err := backupOne(entry.LogicalPath); err != nil {
			return RestoreResult{}, err
		}
		if entry.Kind == "sqlite" {
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				_ = backupOne(entry.LogicalPath + suffix)
			}
		}
	}

	// Step 2: Stage every file beside its destination and rename atomically.
	rollback := func() {
		for _, item := range saved {
			if item.existed {
				_ = copyFileAtomic(item.backupPath, item.targetPath, 0o600)
			} else {
				_ = os.Remove(item.targetPath)
			}
		}
	}

	restored := make([]string, 0, len(verified.Manifest.Files))
	for _, entry := range verified.Manifest.Files {
		if err := ctx.Err(); err != nil {
			rollback()
			return RestoreResult{}, err
		}
		src := filepath.Join(verified.SnapshotDir, filepath.FromSlash(entry.SnapshotPath))
		dst := filepath.Join(targetAbs, filepath.FromSlash(entry.LogicalPath))
		if err := ensureNoSymlinkPathWithin(targetAbs, dst); err != nil {
			rollback()
			return RestoreResult{}, fmt.Errorf("unsafe restore target path %s: %w", entry.LogicalPath, err)
		}
		if err := os.MkdirAll(filepath.Dir(dst), 0o700); err != nil {
			rollback()
			return RestoreResult{}, err
		}
		if err := ensureNoSymlinkPathWithin(targetAbs, dst); err != nil {
			rollback()
			return RestoreResult{}, fmt.Errorf("unsafe restore target path after mkdir %s: %w", entry.LogicalPath, err)
		}
		if err := copyFileAtomic(src, dst, 0o600); err != nil {
			rollback()
			return RestoreResult{}, fmt.Errorf("restore %s: %w", entry.LogicalPath, err)
		}
		if entry.Kind == "sqlite" {
			// Clear stale WAL/SHM/journal sidecars from the previous database instance.
			for _, suffix := range []string{"-wal", "-shm", "-journal"} {
				_ = os.Remove(dst + suffix)
			}
		}
		size, digest, hashErr := fileSizeAndSHA256(dst)
		if hashErr != nil || size != entry.Size || !strings.EqualFold(digest, entry.SHA256) {
			rollback()
			return RestoreResult{}, fmt.Errorf("post-restore verification failed for %s", entry.LogicalPath)
		}
		restored = append(restored, entry.LogicalPath)
	}

	return RestoreResult{
		OK:                  true,
		SnapshotDir:         verified.SnapshotDir,
		TargetAIHome:        targetAbs,
		PreRestoreBackupDir: preBackup,
		RestoredFiles:       restored,
		Manifest:            verified.Manifest,
	}, nil
}

func resolveExistingDir(path string) (string, error) {
	trimmed := strings.TrimSpace(path)
	if trimmed == "" {
		return "", errors.New("path is empty")
	}
	abs, err := filepath.Abs(trimmed)
	if err != nil {
		return "", err
	}
	info, err := os.Stat(abs)
	if err != nil {
		return "", err
	}
	if !info.IsDir() {
		return "", fmt.Errorf("not a directory: %s", abs)
	}
	return filepath.Clean(abs), nil
}

func isAllowedSnapshotLogicalPath(logicalRel, kind string) bool {
	cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(logicalRel)))
	for _, spec := range snapshotTargets {
		if cleaned == spec.logicalPath && (kind == "" || kind == spec.kind) {
			return true
		}
	}
	return false
}

func ensureNoSymlinkPathWithin(baseAbs, targetAbs string) error {
	rel, err := filepath.Rel(baseAbs, targetAbs)
	if err != nil || rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return errors.New("path escapes root directory")
	}
	cur := baseAbs
	for _, seg := range strings.Split(rel, string(filepath.Separator)) {
		if seg == "" || seg == "." {
			continue
		}
		cur = filepath.Join(cur, seg)
		info, statErr := os.Lstat(cur)
		if errors.Is(statErr, os.ErrNotExist) {
			return nil
		}
		if statErr != nil {
			return statErr
		}
		if info.Mode()&os.ModeSymlink != 0 {
			return fmt.Errorf("symlink component rejected: %s", seg)
		}
	}
	if evalBase, err := filepath.EvalSymlinks(baseAbs); err == nil {
		if evalParent, err := filepath.EvalSymlinks(filepath.Dir(targetAbs)); err == nil {
			if pRel, err := filepath.Rel(evalBase, evalParent); err != nil || pRel == ".." || strings.HasPrefix(pRel, ".."+string(filepath.Separator)) {
				return errors.New("resolved parent escapes root directory")
			}
		}
	}
	return nil
}

func isSafeRelativePath(rel string) bool {
	if rel == "" || strings.ContainsAny(rel, ":\x00") || filepath.VolumeName(rel) != "" || strings.HasPrefix(rel, "/") || strings.HasPrefix(rel, "\\") || filepath.IsAbs(rel) {
		return false
	}
	cleaned := filepath.ToSlash(filepath.Clean(filepath.FromSlash(rel)))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, "../") || strings.Contains(cleaned, "/../") {
		return false
	}
	return true
}

func fileSizeAndSHA256(path string) (int64, string, error) {
	f, err := os.Open(path)
	if err != nil {
		return 0, "", err
	}
	defer func() { _ = f.Close() }()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return 0, "", err
	}
	return n, hex.EncodeToString(h.Sum(nil)), nil
}

func writeFileSynced(path string, data []byte, mode os.FileMode) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, wErr := f.Write(data)
	sErr := f.Sync()
	cErr := f.Close()
	return errors.Join(wErr, sErr, cErr)
}

func copyFileSynced(src, dst string, mode os.FileMode) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer func() { _ = in.Close() }()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return err
	}
	_, cErr := io.Copy(out, in)
	sErr := out.Sync()
	clErr := out.Close()
	return errors.Join(cErr, sErr, clErr)
}

func copyFileAtomic(src, dst string, mode os.FileMode) error {
	dir := filepath.Dir(dst)
	tmp, err := os.CreateTemp(dir, ".aih-dr-restore-*")
	if err != nil {
		return err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if err := tmp.Chmod(mode); err != nil {
		_ = tmp.Close()
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		_ = tmp.Close()
		return err
	}
	_, copyErr := io.Copy(tmp, in)
	_ = in.Close()
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if err := errors.Join(copyErr, syncErr, closeErr); err != nil {
		return err
	}
	return os.Rename(tmpName, dst)
}
