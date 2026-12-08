// Package sessionreclaim 只做"能不能回收"的判定，不做终止。
//
// 判定原则：只要有一项证据表明会话可能还在用，就保留。
// 未知（命令超时、解析失败、进程刚起）一律按保留处理，绝不猜测。
package sessionreclaim

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// Session 是持久会话注册表里的一条记录。
type Session struct {
	Provider  string `json:"provider"`
	Socket    string `json:"socket"`
	Name      string `json:"session"`
	Cwd       string `json:"cwd"`
	UpdatedAt int64  `json:"updatedAt"`
	Path      string `json:"-"`
}

type rawSessionRecord struct {
	Provider    string `json:"provider"`
	Socket      string `json:"socket"`
	Name        string `json:"session"`
	Cwd         string `json:"cwd"`
	UpdatedAtMS int64  `json:"updatedAt"`
	UpdatedAt   string `json:"updated_at"`
	CreatedAt   string `json:"created_at"`
}

func decodeSessionRecord(raw []byte) (Session, bool) {
	var record rawSessionRecord
	if json.Unmarshal(raw, &record) != nil {
		return Session{}, false
	}
	if record.Socket == "" || record.Name == "" {
		return Session{}, false
	}
	updatedAt := record.UpdatedAtMS
	if parsed := parseRFC3339Millis(record.UpdatedAt); parsed > updatedAt {
		updatedAt = parsed
	}
	if updatedAt <= 0 {
		if parsed := parseRFC3339Millis(record.CreatedAt); parsed > 0 {
			updatedAt = parsed
		}
	}
	return Session{
		Provider:  record.Provider,
		Socket:    record.Socket,
		Name:      record.Name,
		Cwd:       record.Cwd,
		UpdatedAt: updatedAt,
	}, true
}

func parseRFC3339Millis(raw string) int64 {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return 0
	}
	for _, layout := range []string{time.RFC3339Nano, time.RFC3339} {
		if parsed, err := time.Parse(layout, trimmed); err == nil && !parsed.IsZero() {
			return parsed.UnixMilli()
		}
	}
	return 0
}

// Report 是单个会话的判定结果；Reasons 为空表示四项证据全部满足。
type Report struct {
	Provider         string   `json:"provider"`
	Session          string   `json:"session"`
	Socket           string   `json:"socket"`
	Cwd              string   `json:"cwd"`
	AttachedClients  int      `json:"attachedClients"`
	PanePID          int      `json:"panePid"`
	TreeProcesses    int      `json:"treeProcesses"`
	TreeRSSMB        int      `json:"treeRssMb"`
	CPUDeltaSeconds  float64  `json:"cpuDeltaSeconds"`
	EstablishedConns int      `json:"establishedConns"`
	IdleSeconds      int64    `json:"idleSeconds"`
	Eligible         bool     `json:"eligible"`
	Reasons          []string `json:"reasons"`
}

// Options 控制判定阈值；零值使用保守缺省。
type Options struct {
	// IdleThreshold 是"空闲多久才考虑回收"的宽限期。
	IdleThreshold time.Duration
	// CPUSample 是 CPU 时间增量的采样窗口。
	CPUSample time.Duration
	// CPUIdleFloor 是判定为"没有在干活"的 CPU 增量上限。
	CPUIdleFloor float64
	// Now 可注入，便于测试。
	Now func() time.Time
}

const defaultIdleThreshold = 4 * time.Hour

// Detect 扫描注册表并返回每个会话的判定结果（不执行任何终止）。
func Detect(ctx context.Context, aiHomeDir string, opts Options) ([]Report, error) {
	options := normalize(opts)
	dir := filepath.Join(aiHomeDir, "run", "persistent-sessions")
	sessions := make([]Session, 0, 16)
	entries, err := os.ReadDir(dir)
	if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	for _, entry := range entries {
		if entry.IsDir() || !strings.HasSuffix(entry.Name(), ".json") {
			continue
		}
		path := filepath.Join(dir, entry.Name())
		raw, readErr := os.ReadFile(filepath.Clean(path))
		if readErr != nil {
			continue
		}
		session, ok := decodeSessionRecord(raw)
		if !ok {
			continue
		}
		session.Path = path
		sessions = append(sessions, session)
	}
	// Web 终端（aih-web-*）不写注册表，部分异常/旧版 aih-tmux-* 会话也可能缺少 .json；
	// 从 socket 目录补充发现，保证不会漏检孤立后台会话。
	seen := make(map[string]struct{}, len(sessions))
	for _, session := range sessions {
		seen[session.Socket+"\x00"+session.Name] = struct{}{}
	}
	for _, session := range discoverManagedTmuxSessions(ctx) {
		key := session.Socket + "\x00" + session.Name
		if _, duplicate := seen[key]; duplicate {
			continue
		}
		seen[key] = struct{}{}
		sessions = append(sessions, session)
	}
	reports := make([]Report, 0, len(sessions))
	for _, session := range sessions {
		reports = append(reports, detectOne(ctx, session, options))
	}
	return reports, nil
}

