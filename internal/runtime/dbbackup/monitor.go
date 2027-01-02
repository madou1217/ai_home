package dbbackup

import (
	"context"
	"database/sql"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

const (
	monitorSettingsKVKey = "config:db-monitor"
	monitorStateKVKey    = "status:db-monitor"

	DefaultMonitorSampleSeconds   = 15
	DefaultMonitorHealthIntervalM = 360
	DefaultMonitorWALWarnMB       = 512
	DefaultMonitorLatencyWarnMS   = 200
	monitorProbeTimeoutMS         = 2000
	monitorMaxPoints              = 1440
	monitorMaxPersistedPoints     = 240
	monitorMaxEvents              = 100
	monitorMaxPersistedEvents     = 60
	monitorMaxLogReadPerTick      = 4 << 20
)

// MonitorSettings 控制持续健康监控的采样与深度自检节奏。
type MonitorSettings struct {
	Enabled               bool `json:"enabled"`
	SampleIntervalSeconds int  `json:"sampleIntervalSeconds"`
	HealthIntervalMinutes int  `json:"healthIntervalMinutes"`
	WALWarnMB             int  `json:"walWarnMB"`
	LatencyWarnMS         int  `json:"latencyWarnMs"`
}

func defaultMonitorSettings() MonitorSettings {
	return MonitorSettings{
		Enabled:               true,
		SampleIntervalSeconds: DefaultMonitorSampleSeconds,
		HealthIntervalMinutes: DefaultMonitorHealthIntervalM,
		WALWarnMB:             DefaultMonitorWALWarnMB,
		LatencyWarnMS:         DefaultMonitorLatencyWarnMS,
	}
}

func normalizeMonitorSettings(in MonitorSettings) MonitorSettings {
	out := in
	if out.SampleIntervalSeconds < 5 {
		out.SampleIntervalSeconds = DefaultMonitorSampleSeconds
	}
	if out.SampleIntervalSeconds > 300 {
		out.SampleIntervalSeconds = 300
	}
	if out.HealthIntervalMinutes < 30 {
		out.HealthIntervalMinutes = DefaultMonitorHealthIntervalM
	}
	if out.HealthIntervalMinutes > 7*24*60 {
		out.HealthIntervalMinutes = 7 * 24 * 60
	}
	if out.WALWarnMB < 32 {
		out.WALWarnMB = DefaultMonitorWALWarnMB
	}
	if out.WALWarnMB > 32768 {
		out.WALWarnMB = 32768
	}
	if out.LatencyWarnMS < 20 {
		out.LatencyWarnMS = DefaultMonitorLatencyWarnMS
	}
	if out.LatencyWarnMS > 10000 {
		out.LatencyWarnMS = 10000
	}
	return out
}

// ErrorWindow 是滑动时间窗口内观测到的 SQLite 错误计数。
type ErrorWindow struct {
	IO522    int64 `json:"io522"`
	NotDB26  int64 `json:"notDb26"`
	Corrupt  int64 `json:"corrupt11"`
	LockBusy int64 `json:"lockBusy"`
}

// ErrorTotals 是持续监控累计的各类异常计数。
type ErrorTotals struct {
	IO522        int64 `json:"io522"`
	NotDB26      int64 `json:"notDb26"`
	Corrupt11    int64 `json:"corrupt11"`
	LockBusy     int64 `json:"lockBusy"`
	ProbeTimeout int64 `json:"probeTimeout"`
	ProbeError   int64 `json:"probeError"`
}

// MonitorPoint 是一帧采样指标，用于趋势曲线展示。
type MonitorPoint struct {
	AtMS       int64 `json:"atMs"`
	ProbeMS    int64 `json:"probeMs"`
	WALBytes   int64 `json:"walBytes"`
	DBBytes    int64 `json:"dbBytes"`
	CumIO      int64 `json:"cumIo"`
	CumNotDB   int64 `json:"cumNotDb"`
	CumCorrupt int64 `json:"cumCorrupt"`
	CumLock    int64 `json:"cumLock"`
}

// MonitorEvent 是一条异常事件（相同类别 5 分钟内合并计数，避免刷屏冲掉其它异常）。
type MonitorEvent struct {
	ID      string    `json:"id"`
	At      time.Time `json:"at"`
	LastAt  time.Time `json:"lastAt"`
	Level   string    `json:"level"`
	Kind    string    `json:"kind"`
	Message string    `json:"message"`
	Count   int       `json:"count"`
}

// MonitorSnapshot 是持续健康监控的只读快照；读取只访问内存，满足 100ms 预算。
type MonitorSnapshot struct {
	Enabled         bool            `json:"enabled"`
	Running         bool            `json:"running"`
	Level           string          `json:"level"`
	Reason          string          `json:"reason"`
	LastSampleAt    time.Time       `json:"lastSampleAt,omitempty"`
	NextSampleAt    time.Time       `json:"nextSampleAt,omitempty"`
	ProbeOK         bool            `json:"probeOk"`
	ProbeMS         int64           `json:"probeMs"`
	ProbeTimeoutMS  int             `json:"probeTimeoutMs"`
	DBSize          int64           `json:"dbSize"`
	WALSize         int64           `json:"walSize"`
	SHMSize         int64           `json:"shmSize"`
	FreeBytes       int64           `json:"freeBytes"`
	Window5m        ErrorWindow     `json:"window5m"`
	Window1h        ErrorWindow     `json:"window1h"`
	Totals          ErrorTotals     `json:"totals"`
	LastDeepCheck   Health          `json:"lastDeepCheck"`
	NextDeepCheckAt time.Time       `json:"nextDeepCheckAt,omitempty"`
	Settings        MonitorSettings `json:"settings"`
	Points          []MonitorPoint  `json:"points"`
	Events          []MonitorEvent  `json:"events"`
	UpdatedAt       time.Time       `json:"updatedAt"`
}

type monitorDelta struct {
	at      time.Time
	io      int64
	notdb   int64
	corrupt int64
	lock    int64
}

type persistedMonitor struct {
	Settings MonitorSettings `json:"settings"`
	Totals   ErrorTotals     `json:"totals"`
	Points   []MonitorPoint  `json:"points"`
	Events   []MonitorEvent  `json:"events"`
	SavedAt  time.Time       `json:"savedAt"`
}

type monitorRuntime struct {
	mu             sync.Mutex
	probeMu        sync.Mutex
	loadOnce       sync.Once
	settings       MonitorSettings
	settingsLoaded bool
	running        bool
	lastSampleAt   time.Time
	nextSampleAt   time.Time
	probeOK        bool
	probeMS        int64
	dbSize         int64
	walSize        int64
	shmSize        int64
	freeBytes      int64
	totals         ErrorTotals
	deltas         []monitorDelta
	points         []MonitorPoint
	events         []MonitorEvent
	level          string
	reason         string
	lastCriticalAt time.Time
	updatedAt      time.Time
	lastPersistAt  time.Time
	dirty          bool
	logOffset      int64
	logFile        string
	deepRunning    atomic.Bool
	db             *sql.DB
}

func newMonitorRuntime() *monitorRuntime {
	return &monitorRuntime{
		settings: defaultMonitorSettings(),
		level:    "healthy",
		probeOK:  true,
		reason:   "监控初始化中",
	}
}

type logErrorScan struct {
	io522    int64
	notdb26  int64
	corrupt  int64
	lockBusy int64
	samples  map[string]string
}

func (s *Service) monitorEngine() *monitorRuntime {
	if s.monitor == nil {
		s.monitor = newMonitorRuntime()
	}
	return s.monitor
}

func (m *monitorRuntime) ensureLoaded(s *Service) {
	m.loadOnce.Do(func() {
		dbPath, err := s.dbPath()
		if err != nil {
			return
		}
		ctx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		defer cancel()
		m.mu.Lock()
		defer m.mu.Unlock()
		if raw, found, err := appstate.ReadKV(ctx, dbPath, monitorStateKVKey); err == nil && found && strings.TrimSpace(raw) != "" {
			var pm persistedMonitor
			if json.Unmarshal([]byte(raw), &pm) == nil {
				m.totals = pm.Totals
				m.points = append([]MonitorPoint(nil), pm.Points...)
				m.events = append([]MonitorEvent(nil), pm.Events...)
				if len(pm.Points) > 0 {
					last := pm.Points[len(pm.Points)-1]
					m.dbSize = last.DBBytes
					m.walSize = last.WALBytes
				}
			}
		}
	})
}

// LoadMonitorSettings 读取监控策略设置（不存在时返回默认值）。
func (s *Service) LoadMonitorSettings(ctx context.Context) (MonitorSettings, error) {
	defaults := defaultMonitorSettings()
	dbPath, err := s.dbPath()
	if err != nil {
		return defaults, err
	}
	raw, found, err := appstate.ReadKV(ctx, dbPath, monitorSettingsKVKey)
	if err != nil || !found || strings.TrimSpace(raw) == "" {
		return defaults, nil
	}
	var st MonitorSettings
	if json.Unmarshal([]byte(raw), &st) != nil {
		return defaults, nil
	}
	return normalizeMonitorSettings(st), nil
}

// SaveMonitorSettings 保存监控策略设置，并立即作用于运行中的采集循环。
func (s *Service) SaveMonitorSettings(ctx context.Context, next MonitorSettings) (MonitorSettings, error) {
	st := normalizeMonitorSettings(next)
	dbPath, err := s.dbPath()
	if err != nil {
		return st, err
	}
	encoded, _ := json.Marshal(st)
	err = appstate.UpdateKV(ctx, dbPath, monitorSettingsKVKey, func(_ string, _ bool) (string, error) {
		return string(encoded), nil
	})
	m := s.monitorEngine()
	m.mu.Lock()
	m.settings = st
	m.settingsLoaded = true
	m.mu.Unlock()
	s.notifySubs()
	return st, err
}

// MonitorSnapshot 返回纯内存的实时健康监控快照，不执行额外 SQL 或全量扫描。
func (s *Service) MonitorSnapshot() MonitorSnapshot {
	m := s.monitorEngine()
	m.ensureLoaded(s)
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.snapshotLocked(s)
}

func (m *monitorRuntime) snapshotLocked(s *Service) MonitorSnapshot {
	now := time.Now()
	w5 := ErrorWindow{}
	w1 := ErrorWindow{}
	for _, d := range m.deltas {
		age := now.Sub(d.at)
		if age <= 5*time.Minute {
			w5.IO522 += d.io
			w5.NotDB26 += d.notdb
			w5.Corrupt += d.corrupt
			w5.LockBusy += d.lock
		}
		if age <= time.Hour {
			w1.IO522 += d.io
			w1.NotDB26 += d.notdb
			w1.Corrupt += d.corrupt
			w1.LockBusy += d.lock
		}
	}
	h := s.currentHealth()
	interval := m.settings.HealthIntervalMinutes
	if interval <= 0 {
		interval = DefaultMonitorHealthIntervalM
	}
	var nextDeep time.Time
	if !h.CheckedAt.IsZero() {
		nextDeep = h.CheckedAt.Add(time.Duration(interval) * time.Minute)
	}
	points := make([]MonitorPoint, len(m.points))
	copy(points, m.points)
	events := m.events
	if len(events) > 50 {
		events = events[:50]
	}
	evCopy := make([]MonitorEvent, len(events))
	copy(evCopy, events)
	return MonitorSnapshot{
		Enabled:         m.settings.Enabled,
		Running:         m.running,
		Level:           m.level,
		Reason:          m.reason,
		LastSampleAt:    m.lastSampleAt,
		NextSampleAt:    m.nextSampleAt,
		ProbeOK:         m.probeOK,
		ProbeMS:         m.probeMS,
		ProbeTimeoutMS:  monitorProbeTimeoutMS,
		DBSize:          m.dbSize,
		WALSize:         m.walSize,
		SHMSize:         m.shmSize,
		FreeBytes:       m.freeBytes,
		Window5m:        w5,
		Window1h:        w1,
		Totals:          m.totals,
		LastDeepCheck:   h,
		NextDeepCheckAt: nextDeep,
		Settings:        m.settings,
		Points:          points,
		Events:          evCopy,
		UpdatedAt:       m.updatedAt,
	}
}

func (s *Service) currentHealth() Health {
	s.healthMu.Lock()
	h := s.lastHealth
	s.healthMu.Unlock()
	if h.State == "" {
		h = s.loadPersistedHealth(context.Background())
		s.healthMu.Lock()
		if s.lastHealth.State == "" {
			s.lastHealth = h
		}
		s.healthMu.Unlock()
	}
	if h.State == "" {
		h.State = "unknown"
	}
	return h
}

// RunMonitorProbe 立即执行一轮轻量点查与日志增量扫描并返回最新快照。
func (s *Service) RunMonitorProbe(ctx context.Context) MonitorSnapshot {
	return s.sampleMonitor(ctx)
}

func (s *Service) sampleMonitor(ctx context.Context) MonitorSnapshot {
	m := s.monitorEngine()
	m.ensureLoaded(s)
	m.probeMu.Lock()
	defer m.probeMu.Unlock()

	m.mu.Lock()
	st := m.settings
	needLoadSt := !m.settingsLoaded
	m.mu.Unlock()
	if needLoadSt {
		if loadedSt, err := s.LoadMonitorSettings(ctx); err == nil {
			st = loadedSt
			m.mu.Lock()
			m.settings = st
			m.settingsLoaded = true
			m.mu.Unlock()
		}
	}

	dbPath, _ := s.dbPath()
	var dbSize, walSize, shmSize int64
	if info, err := os.Stat(dbPath); err == nil {
		dbSize = info.Size()
	}
	if info, err := os.Stat(dbPath + "-wal"); err == nil {
		walSize = info.Size()
	}
	if info, err := os.Stat(dbPath + "-shm"); err == nil {
		shmSize = info.Size()
	}
	freeBytes := availableDiskBytes(s.aiHomeDir)

	scan := logErrorScan{samples: make(map[string]string)}
	probeOK := true
	probeMS := int64(0)
	var probeErrKind, probeErrMsg string

	if st.Enabled {
		scan = s.scanServerLogDelta()
		probeStart := time.Now()
		probeCtx, cancel := context.WithTimeout(ctx, monitorProbeTimeoutMS*time.Millisecond)
		pErr := s.runPointProbe(probeCtx)
		probeMS = time.Since(probeStart).Milliseconds()
		cancel()
		if pErr != nil {
			low := strings.ToLower(pErr.Error())
			switch {
			case strings.Contains(low, "context deadline exceeded") || strings.Contains(low, "timeout"):
				probeOK = false
				probeErrKind = "probe_timeout"
				probeErrMsg = "点查超时: " + shortErrText(pErr.Error())
			case strings.Contains(low, "522") || strings.Contains(low, "short read"):
				probeOK = false
				probeErrKind = "io522"
				probeErrMsg = "点查捕获 I/O 错误: " + shortErrText(pErr.Error())
			case strings.Contains(low, "not a database") || strings.Contains(low, "malformed") || strings.Contains(low, "corrupt"):
				probeOK = false
				probeErrKind = "corrupt11"
				probeErrMsg = "点查捕获数据库损坏错误: " + shortErrText(pErr.Error())
			default:
				probeOK = false
				probeErrKind = "probe_error"
				probeErrMsg = "点查异常: " + shortErrText(pErr.Error())
			}
		}
	}

	now := time.Now()
	m.mu.Lock()
	m.dbSize = dbSize
	m.walSize = walSize
	m.shmSize = shmSize
	m.freeBytes = freeBytes
	m.lastSampleAt = now
	m.nextSampleAt = now.Add(time.Duration(st.SampleIntervalSeconds) * time.Second)
	if st.Enabled {
		m.probeOK = probeOK
		m.probeMS = probeMS
		var d monitorDelta
		d.at = now
		d.io = scan.io522
		d.notdb = scan.notdb26
		d.corrupt = scan.corrupt
		d.lock = scan.lockBusy
		m.totals.IO522 += scan.io522
		m.totals.NotDB26 += scan.notdb26
		m.totals.Corrupt11 += scan.corrupt
		m.totals.LockBusy += scan.lockBusy

		if probeErrKind != "" {
			switch probeErrKind {
			case "probe_timeout":
				m.totals.ProbeTimeout++
				m.recordEventLocked("warn", "probe_timeout", probeErrMsg, now)
			case "io522":
				m.totals.IO522++
				d.io++
				m.recordEventLocked("critical", "io522", probeErrMsg, now)
			case "corrupt11":
				m.totals.Corrupt11++
				d.corrupt++
				m.recordEventLocked("critical", "corrupt11", probeErrMsg, now)
			default:
				m.totals.ProbeError++
				m.recordEventLocked("warn", "probe_error", probeErrMsg, now)
			}
			m.dirty = true
		}
		for _, item := range []struct{ kind, level, label, key string }{
			{"io522", "critical", "I/O 错误(522)", "io522"},
			{"notadb26", "critical", "非数据库错误(26)", "notadb26"},
			{"corrupt11", "critical", "数据库损坏(11)", "corrupt11"},
			{"lock_busy", "warn", "数据库锁等待", "lock_busy"},
		} {
			if msg := strings.TrimSpace(scan.samples[item.key]); msg != "" {
				m.recordEventLocked(item.level, item.kind, item.label+": "+shortErrText(msg), now)
				m.dirty = true
			}
		}

		m.deltas = append(m.deltas, d)
		m.points = append(m.points, MonitorPoint{
			AtMS:       now.UnixMilli(),
			ProbeMS:    probeMS,
			WALBytes:   walSize,
			DBBytes:    dbSize,
			CumIO:      m.totals.IO522,
			CumNotDB:   m.totals.NotDB26,
			CumCorrupt: m.totals.Corrupt11,
			CumLock:    m.totals.LockBusy,
		})
		cutoff := now.Add(-time.Hour)
		keepFrom := 0
		for keepFrom < len(m.deltas) && m.deltas[keepFrom].at.Before(cutoff) {
			keepFrom++
		}
		if keepFrom > 0 {
			m.deltas = append([]monitorDelta(nil), m.deltas[keepFrom:]...)
		}
		if len(m.points) > monitorMaxPoints {
			m.points = append([]MonitorPoint(nil), m.points[len(m.points)-monitorMaxPoints:]...)
		}
	}
	backupSt := s.cachedBackupSettings(ctx)
	m.computeLevelLocked(st, backupSt, s.currentHealth(), now)
	m.updatedAt = now
	shouldPersist := m.dirty || time.Since(m.lastPersistAt) >= time.Minute
	m.mu.Unlock()

	if shouldPersist {
		s.persistMonitor()
	}
	s.notifySubs()
	return s.MonitorSnapshot()
}

func (s *Service) cachedBackupSettings(ctx context.Context) Settings {
	s.settingsMu.Lock()
	if !s.settingsCacheAt.IsZero() && time.Since(s.settingsCacheAt) < time.Minute {
		st := s.settingsCache
		s.settingsMu.Unlock()
		return st
	}
	s.settingsMu.Unlock()
	st, err := s.LoadSettings(ctx)
	if err != nil {
		st = defaultSettings()
	}
	s.settingsMu.Lock()
	s.settingsCache = st
	s.settingsCacheAt = time.Now()
	s.settingsMu.Unlock()
	return st
}

func (m *monitorRuntime) recordEventLocked(level, kind, message string, now time.Time) {
	for i := range m.events {
		if m.events[i].Kind != kind {
			continue
		}
		if now.Sub(m.events[i].LastAt) <= 5*time.Minute {
			m.events[i].LastAt = now
			m.events[i].Count++
			m.events[i].Message = message
			m.events[i].Level = level
			return
		}
		break
	}
	ev := MonitorEvent{
		ID:      now.Format("150405.000000") + "-" + kind,
		At:      now,
		LastAt:  now,
		Level:   level,
		Kind:    kind,
		Message: message,
		Count:   1,
	}
	m.events = append([]MonitorEvent{ev}, m.events...)
	if len(m.events) > monitorMaxEvents {
		m.events = m.events[:monitorMaxEvents]
	}
}

func (m *monitorRuntime) computeLevelLocked(st MonitorSettings, backupSt Settings, h Health, now time.Time) {
	var w5 ErrorWindow
	for _, d := range m.deltas {
		if now.Sub(d.at) <= 5*time.Minute {
			w5.IO522 += d.io
			w5.NotDB26 += d.notdb
			w5.Corrupt += d.corrupt
			w5.LockBusy += d.lock
		}
	}
	criticalNow := w5.Corrupt > 0 || w5.IO522 > 0 || w5.NotDB26 > 0 || h.State == "corrupt"
	switch {
	case criticalNow:
		m.lastCriticalAt = now
		m.level = "critical"
		parts := []string{}
		if w5.Corrupt > 0 {
			parts = append(parts, "近5分钟损坏错误 "+strconv.FormatInt(w5.Corrupt, 10)+" 次")
		}
		if w5.IO522 > 0 {
			parts = append(parts, "近5分钟 I/O 错误 "+strconv.FormatInt(w5.IO522, 10)+" 次")
		}
		if w5.NotDB26 > 0 {
			parts = append(parts, "近5分钟非数据库错误 "+strconv.FormatInt(w5.NotDB26, 10)+" 次")
		}
		if h.State == "corrupt" {
			parts = append(parts, "quick_check 报告损坏")
		}
		m.reason = strings.Join(parts, "；")
	case !m.lastCriticalAt.IsZero() && now.Sub(m.lastCriticalAt) < 15*time.Minute:
		m.level = "warn"
		m.reason = "严重异常后观察期（近 15 分钟内曾出现异常，当前 5 分钟窗口已无新增）"
	default:
		m.level = "healthy"
		m.reason = "点查正常，近 5 分钟无 I/O、损坏或非数据库异常"
	}
	if m.level == "healthy" {
		warnReasons := []string{}
		if w5.LockBusy > 0 {
			warnReasons = append(warnReasons, "近5分钟出现 "+strconv.FormatInt(w5.LockBusy, 10)+" 次锁等待")
		}
		if m.probeMS >= int64(st.LatencyWarnMS) {
			warnReasons = append(warnReasons, "点查延迟 "+strconv.FormatInt(m.probeMS, 10)+" ms 超过阈值")
		}
		if m.walSize > int64(st.WALWarnMB)*1024*1024 {
			warnReasons = append(warnReasons, "WAL 体积超过告警阈值")
		}
		if m.freeBytes > 0 && m.freeBytes < int64(backupSt.MinFreeGB)*1024*1024*1024 {
			warnReasons = append(warnReasons, "磁盘剩余空间低于保护阈值")
		}
		if st.Enabled && !m.probeOK {
			warnReasons = append(warnReasons, "最近一次点查未通过（超时/异常）")
		}
		if len(warnReasons) > 0 {
			m.level = "warn"
			m.reason = strings.Join(warnReasons, "；")
		}
	}
}

func shortErrText(s string) string {
	s = strings.TrimSpace(strings.ReplaceAll(s, "\n", " "))
	r := []rune(s)
	if len(r) > 220 {
		return string(r[:220]) + "…"
	}
	return s
}

func (s *Service) runPointProbe(ctx context.Context) error {
	m := s.monitorEngine()
	m.mu.Lock()
	db := m.db
	m.mu.Unlock()
	if db == nil {
		dbPath, err := s.dbPath()
		if err != nil {
			return err
		}
		opened, err := appstate.OpenLiveReader(ctx, dbPath)
		if err != nil {
			return err
		}
		m.mu.Lock()
		if m.db == nil {
			m.db = opened
		} else {
			_ = opened.Close()
		}
		db = m.db
		m.mu.Unlock()
	}
	var kvVal string
	if err := db.QueryRowContext(ctx, "SELECT value FROM app_kv WHERE key = ?", "config:server").Scan(&kvVal); err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil
		}
		return err
	}
	var cnt int64
	err := db.QueryRowContext(ctx, "SELECT count(*) FROM codex_reset_auto").Scan(&cnt)
	if err != nil {
		if strings.Contains(strings.ToLower(err.Error()), "no such table") {
			return nil
		}
		return err
	}
	return nil
}

