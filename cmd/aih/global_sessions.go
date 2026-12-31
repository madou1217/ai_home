package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"sort"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/runtime/sessionproject"
)

// globalSessionDetailTokens 与 Node GLOBAL_SESSION_DETAIL_TOKENS 一致：
// aih ss 的只读列表形态（输出按项目分组）。
var globalSessionDetailTokens = map[string]bool{
	"--list": true, "-l": true, "--detail": true, "--details": true,
	"--verbose": true, "-v": true, "-vv": true, "-vvv": true,
	"list": true, "detail": true, "details": true, "vvv": true,
}

// runGlobalSessions 实现 aih ss|sessions --list/-l/--detail：只读列出所有受管
// 持久会话，按项目分组。交互选择与按名字进入也由 Go CLI 分发。
func runGlobalSessions(
	ctx context.Context,
	arguments []string,
	runtime commandRuntime,
) error {
	allProjects := false
	jsonOutput := false
	previewOutput := false
	options := make([]string, 0, len(arguments))
	for _, arg := range arguments {
		switch arg {
		case "--all-projects", "--all":
			allProjects = true
		case "--json":
			jsonOutput = true
		case "--preview":
			previewOutput = true
		default:
			options = append(options, arg)
		}
	}
	arguments = options
	if len(arguments) == 0 {
		return runGlobalSessionPicker(ctx, runtime, false, allProjects)
	}
	if len(arguments) > 1 {
		return fmt.Errorf("%w: 用法 aih ss --list", errInvalidCommand)
	}
	token := strings.TrimSpace(arguments[0])
	if token == "--help" || token == "-h" || token == "help" {
		writeGlobalSessionsUsage(runtime.stdout)
		return nil
	}
	if token == "--refresh" || token == "-r" {
		return runGlobalSessionPicker(ctx, runtime, true, allProjects)
	}
	if !globalSessionDetailTokens[token] {
		return runGlobalSessionTarget(ctx, token, runtime, allProjects)
	}
	store, err := globalSessionStore(runtime)
	if err != nil {
		return err
	}
	reader := sessionReader(store, runtime)
	rows, err := listGlobalRows(ctx, runtime, reader, false, allProjects)
	if err != nil {
		return err
	}
	if jsonOutput {
		return reader.WriteJSON(ctx, runtime.stdout, rows, previewOutput)
	}
	writeGlobalSessionGroups(runtime.stdout, rows, collectGlobalLabels(ctx, rows, runtime))
	return nil
}

// collectGlobalRows 读取全部受管持久会话的实时行。
func collectGlobalRows(ctx context.Context, runtime commandRuntime, allProjects ...bool) ([]persistent.SessionRow, error) {
	return collectGlobalRowsMode(ctx, runtime, false, allProjects...)
}

// collectGlobalRowsMode 的 refresh=true 时跳过标题缓存，直接用原生会话库
// 重新解析标题/原生 id；其余步骤与普通列表完全一致。
func collectGlobalRowsMode(
	ctx context.Context,
	runtime commandRuntime,
	refresh bool,
	allProjects ...bool,
) ([]persistent.SessionRow, error) {
	store, err := globalSessionStore(runtime)
	if err != nil {
		return nil, err
	}
	return listGlobalRows(ctx, runtime, sessionReader(store, runtime), refresh, allProjectsRequested(allProjects...))
}

func listGlobalRows(ctx context.Context, runtime commandRuntime, reader *sessioninventory.Reader, refresh, all bool) ([]persistent.SessionRow, error) {
	visibleAll := all
	rows, err := reader.Read(ctx, sessioninventory.Query{
		RefreshTitles: refresh,
		Scope: func(rows []persistent.SessionRow) (bool, error) {
			visibleAll, _ = resolveSessionScope(rows, runtime, all)
			return visibleAll, nil
		},
	})
	if err != nil {
		return nil, err
	}
	_ = persistent.WriteSessionCache(reader.Store.AIHomeDir, rows, time.Now())
	return scopeGlobalSessionRows(rows, visibleAll)
}