func normalize(opts Options) Options {
	options := opts
	if options.IdleThreshold <= 0 {
		options.IdleThreshold = defaultIdleThreshold
	}
	if options.CPUSample <= 0 {
		options.CPUSample = 2 * time.Second
	}
	if options.CPUIdleFloor <= 0 {
		options.CPUIdleFloor = 0.05
	}
	if options.Now == nil {
		options.Now = time.Now
	}
	return options
}

func detectOne(ctx context.Context, session Session, opts Options) Report {
	report := Report{
		Provider: session.Provider,
		Session:  session.Name,
		Socket:   session.Socket,
		Cwd:      session.Cwd,
		Reasons:  []string{},
	}
	if !tmuxSessionAlive(ctx, session.Socket, session.Name) {
		report.Reasons = append(report.Reasons, "session_not_running")
		return report
	}
	report.AttachedClients = tmuxAttachedClients(ctx, session.Socket, session.Name)
	if report.AttachedClients > 0 {
		report.Reasons = append(report.Reasons, "terminal_attached")
	}
	report.PanePID = tmuxPanePID(ctx, session.Socket, session.Name)
	if report.PanePID <= 0 {
		report.Reasons = append(report.Reasons, "pane_pid_unknown")
		return report
	}
	first, procs := processTree(ctx, report.PanePID)
	firstConns := establishedConns(ctx, procs)
	report.TreeProcesses = len(procs)
	report.TreeRSSMB = treeRSSMB(first)
	if len(procs) == 0 {
		report.Reasons = append(report.Reasons, "process_tree_unknown")
		return report
	}
	time.Sleep(opts.CPUSample)
	second, _ := processTree(ctx, report.PanePID)
	secondConns := establishedConns(ctx, procs)
	report.CPUDeltaSeconds = roundSeconds(totalCPUSeconds(second) - totalCPUSeconds(first))
	if report.CPUDeltaSeconds > opts.CPUIdleFloor {
		report.Reasons = append(report.Reasons, "cpu_active")
	}
	report.EstablishedConns = secondConns
	switch {
	case firstConns < 0 || secondConns < 0:
		// 拿不到连接信息时不作为放行依据：宁可保留。
		report.Reasons = append(report.Reasons, "connections_unknown")
	case secondConns > firstConns:
		// 采样窗口内新建连接 = 很可能正在请求模型；只看总量会把 keepalive 误判成活跃。
		report.Reasons = append(report.Reasons, "network_active")
	}
	lastActivityMS := session.UpdatedAt
	if tmuxActivityMS := tmuxSessionActivityMillis(ctx, session.Socket, session.Name); tmuxActivityMS > lastActivityMS {
		lastActivityMS = tmuxActivityMS
	}
	report.IdleSeconds = int64(opts.Now().Sub(time.UnixMilli(lastActivityMS)).Seconds())
	if lastActivityMS <= 0 {
		report.Reasons = append(report.Reasons, "activity_unknown")
	} else if time.Duration(report.IdleSeconds)*time.Second < opts.IdleThreshold {
		report.Reasons = append(report.Reasons, "recent_activity")
	}
	report.Eligible = len(report.Reasons) == 0
	return report
}

func tmuxSessionAlive(ctx context.Context, socket, name string) bool {
	_, err := runShort(ctx, "tmux", "-L", socket, "has-session", "-t", name)
	return err == nil
}

func tmuxSessionActivityMillis(ctx context.Context, socket, name string) int64 {
	// Use printable ASCII "|" instead of "\t": under launchd/systemd C locale,
	// tmux escapes control characters like TAB into "_" in format output.
	out, err := runShort(ctx, "tmux", "-L", socket, "display-message", "-p", "-t", name, "#{session_activity}|#{session_created}")
	if err != nil {
		return 0
	}
	fields := strings.Split(strings.TrimSpace(out), "|")
	if len(fields) == 0 {
		return 0
	}
	activity := parseUnixSeconds(fields[0])
	if activity <= 0 && len(fields) > 1 {
		activity = parseUnixSeconds(fields[1])
	}
	if activity <= 0 {
		return 0
	}
	return activity * 1000
}

func tmuxAttachedClients(ctx context.Context, socket, name string) int {
	out, err := runShort(ctx, "tmux", "-L", socket, "list-clients", "-t", name, "-F", "#{client_name}")
	if err != nil {
		return 0
	}
	count := 0
	for _, line := range strings.Split(strings.TrimSpace(out), "\n") {
		if strings.TrimSpace(line) != "" {
			count++
		}
	}
	return count
}

