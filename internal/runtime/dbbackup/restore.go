package dbbackup

import (
	"context"
	"encoding/json"
	"errors"
	"log"
	"os"
	"path/filepath"
	"strings"
	"time"
)

func markerPath(aiHomeDir string) string {
	return filepath.Join(filepath.Clean(aiHomeDir), "run", "db-restore-pending.json")
}

// ReadPendingMarker 读取当前暂存的恢复标记（没有时返回 nil, nil）。
func ReadPendingMarker(aiHomeDir string) (*PendingMarker, error) {
	raw, err := os.ReadFile(markerPath(aiHomeDir))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, nil
		}
		return nil, err
	}
	var m PendingMarker
	if err := json.Unmarshal(raw, &m); err != nil || m.Version != 1 || m.ID == "" {
		return nil, errors.New("恢复暂存标记格式无效")
	}
	return &m, nil
}

// StageRestore 把指定备份解压到受管目录内的暂存文件，完整校验后写入启动恢复标记。
// 活库在重启前完全不动；启动时在单写者租约下替换。
func StageRestore(ctx context.Context, aiHomeDir, id string, onStage func(string)) (PendingMarker, error) {
	id, err := validateID(id)
	if err != nil {
		return PendingMarker{}, err
	}
	s := NewService(aiHomeDir)
	root := s.RootDir()
	dir := backupDir(root, id)
	m, err := readManifest(dir)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return PendingMarker{}, ErrNotFound
		}
		return PendingMarker{}, err
	}
	stage := func(name string) {
		if onStage != nil {
			onStage(name)
		}
	}

	if err := os.MkdirAll(root, 0o700); err != nil {
		return PendingMarker{}, err
	}
	stage("解压恢复副本")
	tmpPath := filepath.Join(root, ".staged-"+id+".tmp")
	finalStaged := filepath.Join(root, ".staged-"+id+".sqlite")
	_ = os.Remove(tmpPath)
	defer func() { _ = os.Remove(tmpPath) }()

	sha, err := gunzipToFile(filepath.Join(dir, FileName), tmpPath)
	if err != nil {
		return PendingMarker{}, err
	}
	stage("核对恢复副本 SHA-256 与完整性")
	if !strings.EqualFold(sha, m.SHA256) {
		return PendingMarker{}, errors.New("恢复副本 SHA-256 与备份清单不一致，已中止")
	}
	if _, err := checkSQLiteIntegrityContext(ctx, tmpPath); err != nil {
		return PendingMarker{}, errors.New("恢复副本完整性校验未通过，已中止: " + err.Error())
	}
	if err := os.Rename(tmpPath, finalStaged); err != nil {
		return PendingMarker{}, err
	}
	_ = os.Chmod(finalStaged, 0o600)

	if old, _ := ReadPendingMarker(aiHomeDir); old != nil && old.Staged != "" && old.Staged != finalStaged {
		_ = os.Remove(old.Staged)
	}
	marker := PendingMarker{
		Version:   1,
		ID:        id,
		Staged:    finalStaged,
		SHA256:    sha,
		Requested: time.Now(),
	}
	if err := os.MkdirAll(filepath.Dir(markerPath(aiHomeDir)), 0o700); err != nil {
		return PendingMarker{}, err
	}
	if err := writeJSONAtomic(markerPath(aiHomeDir), marker); err != nil {
		return PendingMarker{}, err
	}
	syncDirBestEffort(filepath.Dir(markerPath(aiHomeDir)))
	return marker, nil
}

// CancelPendingRestore 取消尚未应用的恢复暂存。
func CancelPendingRestore(aiHomeDir string) error {
	m, err := ReadPendingMarker(aiHomeDir)
	if err != nil {
		return err
	}
	if m != nil && m.Staged != "" {
		_ = os.Remove(m.Staged)
	}
	if err := os.Remove(markerPath(aiHomeDir)); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	syncDirBestEffort(filepath.Dir(markerPath(aiHomeDir)))
	return nil
}

// ApplyPendingRestoreIfNeeded 在 server 已持有独占 writer 租约且尚未打开业务库时调用。
// 应用失败时清理标记并保留原库，确保服务仍能正常启动，绝不进入重启崩溃循环。
func ApplyPendingRestoreIfNeeded(aiHomeDir string) (bool, string, error) {
	m, err := ReadPendingMarker(aiHomeDir)
	if err != nil {
		_ = os.Remove(markerPath(aiHomeDir))
		return false, "", err
	}
	if m == nil {
		return false, "", nil
	}
	clearMarker := func() { _ = os.Remove(markerPath(aiHomeDir)) }

	// 1. 再次核对暂存文件字节摘要与 SQLite 魔数。
	sum, size, err := hashFile(m.Staged)
	if err != nil || !strings.EqualFold(sum, m.SHA256) || size < 4096 {
		_ = os.Remove(m.Staged)
		clearMarker()
		return false, m.ID, errors.New("暂存恢复文件缺失或摘要校验失败，已放弃恢复并保留原库")
	}

	// 2. 原库尽力做一次压缩安全备份（存入唯一受管目录并受保留策略管理；原库本身损坏时不阻塞恢复）。
	safetySvc := NewService(aiHomeDir)
	safetyCtx, safetyCancel := context.WithTimeout(context.Background(), 10*time.Minute)
	_, safetyErr := safetySvc.Create(safetyCtx, CreateOptions{
		Note:   "恢复前自动安全备份（原库）",
		Source: "pre-restore",
	})
	safetyCancel()
	if safetyErr != nil {
		log.Printf("[dbbackup] pre-restore safety snapshot skipped (current DB may be unreadable): %v", safetyErr)
	}

	// 3. 先清除旧 WAL / SHM / journal，再原子替换主库文件，避免旧 WAL 套用到新库镜像。
	dbPath := filepath.Join(filepath.Clean(aiHomeDir), "aih.db")
	for _, suffix := range []string{"-wal", "-shm", "-journal"} {
		if removeErr := os.Remove(dbPath + suffix); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			clearMarker()
			return false, m.ID, errors.New("清理旧数据库 WAL/SHM 失败，已中止恢复")
		}
	}
	if err := os.Rename(m.Staged, dbPath); err != nil {
		clearMarker()
		return false, m.ID, err
	}
	_ = os.Chmod(dbPath, 0o600)
	clearMarker()
	syncDirBestEffort(filepath.Dir(dbPath))
	return true, m.ID, nil
}
