package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/dbbackup"
)

func runBackupDB(ctx context.Context, home string, arguments []string, runtime commandRuntime) error {
	sub := "list"
	if len(arguments) > 0 && strings.TrimSpace(arguments[0]) != "" {
		sub = strings.ToLower(strings.TrimSpace(arguments[0]))
		arguments = arguments[1:]
	}
	if sub == "help" || sub == "--help" || sub == "-h" {
		writeBackupDBUsage(runtime.stdout)
		return nil
	}
	positionals, flags, err := parseBackupTokens(arguments)
	if err != nil {
		return err
	}
	service := dbbackup.NewService(home)
	jsonOut := flags["json"] == "true"

	switch sub {
	case "list", "ls", "status":
		ov, err := service.Overview(ctx)
		if err != nil {
			return err
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, ov)
		}
		writeBackupDBOverview(runtime.stdout, ov)
		return nil

	case "create", "add":
		if err := backupDBRejectExtraPositionals(positionals); err != nil {
			return err
		}
		note := strings.TrimSpace(flags["note"])
		if note == "" {
			note = "手动备份"
		}
		jobCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		m, err := service.Create(jobCtx, dbbackup.CreateOptions{
			Note:   note,
			Source: "manual-cli",
			OnStage: func(stage string) {
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] %s\n", stage)
			},
		})
		if err != nil {
			return err
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "backup": m})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 数据库备份已创建并校验通过：%s\n", m.ID)
		_, _ = fmt.Fprintf(runtime.stdout, "  位置: %s\n", backupDBDirText(home, m.ID))
		_, _ = fmt.Fprintf(runtime.stdout, "  大小: 压缩后 %.1f MB / 原始 %.1f MB（SHA-256 %s）\n",
			float64(m.CompressedSize)/(1<<20), float64(m.Size)/(1<<20), backupDBShortHex(m.SHA256))
		_, _ = fmt.Fprintf(runtime.stdout, "  耗时: %.1fs（integrity_check=ok，超出保留份数的旧备份已自动清理）\n", float64(m.DurationMS)/1000)
		return nil

	case "verify":
		id := backupFirstPositional(positionals)
		if id == "" {
			return errors.New("用法：aih backup db verify <备份ID> [--json]")
		}
		vCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		m, err := service.Verify(vCtx, id, func(stage string) {
			if !jsonOut {
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] %s\n", stage)
			}
		})
		if jsonOut {
			payload := map[string]any{"ok": err == nil, "backup": m}
			if err != nil {
				payload["error"] = err.Error()
			}
			_ = writeJSONDocument(runtime.stdout, payload)
			if err != nil {
				return &cliExitCode{code: 1}
			}
			return nil
		}
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 备份校验通过：%s（SHA-256 与 integrity_check 均通过）\n", m.ID)
		return nil

	case "delete", "remove", "rm":
		id := backupFirstPositional(positionals)
		if id == "" {
			return errors.New("用法：aih backup db delete <备份ID>")
		}
		if err := service.Delete(id); err != nil {
			return err
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "deleted": id})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 已删除备份：%s\n", id)
		return nil

	case "prune":
		keep := 0
		if raw := strings.TrimSpace(flags["keep"]); raw != "" {
			n, convErr := strconv.Atoi(raw)
			if convErr != nil || n < 1 {
				return errors.New("--keep 必须是大于等于 1 的整数")
			}
			keep = n
		}
		removed, err := service.Prune(keep)
		if err != nil {
			return err
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "removed": removed})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 已清理 %d 份超出保留策略的旧备份\n", removed)
		return nil

	case "config", "settings":
		current, err := service.LoadSettings(ctx)
		if err != nil {
			return err
		}
		next := current
		changed := false
		if raw := strings.TrimSpace(flags["auto"]); raw != "" {
			switch strings.ToLower(raw) {
			case "on", "true", "1", "yes":
				next.AutoEnabled, changed = true, true
			case "off", "false", "0", "no":
				next.AutoEnabled, changed = false, true
			default:
				return errors.New("--auto 只接受 on|off（或 true|false）")
			}
		}
		if raw := strings.TrimSpace(flags["interval"]); raw != "" {
			n, convErr := strconv.Atoi(raw)
			if convErr != nil || n < 30 {
				return errors.New("--interval 必须是 >= 30 的分钟数")
			}
			next.IntervalMinutes, changed = n, true
		}
		if raw := strings.TrimSpace(flags["keep"]); raw != "" {
			n, convErr := strconv.Atoi(raw)
			if convErr != nil || n < 2 {
				return errors.New("--keep 必须是 >= 2 的整数")
			}
			next.MaxCount, changed = n, true
		}
		if changed {
			saved, saveErr := service.SaveSettings(ctx, next)
			if saveErr != nil {
				return saveErr
			}
			current = saved
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "settings": current})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "自动备份: %s（间隔 %d 分钟，最多保留 %d 份，磁盘最小空闲 %d GB）\n",
			backupDBOnOffText(current.AutoEnabled), current.IntervalMinutes, current.MaxCount, current.MinFreeGB)
		return nil

	case "restore":
		id := backupFirstPositional(positionals)
		if id == "" {
			return errors.New("用法：aih backup db restore <备份ID> [--dry-run] [--yes] [--json]")
		}
		if flags["dry-run"] == "true" {
			m, err := service.FindBackup(id)
			if err != nil {
				return err
			}
			if jsonOut {
				return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "dryRun": true, "backup": m})
			}
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] 恢复预演：将把 %s（创建于 %s，原始大小 %.1f MB）恢复到当前业务库。\n", m.ID, m.CreatedAt.Format("2006-01-02 15:04:05"), float64(m.Size)/(1<<20))
			_, _ = fmt.Fprintf(runtime.stdout, "  流程：解压并完整校验 -> 暂存 -> 重启服务 -> 开库前自动替换并清除旧 WAL -> 原库自动做一次压缩安全备份。\n")
			return nil
		}
		if flags["yes"] != "true" {
			return errors.New("恢复会重启 aih-server 并用所选备份替换当前数据库；确认执行请加 --yes（可先用 --dry-run 预览）")
		}
		rCtx, cancel := context.WithTimeout(ctx, 20*time.Minute)
		defer cancel()
		marker, err := dbbackup.StageRestore(rCtx, home, id, func(stage string) {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] %s\n", stage)
		})
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stderr, "[aih] 恢复副本 %s 已校验并暂存，正在重启服务以在启动时应用...\n", marker.ID)
		_, restartErr := runServerLifecycle(ctx, []string{"server", "restart"}, runtime)
		if restartErr != nil {
			return fmt.Errorf("服务重启未确认完成：%w（可执行 aih server status 检查；恢复标记仍会在下次成功启动时安全应用或自动回退）", restartErr)
		}
		if pending, checkErr := dbbackup.ReadPendingMarker(home); checkErr == nil && pending != nil {
			return errors.New("服务已重启但恢复标记尚未清除，请查看 aih server 日志确认")
		}
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "restored": marker.ID})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] 数据库已恢复为备份 %s，aih-server 已在新库上启动并就绪。\n", marker.ID)
		return nil

	case "health":
		h := dbbackup.RunHealthCheck(ctx, home)
		if jsonOut {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": h.State == "ok", "health": h})
		}
		_, _ = fmt.Fprintf(runtime.stdout, "数据库健康检查: %s（%s，耗时 %d ms，检查于 %s）\n", h.State, h.Message, h.DurationMS, h.CheckedAt.Format("2006-01-02 15:04:05"))
		if h.State != "ok" {
			return &cliExitCode{code: 1}
		}
		return nil

	case "monitor", "watch":
		return runBackupDBMonitorCommand(ctx, home, flags, jsonOut, runtime)

	case "events":
		return runBackupDBMonitorEventsCommand(ctx, home, flags, jsonOut, runtime)

	case "monitor-config":
		return runBackupDBMonitorConfigCommand(ctx, home, flags, jsonOut, runtime)

	case "cancel-restore":
		if err := service.CancelRestore(); err != nil {
			return err
		}
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] 已取消待应用的恢复暂存")
		return nil
	}

	_, _ = fmt.Fprintf(runtime.stderr, "未知的备份子命令: %s\n", sub)
	writeBackupDBUsage(runtime.stderr)
	return &cliExitCode{code: 1}
}

func writeBackupDBUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, "本地数据库备份管理（统一保存在 <AIH_HOME>/backups/database/，不在各处散落 --out 目录）")
	_, _ = fmt.Fprintln(output, "用法:")
	_, _ = fmt.Fprintln(output, "  aih backup db [list] [--json]        查看备份列表、保留设置、数据库健康状态与占用")
	_, _ = fmt.Fprintln(output, "  aih backup db create [--note 文本]   在线创建压缩备份（VACUUM INTO + integrity_check + SHA-256）")
	_, _ = fmt.Fprintln(output, "  aih backup db verify <ID>            重新校验压缩包与解压后的完整性")
	_, _ = fmt.Fprintln(output, "  aih backup db prune [--keep N]       按保留份数清理旧备份")
	_, _ = fmt.Fprintln(output, "  aih backup db delete <ID>            删除指定备份")
	_, _ = fmt.Fprintln(output, "  aih backup db config [--auto on|off] [--interval 分钟] [--keep 份数]")
	_, _ = fmt.Fprintln(output, "  aih backup db restore <ID> --dry-run 预览恢复计划并确认备份可读")
	_, _ = fmt.Fprintln(output, "  aih backup db restore <ID> --yes     校验并暂存恢复副本，重启服务在开库前原子替换")
	_, _ = fmt.Fprintln(output, "  aih backup db health                 立即对当前活库执行 PRAGMA quick_check")
	_, _ = fmt.Fprintln(output, "  aih backup db monitor [--watch] [--interval 秒] [--json]  查看持续健康监控指标与趋势（在线读 server，离线回落快照）")
	_, _ = fmt.Fprintln(output, "  aih backup db events [--limit N] [--json]   查看持续监控记录的最近数据库异常事件")
	_, _ = fmt.Fprintln(output, "  aih backup db monitor-config [--enable|--disable] [--sample-seconds N] [--health-interval 分钟] [--wal-warn-mb N] [--latency-warn-ms N]")
	_, _ = fmt.Fprintln(output, "  aih backup db cancel-restore         取消尚未重启应用的恢复暂存")
}

