// Package drbackup implements atomic, SHA-256 verified disaster-recovery
// snapshots and restores for an AIH_HOME directory.
package drbackup

import (
	"context"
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
	generation, err := RestoreGeneration(homeAbs)
	if err != nil {
		return Manifest{}, err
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
	if err := prepareSnapshotParent(parent); err != nil {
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
	for _, file := range manifest.Files {
		dir := filepath.Dir(filepath.Join(staging, filepath.FromSlash(file.SnapshotPath)))
		if err := syncDirectoryChain(dir, staging); err != nil {
			return Manifest{}, err
		}
	}

	if err := CheckRestoreGeneration(homeAbs, generation); err != nil {
		return Manifest{}, err
	}
	if err := os.Rename(staging, outAbs); err != nil {
		return Manifest{}, fmt.Errorf("commit snapshot directory: %w", err)
	}
	committed = true
	// The final name becomes visible on rename. Confirm its durability before
	// reporting success, and preserve the visible snapshot on a flush error.
	if err := syncDirectory(parent); err != nil {
		return Manifest{}, fmt.Errorf("snapshot published at %s, durability unconfirmed: %w", outAbs, err)
	}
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

	seen := make(map[string]bool, len(snapshotTargets))
	for _, entry := range manifest.Files {
		if !isSafeRelativePath(entry.LogicalPath) || !isSafeRelativePath(entry.SnapshotPath) {
			result.Errors = append(result.Errors, fmt.Sprintf("unsafe path in manifest: logical=%q snapshot=%q", entry.LogicalPath, entry.SnapshotPath))
			continue
		}
		if !isAllowedSnapshotLogicalPath(entry.LogicalPath, entry.Kind) {
			result.Errors = append(result.Errors, fmt.Sprintf("disallowed logical path in manifest: %q (kind=%q)", entry.LogicalPath, entry.Kind))
			continue
		}
		if seen[entry.LogicalPath] {
			result.Errors = append(result.Errors, fmt.Sprintf("duplicate snapshot artifact: %s", entry.LogicalPath))
			continue
		}
		seen[entry.LogicalPath] = true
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
			_, check, checkErr := inspectSQLiteReadOnly(ctx, filePath, true)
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
	for _, spec := range snapshotTargets {
		if logicalRel == spec.logicalPath && kind == spec.kind {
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
