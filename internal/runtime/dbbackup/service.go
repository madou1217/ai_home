package dbbackup

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// Service 管理唯一受管目录下的本地数据库备份。
type Service struct {
	aiHomeDir string

	createMu sync.Mutex
	jobMu    sync.Mutex
	current  *Job
	last     *Job

	healthMu   sync.Mutex
	lastHealth Health

	monitor *monitorRuntime

	settingsMu      sync.Mutex
	settingsCache   Settings
	settingsCacheAt time.Time

	subMu sync.Mutex
	subs  map[chan struct{}]struct{}
}

// NewService 按数据根目录返回进程内唯一实例：自动备份、手动备份、健康自检与监控共享同一互斥与状态。
func NewService(aiHomeDir string) *Service {
	cleaned := filepath.Clean(strings.TrimSpace(aiHomeDir))
	if v, ok := servicesByDir.Load(cleaned); ok {
		return v.(*Service)
	}
	svc := &Service{aiHomeDir: cleaned, monitor: newMonitorRuntime()}
	actual, _ := servicesByDir.LoadOrStore(cleaned, svc)
	return actual.(*Service)
}

// RootDir 返回唯一受管备份目录（<AIH_HOME>/backups/database）。
func (s *Service) RootDir() string {
	return filepath.Join(s.aiHomeDir, "backups", DirName)
}

// CancelRestore 取消尚未应用的恢复暂存。
func (s *Service) CancelRestore() error {
	return CancelPendingRestore(s.aiHomeDir)
}

// FindBackup 读取指定 ID 的备份清单。
func (s *Service) FindBackup(id string) (Manifest, error) {
	id, err := validateID(id)
	if err != nil {
		return Manifest{}, err
	}
	m, err := readManifest(backupDir(s.RootDir(), id))
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return Manifest{}, ErrNotFound
		}
		return Manifest{}, err
	}
	return m, nil
}

func (s *Service) dbPath() (string, error) {
	return appstate.DatabasePath(s.aiHomeDir)
}

// LoadSettings 读取备份策略设置（不存在时返回默认值）。
func (s *Service) LoadSettings(ctx context.Context) (Settings, error) {
	defaults := defaultSettings()
	dbPath, err := s.dbPath()
	if err != nil {
		return defaults, err
	}
	raw, found, err := appstate.ReadKV(ctx, dbPath, settingsKVKey)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return defaults, nil
	}
	var st Settings
	if json.Unmarshal([]byte(raw), &st) != nil {
		return defaults, nil
	}
	// 持久化布尔值显式为 false 时保留 false；其它数值字段越界回落默认。
	norm := normalizeSettings(st)
	return norm, nil
}

// SaveSettings 保存备份策略设置。
func (s *Service) SaveSettings(ctx context.Context, next Settings) (Settings, error) {
	st := normalizeSettings(next)
	dbPath, err := s.dbPath()
	if err != nil {
		return st, err
	}
	encoded, _ := json.Marshal(st)
	err = appstate.UpdateKV(ctx, dbPath, settingsKVKey, func(_ string, _ bool) (string, error) {
		return string(encoded), nil
	})
	s.settingsMu.Lock()
	s.settingsCache = st
	s.settingsCacheAt = time.Now()
	s.settingsMu.Unlock()
	s.notifySubs()
	return st, err
}

// List 返回按创建时间倒序的已发布备份列表。
func (s *Service) List(ctx context.Context) ([]Manifest, error) {
	root := s.RootDir()
	entries, err := os.ReadDir(root)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return []Manifest{}, nil
		}
		return nil, err
	}
	out := make([]Manifest, 0, len(entries))
	for _, entry := range entries {
		if !entry.IsDir() || strings.HasPrefix(entry.Name(), ".") {
			continue
		}
		if _, err := validateID(entry.Name()); err != nil {
			continue
		}
		m, err := readManifest(filepath.Join(root, entry.Name()))
		if err != nil || m.Version != ManifestVersion || m.ID != entry.Name() {
			continue
		}
		out = append(out, m)
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].CreatedAt.Equal(out[j].CreatedAt) {
			return out[i].ID > out[j].ID
		}
		return out[i].CreatedAt.After(out[j].CreatedAt)
	})
	return out, nil
}

