package distributioninstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
	"github.com/madou1217/ai_home/internal/runtime/drbackup"
)

// RollbackPoint describes one completed install transaction retained for rollback.
type RollbackPoint struct {
	ID               string `json:"id"`
	JournalPath      string `json:"journalPath"`
	Home             string `json:"home"`
	Target           string `json:"target"`
	PackageRoot      string `json:"packageRoot"`
	PreviousVersion  string `json:"previousVersion,omitempty"`
	ServiceRequested bool   `json:"serviceRequested"`
	KeepBackup       bool   `json:"keepBackup,omitempty"`
	HasDataBackup    bool   `json:"hasDataBackup"`
	Verified         bool   `json:"verified"`
	VerifyError      string `json:"verifyError,omitempty"`
}

// RollbackOptions configures an explicit post-upgrade rollback operation.
type RollbackOptions struct {
	Home          string
	HostHome      string
	TransactionID string
	RestoreData   bool
	Service       *bool
	Force         bool
	Output        io.Writer
}

// RollbackResult summarizes the result of a post-upgrade rollback.
type RollbackResult struct {
	OK                   bool   `json:"ok"`
	TransactionID        string `json:"transactionId"`
	PreviousVersion      string `json:"previousVersion,omitempty"`
	RestoredData         bool   `json:"restoredData"`
	ServiceRestored      bool   `json:"serviceRestored"`
	PreRollbackBackupDir string `json:"preRollbackBackupDir,omitempty"`
	Message              string `json:"message"`
}

func resolveRollbackHome(home, hostHome string) (string, string, error) {
	var err error
	if strings.TrimSpace(hostHome) == "" {
		hostHome, err = os.UserHomeDir()
		if err != nil {
			return "", "", err
		}
	}
	hostHome, err = canonical(hostHome)
	if err != nil {
		return "", "", err
	}
	if strings.TrimSpace(home) == "" {
		home = os.Getenv("AIH_HOME_DIR")
	}
	if strings.TrimSpace(home) == "" {
		home = filepath.Join(hostHome, ".ai_home")
	}
	home, err = canonical(home)
	if err != nil {
		return "", "", err
	}
	return home, hostHome, nil
}

func verifyFileRecordBackup(r fileRecord) error {
	if !r.Exists || r.Symlink != "" {
		return nil
	}
	if strings.TrimSpace(r.Backup) == "" || strings.TrimSpace(r.SHA256) == "" {
		return fmt.Errorf("backup metadata missing for %s", r.Path)
	}
	actual, err := hashFile(r.Backup)
	if err != nil {
		return fmt.Errorf("backup file missing for %s: %w", r.Path, err)
	}
	if actual != r.SHA256 {
		return fmt.Errorf("backup sha256 mismatch for %s", r.Path)
	}
	return nil
}

func verifyJournalBackups(j *journal) error {
	for _, rec := range []fileRecord{j.PreviousLauncher, j.PreviousBinding, j.PreviousReceipt} {
		if err := verifyFileRecordBackup(rec); err != nil {
			return err
		}
	}
	for _, rec := range j.Service.Files {
		if err := verifyFileRecordBackup(rec); err != nil {
			return err
		}
	}
	return verifyRollbackBundle(j)
}

func readPreviousVersion(rec fileRecord) string {
	if !rec.Exists || rec.Backup == "" {
		return ""
	}
	raw, err := os.ReadFile(rec.Backup)
	if err != nil || len(raw) > 256*1024 {
		return ""
	}
	var prev Receipt
	if json.Unmarshal(raw, &prev) == nil {
		return strings.TrimSpace(prev.ReleaseVersion)
	}
	return ""
}

