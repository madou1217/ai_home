package dbbackup

import (
	"context"
	"encoding/json"
	"log"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
)

// RunHealthCheck 在后台对活库执行 PRAGMA quick_check(1) 并持久化结果供 CLI/API 查看。
func RunHealthCheck(ctx context.Context, aiHomeDir string) Health {
	started := time.Now()
	s := NewService(aiHomeDir)
	dbPath, err := s.dbPath()
	h := Health{CheckedAt: time.Now(), State: "error"}
	if err != nil {
		h.Message = err.Error()
		return h
	}
	checkCtx, cancel := context.WithTimeout(ctx, 5*time.Minute)
	defer cancel()
	db, openErr := appstate.OpenLiveReader(checkCtx, dbPath)
	if openErr != nil {
		h.Message = openErr.Error()
		h.DurationMS = time.Since(started).Milliseconds()
		s.recordHealth(checkCtx, h)
		return h
	}
	defer db.Close()
	var result string
	qErr := db.QueryRowContext(checkCtx, "PRAGMA quick_check(1)").Scan(&result)
	h.DurationMS = time.Since(started).Milliseconds()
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
	s.recordHealth(context.Background(), h)
	return h
}

func (s *Service) recordHealth(ctx context.Context, h Health) {
	s.healthMu.Lock()
	s.lastHealth = h
	s.healthMu.Unlock()
	dbPath, err := s.dbPath()
	if err != nil {
		return
	}
	encoded, err := json.Marshal(h)
	if err != nil {
		return
	}
	writeCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = appstate.UpdateKV(writeCtx, dbPath, healthKVKey, func(_ string, _ bool) (string, error) {
		return string(encoded), nil
	})
}

// StartScheduler 启动后台自动备份与健康自检；ctx 取消时自动退出。
func StartScheduler(ctx context.Context, aiHomeDir string) func() {
	svc := NewService(aiHomeDir)
	loopCtx, cancel := context.WithCancel(ctx)
	done := make(chan struct{})
	go func() {
		defer close(done)
		svc.cleanupStaleTemps()
		// 服务起来后先稳定 45 秒再做首轮检查，不抢启动窗口。
		timer := time.NewTimer(45 * time.Second)
		defer timer.Stop()
		select {
		case <-loopCtx.Done():
			return
		case <-timer.C:
		}

		lastHealthRun := time.Now()
		_ = RunHealthCheck(loopCtx, aiHomeDir)
		maybeAutoBackup(loopCtx, svc)

		ticker := time.NewTicker(1 * time.Minute)
		defer ticker.Stop()
		for {
			select {
			case <-loopCtx.Done():
				return
			case <-ticker.C:
				if time.Since(lastHealthRun) >= 24*time.Hour {
					lastHealthRun = time.Now()
					_ = RunHealthCheck(loopCtx, aiHomeDir)
				}
				maybeAutoBackup(loopCtx, svc)
			}
		}
	}()
	return func() {
		cancel()
		<-done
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
	// 后台自动任务由 job goroutine 执行；此处只在启动日志记录已触发。
	log.Printf("[dbbackup] auto backup started (job=%s interval=%dmin keep=%d)", job.ID, st.IntervalMinutes, st.MaxCount)
}
