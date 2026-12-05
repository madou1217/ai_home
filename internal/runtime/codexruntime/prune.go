package codexruntime

import (
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"
	"time"
)

// PruneReport 描述一轮旧 generation 清理的结果。
//
// Busy 表示安装/更新事务持有 mutation.lock，本轮未触碰任何目录；
// SkippedInUse 表示目录仍被运行中的 Codex 进程引用，必须保留。
type PruneReport struct {
	Removed      []string `json:"removed"`
	Kept         []string `json:"kept"`
	SkippedInUse []string `json:"skippedInUse"`
	Failed       []string `json:"failed"`
	FreedBytes   int64    `json:"freedBytes"`
	Busy         bool     `json:"busy"`
}

// Prune 删除不在 receipt current/previous 中、且没有进程引用的旧 generation。
//
// 安全边界：
//   - 只处理 releases/ 下匹配 runtime-<digits> 的目录；
//   - current 与 previous 永远保留；
//   - 安装/更新事务持锁时直接跳过（Busy）；
//   - 进程枚举失败时不删除任何目录（fail closed）；
//   - symlink 和逃逸 releases 的路径不处理。
func Prune(home string) (PruneReport, error) {
	return prune(home, false)
}

// Retire deactivates releases imported from the previous managed-npm model
// and prunes only generations that no live process still references. The
// retired receipt lets subsequent maintenance finish cleaning busy releases.
func Retire(home string) (PruneReport, error) {
	return prune(home, true)
}

func prune(home string, retire bool) (PruneReport, error) {
	var report PruneReport
	root := Root(home)
	if !filepath.IsAbs(root) {
		return report, errors.New("Codex managed root must be absolute")
	}
	if info, err := os.Stat(root); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, nil
		}
		return report, err
	} else if !info.IsDir() {
		return report, errors.New("Codex managed root is not a directory")
	}

	lock, err := os.OpenFile(filepath.Join(root, "mutation.lock"), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return report, err
	}
	defer func() {
		unlock(lock)
		_ = lock.Close()
	}()
	if err = lockExclusive(lock); err != nil {
		report.Busy = true
		if retire {
			return report, fmt.Errorf("Codex 旧安装正在使用，请稍后再试：%w", err)
		}
		return report, nil
	}

	rec, err := readReceipt(root)
	if err != nil {
		return report, err
	}
	if rec == nil || !generationName.MatchString(rec.Current.Generation) {
		return report, nil
	}
	if retire && !rec.Retired {
		rec.Disabled, rec.Retired = true, true
		rec.ActivatedAt = time.Now().UTC()
		data, err := json.MarshalIndent(rec, "", "  ")
		if err != nil {
			return report, err
		}
		if err := writeAtomic(filepath.Join(root, receiptName), append(data, '\n')); err != nil {
			return report, err
		}
	}
	keep := make(map[string]struct{}, 2)
	if !rec.Retired {
		keep[rec.Current.Generation] = struct{}{}
		if rec.Previous != nil && generationName.MatchString(rec.Previous.Generation) {
			keep[rec.Previous.Generation] = struct{}{}
		}
	}

	entries, err := os.ReadDir(filepath.Join(root, "releases"))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return report, nil
		}
		return report, err
	}
	for _, entry := range entries {
		name := entry.Name()
		if !generationName.MatchString(name) || !entry.IsDir() {
			continue
		}
		if _, ok := keep[name]; ok {
			report.Kept = append(report.Kept, name)
			continue
		}
		path := filepath.Join(root, "releases", name)
		info, statErr := os.Lstat(path)
		if statErr != nil || !info.IsDir() {
			continue
		}
		inUse, inUseErr := generationInUse(path)
		if inUseErr != nil {
			return report, fmt.Errorf("检查 Codex generation %s 的进程引用失败: %w", name, inUseErr)
		}
		if inUse {
			report.SkippedInUse = append(report.SkippedInUse, name)
			continue
		}
		size := directorySize(path)
		if removeErr := os.RemoveAll(path); removeErr != nil {
			report.Failed = append(report.Failed, name)
			continue
		}
		report.Removed = append(report.Removed, name)
		report.FreedBytes += size
	}

	sort.Strings(report.Removed)
	sort.Strings(report.Kept)
	sort.Strings(report.SkippedInUse)
	sort.Strings(report.Failed)
	return report, nil
}

// directorySize 只统计普通文件逻辑大小，用于日志中的近似释放量；硬链接或 APFS
// clone 的实际释放量可能更小。
func directorySize(root string) int64 {
	var total int64
	_ = filepath.WalkDir(root, func(path string, entry fs.DirEntry, err error) error {
		if err != nil || entry == nil || !entry.Type().IsRegular() {
			return nil
		}
		if info, infoErr := entry.Info(); infoErr == nil {
			total += info.Size()
		}
		return nil
	})
	return total
}
