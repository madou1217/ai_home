package dbbackup

import (
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/adapters/sqlitefile"
	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

// CreateOptions 控制一次备份创建。
type CreateOptions struct {
	Note    string
	Source  string
	OnStage func(string)
}

// Create 在线导出一致性的压缩数据库备份并原子发布到受管目录，随后执行保留清理。
func (s *Service) Create(ctx context.Context, opts CreateOptions) (Manifest, error) {
	s.createMu.Lock()
	defer s.createMu.Unlock()
	started := time.Now()
	stage := func(name string) {
		if opts.OnStage != nil {
			opts.OnStage(name)
		}
	}

	root := s.RootDir()
	if err := os.MkdirAll(root, 0o700); err != nil {
		return Manifest{}, err
	}
	s.cleanupStaleTemps()

	settings, err := s.LoadSettings(ctx)
	if err != nil {
		return Manifest{}, err
	}
	dbPath, err := appstate.DatabasePath(s.aiHomeDir)
	if err != nil {
		return Manifest{}, err
	}
	info, err := os.Stat(dbPath)
	if err != nil {
		return Manifest{}, err
	}
	free := availableDiskBytes(root)
	if free > 0 {
		required := int64(settings.MinFreeGB)*1024*1024*1024 + info.Size()
		if free < required {
			return Manifest{}, fmt.Errorf("备份空间不足：当前可用 %.1f GiB，建议至少保留 %.0f GiB + 库大小（请先清理磁盘再备份）", float64(free)/(1<<30), float64(settings.MinFreeGB)+(float64(info.Size())/(1<<30)))
		}
	}

	id := newID()
	stagingDir := filepath.Join(root, ".staging-"+id)
	if err := os.Mkdir(stagingDir, 0o700); err != nil {
		return Manifest{}, err
	}
	published := false
	defer func() {
		if !published {
			_ = os.RemoveAll(stagingDir)
		}
	}()

	source := strings.TrimSpace(opts.Source)
	if source == "" {
		source = "manual"
	}

	// 1. VACUUM INTO 从运行中的 WAL 数据库导出一致性的紧凑快照（不阻塞写者）。
	stage("导出在线一致性快照 (VACUUM INTO)")
	rawPath := filepath.Join(stagingDir, "snapshot.sqlite")
	if err := vacuumInto(ctx, dbPath, rawPath); err != nil {
		return Manifest{}, err
	}

	// 2. 对导出副本执行完整 integrity_check（静态文件，使用 immutable 只读打开）。
	stage("执行 integrity_check 完整性校验")
	schemaVersion, err := checkSQLiteIntegrity(rawPath)
	if err != nil {
		return Manifest{}, err
	}

	// 3. 压缩并计算 SHA-256。
	stage("压缩归档并计算 SHA-256")
	gzTmp := filepath.Join(stagingDir, "aih.db.gz.tmp")
	rawSize, rawSHA, err := gzipFile(rawPath, gzTmp)
	if err != nil {
		return Manifest{}, err
	}
	gzSHA, gzSize, err := hashFile(gzTmp)
	if err != nil {
		return Manifest{}, err
	}
	gzPath := filepath.Join(stagingDir, FileName)
	if err := os.Rename(gzTmp, gzPath); err != nil {
		return Manifest{}, err
	}

	now := time.Now()
	manifest := Manifest{
		Version:          ManifestVersion,
		ID:               id,
		CreatedAt:        now,
		Note:             strings.TrimSpace(opts.Note),
		Source:           source,
		Size:             rawSize,
		CompressedSize:   gzSize,
		SHA256:           rawSHA,
		CompressedSHA256: gzSHA,
		SchemaVersion:    schemaVersion,
		IntegrityCheck:   "ok",
		VerifyState:      "verified",
		LastVerifiedAt:   now,
		DurationMS:       time.Since(started).Milliseconds(),
	}
	stage("写入清单并原子发布")
	if err := writeJSONAtomic(filepath.Join(stagingDir, ManifestFileName), manifest); err != nil {
		return Manifest{}, err
	}
	if err := os.Remove(rawPath); err != nil {
		return Manifest{}, err
	}
	_ = os.Chmod(gzPath, 0o600)
	finalDir := backupDir(root, id)
	if err := os.Rename(stagingDir, finalDir); err != nil {
		return Manifest{}, err
	}
	published = true
	syncDirBestEffort(root)

	// 4. 保留清理：超出上限的旧快照立即删除。
	_, _ = s.Prune(settings.MaxCount)
	return manifest, nil
}

// Verify 校验备份压缩包与解压后 SQLite 的 SHA-256 及完整 integrity_check。
func (s *Service) Verify(ctx context.Context, id string, onStage func(string)) (Manifest, error) {
	id, err := validateID(id)
	if err != nil {
		return Manifest{}, err
	}
	dir := backupDir(s.RootDir(), id)
	manifest, err := readManifest(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{}, ErrNotFound
		}
		return Manifest{}, err
	}
	stage := func(name string) {
		if onStage != nil {
			onStage(name)
		}
	}

	stage("校验压缩包 SHA-256")
	gzSHA, _, err := hashFile(filepath.Join(dir, FileName))
	if err != nil {
		return Manifest{}, err
	}
	if manifest.CompressedSHA256 != "" && !strings.EqualFold(gzSHA, manifest.CompressedSHA256) {
		_, _ = s.markVerifyState(dir, manifest, "corrupt")
		return Manifest{}, errors.New("备份压缩包 SHA-256 与清单不一致，文件已损坏")
	}

	stage("解压临时副本并校验 SHA-256")
	tmpDir, err := os.MkdirTemp("", "aih-db-verify-*")
	if err != nil {
		return Manifest{}, err
	}
	defer os.RemoveAll(tmpDir)
	tmpDB := filepath.Join(tmpDir, "verify.sqlite")
	rawSHA, err := gunzipToFile(filepath.Join(dir, FileName), tmpDB)
	if err != nil {
		_, _ = s.markVerifyState(dir, manifest, "corrupt")
		return Manifest{}, fmt.Errorf("解压备份失败: %w", err)
	}
	if !strings.EqualFold(rawSHA, manifest.SHA256) {
		_, _ = s.markVerifyState(dir, manifest, "corrupt")
		return Manifest{}, errors.New("解压后数据库 SHA-256 与清单不一致")
	}

	stage("执行完整性校验 (integrity_check)")
	_, checkErr := checkSQLiteIntegrityContext(ctx, tmpDB)
	if checkErr != nil {
		_, _ = s.markVerifyState(dir, manifest, "corrupt")
		return Manifest{}, fmt.Errorf("备份完整性校验失败: %w", checkErr)
	}
	updated, _ := s.markVerifyState(dir, manifest, "verified")
	return updated, nil
}