// Overview 返回一次完整的管理视图。
func (s *Service) Overview(ctx context.Context) (Overview, error) {
	st, err := s.LoadSettings(ctx)
	if err != nil {
		return Overview{}, err
	}
	backups, err := s.List(ctx)
	if err != nil {
		return Overview{}, err
	}
	dbPath, err := s.dbPath()
	if err != nil {
		return Overview{}, err
	}
	var dbSize, walSize int64
	if info, err := os.Stat(dbPath); err == nil {
		dbSize = info.Size()
	}
	if info, err := os.Stat(dbPath + "-wal"); err == nil {
		walSize = info.Size()
	}
	var totalGz, totalRaw int64
	for _, b := range backups {
		totalGz += b.CompressedSize
		totalRaw += b.Size
	}
	s.healthMu.Lock()
	health := s.lastHealth
	s.healthMu.Unlock()
	if health.State == "" {
		health = s.loadPersistedHealth(ctx)
	}
	pending, _ := ReadPendingMarker(s.aiHomeDir)
	s.jobMu.Lock()
	var active, last *Job
	if s.current != nil {
		cp := *s.current
		active = &cp
	}
	if s.last != nil {
		cp := *s.last
		last = &cp
	}
	s.jobMu.Unlock()
	return Overview{
		OK:                    true,
		Directory:             s.RootDir(),
		DBPath:                dbPath,
		DBSize:                dbSize,
		DBWALSize:             walSize,
		FreeBytes:             availableDiskBytes(s.aiHomeDir),
		TotalCompressedBytes:  totalGz,
		TotalUncompressedSize: totalRaw,
		Settings:              st,
		Health:                health,
		Monitor:               s.MonitorSnapshot(),
		Backups:               backups,
		ActiveJob:             active,
		LastJob:               last,
		PendingRestore:        pending,
	}, nil
}

func (s *Service) loadPersistedHealth(ctx context.Context) Health {
	dbPath, err := s.dbPath()
	if err != nil {
		return Health{State: "unknown"}
	}
	raw, found, err := appstate.ReadKV(ctx, dbPath, healthKVKey)
	if err != nil || !found {
		return Health{State: "unknown"}
	}
	var h Health
	if json.Unmarshal([]byte(raw), &h) != nil || h.State == "" {
		return Health{State: "unknown"}
	}
	return h
}

// Delete 删除指定备份。
func (s *Service) Delete(id string) error {
	id, err := validateID(id)
	if err != nil {
		return err
	}
	if pending, _ := ReadPendingMarker(s.aiHomeDir); pending != nil && pending.ID == id {
		return errors.New("该备份已被暂存用于恢复，不能删除；请先取消恢复或完成重启")
	}
	dir := backupDir(s.RootDir(), id)
	if _, err := os.Stat(dir); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return ErrNotFound
		}
		return err
	}
	if err := os.RemoveAll(dir); err != nil {
		return err
	}
	syncDirBestEffort(s.RootDir())
	s.notifySubs()
	return nil
}

// Prune 保留最新 keep 份备份，删除超出部分（keep<=0 使用配置默认值）。
func (s *Service) Prune(keep int) (int, error) {
	if keep <= 0 {
		keep = DefaultMaxCount
	}
	backups, err := s.List(context.Background())
	if err != nil {
		return 0, err
	}
	removed := 0
	for i := keep; i < len(backups); i++ {
		if err := s.Delete(backups[i].ID); err != nil {
			return removed, err
		}
		removed++
	}
	return removed, nil
}

