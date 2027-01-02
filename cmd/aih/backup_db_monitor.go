package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
)

func runBackupDBMonitorCommand(ctx context.Context, home string, flags map[string]string, jsonOut bool, runtime commandRuntime) error {
	service := dbbackup.NewService(home)
	if flags["watch"] != "true" {
		snap, source := readCurrentMonitorSnapshot(ctx, home, service, true)
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "source": source, "monitor": snap})
		}
		writeBackupMonitorSnapshot(runtime.stdout, snap, source)
		if snap.Level == "critical" {
			return &cliExitCode{code: 2}
		}
		return nil
	}

	intervalSec := parsePositiveIntFlag(flags, "interval", 5)
	if intervalSec < 2 {
		intervalSec = 2
	}
	if intervalSec > 3600 {
		intervalSec = 3600
	}
	if !jsonOut {
		_, _ = fmt.Fprintf(runtime.stdout, "持续监控运行中（每 %d 秒刷新，Ctrl-C 退出）\n", intervalSec)
	}
	for {
		if ctx.Err() != nil {
			return nil
		}
		snap, source := readCurrentMonitorSnapshot(ctx, home, service, false)
		if jsonOut {
			_ = writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "source": source, "monitor": snap})
		} else {
			writeBackupMonitorSnapshot(runtime.stdout, snap, source)
			_, _ = fmt.Fprintln(runtime.stdout)
		}
		timer := time.NewTimer(time.Duration(intervalSec) * time.Second)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil
		case <-timer.C:
		}
	}
}

func runBackupDBMonitorEventsCommand(ctx context.Context, home string, flags map[string]string, jsonOut bool, runtime commandRuntime) error {
	service := dbbackup.NewService(home)
	snap, source := readCurrentMonitorSnapshot(ctx, home, service, false)
	limit := parsePositiveIntFlag(flags, "limit", 30)
	if limit < 1 {
		limit = 1
	}
	if limit > len(snap.Events) {
		limit = len(snap.Events)
	}
	events := snap.Events[:limit]
	if jsonOut {
		return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "source": source, "events": events})
	}
	if len(events) == 0 {
		_, _ = fmt.Fprintln(runtime.stdout, "监控期间未记录到数据库异常事件（来源: "+source+"）")
		return nil
	}
	_, _ = fmt.Fprintf(runtime.stdout, "最近 %d 条数据库异常事件（来源: %s）:\n", len(events), source)
	for _, ev := range events {
		lvl := eventLevelLabel(ev.Level)
		_, _ = fmt.Fprintf(runtime.stdout, "%s  [%s] %-10s 次数=%-3d %s\n", ev.LastAt.Format("01-02 15:04:05"), lvl, ev.Kind, ev.Count, ev.Message)
	}
	return nil
}

func runBackupDBMonitorConfigCommand(ctx context.Context, home string, flags map[string]string, jsonOut bool, runtime commandRuntime) error {
	service := dbbackup.NewService(home)
	current, err := service.LoadMonitorSettings(ctx)
	if err != nil {
		return err
	}
	if snap, online := fetchServerOverviewMonitor(ctx, home); online {
		current = snap.Settings
	}
	next := current
	if flags["enable"] == "true" {
		next.Enabled = true
	}
	if flags["disable"] == "true" {
		next.Enabled = false
	}
	if v := parsePositiveIntFlag(flags, "sample-seconds", 0); v > 0 {
		next.SampleIntervalSeconds = v
	}
	if v := parsePositiveIntFlag(flags, "health-interval", 0); v > 0 {
		next.HealthIntervalMinutes = v
	}
	if v := parsePositiveIntFlag(flags, "wal-warn-mb", 0); v > 0 {
		next.WALWarnMB = v
	}
	if v := parsePositiveIntFlag(flags, "latency-warn-ms", 0); v > 0 {
		next.LatencyWarnMS = v
	}

	saved := next
	source := "本地持久化设置"
	if st, ok := saveServerMonitorSettings(ctx, home, next); ok {
		saved = st
		source = "运行中的 server（已立即生效）"
	} else {
		st, saveErr := service.SaveMonitorSettings(ctx, next)
		if saveErr != nil {
			return saveErr
		}
		saved = st
	}
	if jsonOut {
		return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "source": source, "settings": saved})
	}
	_, _ = fmt.Fprintf(runtime.stdout, "监控设置（%s）: 启用=%s · 采样间隔 %d 秒 · 深度自检每 %d 分钟 · WAL 告警 %d MB · 点查延迟告警 %d ms\n",
		source, backupDBOnOffText(saved.Enabled), saved.SampleIntervalSeconds, saved.HealthIntervalMinutes, saved.WALWarnMB, saved.LatencyWarnMS)
	return nil
}