func (s *Service) markVerifyState(dir string, m Manifest, state string) (Manifest, error) {
	m.VerifyState = state
	m.LastVerifiedAt = time.Now()
	err := writeJSONAtomic(filepath.Join(dir, ManifestFileName), m)
	return m, err
}

func vacuumInto(ctx context.Context, sourcePath, targetPath string) error {
	vacCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	// 用 SQLite 原生 mode=ro 打开（不设置 query_only，兼容 VACUUM INTO 写目标库语义）。
	fileURL := sqlitefile.URL(sourcePath)
	q := fileURL.Query()
	q.Set("mode", "ro")
	q.Add("_pragma", "busy_timeout(15000)")
	fileURL.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", fileURL.String())
	if err != nil {
		return fmt.Errorf("打开数据库失败: %w", err)
	}
	defer db.Close()
	if _, err := db.ExecContext(vacCtx, "VACUUM INTO ?", targetPath); err != nil {
		return fmt.Errorf("在线导出一致性快照失败: %w", err)
	}
	return nil
}

func checkSQLiteIntegrity(path string) (int64, error) {
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	return checkSQLiteIntegrityContext(ctx, path)
}

func checkSQLiteIntegrityContext(ctx context.Context, path string) (int64, error) {
	fileURL := sqlitefile.URL(path)
	q := fileURL.Query()
	q.Set("mode", "ro")
	q.Set("immutable", "1")
	q.Add("_pragma", "query_only(1)")
	q.Add("_pragma", "busy_timeout(5000)")
	fileURL.RawQuery = q.Encode()
	db, err := sql.Open("sqlite", fileURL.String())
	if err != nil {
		return 0, err
	}
	defer db.Close()
	var schemaVersion int64
	if err := db.QueryRowContext(ctx, "PRAGMA schema_version").Scan(&schemaVersion); err != nil {
		return 0, err
	}
	rows, err := db.QueryContext(ctx, "PRAGMA integrity_check")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var problems []string
	for rows.Next() {
		var line string
		if err := rows.Scan(&line); err != nil {
			return 0, err
		}
		if !strings.EqualFold(strings.TrimSpace(line), "ok") {
			problems = append(problems, line)
		}
	}
	if err := rows.Err(); err != nil {
		return 0, err
	}
	if len(problems) > 0 {
		if len(problems) > 3 {
			problems = problems[:3]
		}
		return 0, errors.New(strings.Join(problems, "; "))
	}
	return schemaVersion, nil
}