func (s *Service) cleanupStaleTemps() {
	entries, err := os.ReadDir(s.RootDir())
	if err != nil {
		return
	}
	cutoff := time.Now().Add(-2 * time.Hour)
	for _, e := range entries {
		if !e.IsDir() || !strings.HasPrefix(e.Name(), ".staging-") {
			continue
		}
		if info, err := e.Info(); err == nil && info.ModTime().Before(cutoff) {
			_ = os.RemoveAll(filepath.Join(s.RootDir(), e.Name()))
		}
	}
}

// StartJob 启动一个后台任务（同一时刻只允许一个备份/校验/恢复暂存任务）。
func (s *Service) StartJob(kind, targetID, note string, sources ...string) (*Job, error) {
	s.jobMu.Lock()
	defer s.notifySubs()
	defer s.jobMu.Unlock()
	if s.current != nil && s.current.State == "running" {
		return nil, ErrJobBusy
	}
	now := time.Now()
	job := &Job{
		ID:        time.Now().Format("150405") + "-" + newToken(3),
		Kind:      kind,
		State:     "running",
		Stage:     "排队中",
		TargetID:  targetID,
		StartedAt: now,
	}
	s.current = job
	source := "manual"
	if len(sources) > 0 && strings.TrimSpace(sources[0]) != "" {
		source = strings.TrimSpace(sources[0])
	}
	go s.runJob(job.ID, kind, targetID, note, source)
	cp := *job
	return &cp, nil
}

func (s *Service) updateJob(id string, mutate func(*Job)) {
	s.jobMu.Lock()
	defer s.notifySubs()
	defer s.jobMu.Unlock()
	if s.current == nil || s.current.ID != id {
		return
	}
	mutate(s.current)
}

func (s *Service) finishJob(id string, err error, resultMsg string, backupID string) {
	now := time.Now()
	s.jobMu.Lock()
	defer s.notifySubs()
	defer s.jobMu.Unlock()
	if s.current == nil || s.current.ID != id {
		return
	}
	finished := *s.current
	finished.FinishedAt = &now
	if err != nil {
		finished.State = "failed"
		finished.Message = err.Error()
	} else {
		finished.State = "done"
		finished.Message = resultMsg
	}
	if backupID != "" {
		finished.BackupID = backupID
	}
	cp := finished
	s.last = &cp
	s.current = nil
}

func (s *Service) runJob(id, kind, targetID, note, source string) {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Minute)
	defer cancel()
	setStage := func(stage string) {
		s.updateJob(id, func(j *Job) { j.Stage = stage })
	}
	switch kind {
	case "create":
		m, err := s.Create(ctx, CreateOptions{Note: note, Source: source, OnStage: setStage})
		msg := "备份已创建并通过完整性校验"
		if err == nil {
			msg += "（压缩后 " + formatBytes(m.CompressedSize) + "）"
		}
		s.finishJob(id, err, msg, m.ID)
	case "verify":
		m, err := s.Verify(ctx, targetID, setStage)
		msg := "备份校验通过（SHA-256 与 integrity_check 一致）"
		s.finishJob(id, err, msg, m.ID)
	case "health-check":
		h := RunHealthCheck(ctx, s.aiHomeDir)
		msg := "数据库健康检查完成"
		if h.State != "ok" {
			msg = "数据库健康检查异常: " + h.Message
			s.finishJob(id, errors.New(msg), "", "")
			return
		}
		s.finishJob(id, nil, "数据库健康检查通过（"+h.Message+"）", "")
	case "restore-stage":
		st, err := StageRestore(ctx, s.aiHomeDir, targetID, setStage)
		msg := "恢复副本已校验并暂存；重启服务后将自动应用"
		if err == nil {
			s.finishJob(id, err, msg, st.ID)
		} else {
			s.finishJob(id, err, "", "")
		}
	default:
		s.finishJob(id, errors.New("未知备份任务类型: "+kind), "", "")
	}
}

func formatBytes(n int64) string {
	if n >= 1<<30 {
		return fmt.Sprintf("%.2f GiB", float64(n)/(1<<30))
	}
	return fmt.Sprintf("%.0f MiB", float64(n)/(1<<20))
}
