package dbbackup

import (
	"errors"
	"path/filepath"
	"regexp"
	"strings"
	"time"
)

const (
	DirName          = "database"
	FileName         = "aih.db.gz"
	ManifestFileName = "manifest.json"
	ManifestVersion  = 1

	settingsKVKey = "config:db-backup"
	healthKVKey   = "status:db-health"

	DefaultIntervalMinutes = 360
	DefaultMaxCount        = 8
	DefaultMinFreeGB       = 8
)

var (
	idPattern    = regexp.MustCompile(`^[A-Za-z0-9_-]{1,80}$`)
	ErrJobBusy   = errors.New("backup_db_job_busy")
	ErrNotFound  = errors.New("backup_db_not_found")
	ErrInvalidID = errors.New("backup_db_invalid_id")
)

// Settings 是受管数据库备份的策略设置。
type Settings struct {
	AutoEnabled     bool `json:"autoEnabled"`
	IntervalMinutes int  `json:"intervalMinutes"`
	MaxCount        int  `json:"maxCount"`
	MinFreeGB       int  `json:"minFreeGB"`
}

func defaultSettings() Settings {
	return Settings{
		AutoEnabled:     true,
		IntervalMinutes: DefaultIntervalMinutes,
		MaxCount:        DefaultMaxCount,
		MinFreeGB:       DefaultMinFreeGB,
	}
}

func normalizeSettings(in Settings) Settings {
	out := in
	if out.IntervalMinutes < 30 {
		out.IntervalMinutes = DefaultIntervalMinutes
	}
	if out.IntervalMinutes > 7*24*60 {
		out.IntervalMinutes = 7 * 24 * 60
	}
	if out.MaxCount < 2 {
		out.MaxCount = DefaultMaxCount
	}
	if out.MaxCount > 60 {
		out.MaxCount = 60
	}
	if out.MinFreeGB < 2 {
		out.MinFreeGB = DefaultMinFreeGB
	}
	if out.MinFreeGB > 500 {
		out.MinFreeGB = 500
	}
	return out
}

// Manifest 是一次已落盘备份的元数据与摘要。
type Manifest struct {
	Version          int       `json:"version"`
	ID               string    `json:"id"`
	CreatedAt        time.Time `json:"createdAt"`
	Note             string    `json:"note,omitempty"`
	Source           string    `json:"source"`
	Size             int64     `json:"size"`
	CompressedSize   int64     `json:"compressedSize"`
	SHA256           string    `json:"sha256"`
	CompressedSHA256 string    `json:"compressedSha256"`
	SchemaVersion    int64     `json:"schemaVersion"`
	IntegrityCheck   string    `json:"integrityCheck"`
	VerifyState      string    `json:"verifyState"`
	LastVerifiedAt   time.Time `json:"lastVerifiedAt,omitempty"`
	DurationMS       int64     `json:"durationMs"`
}

// Health 是最近一次活库 quick_check 结果。
type Health struct {
	State      string    `json:"state"`
	CheckedAt  time.Time `json:"checkedAt,omitempty"`
	DurationMS int64     `json:"durationMs"`
	Message    string    `json:"message,omitempty"`
}

// Job 描述正在运行或最近结束的后台备份任务（create / verify / restore-stage）。
type Job struct {
	ID         string     `json:"id"`
	Kind       string     `json:"kind"`
	State      string     `json:"state"`
	Stage      string     `json:"stage,omitempty"`
	TargetID   string     `json:"targetId,omitempty"`
	Message    string     `json:"message,omitempty"`
	BackupID   string     `json:"backupId,omitempty"`
	StartedAt  time.Time  `json:"startedAt"`
	FinishedAt *time.Time `json:"finishedAt,omitempty"`
}

// PendingMarker 是已校验并等待服务重启应用的恢复暂存标记。
type PendingMarker struct {
	Version   int       `json:"version"`
	ID        string    `json:"id"`
	Staged    string    `json:"staged"`
	SHA256    string    `json:"sha256"`
	Requested time.Time `json:"requested"`
}

// Overview 汇总备份目录、设置、健康状态、任务与备份列表。
type Overview struct {
	OK                    bool            `json:"ok"`
	Directory             string          `json:"directory"`
	DBPath                string          `json:"dbPath"`
	DBSize                int64           `json:"dbSize"`
	DBWALSize             int64           `json:"dbWalSize"`
	FreeBytes             int64           `json:"freeBytes"`
	TotalCompressedBytes  int64           `json:"totalCompressedBytes"`
	TotalUncompressedSize int64           `json:"totalUncompressedBytes"`
	Settings              Settings        `json:"settings"`
	Health                Health          `json:"health"`
	Monitor               MonitorSnapshot `json:"monitor"`
	Backups               []Manifest      `json:"backups"`
	ActiveJob             *Job            `json:"activeJob,omitempty"`
	LastJob               *Job            `json:"lastJob,omitempty"`
	PendingRestore        *PendingMarker  `json:"pendingRestore,omitempty"`
}

func validateID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if !idPattern.MatchString(id) || id == "." || id == ".." || strings.HasPrefix(id, ".") {
		return "", ErrInvalidID
	}
	return id, nil
}

func backupDir(root, id string) string {
	return filepath.Join(root, id)
}