// ListRollbackPoints returns completed install transactions retained under
// <home>.install-history, sorted newest first with SHA-256 verification status.
func ListRollbackPoints(home string) ([]RollbackPoint, error) {
	resolvedHome, _, err := resolveRollbackHome(home, "")
	if err != nil {
		return nil, err
	}
	root := transactionRoot(resolvedHome)
	entries, err := os.ReadDir(root)
	if errors.Is(err, os.ErrNotExist) {
		return []RollbackPoint{}, nil
	}
	if err != nil {
		return nil, err
	}
	points := make([]RollbackPoint, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() {
			continue
		}
		txDir := filepath.Join(root, entry.Name())
		jp := filepath.Join(txDir, "journal.json")
		raw, readErr := os.ReadFile(jp)
		if readErr != nil || len(raw) > 4<<20 {
			continue
		}
		var j journal
		if json.Unmarshal(raw, &j) != nil || j.Version != 1 || j.Phase != "complete" || !sameInstallPath(j.Home, resolvedHome) {
			continue
		}
		point := RollbackPoint{
			ID:               j.ID,
			JournalPath:      jp,
			Home:             j.Home,
			Target:           j.Target,
			PackageRoot:      j.PackageRoot,
			PreviousVersion:  readPreviousVersion(j.PreviousReceipt),
			ServiceRequested: j.ServiceRequested,
			KeepBackup:       j.KeepBackup,
			Verified:         true,
		}
		if _, statErr := os.Stat(filepath.Join(txDir, "displaced", "aih.db")); statErr == nil {
			point.HasDataBackup = true
		}
		if vErr := verifyJournalBackups(&j); vErr != nil {
			point.Verified = false
			point.VerifyError = vErr.Error()
		}
		points = append(points, point)
	}
	sort.Slice(points, func(i, j int) bool { return points[i].ID > points[j].ID })
	return points, nil
}