func (s *Service) scanServerLogDelta() logErrorScan {
	out := logErrorScan{samples: make(map[string]string)}
	logPath := filepath.Join(s.aiHomeDir, "logs", "server", time.Now().Format("2006-01-02")+".log")
	info, err := os.Stat(logPath)
	if err != nil {
		return out
	}
	m := s.monitorEngine()
	m.mu.Lock()
	if m.logFile != logPath {
		m.logFile = logPath
		m.logOffset = info.Size()
		m.mu.Unlock()
		return out
	}
	offset := m.logOffset
	m.mu.Unlock()
	if info.Size() < offset {
		offset = 0
	}
	if info.Size() == offset {
		return out
	}
	f, err := os.Open(logPath)
	if err != nil {
		return out
	}
	defer f.Close()
	if _, err := f.Seek(offset, io.SeekStart); err != nil {
		return out
	}
	raw, err := io.ReadAll(io.LimitReader(f, monitorMaxLogReadPerTick))
	if err != nil || len(raw) == 0 {
		return out
	}
	consumed := len(raw)
	if raw[len(raw)-1] != 10 {
		lastNL := -1
		for i := len(raw) - 1; i >= 0; i-- {
			if raw[i] == 10 {
				lastNL = i
				break
			}
		}
		if lastNL < 0 {
			return out
		}
		consumed = lastNL + 1
		raw = raw[:consumed]
	}
	for _, lineBytes := range strings.Split(string(raw), "\n") {
		lineOut := strings.TrimSpace(lineBytes)
		if lineOut == "" {
			continue
		}
		low := strings.ToLower(lineOut)
		switch {
		case strings.Contains(lineOut, "(522)") || strings.Contains(low, "short read"):
			out.io522++
			out.samples["io522"] = lineOut
		case strings.Contains(low, "file is not a database") || strings.Contains(low, "not a database (26)"):
			out.notdb26++
			out.samples["notadb26"] = lineOut
		case strings.Contains(low, "database disk image is malformed") || strings.Contains(low, "malformed (11)") || strings.Contains(low, "database is corrupt"):
			out.corrupt++
			out.samples["corrupt11"] = lineOut
		case strings.Contains(low, "database is locked") || strings.Contains(low, "sqlite_busy"):
			out.lockBusy++
			out.samples["lock_busy"] = lineOut
		}
	}
	m.mu.Lock()
	if m.logFile == logPath {
		m.logOffset = offset + int64(consumed)
	}
	m.mu.Unlock()
	return out
}