func writeBackupDBOverview(out io.Writer, ov dbbackup.Overview) {
	_, _ = fmt.Fprintf(out, "备份目录: %s\n", ov.Directory)
	_, _ = fmt.Fprintf(out, "当前库: %.1f MB（WAL %.1f MB） · 磁盘可用 %.1f GB\n", float64(ov.DBSize)/(1<<20), float64(ov.DBWALSize)/(1<<20), float64(ov.FreeBytes)/(1<<30))
	healthAt := "-"
	if !ov.Health.CheckedAt.IsZero() {
		healthAt = ov.Health.CheckedAt.Format("15:04:05")
	}
	_, _ = fmt.Fprintf(out, "健康状态: %s（%s，%s）\n", ov.Health.State, ov.Health.Message, healthAt)
	_, _ = fmt.Fprintf(out, "自动备份: %s（每 %d 分钟，最多 %d 份） · 已存 %d 份（压缩共 %.1f MB）\n",
		backupDBOnOffText(ov.Settings.AutoEnabled), ov.Settings.IntervalMinutes, ov.Settings.MaxCount, len(ov.Backups), float64(ov.TotalCompressedBytes)/(1<<20))
	_, _ = fmt.Fprintf(out, "持续监控: 状态=%s · 点查=%d ms · 近5分钟异常(522=%d, 非DB=%d, 损坏=%d)（aih backup db monitor 查看详情）\n",
		ov.Monitor.Level, ov.Monitor.ProbeMS, ov.Monitor.Window5m.IO522, ov.Monitor.Window5m.NotDB26, ov.Monitor.Window5m.Corrupt)
	if ov.PendingRestore != nil {
		_, _ = fmt.Fprintf(out, "待应用恢复: %s（下次服务重启时自动应用，可执行 aih backup db cancel-restore 取消）\n", ov.PendingRestore.ID)
	}
	if ov.ActiveJob != nil {
		_, _ = fmt.Fprintf(out, "运行中任务: %s %s（%s）\n", ov.ActiveJob.Kind, ov.ActiveJob.State, ov.ActiveJob.Stage)
	}
	if len(ov.Backups) == 0 {
		_, _ = fmt.Fprintln(out, "（暂无受管备份，执行 aih backup db create 创建第一份）")
		return
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintln(out, "ID                        创建时间            来源        压缩后/原始(MB)    校验    备注")
	for _, m := range ov.Backups {
		_, _ = fmt.Fprintf(out, "%-25s %-19s %-11s %6.0f/%-7.0f %-7s %s\n",
			m.ID, m.CreatedAt.Local().Format("2006-01-02 15:04:05"), backupDBTruncate(m.Source, 10),
			float64(m.CompressedSize)/(1<<20), float64(m.Size)/(1<<20), m.VerifyState, backupDBTruncate(m.Note, 24))
	}
}

func backupDBRejectExtraPositionals(p []string) error {
	if len(p) > 0 {
		return fmt.Errorf("该命令不接受位置参数: %s", strings.Join(p, " "))
	}
	return nil
}

func backupFirstPositional(p []string) string {
	if len(p) == 0 {
		return ""
	}
	return strings.TrimSpace(p[0])
}

func backupDBOnOffText(on bool) string {
	if on {
		return "开"
	}
	return "关"
}

func backupDBShortHex(s string) string {
	if len(s) > 16 {
		return s[:16]
	}
	return s
}

func backupDBDirText(home, id string) string {
	return strings.TrimRight(home, "/") + "/backups/database/" + id
}

func backupDBTruncate(s string, n int) string {
	r := []rune(strings.ReplaceAll(s, "\n", " "))
	if len(r) <= n {
		return string(r)
	}
	return string(r[:n]) + "…"
}