// Rollback restores a previously completed distribution upgrade from its
// SHA-256 verified transaction backup snapshot.
func Rollback(ctx context.Context, options RollbackOptions) (RollbackResult, error) {
	home, hostHome, err := resolveRollbackHome(options.Home, options.HostHome)
	if err != nil {
		return RollbackResult{}, err
	}
	out := options.Output
	if out == nil {
		out = io.Discard
	}
	if err := privateDir(filepath.Join(home, "run")); err != nil {
		return RollbackResult{}, err
	}
	lock, err := os.OpenFile(filepath.Join(home, "run", "distribution-install.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return RollbackResult{}, err
	}
	defer func() { _ = lock.Close() }()
	if err := lockFile(lock); err != nil {
		return RollbackResult{}, errors.New("另一次安装或更新正在进行")
	}
	defer unlockFile(lock)

	points, err := ListRollbackPoints(home)
	if err != nil {
		return RollbackResult{}, err
	}
	if len(points) == 0 {
		return RollbackResult{}, errors.New("未找到可用的回滚备份点（请先使用 aih install --keep-backup）")
	}

	var selected *RollbackPoint
	if targetID := strings.TrimSpace(options.TransactionID); targetID != "" {
		for i := range points {
			if points[i].ID == targetID {
				selected = &points[i]
				break
			}
		}
		if selected == nil {
			return RollbackResult{}, fmt.Errorf("未找到指定的回滚事务：%s", targetID)
		}
	} else {
		if receipt, rErr := ReadReceipt(home); rErr == nil && receipt.Transaction != "" {
			for i := range points {
				if sameInstallPath(points[i].JournalPath, receipt.Transaction) {
					selected = &points[i]
					break
				}
			}
		}
		if selected == nil {
			selected = &points[0]
		}
	}

	if !selected.Verified {
		return RollbackResult{}, fmt.Errorf("回滚备份点 %s 完整性校验失败：%s", selected.ID, selected.VerifyError)
	}

	raw, err := os.ReadFile(selected.JournalPath)
	if err != nil {
		return RollbackResult{}, err
	}
	var j journal
	if err := json.Unmarshal(raw, &j); err != nil || j.Version != 1 || j.Phase != "complete" {
		return RollbackResult{}, errors.New("回滚事务日志无效")
	}
	if err := verifyJournalBackups(&j); err != nil {
		return RollbackResult{}, fmt.Errorf("回滚备份校验失败：%w", err)
	}

	serviceEnabled := j.ServiceRequested
	if options.Service != nil {
		serviceEnabled = *options.Service
	}
	o := Options{
		Home:     home,
		HostHome: hostHome,
		Service:  serviceEnabled,
		Output:   out,
	}
	if serviceEnabled && !options.Force {
		busy, why, busyErr := Busy(ctx, home)
		if busyErr == nil && busy {
			return RollbackResult{}, fmt.Errorf("暂不回滚：%s；请结束任务后重试或加 --force", why)
		}
	}

	opCtx, cancel := context.WithTimeout(ctx, 90*time.Second)
	defer cancel()
	h := platformHooks{}
	if serviceEnabled {
		_, _ = fmt.Fprintln(out, "[aih] 正在安全停止当前后台服务…")
		current := j.Service
		current.Installed = true
		current.Running = true
		if err := h.Stop(opCtx, o, current); err != nil {
			return RollbackResult{}, err
		}
	}

	writer, err := accountwriterlease.Acquire(home)
	if err != nil {
		return RollbackResult{}, errors.New("回滚前无法获取数据写入锁，已停止操作")
	}
	writerOpen := true
	defer func() {
		if writerOpen {
			_ = writer.Close()
		}
	}()

	txDir := filepath.Dir(selected.JournalPath)
	preRollbackDir := filepath.Join(txDir, "pre-rollback-"+time.Now().UTC().Format("20060102T150405Z"))
	if err := privateDir(preRollbackDir); err != nil {
		return RollbackResult{}, err
	}
	_, _ = snapshotFile(j.Target, preRollbackDir)
	_, _ = snapshotFile(receiptPath(home), preRollbackDir)

	restoredData := false
	if options.RestoreData {
		displacedDir := filepath.Join(txDir, "displaced")
		displacedDB := filepath.Join(displacedDir, "aih.db")
		if _, statErr := os.Stat(displacedDB); statErr != nil {
			return RollbackResult{}, errors.New("该回滚事务没有保留旧版数据库快照，无法使用 --restore-data")
		}
		checkCtx, cancel := context.WithTimeout(ctx, 15*time.Second)
		checkRes, checkErr := drbackup.QuickCheckSQLite(checkCtx, displacedDB)
		cancel()
		if checkErr != nil || !strings.EqualFold(checkRes, "ok") {
			return RollbackResult{}, fmt.Errorf("旧版数据库快照完整性校验失败，已中止数据回滚（%q / %v）", checkRes, checkErr)
		}
		for _, name := range dataFiles {
			live := filepath.Join(home, name)
			if _, e := os.Lstat(live); e == nil {
				if err := copyFile(live, filepath.Join(preRollbackDir, name), 0o600); err != nil {
					return RollbackResult{}, err
				}
			}
		}
		for _, name := range dataFiles {
			live := filepath.Join(home, name)
			saved := filepath.Join(displacedDir, name)
			if _, e := os.Lstat(saved); e == nil {
				if err := copyFile(saved, live, 0o600); err != nil {
					return RollbackResult{}, err
				}
			} else if os.IsNotExist(e) {
				_ = os.Remove(live)
			}
		}
		restoredData = true
	}

	_, _ = fmt.Fprintf(out, "[aih] 正在从事务 %s 恢复旧版本启动器与安装记录…\n", selected.ID)
	if err := restoreFile(j.PreviousLauncher); err != nil {
		return RollbackResult{}, err
	}
	if j.PreviousBinding.Path != "" {
		if err := restoreFile(j.PreviousBinding); err != nil {
			return RollbackResult{}, err
		}
	}
	if err := restoreFile(j.PreviousReceipt); err != nil {
		return RollbackResult{}, err
	}

	if err := writer.Close(); err != nil {
		return RollbackResult{}, err
	}
	writerOpen = false

	j.Phase = "rolled_back"
	if err := atomicJSON(selected.JournalPath, j); err != nil {
		return RollbackResult{}, err
	}

	serviceRestored := false
	if serviceEnabled {
		_, _ = fmt.Fprintln(out, "[aih] 正在恢复并验证旧版后台服务…")
		if err := h.Restore(opCtx, o, j.Service); err != nil {
			return RollbackResult{}, err
		}
		if err := verifyRestored(opCtx, o, j.Service); err != nil {
			return RollbackResult{}, err
		}
		serviceRestored = true
	}

	msg := fmt.Sprintf("已回滚到事务 %s 之前的版本", selected.ID)
	if selected.PreviousVersion != "" {
		msg = fmt.Sprintf("已回滚到版本 %s（事务 %s）", selected.PreviousVersion, selected.ID)
	}
	return RollbackResult{
		OK:                   true,
		TransactionID:        selected.ID,
		PreviousVersion:      selected.PreviousVersion,
		RestoredData:         restoredData,
		ServiceRestored:      serviceRestored,
		PreRollbackBackupDir: preRollbackDir,
		Message:              msg,
	}, nil
}