func (s *Service) persistMonitor() {
	m := s.monitorEngine()
	m.mu.Lock()
	pts := m.points
	if len(pts) > monitorMaxPersistedPoints {
		pts = pts[len(pts)-monitorMaxPersistedPoints:]
	}
	evs := m.events
	if len(evs) > monitorMaxPersistedEvents {
		evs = evs[:monitorMaxPersistedEvents]
	}
	pm := persistedMonitor{
		Settings: m.settings,
		Totals:   m.totals,
		Points:   append([]MonitorPoint(nil), pts...),
		Events:   append([]MonitorEvent(nil), evs...),
		SavedAt:  time.Now(),
	}
	m.lastPersistAt = time.Now()
	m.dirty = false
	m.mu.Unlock()

	dbPath, err := s.dbPath()
	if err != nil {
		return
	}
	encoded, err := json.Marshal(pm)
	if err != nil {
		return
	}
	wCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	_ = appstate.UpdateKV(wCtx, dbPath, monitorStateKVKey, func(_ string, _ bool) (string, error) {
		return string(encoded), nil
	})
}

func (s *Service) maybeScheduleDeepCheck(ctx context.Context) {
	m := s.monitorEngine()
	m.mu.Lock()
	st := m.settings
	m.mu.Unlock()
	if !st.Enabled || m.deepRunning.Load() {
		return
	}
	h := s.currentHealth()
	interval := time.Duration(st.HealthIntervalMinutes) * time.Minute
	if !h.CheckedAt.IsZero() && time.Since(h.CheckedAt) < interval {
		return
	}
	if !m.deepRunning.CompareAndSwap(false, true) {
		return
	}
	go func() {
		defer m.deepRunning.Store(false)
		dCtx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
		defer cancel()
		_ = RunHealthCheck(dCtx, s.aiHomeDir)
	}()
}

func (s *Service) startMonitorLoop(ctx context.Context) {
	m := s.monitorEngine()
	m.ensureLoaded(s)
	m.mu.Lock()
	m.settingsLoaded = false
	m.running = true
	m.mu.Unlock()

	timer := time.NewTimer(3 * time.Second)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		m.mu.Lock()
		m.running = false
		m.closeProbeDBLocked()
		m.mu.Unlock()
		return
	case <-timer.C:
	}

	for {
		select {
		case <-ctx.Done():
			m.mu.Lock()
			m.running = false
			m.closeProbeDBLocked()
			m.mu.Unlock()
			return
		default:
		}
		snap := s.sampleMonitor(ctx)
		if snap.Enabled {
			s.maybeScheduleDeepCheck(ctx)
		}
		interval := time.Duration(snap.Settings.SampleIntervalSeconds) * time.Second
		if interval < 5*time.Second {
			interval = DefaultMonitorSampleSeconds * time.Second
		}
		t := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			t.Stop()
		case <-t.C:
		}
	}
}

func (m *monitorRuntime) closeProbeDBLocked() {
	if m.db != nil {
		_ = m.db.Close()
		m.db = nil
	}
}