func readCurrentMonitorSnapshot(ctx context.Context, home string, service *dbbackup.Service, probe bool) (dbbackup.MonitorSnapshot, string) {
	if probe {
		body, err := doLocalMonitorRequest(ctx, home, http.MethodPost, "/probe", []byte("{}"))
		if err == nil {
			var resp struct {
				OK      bool                     `json:"ok"`
				Monitor dbbackup.MonitorSnapshot `json:"monitor"`
			}
			if json.Unmarshal(body, &resp) == nil && resp.OK {
				return resp.Monitor, "运行中的 server（刚刚实时点查）"
			}
		}
	} else if snap, ok := fetchServerOverviewMonitor(ctx, home); ok {
		return snap, "运行中的 server（监控内存快照）"
	}
	return service.MonitorSnapshot(), "本地 app_kv 持久化快照（server 离线或监控未写入时仅含上次持久化数据）"
}

func fetchServerOverviewMonitor(ctx context.Context, home string) (dbbackup.MonitorSnapshot, bool) {
	body, err := doLocalMonitorRequest(ctx, home, http.MethodGet, "", nil)
	if err != nil {
		return dbbackup.MonitorSnapshot{}, false
	}
	var ov dbbackup.Overview
	if json.Unmarshal(body, &ov) != nil || !ov.OK {
		return dbbackup.MonitorSnapshot{}, false
	}
	return ov.Monitor, true
}

func saveServerMonitorSettings(ctx context.Context, home string, st dbbackup.MonitorSettings) (dbbackup.MonitorSettings, bool) {
	payload, _ := json.Marshal(st)
	body, err := doLocalMonitorRequest(ctx, home, http.MethodPost, "/monitor-settings", payload)
	if err != nil {
		return dbbackup.MonitorSettings{}, false
	}
	var resp struct {
		OK              bool                     `json:"ok"`
		MonitorSettings dbbackup.MonitorSettings `json:"monitorSettings"`
	}
	if json.Unmarshal(body, &resp) != nil || !resp.OK {
		return dbbackup.MonitorSettings{}, false
	}
	return resp.MonitorSettings, true
}

func doLocalMonitorRequest(ctx context.Context, home string, method, suffix string, body []byte) ([]byte, error) {
	key := strings.TrimSpace(resolveManagementKey(home))
	if key == "" {
		return nil, errors.New("management_key_unavailable")
	}
	host := "127.0.0.1"
	port := 9527
	dbPath := filepath.Join(home, "aih.db")
	if raw, found, err := appstate.ReadKV(ctx, dbPath, appstate.KeyServerConfig); err == nil && found {
		var cfg struct {
			Host string `json:"host"`
			Port int    `json:"port"`
		}
		if json.Unmarshal([]byte(raw), &cfg) == nil {
			h := strings.TrimSpace(cfg.Host)
			if h != "" && h != "0.0.0.0" && h != "::" && h != "[::]" {
				host = h
			}
			if cfg.Port > 0 && cfg.Port < 65536 {
				port = cfg.Port
			}
		}
	}
	var reader io.Reader
	if body != nil {
		reader = bytes.NewReader(body)
	}
	reqCtx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	url := fmt.Sprintf("http://%s:%d/v1/management/webui/backup-db%s", host, port, suffix)
	req, err := http.NewRequestWithContext(reqCtx, method, url, reader)
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+key)
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{
		Timeout:   10 * time.Second,
		Transport: &http.Transport{Proxy: nil},
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4*1024*1024))
	if err != nil {
		return nil, err
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, string(raw))
	}
	return raw, nil
}