func tmuxPanePID(ctx context.Context, socket, name string) int {
	out, err := runShort(ctx, "tmux", "-L", socket, "list-panes", "-t", name, "-F", "#{pane_pid}")
	if err != nil {
		return 0
	}
	value, convErr := strconv.Atoi(strings.TrimSpace(strings.Split(strings.TrimSpace(out), "\n")[0]))
	if convErr != nil {
		return 0
	}
	return value
}

type procInfo struct {
	pid   int
	ppid  int
	cpu   float64
	rssKB int
}

func processTree(ctx context.Context, rootPID int) (map[int]procInfo, []int) {
	out, err := runShort(ctx, "ps", "-Ao", "pid,ppid,time,rss")
	if err != nil {
		return nil, nil
	}
	children := map[int][]int{}
	byPID := map[int]procInfo{}
	for _, line := range strings.Split(out, "\n")[1:] {
		fields := strings.Fields(line)
		if len(fields) < 4 {
			continue
		}
		pid, pidErr := strconv.Atoi(fields[0])
		ppid, ppidErr := strconv.Atoi(fields[1])
		if pidErr != nil || ppidErr != nil {
			continue
		}
		rss, _ := strconv.Atoi(fields[3])
		info := procInfo{pid: pid, ppid: ppid, cpu: parseCPUTime(fields[2]), rssKB: rss}
		byPID[pid] = info
		children[ppid] = append(children[ppid], pid)
	}
	seen := map[int]bool{}
	order := []int{}
	stack := append([]int{}, children[rootPID]...)
	if _, ok := byPID[rootPID]; ok {
		stack = append([]int{rootPID}, stack...)
	}
	for len(stack) > 0 {
		pid := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		if seen[pid] {
			continue
		}
		seen[pid] = true
		order = append(order, pid)
		stack = append(stack, children[pid]...)
	}
	result := make(map[int]procInfo, len(order))
	for _, pid := range order {
		if info, ok := byPID[pid]; ok {
			result[pid] = info
		}
	}
	return result, order
}

func treeRSSMB(procs map[int]procInfo) int {
	total := 0
	for _, info := range procs {
		total += info.rssKB
	}
	return total / 1024
}

func totalCPUSeconds(procs map[int]procInfo) float64 {
	total := 0.0
	for _, info := range procs {
		total += info.cpu
	}
	return total
}

func establishedConns(ctx context.Context, procs []int) int {
	if len(procs) == 0 {
		return -1
	}
	pidArgs := make([]string, 0, len(procs)*2)
	for _, pid := range procs {
		pidArgs = append(pidArgs, "-p", strconv.Itoa(pid))
	}
	// -a 必须显式给出：lsof 默认把 -p 与 -i 的条件取并集，
	// 不加上就会把全机连接算进单个会话的统计。
	args := append([]string{"-nP", "-a"}, pidArgs...)
	args = append(args, "-iTCP", "-sTCP:ESTABLISHED")
	out, err := runShort(ctx, "lsof", args...)
	if err != nil {
		// lsof 在"没有任何匹配"时也返回 1：空输出 + 退出码 1 应视为 0 条连接，
		// 否则空闲会话永远被判成 connections_unknown，回收功能形同虚设。
		if exitErr, ok := err.(*exec.ExitError); ok && exitErr.ExitCode() == 1 && strings.TrimSpace(out) == "" {
			return 0
		}
		return -1
	}
	count := 0
	for _, line := range strings.Split(out, "\n")[1:] {
		if strings.Contains(line, "ESTABLISHED") {
			count++
		}
	}
	return count
}

// parseCPUTime 解析 ps 的 time 列：MM:SS.ss / HH:MM:SS / D-HH:MM:SS。
func parseCPUTime(value string) float64 {
	text := strings.TrimSpace(value)
	if text == "" {
		return 0
	}
	days := 0
	if index := strings.Index(text, "-"); index > 0 {
		days, _ = strconv.Atoi(text[:index])
		text = text[index+1:]
	}
	parts := strings.Split(text, ":")
	if len(parts) == 0 {
		return 0
	}
	seconds := 0.0
	for _, part := range parts {
		number, _ := strconv.ParseFloat(part, 64)
		seconds = seconds*60 + number
	}
	return seconds + float64(days)*86400
}

func roundSeconds(value float64) float64 {
	return float64(int64(value*100)) / 100
}

func runShort(ctx context.Context, name string, args ...string) (string, error) {
	runCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(runCtx, name, args...).Output()
	return string(out), err
}