// cachedGlobalRows 用 30 分钟内的 ss-rows.json 先渲染首帧；真实采集
// 在 picker 起来后由后台刷新接管，避免终端空等 2~3 秒。
func cachedGlobalRows(aiHomeDir string) []persistent.SessionRow {
	entries := persistent.ReadSessionCache(aiHomeDir, time.Now())
	if len(entries) == 0 {
		return nil
	}
	rows := make([]persistent.SessionRow, 0, len(entries))
	for _, entry := range entries {
		name := strings.TrimSpace(entry.Name)
		if name == "" || strings.TrimSpace(entry.Origin) == "" {
			// 旧缓存没有来源字段，不能把可能的外部 Codex 会话渲染到首帧。
			continue
		}
		rows = append(rows, persistent.SessionRow{
			Provider:         strings.TrimSpace(entry.Provider),
			Origin:           strings.TrimSpace(entry.Origin),
			Name:             name,
			Label:            strings.TrimSpace(entry.Title),
			NativeID:         strings.TrimSpace(entry.AgentSessionID),
			Path:             strings.TrimSpace(entry.ProjectPath),
			StartPath:        strings.TrimSpace(entry.ProjectPath),
			Socket:           strings.TrimSpace(entry.Socket),
			NativeOnly:       entry.NativeOnly || (entry.Socket == "" && strings.TrimSpace(entry.AgentSessionID) != ""),
			AccountRef:       strings.TrimSpace(entry.AccountRef),
			AccountProvider:  strings.TrimSpace(entry.AccountProvider),
			AccountID:        strings.TrimSpace(entry.AccountID),
			Model:            strings.TrimSpace(entry.Model),
			Effort:           strings.TrimSpace(entry.Effort),
			TurnState:        strings.TrimSpace(entry.TurnState),
			LastMessage:      strings.TrimSpace(entry.LastMessage),
			LastMessageRole:  strings.TrimSpace(entry.LastMessageRole),
			LastMessageAtMS:  entry.LastMessageAt,
			ParentID:         strings.TrimSpace(entry.ParentID),
			Subagent:         entry.Subagent,
			AgentName:        strings.TrimSpace(entry.AgentName),
			Live:             entry.Live,
			CreatedAtMS:      entry.CreatedAt,
			LastActivityAtMS: entry.UpdatedAt,
			LastActiveAtMS:   entry.UpdatedAt,
		})
	}
	sessioninventory.EnsureUniqueTitles(rows)
	sessioninventory.SortRows(rows)
	return rows
}

func allProjectsRequested(values ...bool) bool {
	return len(values) > 0 && values[0]
}

func scopeGlobalSessionRows(rows []persistent.SessionRow, allProjects bool) ([]persistent.SessionRow, error) {
	if allProjects {
		return rows, nil
	}
	cwd, err := os.Getwd()
	if err != nil {
		return nil, err
	}
	return persistent.FilterSessionsByCwd(rows, cwd), nil
}

func resolveSessionScope(rows []persistent.SessionRow, runtime commandRuntime, explicitAll bool) (bool, string) {
	if explicitAll {
		return true, "全部项目"
	}
	cwd, err := os.Getwd()
	if err != nil {
		return true, "全部项目"
	}
	if isSessionHomeDir(cwd, runtime) {
		return true, "全部项目（HOME）"
	}
	if len(persistent.FilterSessionsByCwd(rows, cwd)) > 0 {
		return false, "当前项目"
	}
	return true, "全部项目（当前目录无会话）"
}

func isSessionHomeDir(cwd string, runtime commandRuntime) bool {
	candidates := make([]string, 0, 3)
	if home, err := runtime.userHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	if host := strings.TrimSpace(readEnv(runtime.lookupEnv, "AIH_HOST_HOME")); host != "" {
		candidates = append(candidates, host)
	}
	if home, err := os.UserHomeDir(); err == nil {
		candidates = append(candidates, home)
	}
	for _, home := range candidates {
		if strings.TrimSpace(home) != "" && sessionproject.MatchesCwd(home, cwd) {
			return true
		}
	}
	return false
}

// sessionGroup 是一个项目下的会话集合。
type sessionGroup struct {
	Project string
	Rows    []persistent.SessionRow
}

// groupSessionsByProject 按项目路径分组；组间按路径排序，组内按最近活动倒序。
func groupSessionsByProject(rows []persistent.SessionRow) []sessionGroup {
	groups := make(map[string][]persistent.SessionRow)
	order := make([]string, 0)
	for _, row := range rows {
		project := sessionProjectPath(row)
		if _, exists := groups[project]; !exists {
			order = append(order, project)
		}
		groups[project] = append(groups[project], row)
	}
	cwd, _ := os.Getwd()
	sort.SliceStable(order, func(left, right int) bool {
		leftHere := sessionproject.MatchesCwd(order[left], cwd)
		rightHere := sessionproject.MatchesCwd(order[right], cwd)
		if leftHere != rightHere {
			return leftHere
		}
		return order[left] < order[right]
	})
	result := make([]sessionGroup, 0, len(order))
	for _, project := range order {
		groupRows := groups[project]
		sessioninventory.SortRows(groupRows)
		result = append(result, sessionGroup{Project: project, Rows: groupRows})
	}
	return result
}