func parsePositiveIntFlag(flags map[string]string, key string, fallback int) int {
	raw := strings.TrimSpace(flags[key])
	if raw == "" {
		return fallback
	}
	v, err := strconv.Atoi(raw)
	if err != nil {
		return fallback
	}
	return v
}

func eventLevelLabel(level string) string {
	if level == "critical" {
		return "严重"
	}
	return "警告"
}

func writeBackupMonitorSnapshot(out io.Writer, snap dbbackup.MonitorSnapshot, source string) {
	lvlText := "正常"
	if snap.Level == "critical" {
		lvlText = "异常"
	} else if snap.Level == "warn" {
		lvlText = "注意"
	}
	_, _ = fmt.Fprintf(out, "【数据库持续健康监控】状态: %s · 监控运行中=%v · 启用=%v · 采样间隔 %d 秒（来源: %s）\n",
		lvlText, snap.Running, snap.Enabled, snap.Settings.SampleIntervalSeconds, source)
	if snap.Reason != "" {
		_, _ = fmt.Fprintf(out, "判定说明: %s\n", snap.Reason)
	}
	_, _ = fmt.Fprintf(out, "实时点查: ok=%v · 延迟 %d ms（超时阈值 %d ms） · 最近采样 %s · 下次采样 %s\n",
		snap.ProbeOK, snap.ProbeMS, snap.ProbeTimeoutMS, monitorClockText(snap.LastSampleAt), monitorClockText(snap.NextSampleAt))
	_, _ = fmt.Fprintf(out, "文件指标: 库大小 %.1f MB · WAL %.1f MB · SHM %.2f MB · 磁盘可用 %.1f GB\n",
		float64(snap.DBSize)/(1<<20), float64(snap.WALSize)/(1<<20), float64(snap.SHMSize)/(1<<20), float64(snap.FreeBytes)/(1<<30))
	_, _ = fmt.Fprintf(out, "错误窗口: 近5分钟[522=%d 非DB26=%d 损坏11=%d 锁等待=%d] · 近1小时[522=%d 非DB26=%d 损坏11=%d 锁等待=%d]\n",
		snap.Window5m.IO522, snap.Window5m.NotDB26, snap.Window5m.Corrupt, snap.Window5m.LockBusy,
		snap.Window1h.IO522, snap.Window1h.NotDB26, snap.Window1h.Corrupt, snap.Window1h.LockBusy)
	_, _ = fmt.Fprintf(out, "累计计数: 522=%d · 26=%d · 11=%d · 锁等待=%d · 点查超时=%d · 点查其他错误=%d\n",
		snap.Totals.IO522, snap.Totals.NotDB26, snap.Totals.Corrupt11, snap.Totals.LockBusy, snap.Totals.ProbeTimeout, snap.Totals.ProbeError)
	deepAt := "-"
	if !snap.LastDeepCheck.CheckedAt.IsZero() {
		deepAt = snap.LastDeepCheck.CheckedAt.Format("01-02 15:04:05")
	}
	nextAt := "-"
	if !snap.NextDeepCheckAt.IsZero() {
		nextAt = snap.NextDeepCheckAt.Format("01-02 15:04:05")
	}
	_, _ = fmt.Fprintf(out, "全量自检: 上次 %s · 状态 %s · %s · 耗时 %d ms · 下次预计 %s\n",
		deepAt, snap.LastDeepCheck.State, snap.LastDeepCheck.Message, snap.LastDeepCheck.DurationMS, nextAt)
	if len(snap.Events) > 0 {
		n := len(snap.Events)
		if n > 5 {
			n = 5
		}
		_, _ = fmt.Fprintf(out, "最近 %d 条事件（更多见 aih backup db events）:\n", n)
		for i := 0; i < n; i++ {
			ev := snap.Events[i]
			_, _ = fmt.Fprintf(out, "  %s [%s] %s 次数=%d %s\n", ev.LastAt.Format("01-02 15:04:05"), eventLevelLabel(ev.Level), ev.Kind, ev.Count, ev.Message)
		}
	}
}

func monitorClockText(t time.Time) string {
	if t.IsZero() {
		return "-"
	}
	return t.Format("15:04:05")
}
