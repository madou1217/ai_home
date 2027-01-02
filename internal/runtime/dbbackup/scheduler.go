package dbbackup

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// RunHealthCheck 在后台对活库执行 PRAGMA quick_check(1) 并持久化结果供 CLI/API/SSE 查看。
func RunHealthCheck(ctx context.Context, aiHomeDir string) Health {
	started := time.Now()
	s := NewService(aiHomeDir)
	dbPath, err := s.dbPath()
	h := Health{CheckedAt: time.Now(), State: "error"}
	if err != nil {
		h.Message = err.Error()
		s.recordHealth(h)
		return h
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	db, openErr := appstate.OpenLiveReader(checkCtx, dbPath)
	if openErr != nil {
		h.Message = openErr.Error()
		h.DurationMS = time.Since(started).Milliseconds()
		s.recordHealth(h)
		return h
	}
	defer db.Close()
	var result string
	qErr := db.QueryRowContext(checkCtx, "PRAGMA quick_check(1)").Scan(&result)
	h.DurationMS = time.Since(started).Milliseconds()
	h.CheckedAt = time.Now()
	if qErr != nil {
		h.State = "corrupt"
		if ctx.Err() != nil || checkCtx.Err() != nil {
			h.State = "error"
			h.Message = "quick_check 超时或取消"
		} else {
			h.Message = qErr.Error()
		}
	} else if strings.EqualFold(strings.TrimSpace(result), "ok") {
		h.State = "ok"
		h.Message = "quick_check=ok"
	} else {
		h.State = "corrupt"
		h.Message = result
	}
	s.recordHealth(h)
	return h
}

func (s *Service) recordHealth(h Health) {
	s.healthMu.Lock()
	s.lastHealth = h
	s.healthMu.Unlock()

	dbPath, err := s.dbPath()
	if err == nil {
		encoded, encErr := json.Marshal(h)
		if encErr == nil {
			writeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			_ = appstate.UpdateKV(writeCtx, dbPath, healthKVKey, func(_ string, _ bool) (string, error) {
				return string(encoded), nil
			})
			cancel()
		}
	}
	s.notifySubs()
}

// StartScheduler 启动后台持续监控、深度健康自检与自动备份；ctx 取消或调用返回的 stop 时退出。
func StartScheduler(ctx context.Context, aiHomeDir string) func() {
	svc := NewService(aiHomeDir)
	loopCtx, cancel := context.WithCancel(ctx)
	var wg sync.WaitGroup

	wg.Add(1)
	go func() {
		defer wg.Done()
		svc.startMonitorLoop(loopCtx)
	}()

	wg.Add(1)
	go func() {
		defer wg.Done()
		svc.cleanupStaleTemps()
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		select {
		case <-loopCtx.Done():
			return
		case <-timer.C:
		}
		maybeAutoBackup(loopCtx, svc)

		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				maybeAutoBackup(loopCtx, svc)
			}
		}
	}()

	return func() {
		cancel()
		wg.Wait()
	}
}

func maybeAutoBackup(ctx context.Context, svc *Service) {
	st, err := svc.LoadSettings(ctx)
	if err != nil || !st.AutoEnabled {
		return
	}
	list, err := svc.List(ctx)
	if err != nil {
		return
	}
	var latest time.Time
	for _, m := range list {
		if m.Source == "pre-restore" {
			continue
		}
		if m.CreatedAt.After(latest) {
			latest = m.CreatedAt
		}
	}
	if !latest.IsZero() && time.Since(latest) < time.Duration(st.IntervalMinutes)*time.Minute {
		return
	}
	job, err := svc.StartJob("create", "", "自动定时备份", "auto")
	if err != nil {
		return
	}
	log.Printf("[dbbackup] auto backup started (job=%s interval=%dmin keep=%d)", job.ID, st.IntervalMinutes, st.MaxCount)
}