func gzipFile(src, dst string) (int64, string, error) {
	in, err := os.Open(src)
	if err != nil {
		return 0, "", err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return 0, "", err
	}
	hasher := sha256.New()
	gz, err := gzip.NewWriterLevel(out, gzip.BestSpeed)
	if err != nil {
		_ = out.Close()
		return 0, "", err
	}
	written, copyErr := io.Copy(gz, io.TeeReader(in, hasher))
	closeGzErr := gz.Close()
	syncErr := out.Sync()
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeGzErr, syncErr, closeErr); err != nil {
		_ = os.Remove(dst)
		return 0, "", err
	}
	return written, hex.EncodeToString(hasher.Sum(nil)), nil
}

func gunzipToFile(src, dst string) (string, error) {
	in, err := os.Open(src)
	if err != nil {
		return "", err
	}
	defer in.Close()
	gz, err := gzip.NewReader(in)
	if err != nil {
		return "", err
	}
	defer gz.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return "", err
	}
	hasher := sha256.New()
	_, copyErr := io.Copy(io.MultiWriter(out, hasher), gz)
	closeErr := out.Close()
	if err := errors.Join(copyErr, closeErr); err != nil {
		_ = os.Remove(dst)
		return "", err
	}
	return hex.EncodeToString(hasher.Sum(nil)), nil
}

func hashFile(path string) (string, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", 0, err
	}
	defer f.Close()
	h := sha256.New()
	n, err := io.Copy(h, f)
	if err != nil {
		return "", 0, err
	}
	return hex.EncodeToString(h.Sum(nil)), n, nil
}

func readManifest(dir string) (Manifest, error) {
	raw, err := os.ReadFile(filepath.Join(dir, ManifestFileName))
	if err != nil {
		return Manifest{}, err
	}
	var m Manifest
	if err := json.Unmarshal(raw, &m); err != nil {
		return Manifest{}, err
	}
	return m, nil
}

func writeJSONAtomic(path string, value any) error {
	data, err := json.MarshalIndent(value, "", "  ")
	if err != nil {
		return err
	}
	tmp := path + ".tmp." + newToken(4)
	if err := os.WriteFile(tmp, append(data, '\n'), 0o600); err != nil {
		return err
	}
	if err := os.Rename(tmp, path); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

func syncDirBestEffort(path string) {
	f, err := os.Open(path)
	if err != nil {
		return
	}
	_ = f.Sync()
	_ = f.Close()
}

func newToken(n int) string {
	b := make([]byte, n)
	if _, err := rand.Read(b); err != nil {
		return fmt.Sprintf("%x", time.Now().UnixNano())[:2*n]
	}
	return hex.EncodeToString(b)
}

func newID() string {
	return time.Now().Format("20060102-150405") + "-" + newToken(3)
}