func sessionProjectPath(row persistent.SessionRow) string { return sessioninventory.ProjectPath(row) }
func sessionActivityMillis(row persistent.SessionRow) int64 {
	return sessioninventory.ActivityMillis(row)
}

// writeGlobalSessionGroups 渲染按项目分组的固定列表。
func writeGlobalSessionGroups(
	output io.Writer,
	rows []persistent.SessionRow,
	labels map[string]string,
) {
	groups := groupSessionsByProject(mainSessionRows(rows))
	if len(groups) == 0 {
		_, _ = fmt.Fprintln(output, "[aih] 当前没有活跃的持久会话。")
		return
	}
	_, _ = fmt.Fprintln(output, "[aih] 活跃持久会话：")
	for _, group := range groups {
		_, _ = fmt.Fprintf(output, "\n  项目：%s\n", group.Project)
		writer := tabwriter.NewWriter(output, 0, 4, 2, ' ', 0)
		_, _ = fmt.Fprintln(writer, "  状态\t来源\tprovider\t账号\t会话名称\t最新消息\t会话ID\t最近活动")
		for _, row := range group.Rows {
			_, _ = fmt.Fprintf(
				writer,
				"  %s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
				globalSessionStatus(row),
				sessionOriginLabel(row),
				row.Provider,
				globalSessionAccount(row, labels),
				foldedSessionTitle(rows, row),
				truncateDisplay(pickerLatestMessage(row), 60),
				globalSessionID(row),
				globalSessionActivityLabel(row),
			)
		}
		_ = writer.Flush()
	}
	_, _ = fmt.Fprintln(output, "\n提示（● 运行中 / ◐ 等待输入 / ○ 空闲 / ✕ 已结束）：Enter=进入，c=复制ID，y=复制命令，d=详情，x=关闭选中，X=关闭空闲/已结束。")
}

type sessionStatus = sessioninventory.Status

func globalSessionState(row persistent.SessionRow) sessionStatus { return sessioninventory.State(row) }

func globalSessionStatus(row persistent.SessionRow) string {
	state := globalSessionState(row)
	return state.Icon + " " + state.Label
}

func globalSessionAccount(row persistent.SessionRow, labels map[string]string) string {
	if row.Gateway {
		if label := strings.TrimSpace(labels[row.AccountRef]); label != "" {
			return label
		}
		if id := strings.TrimSpace(row.AccountID); id != "" {
			return "#" + id
		}
		return "gateway"
	}
	label := ""
	if l := strings.TrimSpace(labels[row.AccountRef]); l != "" {
		label = l
	} else if id := strings.TrimSpace(row.AccountID); id != "" {
		label = "#" + id
	} else if strings.TrimSpace(row.AccountRef) == "" {
		return "-"
	} else {
		label = shortAccountRef(row.AccountRef)
	}
	if ap := strings.TrimSpace(row.AccountProvider); ap != "" && !strings.EqualFold(ap, strings.TrimSpace(row.Provider)) {
		return ap + " " + label
	}
	return label
}

func globalSessionTitle(row persistent.SessionRow) string {
	return sessioninventory.DisplayTitle(row)
}

func globalSessionID(row persistent.SessionRow) string {
	if row.NativeOnly {
		if native := strings.TrimSpace(row.NativeID); native != "" {
			return native
		}
	}
	if name := strings.TrimSpace(row.Name); name != "" {
		return name
	}
	return row.Socket
}

func globalSessionActivityLabel(row persistent.SessionRow) string {
	millis := sessionActivityMillis(row)
	if millis == 0 {
		return "-"
	}
	return time.UnixMilli(millis).Format("2006-01-02 15:04")
}

func writeGlobalSessionsUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "Usage:")
	_, _ = fmt.Fprintln(output, "  aih ss                    上下选择活跃持久会话")
	_, _ = fmt.Fprintln(output, "  aih ss <名字>             直接进入指定会话（TAB 可补名字/项目描述）")
	_, _ = fmt.Fprintln(output, "  aih ss --list             预览当前项目会话")
	_, _ = fmt.Fprintln(output, "  aih ss --all-projects     显式查看全部项目（也可用 --all）")
	_, _ = fmt.Fprintln(output, "  aih ss --refresh          强制重新采集（默认走缓存，打开更快）")
	_, _ = fmt.Fprintln(output, "  aih ss --list --json      机器可读的会话列表")
	_, _ = fmt.Fprintln(output, "  aih ss --list --json --preview  附带实时终端/对话内容预览")
}
