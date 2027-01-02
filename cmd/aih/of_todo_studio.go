package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/madou1217/ai_home/internal/runtime/aihhome"
	"github.com/madou1217/ai_home/internal/runtime/terminaltitle"
	"github.com/madou1217/ai_home/internal/runtime/todolist"
)

// of_todo_studio.go：旗舰级 OpenFactory × 宋瓷美学「待办清单工作台」（`aih todolist` / `aih todo`）。
// 数据存储于 <aiHome>/run/todolist/store.json，与 WebUI「Markdown 编辑器 → 待办（todolist）」
// 通过 HTTP + SSE 双向实时同步：无论在终端还是浏览器勾选/新增/分组，两端秒级一致。

func runTodoCommand(ctx context.Context, args []string, runtime commandRuntime) error {
	if len(args) > 0 && hasHelpToken(args[:1]) {
		writeTodoUsage(runtime)
		return nil
	}
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	if explicit, found := runtime.lookupEnv("AIH_HOME_DIR"); !found || strings.TrimSpace(explicit) == "" {
		if hostAIHome := aihhome.ProjectedHostAIHome(home); hostAIHome != "" {
			home = hostAIHome
		}
	}
	store, err := todolist.New(home)
	if err != nil {
		return err
	}

	if len(args) == 0 {
		if canRunOFWorkbench(runtime) {
			return runTodoStudio(ctx, runtime, store, todolist.DefaultWorkspace)
		}
		return runTodoListCLI(ctx, store, nil, runtime)
	}

	sub := strings.ToLower(strings.TrimSpace(args[0]))
	rest := args[1:]
	switch sub {
	case "ui", "studio":
		if canRunOFWorkbench(runtime) {
			return runTodoStudio(ctx, runtime, store, todolist.DefaultWorkspace)
		}
		return runTodoListCLI(ctx, store, rest, runtime)
	case "ls", "list":
		return runTodoListCLI(ctx, store, rest, runtime)
	case "add", "new", "create":
		return runTodoAddCLI(store, rest, runtime)
	case "done", "check", "complete":
		return runTodoSetDoneCLI(store, rest, true, false, runtime)
	case "reopen", "undo", "open":
		return runTodoSetDoneCLI(store, rest, false, false, runtime)
	case "toggle":
		return runTodoSetDoneCLI(store, rest, false, true, runtime)
	case "rm", "del", "delete", "remove":
		return runTodoRemoveCLI(store, rest, runtime)
	case "group", "groups":
		return runTodoGroupCLI(store, rest, runtime)
	default:
		// 快捷体验：若首参数不是子命令且无 '-'，支持 `aih todo --json` / `aih todo --open` 等直接列表参数
		if strings.HasPrefix(sub, "-") {
			return runTodoListCLI(ctx, store, args, runtime)
		}
		_, _ = fmt.Fprintf(runtime.stderr, "[aih todo] 未知子命令: %s\n", sub)
		writeTodoUsage(runtime)
		return cliExitCode{code: 1}
	}
}

func writeTodoUsage(runtime commandRuntime) {
	if renderTodoHelpHUD(runtime) {
		return
	}
	_, _ = fmt.Fprintln(runtime.stdout, `用法: aih todolist|todo [子命令] [选项]

子命令:
  (无参数)                 进入 OpenFactory 交互式待办工作台（与 WebUI Markdown 编辑器实时同步）
  ls [--open|--done|--all] [--group <组名>] [--json] [--plain]
  add <标题> [--group <组名>] [--priority p0|p1|p2] [--note <说明>] [--done]
  done <id|#序号>          标记已完成
  reopen <id|#序号>        重新打开为待处理
  toggle <id|#序号>        切换完成状态
  rm <id|#序号>            删除待办
  group ls|add <名称>|rm <名称|id>`)
}

func renderTodoHelpHUD(runtime commandRuntime) bool {
	h, ok := newCLIHUD(runtime, "待办清单 TodoList", "aih todo · 与 WebUI 实时同步")
	if !ok {
		return false
	}
	h.Block(func(view *cliHUD) {
		for _, line := range ofWrap("与 WebUI「Markdown 编辑器 → 待办」共享同一底层存储，终端与浏览器实时双向同步", ofLayoutAvailWidth(view.width)) {
			view.Lead(ofDimText(view.p, line))
		}
	})
	h.Section("常用命令", "")
	h.KV("aih todo", "进入全屏交互式待办工作台（鼠标点击 / 快捷键 / 分组进度）", 22)
	h.KV("aih todo ls", "列出待办清单（支持 --open / --done / --all / --group / --json）", 22)
	h.KV("aih todo add <标题>", "快速新增（支持 --group <组名> --priority p0|p1|p2 --note <说明>）", 22)
	h.KV("aih todo done <#1>", "标记完成（也支持 reopen / toggle / rm）", 22)
	h.KV("aih todo group ls", "查看或新增分组（aih todo group add <名称>）", 22)
	h.KeycapFooter([][2]string{
		{"aih todo", "打开工作台"},
		{"aih todo ls", "列表"},
		{"aih todo add \"...\"", "新建"},
	})
	h.WriteTo(runtime.stdout)
	return true
}

func runTodoListCLI(ctx context.Context, store *todolist.Store, args []string, runtime commandRuntime) error {
	workspace := todolist.DefaultWorkspace
	filter := "all" // all | open | done
	groupFilter := ""
	jsonOut := false
	plainOut := false

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case arg == "--json":
			jsonOut = true
		case arg == "--plain", arg == "--no-interactive":
			plainOut = true
		case arg == "-i", arg == "--interactive":
			plainOut = false
		case arg == "--open", arg == "--todo":
			filter = "open"
		case arg == "--done":
			filter = "done"
		case arg == "--all":
			filter = "all"
		case arg == "--workspace" && i+1 < len(args):
			i++
			workspace = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--workspace="):
			workspace = strings.TrimSpace(strings.TrimPrefix(arg, "--workspace="))
		case (arg == "--group" || arg == "-g") && i+1 < len(args):
			i++
			groupFilter = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--group="):
			groupFilter = strings.TrimSpace(strings.TrimPrefix(arg, "--group="))
		default:
			return fmt.Errorf("未知参数: %s", arg)
		}
	}

	// 独立执行 `aih todo ls` 在交互终端里默认直接进入旗舰级全屏交互待办工作台
	if !jsonOut && !plainOut && canRunOFWorkbench(runtime) {
		initStatus := 2
		if filter == "open" {
			initStatus = 0
		} else if filter == "done" {
			initStatus = 1
		}
		initGroup := ""
		if groupFilter != "" {
			snap0 := store.Snapshot(workspace)
			for _, g := range snap0.Groups {
				if strings.EqualFold(g.ID, groupFilter) || strings.Contains(strings.ToLower(g.Name), strings.ToLower(groupFilter)) {
					initGroup = g.ID
					break
				}
			}
		}
		return runTodoStudioWithOptions(ctx, runtime, store, todoStudioOptions{
			Workspace:       workspace,
			InitialStatus:   initStatus,
			InitialGroupID:  initGroup,
		})
	}

	snap := store.Snapshot(workspace)
	groupByID := make(map[string]todolist.Group, len(snap.Groups))
	for _, g := range snap.Groups {
		groupByID[g.ID] = g
	}

	filtered := make([]todolist.Task, 0, len(snap.Tasks))
	for _, t := range snap.Tasks {
		if filter == "open" && t.Done {
			continue
		}
		if filter == "done" && !t.Done {
			continue
		}
		if groupFilter != "" {
			gname := groupByID[t.GroupID].Name
			if !strings.EqualFold(t.GroupID, groupFilter) && !strings.Contains(strings.ToLower(gname), strings.ToLower(groupFilter)) {
				continue
			}
		}
		filtered = append(filtered, t)
	}

	if jsonOut {
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"ok":          true,
			"workspace":   workspace,
			"updatedAtMs": snap.UpdatedAtMs,
			"groups":      snap.Groups,
			"tasks":       filtered,
		})
	}

	if !plainOut && terminalWriterIsTTY(runtime.stdout) {
		renderTodoListHUD(runtime, snap.Groups, filtered, filter, groupFilter)
		return nil
	}

	if len(filtered) == 0 {
		_, _ = fmt.Fprintln(runtime.stdout, "(暂无待办)")
		return nil
	}
	for i, t := range filtered {
		mark := "[ ]"
		if t.Done {
			mark = "[x]"
		}
		g := groupByID[t.GroupID].Name
		if g != "" {
			g = " [" + g + "]"
		}
		prio := ""
		if t.Priority != "" {
			prio = " (" + strings.ToUpper(t.Priority) + ")"
		}
		_, _ = fmt.Fprintf(runtime.stdout, "#%-3d %s%s %s%s\n", i+1, mark, prio, t.Title, g)
	}
	return nil
}

func renderTodoListHUD(runtime commandRuntime, groups []todolist.Group, tasks []todolist.Task, filter, groupFilter string) {
	doneCount := 0
	for _, t := range tasks {
		if t.Done {
			doneCount++
		}
	}
	meta := fmt.Sprintf("完成 %d/%d", doneCount, len(tasks))
	if groupFilter != "" {
		meta = groupFilter + " · " + meta
	}
	h, ok := newCLIHUD(runtime, "待办清单 TodoList", meta)
	if !ok {
		return
	}
	p := h.p
	groupByID := make(map[string]string, len(groups))
	for _, g := range groups {
		groupByID[g.ID] = g.Name
	}

	pct := 0
	if len(tasks) > 0 {
		pct = doneCount * 100 / len(tasks)
	}
	barW := minInt(28, maxInt(12, h.inner/4))
	filled := barW * pct / 100
	bar := ofInk(p, strings.Repeat("━", filled), ofGood) + ofRaw(p, strings.Repeat("─", barW-filled), ofLineRGB(p))
	h.Lead(ofBold(p, fmt.Sprintf("%d 项待办", len(tasks))) + "  " +
		ofInk(p, fmt.Sprintf("待处理 %d", len(tasks)-doneCount), ofWarn) + "  " +
		ofInk(p, fmt.Sprintf("已完成 %d", doneCount), ofGood) + "   " +
		bar + " " + ofDimText(p, fmt.Sprintf("%d%%", pct)))

	if len(tasks) == 0 {
		h.Empty("当前筛选下暂无待办，运行 `aih todo add \"任务名\"` 或 `aih todo` 添加")
		h.KeycapFooter([][2]string{{"aih todo", "交互工作台"}, {"aih todo add \"...\"", "新增"}})
		h.WriteTo(runtime.stdout)
		return
	}

	// 按分组归类输出，层次清晰一目了然
	type bucket struct {
		name  string
		items []struct {
			idx  int
			task todolist.Task
		}
	}
	order := []string{}
	buckets := map[string]*bucket{}
	for i, t := range tasks {
		gname := groupByID[t.GroupID]
		if gname == "" {
			gname = "未分组"
		}
		if _, exists := buckets[gname]; !exists {
			buckets[gname] = &bucket{name: gname}
			order = append(order, gname)
		}
		buckets[gname].items = append(buckets[gname].items, struct {
			idx  int
			task todolist.Task
		}{idx: i + 1, task: t})
	}

	for _, gname := range order {
		b := buckets[gname]
		gDone := 0
		for _, it := range b.items {
			if it.task.Done {
				gDone++
			}
		}
		h.Section(b.name, ofDimText(p, fmt.Sprintf("%d/%d 完成", gDone, len(b.items))))
		for _, it := range b.items {
			t := it.task
			idxText := ofPad(ofDimText(p, fmt.Sprintf("#%d", it.idx)), 5)
			mark := ofInk(p, "○", ofPink)
			titleText := ofInk(p, t.Title, ofText)
			if t.Done {
				mark = ofInk(p, "✓", ofGood)
				titleText = ofDimText(p, t.Title)
			}
			prio := ""
			switch t.Priority {
			case "p0":
				prio = ofTodoPriorityBadge(p, "p0") + " "
			case "p1":
				prio = ofTodoPriorityBadge(p, "p1") + " "
			case "p2":
				prio = ofTodoPriorityBadge(p, "p2") + " "
			}
			maxTitle := maxInt(16, h.inner-10-ofSize(prio))
			h.Row(idxText + mark + "  " + prio + ofCut(titleText, maxTitle))
		}
	}
	h.KeycapFooter([][2]string{
		{"aih todo", "交互工作台"},
		{"aih todo done #1", "标记完成"},
		{"aih todo add \"...\"", "新增待办"},
	})
	h.WriteTo(runtime.stdout)
}

func ofTodoPriorityBadge(p pickerPalette, prio string) string {
	switch strings.ToLower(strings.TrimSpace(prio)) {
	case "p0":
		return ofSealBadge(p, "P0", ofBad)
	case "p1":
		return ofSealBadge(p, "P1", ofWarn)
	case "p2":
		return ofSealBadge(p, "P2", ofDeep)
	default:
		return ""
	}
}

// ofSealBadge 渲染 4 列宋瓷印章徽标（用于 P0/P1/P2、TXT/URL/IMG/FILE 等高辨识度标签）。
func ofSealBadge(p pickerPalette, code string, rgb [3]int) string {
	clean := strings.TrimSpace(code)
	if displayWidth(clean) < 2 {
		clean = ofPad(clean, 2)
	}
	if p.depth == depthNone {
		return "[" + clean + "]"
	}
	if p.lightBG {
		cal := ofRGB(p, rgb)
		bg := mixRGB(p.bgBase(), cal, 0.14)
		return ofBG(p, bg) + ofFG(p, cal) + "\x1b[1m " + clean + " \x1b[22m\x1b[39m\x1b[49m"
	}
	fg := mixRGB(ofRGB(p, rgb), ofWhite, 0.18)
	bg := mixRGB(p.bgBase(), rgb, 0.24)
	return ofBG(p, bg) + ofFG(p, fg) + "\x1b[1m " + clean + " \x1b[22m\x1b[39m\x1b[49m"
}

func runTodoAddCLI(store *todolist.Store, args []string, runtime commandRuntime) error {
	workspace := todolist.DefaultWorkspace
	groupName := ""
	priority := ""
	note := ""
	done := false
	jsonOut := false
	var titleParts []string

	for i := 0; i < len(args); i++ {
		arg := args[i]
		switch {
		case (arg == "--group" || arg == "-g") && i+1 < len(args):
			i++
			groupName = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--group="):
			groupName = strings.TrimSpace(strings.TrimPrefix(arg, "--group="))
		case (arg == "--priority" || arg == "-p") && i+1 < len(args):
			i++
			priority = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--priority="):
			priority = strings.TrimSpace(strings.TrimPrefix(arg, "--priority="))
		case (arg == "--note" || arg == "-n") && i+1 < len(args):
			i++
			note = strings.TrimSpace(args[i])
		case strings.HasPrefix(arg, "--note="):
			note = strings.TrimSpace(strings.TrimPrefix(arg, "--note="))
		case arg == "--workspace" && i+1 < len(args):
			i++
			workspace = strings.TrimSpace(args[i])
		case arg == "--done":
			done = true
		case arg == "--json":
			jsonOut = true
		default:
			titleParts = append(titleParts, arg)
		}
	}
	title := strings.TrimSpace(strings.Join(titleParts, " "))
	if title == "" {
		return errors.New("用法: aih todo add <待办标题> [--group <组名>] [--priority p0|p1|p2] [--note <说明>]")
	}
	groupID := ""
	if groupName != "" {
		g, err := store.UpsertGroup("", workspace, groupName)
		if err != nil {
			return err
		}
		groupID = g.ID
	}
	created, err := store.CreateTasks([]todolist.NewTaskInput{{
		Workspace: workspace,
		GroupID:   groupID,
		Title:     title,
		Done:      done,
		Note:      note,
		Priority:  priority,
	}})
	if err != nil {
		return err
	}
	t := created[0]
	if jsonOut {
		enc := json.NewEncoder(runtime.stdout)
		enc.SetIndent("", "  ")
		return enc.Encode(map[string]any{
			"ok":   true,
			"id":   t.ID,
			"task": t,
		})
	}
	_, _ = fmt.Fprintf(runtime.stdout, "✓ 已添加待办：%s (%s)\n", t.Title, shortSessionID(t.ID))
	return nil
}

func resolveTodoSelector(store *todolist.Store, workspace, selector string) (todolist.Task, error) {
	sel := strings.TrimSpace(selector)
	if sel == "" {
		return todolist.Task{}, errors.New("请提供待办序号（如 #1）或 ID 前缀")
	}
	snap := store.Snapshot(workspace)
	if strings.HasPrefix(sel, "#") {
		idx, err := strconv.Atoi(strings.TrimPrefix(sel, "#"))
		if err != nil || idx < 1 || idx > len(snap.Tasks) {
			return todolist.Task{}, fmt.Errorf("未找到序号 %s（共 %d 项）", sel, len(snap.Tasks))
		}
		return snap.Tasks[idx-1], nil
	}
	if idx, err := strconv.Atoi(sel); err == nil && idx >= 1 && idx <= len(snap.Tasks) {
		return snap.Tasks[idx-1], nil
	}
	low := strings.ToLower(sel)
	for _, t := range snap.Tasks {
		if strings.EqualFold(t.ID, sel) || strings.HasPrefix(strings.ToLower(t.ID), low) {
			return t, nil
		}
	}
	return todolist.Task{}, fmt.Errorf("未找到匹配的待办: %s", sel)
}

func runTodoSetDoneCLI(store *todolist.Store, args []string, doneVal, toggle bool, runtime commandRuntime) error {
	if len(args) == 0 {
		return errors.New("用法: aih todo done|reopen|toggle <id|#序号>")
	}
	task, err := resolveTodoSelector(store, todolist.DefaultWorkspace, args[0])
	if err != nil {
		return err
	}
	nextDone := doneVal
	if toggle {
		nextDone = !task.Done
	}
	updated, err := store.UpdateTask(task.ID, todolist.TaskPatch{Done: &nextDone})
	if err != nil {
		return err
	}
	if updated.Done {
		_, _ = fmt.Fprintf(runtime.stdout, "✓ 已完成：%s\n", updated.Title)
	} else {
		_, _ = fmt.Fprintf(runtime.stdout, "○ 已重新打开：%s\n", updated.Title)
	}
	return nil
}

func runTodoRemoveCLI(store *todolist.Store, args []string, runtime commandRuntime) error {
	if len(args) == 0 {
		return errors.New("用法: aih todo rm <id|#序号>")
	}
	task, err := resolveTodoSelector(store, todolist.DefaultWorkspace, args[0])
	if err != nil {
		return err
	}
	if err := store.DeleteTask(task.ID); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(runtime.stdout, "✕ 已删除：%s\n", task.Title)
	return nil
}

func runTodoGroupCLI(store *todolist.Store, args []string, runtime commandRuntime) error {
	if len(args) == 0 || strings.EqualFold(args[0], "ls") || strings.EqualFold(args[0], "list") {
		snap := store.Snapshot(todolist.DefaultWorkspace)
		if len(snap.Groups) == 0 {
			_, _ = fmt.Fprintln(runtime.stdout, "(暂无分组)")
			return nil
		}
		counts := map[string][2]int{}
		for _, t := range snap.Tasks {
			c := counts[t.GroupID]
			c[1]++
			if t.Done {
				c[0]++
			}
			counts[t.GroupID] = c
		}
		for _, g := range snap.Groups {
			c := counts[g.ID]
			_, _ = fmt.Fprintf(runtime.stdout, "• %-24s %d/%d 完成  (%s)\n", g.Name, c[0], c[1], shortSessionID(g.ID))
		}
		return nil
	}
	switch strings.ToLower(args[0]) {
	case "add", "new", "create":
		name := strings.TrimSpace(strings.Join(args[1:], " "))
		g, err := store.UpsertGroup("", todolist.DefaultWorkspace, name)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stdout, "✓ 分组就绪：%s (%s)\n", g.Name, shortSessionID(g.ID))
		return nil
	case "rm", "del", "delete":
		if len(args) < 2 {
			return errors.New("用法: aih todo group rm <分组名|id>")
		}
		target := strings.TrimSpace(strings.Join(args[1:], " "))
		snap := store.Snapshot(todolist.DefaultWorkspace)
		for _, g := range snap.Groups {
			if strings.EqualFold(g.ID, target) || strings.EqualFold(g.Name, target) || strings.HasPrefix(strings.ToLower(g.ID), strings.ToLower(target)) {
				if err := store.DeleteGroup(g.ID); err != nil {
					return err
				}
				_, _ = fmt.Fprintf(runtime.stdout, "✕ 已删除分组：%s\n", g.Name)
				return nil
			}
		}
		return fmt.Errorf("未找到分组: %s", target)
	default:
		return fmt.Errorf("未知 group 子命令: %s", args[0])
	}
}

// ---------------------------------------------------------------------------
// 全屏交互式待办工作台（OpenFactory × 宋瓷美学，支持鼠标点击与零退出顶栏）
// ---------------------------------------------------------------------------

type todoEditMode int

const (
	todoEditNone todoEditMode = iota
	todoEditSearch
	todoEditAddTask
	todoEditRenameTask
	todoEditNote
	todoEditAddGroup
)

type todoStudioOptions struct {
	Workspace      string
	InitialStatus  int // 0=待处理 1=已完成 2=全部
	InitialGroupID string
}

type todoStudioModel struct {
	store       *todolist.Store
	workspace   string
	snap        todolist.Snapshot
	statusTab   int    // 0=待处理 1=已完成 2=全部
	groupFilter string // ""=全部分组, "__none__"=未分组, 否则为 groupId
	query       string
	editMode    todoEditMode
	editBuf     string
	selectedID  string
	scroll      int
	pageSize    int
	animFrame   int
	revealAt    time.Time
	toast       string
	toastTone   ofTone
	toastUntil  time.Time
	lastClickID string
	lastClickAt time.Time
	navHits     []ofNavDockHit
	actionHits  []terminalActionHit
	rowHits     map[int]string
	finder      *ofFinderModel
}

func runTodoStudio(ctx context.Context, runtime commandRuntime, store *todolist.Store, workspace string) error {
	return runTodoStudioWithOptions(ctx, runtime, store, todoStudioOptions{
		Workspace:     workspace,
		InitialStatus: 2,
	})
}

func runTodoStudioWithOptions(ctx context.Context, runtime commandRuntime, store *todolist.Store, opts todoStudioOptions) error {
	workspace := opts.Workspace
	if workspace == "" {
		workspace = todolist.DefaultWorkspace
	}
	var jumpReq *ofNavRequest
	err := func() error {
		terminal, err := openTerminalSessionInput(runtime, pickerInputOptions{includePaste: true, commandKeys: true})
		if err != nil || terminal == nil {
			return err
		}
		defer func() {
			if jumpReq != nil {
				ofPrepareNavTransition(runtime.stdout, *jumpReq)
			}
			terminal.close()
		}()

		if providerTerminalTitleEnabled(runtime) {
			terminaltitle.Write(runtime.stdout, "aih · 待办清单 TodoList")
		}

		model := &todoStudioModel{
			store:       store,
			workspace:   workspace,
			snap:        store.Snapshot(workspace),
			statusTab:   opts.InitialStatus,
			groupFilter: opts.InitialGroupID,
			revealAt:    time.Now(),
			rowHits:     map[int]string{},
		}
		model.ensureSelection()

		width, height := terminalSize(runtime.stdout)
		draw := func() error {
			return terminal.screen.Draw(model.frame(width, height), width, height)
		}
		if err := draw(); err != nil {
			return err
		}

		frameTicker := time.NewTicker(45 * time.Millisecond)
		defer frameTicker.Stop()
		pulseTicker := time.NewTicker(140 * time.Millisecond)
		defer pulseTicker.Stop()
		syncTicker := time.NewTicker(1200 * time.Millisecond)
		defer syncTicker.Stop()

		for {
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-terminal.signals:
				return errTerminalInputClosed
			case <-syncTicker.C:
				if model.editMode == todoEditNone {
					next := store.Snapshot(workspace)
					if next.UpdatedAtMs != model.snap.UpdatedAtMs {
						model.snap = next
						model.revealAt = time.Now()
						model.flash("已同步最新 WebUI 待办变更", ofToneGood)
						model.ensureSelection()
						if err := draw(); err != nil {
							return err
						}
					}
				}
			case <-frameTicker.C:
				nw, nh := terminalSize(runtime.stdout)
				need := false
				if nw != width || nh != height {
					width, height = nw, nh
					need = true
				}
				if _, animating := ofRevealProgress(model.revealAt, time.Now(), 280*time.Millisecond); animating {
					need = true
				}
				if model.toast != "" && !time.Now().Before(model.toastUntil) {
					model.toast = ""
					need = true
				}
				if need {
					if err := draw(); err != nil {
						return err
					}
				}
			case <-pulseTicker.C:
				if terminalMotionEnabled() {
					model.animFrame++
					if (model.toast != "" && time.Now().Before(model.toastUntil)) || model.animFrame%3 == 0 {
						if err := draw(); err != nil {
							return err
						}
					}
				}
			case ev, ok := <-terminal.input:
				if !ok || ev.err != nil {
					return errTerminalInputClosed
				}
				if ev.pasted {
					if model.finder != nil && model.finder.open {
						model.finder.appendPaste(ev.text)
					} else if model.editMode != todoEditNone {
						model.editBuf += strings.ReplaceAll(ev.text, "\n", " ")
						if model.editMode == todoEditSearch {
							model.query = model.editBuf
							model.scroll = 0
							model.ensureSelection()
						}
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if ev.mouse != nil {
					if req := model.handleMouse(*ev.mouse); req != nil {
						jumpReq = req
						return nil
					}
					if err := draw(); err != nil {
						return err
					}
					continue
				}
				if ev.key == "" {
					continue
				}
				req, quit := model.handleKey(ev.key)
				if req != nil {
					jumpReq = req
					return nil
				}
				if quit {
					return nil
				}
				if err := draw(); err != nil {
					return err
				}
			}
		}
	}()
	if jumpReq != nil {
		return runOFNavLoop(ctx, runtime, *jumpReq)
	}
	if errors.Is(err, errTerminalInputClosed) {
		return nil
	}
	return err
}

func (m *todoStudioModel) flash(msg string, tone ofTone) {
	m.toast = msg
	m.toastTone = tone
	m.toastUntil = time.Now().Add(3 * time.Second)
}

func (m *todoStudioModel) groupMap() map[string]todolist.Group {
	out := make(map[string]todolist.Group, len(m.snap.Groups))
	for _, g := range m.snap.Groups {
		out[g.ID] = g
	}
	return out
}

func (m *todoStudioModel) visibleTasks() []todolist.Task {
	groups := m.groupMap()
	q := strings.ToLower(strings.TrimSpace(m.query))
	out := make([]todolist.Task, 0, len(m.snap.Tasks))
	for _, t := range m.snap.Tasks {
		switch m.statusTab {
		case 0:
			if t.Done {
				continue
			}
		case 1:
			if !t.Done {
				continue
			}
		}
		if m.groupFilter == "__none__" {
			if t.GroupID != "" {
				continue
			}
		} else if m.groupFilter != "" && t.GroupID != m.groupFilter {
			continue
		}
		if q != "" {
			hay := strings.ToLower(t.Title + " " + t.Note + " " + groups[t.GroupID].Name + " " + t.Priority)
			if !strings.Contains(hay, q) {
				continue
			}
		}
		out = append(out, t)
	}
	// 排序：待处理在前（P0>P1>P2），已完成在后；同级按创建时间新到旧
	prioRank := func(pr string) int {
		switch pr {
		case "p0":
			return 0
		case "p1":
			return 1
		case "p2":
			return 2
		default:
			return 3
		}
	}
	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Done != out[j].Done {
			return !out[i].Done
		}
		if !out[i].Done {
			pi, pj := prioRank(out[i].Priority), prioRank(out[j].Priority)
			if pi != pj {
				return pi < pj
			}
		}
		return out[i].CreatedAt > out[j].CreatedAt
	})
	return out
}

func (m *todoStudioModel) ensureSelection() {
	list := m.visibleTasks()
	if len(list) == 0 {
		m.selectedID = ""
		m.scroll = 0
		return
	}
	idx := -1
	for i, t := range list {
		if t.ID == m.selectedID {
			idx = i
			break
		}
	}
	if idx < 0 {
		idx = 0
		m.selectedID = list[0].ID
	}
	ps := maxInt(1, m.pageSize)
	if idx < m.scroll {
		m.scroll = idx
	} else if idx >= m.scroll+ps {
		m.scroll = idx - ps + 1
	}
}

func (m *todoStudioModel) currentTask() *todolist.Task {
	for _, t := range m.visibleTasks() {
		if t.ID == m.selectedID {
			cp := t
			return &cp
		}
	}
	return nil
}

func (m *todoStudioModel) move(delta int) {
	list := m.visibleTasks()
	if len(list) == 0 {
		return
	}
	idx := 0
	for i, t := range list {
		if t.ID == m.selectedID {
			idx = i
			break
		}
	}
	idx = maxInt(0, minInt(len(list)-1, idx+delta))
	m.selectedID = list[idx].ID
	m.ensureSelection()
}

func (m *todoStudioModel) toggleSelected() {
	cur := m.currentTask()
	if cur == nil {
		return
	}
	nextDone := !cur.Done
	if _, err := m.store.UpdateTask(cur.ID, todolist.TaskPatch{Done: &nextDone}); err != nil {
		m.flash("更新失败："+err.Error(), ofToneBad)
		return
	}
	m.snap = m.store.Snapshot(m.workspace)
	m.ensureSelection()
	if nextDone {
		m.flash("✓ 已完成："+ofCut(cur.Title, 36)+"（已同步 WebUI）", ofToneGood)
	} else {
		m.flash("○ 已重新打开："+ofCut(cur.Title, 36), ofTonePink)
	}
}

func (m *todoStudioModel) cyclePriority() {
	cur := m.currentTask()
	if cur == nil {
		return
	}
	next := "p0"
	switch cur.Priority {
	case "":
		next = "p0"
	case "p0":
		next = "p1"
	case "p1":
		next = "p2"
	case "p2":
		next = ""
	}
	if _, err := m.store.UpdateTask(cur.ID, todolist.TaskPatch{Priority: &next}); err != nil {
		m.flash("更新优先级失败："+err.Error(), ofToneBad)
		return
	}
	m.snap = m.store.Snapshot(m.workspace)
	lbl := strings.ToUpper(next)
	if lbl == "" {
		lbl = "常规"
	}
	m.flash("已设为优先级："+lbl, ofTonePink)
}

func (m *todoStudioModel) cycleGroupFilter(step int) {
	opts := []string{""}
	for _, g := range m.snap.Groups {
		opts = append(opts, g.ID)
	}
	opts = append(opts, "__none__")
	idx := 0
	for i, o := range opts {
		if o == m.groupFilter {
			idx = i
			break
		}
	}
	idx = (idx + step + len(opts)) % len(opts)
	m.groupFilter = opts[idx]
	m.scroll = 0
	m.ensureSelection()
}

func (m *todoStudioModel) cycleTaskGroup() {
	cur := m.currentTask()
	if cur == nil || len(m.snap.Groups) == 0 {
		m.flash("按 G 新建分组后即可为待办分配分组", ofToneWarn)
		return
	}
	opts := []string{""}
	for _, g := range m.snap.Groups {
		opts = append(opts, g.ID)
	}
	idx := 0
	for i, o := range opts {
		if o == cur.GroupID {
			idx = i
			break
		}
	}
	nextGID := opts[(idx+1)%len(opts)]
	if _, err := m.store.UpdateTask(cur.ID, todolist.TaskPatch{GroupID: &nextGID}); err != nil {
		m.flash("调整分组失败："+err.Error(), ofToneBad)
		return
	}
	m.snap = m.store.Snapshot(m.workspace)
	m.ensureSelection()
	gname := m.groupMap()[nextGID].Name
	if gname == "" {
		gname = "未分组"
	}
	m.flash("已移至分组："+gname, ofToneGood)
}

func (m *todoStudioModel) deleteSelected() {
	cur := m.currentTask()
	if cur == nil {
		return
	}
	if err := m.store.DeleteTask(cur.ID); err != nil {
		m.flash("删除失败："+err.Error(), ofToneBad)
		return
	}
	m.snap = m.store.Snapshot(m.workspace)
	m.ensureSelection()
	m.flash("✕ 已删除："+ofCut(cur.Title, 32)+"（已同步 WebUI）", ofToneWarn)
}

func (m *todoStudioModel) commitEdit() {
	val := strings.TrimSpace(m.editBuf)
	mode := m.editMode
	m.editMode = todoEditNone
	m.editBuf = ""
	switch mode {
	case todoEditSearch:
		m.query = val
		m.scroll = 0
		m.ensureSelection()
	case todoEditAddTask:
		if val == "" {
			return
		}
		gid := ""
		if m.groupFilter != "" && m.groupFilter != "__none__" {
			gid = m.groupFilter
		}
		created, err := m.store.CreateTasks([]todolist.NewTaskInput{{
			Workspace: m.workspace,
			GroupID:   gid,
			Title:     val,
		}})
		if err != nil {
			m.flash("新建失败："+err.Error(), ofToneBad)
			return
		}
		m.snap = m.store.Snapshot(m.workspace)
		m.selectedID = created[0].ID
		if m.statusTab == 1 {
			m.statusTab = 0
		}
		m.ensureSelection()
		m.flash("✓ 已新增待办（已同步 WebUI Markdown 编辑器）", ofToneGood)
	case todoEditRenameTask:
		cur := m.currentTask()
		if cur == nil || val == "" {
			return
		}
		if _, err := m.store.UpdateTask(cur.ID, todolist.TaskPatch{Title: &val}); err != nil {
			m.flash("重命名失败："+err.Error(), ofToneBad)
			return
		}
		m.snap = m.store.Snapshot(m.workspace)
		m.flash("✓ 已更新待办名称", ofToneGood)
	case todoEditNote:
		cur := m.currentTask()
		if cur == nil {
			return
		}
		if _, err := m.store.UpdateTask(cur.ID, todolist.TaskPatch{Note: &val}); err != nil {
			m.flash("保存备注失败："+err.Error(), ofToneBad)
			return
		}
		m.snap = m.store.Snapshot(m.workspace)
		m.flash("✓ 已保存待办备注", ofToneGood)
	case todoEditAddGroup:
		if val == "" {
			return
		}
		g, err := m.store.UpsertGroup("", m.workspace, val)
		if err != nil {
			m.flash("新建分组失败："+err.Error(), ofToneBad)
			return
		}
		m.snap = m.store.Snapshot(m.workspace)
		m.groupFilter = g.ID
		m.ensureSelection()
		m.flash("✓ 已创建分组："+g.Name, ofToneGood)
	}
}

func (m *todoStudioModel) handleKey(key string) (*ofNavRequest, bool) {
	if m.finder != nil {
		if chosen, closed := m.finder.handleKey(key); closed {
			m.finder = nil
			if chosen != nil && !(chosen.Req.View == ofViewCommand && len(chosen.Req.Args) > 0 && chosen.Req.Args[0] == "todo") {
				req := chosen.Req
				return &req, false
			}
		}
		return nil, false
	}

	if m.editMode != todoEditNone {
		switch key {
		case "esc":
			m.editMode = todoEditNone
			m.editBuf = ""
		case "enter":
			m.commitEdit()
		case "backspace":
			if len(m.editBuf) > 0 {
				_, sz := utf8.DecodeLastRuneInString(m.editBuf)
				m.editBuf = m.editBuf[:len(m.editBuf)-sz]
				if m.editMode == todoEditSearch {
					m.query = m.editBuf
					m.scroll = 0
					m.ensureSelection()
				}
			}
		default:
			if strings.HasPrefix(key, "paste:") {
				txt := strings.ReplaceAll(strings.TrimPrefix(key, "paste:"), "\n", " ")
				m.editBuf += txt
			} else if len([]rune(key)) == 1 && key[0] >= 0x20 {
				m.editBuf += key
			}
			if m.editMode == todoEditSearch {
				m.query = m.editBuf
				m.scroll = 0
				m.ensureSelection()
			}
		}
		return nil, false
	}

	switch key {
	case "ctrl-c", "q":
		return nil, true
	case "esc":
		if m.query != "" {
			m.query = ""
			m.scroll = 0
			m.ensureSelection()
			return nil, false
		}
		return nil, true
	case "ctrl-k":
		p := newPickerPalette()
		m.finder = newOFFinder(buildDefaultFinderItems(p, ofSidebarSummary{}, nil))
		return nil, false
	case "up", "k":
		m.move(-1)
	case "down", "j":
		m.move(1)
	case "pgup":
		m.move(-maxInt(1, m.pageSize/2))
	case "pgdown":
		m.move(maxInt(1, m.pageSize/2))
	case "home":
		m.scroll = 0
		if list := m.visibleTasks(); len(list) > 0 {
			m.selectedID = list[0].ID
		}
	case "end":
		if list := m.visibleTasks(); len(list) > 0 {
			m.selectedID = list[len(list)-1].ID
			m.ensureSelection()
		}
	case " ", "enter":
		m.toggleSelected()
	case "tab":
		m.statusTab = (m.statusTab + 1) % 3
		m.scroll = 0
		m.ensureSelection()
	case "shift-tab":
		m.statusTab = (m.statusTab + 2) % 3
		m.scroll = 0
		m.ensureSelection()
	case "[", "left":
		m.cycleGroupFilter(-1)
	case "]", "right":
		m.cycleGroupFilter(1)
	case "/":
		m.editMode = todoEditSearch
		m.editBuf = m.query
	case "a":
		m.editMode = todoEditAddTask
		m.editBuf = ""
	case "e":
		if cur := m.currentTask(); cur != nil {
			m.editMode = todoEditRenameTask
			m.editBuf = cur.Title
		}
	case "n":
		if cur := m.currentTask(); cur != nil {
			m.editMode = todoEditNote
			m.editBuf = cur.Note
		}
	case "p":
		m.cyclePriority()
	case "g":
		m.cycleTaskGroup()
	case "G":
		m.editMode = todoEditAddGroup
		m.editBuf = ""
	case "x", "d":
		m.deleteSelected()
	case "r":
		m.snap = m.store.Snapshot(m.workspace)
		m.ensureSelection()
		m.flash("✓ 已刷新最新待办", ofToneGood)
	case "h":
		return &ofNavRequest{View: ofViewHome}, false
	}
	return nil, false
}

func (m *todoStudioModel) handleMouse(ev terminalMouseEvent) *ofNavRequest {
	if ev.wheel != 0 {
		m.move(ev.wheel * 2)
		return nil
	}
	if ev.release || ev.button != 0 {
		return nil
	}
	if hit, ok := ofMatchNavDockHit(m.navHits, ev); ok {
		if hit.IsFinder {
			p := newPickerPalette()
			m.finder = newOFFinder(buildDefaultFinderItems(p, ofSidebarSummary{}, nil))
			return nil
		}
		if !(hit.Req.View == ofViewCommand && len(hit.Req.Args) > 0 && hit.Req.Args[0] == "todo") {
			req := hit.Req
			return &req
		}
		return nil
	}
	for _, ah := range m.actionHits {
		if ev.y == ah.y && ev.x >= ah.x && ev.x < ah.x+ah.width {
			switch {
			case strings.HasPrefix(ah.action, "status:"):
				idx, _ := strconv.Atoi(strings.TrimPrefix(ah.action, "status:"))
				m.statusTab = idx
				m.scroll = 0
				m.ensureSelection()
			case strings.HasPrefix(ah.action, "grp:"):
				idx, _ := strconv.Atoi(strings.TrimPrefix(ah.action, "grp:"))
				opts := m.groupFilterOptions()
				if idx >= 0 && idx < len(opts) {
					m.groupFilter = opts[idx]
					m.scroll = 0
					m.ensureSelection()
				}
			case ah.action == "add":
				m.editMode = todoEditAddTask
				m.editBuf = ""
			case ah.action == "toggle":
				m.toggleSelected()
			case ah.action == "new_group":
				m.editMode = todoEditAddGroup
				m.editBuf = ""
			}
			return nil
		}
	}
	if id, ok := m.rowHits[ev.y]; ok {
		now := time.Now()
		if id == m.lastClickID && now.Sub(m.lastClickAt) < 420*time.Millisecond {
			m.selectedID = id
			m.toggleSelected()
			m.lastClickID = ""
		} else {
			m.selectedID = id
			m.lastClickID = id
			m.lastClickAt = now
		}
		m.ensureSelection()
	}
	return nil
}

func (m *todoStudioModel) groupFilterOptions() []string {
	opts := make([]string, 0, len(m.snap.Groups)+2)
	opts = append(opts, "")
	for _, g := range m.snap.Groups {
		opts = append(opts, g.ID)
	}
	opts = append(opts, "__none__")
	return opts
}

func (m *todoStudioModel) frame(width, height int) []string {
	p := newPickerPalette()
	s := newOFScreen(p, width)
	m.navHits = nil
	m.actionHits = nil
	m.rowHits = map[int]string{}

	total := len(m.snap.Tasks)
	doneCnt := 0
	for _, t := range m.snap.Tasks {
		if t.Done {
			doneCnt++
		}
	}
	openCnt := total - doneCnt
	pct := 0
	if total > 0 {
		pct = doneCnt * 100 / total
	}
	topStats := []ofStat{
		{dot: ofWarn, words: fmt.Sprintf("%d 待办", openCnt), hot: openCnt > 0},
		{dot: ofGood, words: fmt.Sprintf("%d%% 完成", pct)},
	}
	navLine, ruleLine, navHits := ofRenderNavDockWithRule(p, ofViewCommand, "待办清单", s.avail, 3, 2)
	m.navHits = navHits
	lines := []string{
		s.row(ofTopBar(p, s.avail, "待办清单", topStats)),
		s.row(navLine),
		s.row(ruleLine),
	}
	now := time.Now()
	reveal, _ := ofRevealProgress(m.revealAt, now, 280*time.Millisecond)
	syncPill := ofLivePulseBadge(p, "WebUI 实时同步", m.animFrame, ofGood)
	if toastStr := ofAnimatedToast(p, m.toast, m.toastTone, now, m.toastUntil, 3*time.Second); toastStr != "" {
		syncPill = toastStr
	}
	titleLine := ofEnds(
		ofHeroInk(p, "待办清单 TodoList")+"  "+ofWhisperText(p, fmt.Sprintf("工作区 %s · %d/%d 完成 (%d%%)", m.workspace, doneCnt, total, pct)),
		syncPill,
		s.avail,
	)
	lines = append(lines, s.row(titleLine))

	// 状态筛选分段轨道 + 新增按钮
	railRowY := len(lines) + 1
	statusTabs := []ofTabItem{
		{Label: "待处理", Count: fmt.Sprint(openCnt), HasCount: true, ActiveBG: ofWarn, HasBG: true},
		{Label: "已完成", Count: fmt.Sprint(doneCnt), HasCount: true, ActiveBG: ofGood, HasBG: true},
		{Label: "全部", Count: fmt.Sprint(total), HasCount: true, ActiveBG: ofPink, HasBG: true},
	}
	addBtn := ofSolidChip(p, "+ 新增 a", ofPink)
	addW := ofSize(addBtn)
	railStr, railHits := ofRenderTabRail(p, statusTabs, m.statusTab, maxInt(24, s.avail-addW-2), 3, railRowY, "status")
	m.actionHits = append(m.actionHits, railHits...)
	m.actionHits = append(m.actionHits, terminalActionHit{
		x:      3 + s.avail - addW,
		y:      railRowY,
		width:  addW,
		action: "add",
	})
	lines = append(lines, s.row(ofEnds(railStr, addBtn, s.avail)))

	// 分组筛选行
	groupRowY := len(lines) + 1
	opts := m.groupFilterOptions()
	activeGrpIdx := 0
	for i, o := range opts {
		if o == m.groupFilter {
			activeGrpIdx = i
			break
		}
	}
	groupTabs := make([]ofTabItem, 0, len(opts))
	groupTabs = append(groupTabs, ofTabItem{Label: "全部分组", ActiveBG: ofDeep, HasBG: true})
	for _, g := range m.snap.Groups {
		groupTabs = append(groupTabs, ofTabItem{Label: ofCut(g.Name, 18), ActiveBG: ofDeep, HasBG: true})
	}
	groupTabs = append(groupTabs, ofTabItem{Label: "未分组", ActiveBG: ofDim, HasBG: true})
	groupStr, gHits := ofRenderTabRail(p, groupTabs, activeGrpIdx, s.avail, 3, groupRowY, "grp")
	m.actionHits = append(m.actionHits, gHits...)
	lines = append(lines, s.row(groupStr))

	// 内联输入条（搜索 / 新增 / 编辑 / 备注 / 新建分组）
	var editLine string
	if m.editMode != todoEditNone {
		prompt := "筛选："
		switch m.editMode {
		case todoEditAddTask:
			prompt = "+ 新增待办："
		case todoEditRenameTask:
			prompt = "✎ 编辑名称："
		case todoEditNote:
			prompt = "✎ 编辑备注："
		case todoEditAddGroup:
			prompt = "+ 新建分组："
		}
		editLine = ofInk(p, prompt, ofPink) + ofHeroInk(p, m.editBuf) + ofInk(p, "_", ofPink) + "  " + ofWhisperText(p, "Enter 确认 · Esc 取消")
	} else if m.toast != "" && time.Now().Before(m.toastUntil) {
		c := ofGood
		if m.toastTone == ofToneWarn {
			c = ofWarn
		} else if m.toastTone == ofToneBad {
			c = ofBad
		} else if m.toastTone == ofTonePink {
			c = ofPink
		}
		editLine = ofInk(p, m.toast, c)
	} else if m.query != "" {
		editLine = ofInk(p, "⌕ 筛选："+m.query, ofPink) + "  " + ofWhisperText(p, "Esc 清除")
	}
	lines = append(lines, s.row(editLine))

	if m.finder != nil && m.finder.open {
		for _, fl := range m.finder.render(p, s.avail, maxInt(10, height-len(lines)-2), len(lines)+1) {
			lines = append(lines, s.row(fl))
		}
	} else {
		bodyStartY := len(lines) + 1
		bodyH := maxInt(8, height-len(lines)-2)
		list := m.visibleTasks()
		groups := m.groupMap()

		wide := s.avail >= 96
		leftW := s.avail
		rightW := 0
		if wide {
			leftW = maxInt(48, s.avail*58/100)
			rightW = s.avail - leftW - 2
		}

		innerLeft := maxInt(24, leftW-4)
		// 呼吸感 3 行节律：第 1 行(状态/优先级/标题 + 右侧精准中文时间) + 第 2 行(分组与备注摘录) + 第 3 行(留白呼吸行)
		stride := 3
		if bodyH-2 < 9 {
			stride = 2
		}
		m.pageSize = maxInt(1, (bodyH-2+1)/stride)
		m.ensureSelection()

		leftLines := make([]string, 0, bodyH-2)
		if len(list) == 0 {
			leftLines = append(leftLines,
				"",
				ofDimText(p, "  当前视图暂无待办"),
				"",
				ofWhisperText(p, "  按 a 快速新增待办，或按 [ / ] 切换分组"),
			)
		} else {
			end := minInt(len(list), m.scroll+m.pageSize)
			for i := m.scroll; i < end; i++ {
				if len(leftLines) >= bodyH-2 {
					break
				}
				t := list[i]
				sel := t.ID == m.selectedID
				mark := ofInk(p, "○", ofPink)
				if t.Done {
					mark = ofInk(p, "✓", ofGood)
				}
				prio := ofTodoPriorityBadge(p, t.Priority)
				if prio != "" {
					prio += " "
				}
				timeTag := ofCompactChineseTime(t.UpdatedAt, now)
				if innerLeft >= 58 {
					timeTag = ofExactChineseTime(t.UpdatedAt, now)
				}
				timeStyled := ofWhisperText(p, timeTag)
				if sel {
					timeStyled = ofInk(p, timeTag, ofPink)
				}
				timeW := ofSize(timeStyled)

				cursor := ofCursor(p, sel)
				lead := cursor + mark + " " + prio
				titleBudget := maxInt(10, innerLeft-ofSize(lead)-timeW-3)
				titleCut := ofCut(t.Title, titleBudget)
				titleStyled := ofInk(p, titleCut, ofText)
				if sel {
					titleStyled = ofBold(p, titleCut)
				}
				if t.Done {
					titleStyled = ofDimText(p, titleCut)
				}
				line1 := ofEnds(lead+titleStyled, timeStyled, innerLeft)

				gname := groups[t.GroupID].Name
				if gname == "" {
					gname = "未分组"
				}
				metaParts := []string{gname}
				if strings.TrimSpace(t.Note) != "" {
					metaParts = append(metaParts, lsCleanLine(t.Note))
				}
				line2 := "     " + ofWhisperText(p, ofCut(strings.Join(metaParts, " · "), maxInt(10, innerLeft-5)))

				if sel {
					bg := ofBG(p, ofRaisedRGB(p))
					if bg != "" {
						line1 = bg + cliKeepBG(ofPad(line1, innerLeft), bg) + "\x1b[49m"
						line2 = bg + cliKeepBG(ofPad(line2, innerLeft), bg) + "\x1b[49m"
					}
				}
				y1 := bodyStartY + 1 + len(leftLines)
				m.rowHits[y1] = t.ID
				leftLines = append(leftLines, line1)
				if len(leftLines) < bodyH-2 {
					m.rowHits[y1+1] = t.ID
					leftLines = append(leftLines, line2)
				}
				if stride >= 3 && len(leftLines) < bodyH-2 {
					leftLines = append(leftLines, "")
				}
			}
		}
		for len(leftLines) < bodyH-2 {
			leftLines = append(leftLines, "")
		}
		listTitle := fmt.Sprintf("待办列表 · %d 项", len(list))
		if len(list) > m.pageSize {
			listTitle += fmt.Sprintf(" (%d/%d)", m.scroll+1, len(list))
		}
		leftCard := ofCardMeta(p, listTitle, "Space/双击 切换完成", leftLines[:bodyH-2], leftW, ofToneDim)

		if !wide {
			for _, ln := range leftCard {
				lines = append(lines, s.row(ln))
			}
		} else {
			rightLines := m.buildDetailLines(p, groups, maxInt(18, rightW-4), bodyH-2, now, reveal)
			for len(rightLines) < bodyH-2 {
				rightLines = append(rightLines, "")
			}
			rightCard := ofCardMeta(p, "待办详情与分组进度", "WebUI 实时同步", rightLines[:bodyH-2], rightW, ofTonePink)
			maxR := maxInt(len(leftCard), len(rightCard))
			for i := 0; i < maxR; i++ {
				l, r := "", ""
				if i < len(leftCard) {
					l = leftCard[i]
				}
				if i < len(rightCard) {
					r = rightCard[i]
				}
				lines = append(lines, s.row(ofPad(l, leftW)+"  "+r))
			}
		}
	}

	for len(lines) < height-2 {
		lines = append(lines, s.row(""))
	}
	if len(lines) > height-2 {
		lines = lines[:height-2]
	}

	foot := ofFoot(p, []ofKey{
		{"↑↓", "选择"},
		{"Space", "完成/重开"},
		{"a", "新增"},
		{"e", "编辑"},
		{"n", "备注"},
		{"p", "优先级"},
		{"g", "换分组"},
		{"G", "建分组"},
		{"x", "删除"},
		{"/", "筛选"},
		{"Tab", "状态"},
		{"q", "退出"},
	}, "aih todo", s.avail)
	lines = append(lines, s.row(foot), "")
	return lines
}

func (m *todoStudioModel) buildDetailLines(p pickerPalette, groups map[string]todolist.Group, innerW, maxH int, now time.Time, reveal float64) []string {
	cur := m.currentTask()
	var lines []string
	if cur == nil {
		lines = append(lines,
			"",
			ofDimText(p, "未选中任何待办"),
			"",
			ofWhisperText(p, "按 a 快速创建第一条待办，将自动实时同步至 WebUI"),
			ofWhisperText(p, "「Markdown 编辑器 → 待办」视图。"),
		)
	} else {
		statusPill := ofPill(p, "○ 待处理", ofWarn)
		if cur.Done {
			statusPill = ofPill(p, "✓ 已完成", ofGood)
		}
		prioPill := ofTodoPriorityBadge(p, cur.Priority)
		top := statusPill
		if prioPill != "" {
			top += "  " + prioPill
		}
		lines = append(lines, top, "")
		for _, wl := range ofWrap(cur.Title, innerW) {
			lines = append(lines, ofHeroInk(p, wl))
		}
		lines = append(lines, "")

		gname := groups[cur.GroupID].Name
		if gname == "" {
			gname = "未分组"
		}
		kv := func(k, v string) {
			lines = append(lines, ofPad(ofDimText(p, k), 10)+ofCut(v, maxInt(8, innerW-10)))
		}
		kv("所属分组", ofInk(p, gname, ofDeep))
		kv("工作区", ofDimText(p, cur.Workspace))
		if cur.CreatedAt > 0 {
			kv("创建时间", ofDimText(p, ofExactChineseTime(cur.CreatedAt, now)))
		}
		if cur.UpdatedAt > 0 {
			rel := ofRelativeAgeCN(cur.UpdatedAt, now)
			val := ofExactChineseTime(cur.UpdatedAt, now)
			if rel != "" {
				val += "（" + rel + "）"
			}
			kv("更新时间", ofInk(p, val, ofPink))
		}
		kv("ID", ofWhisperText(p, shortSessionID(cur.ID)))
		lines = append(lines, "")
		if cur.Note != "" {
			lines = append(lines, ofInk(p, "备注说明", ofPink))
			for _, wl := range ofWrap(cur.Note, innerW) {
				lines = append(lines, ofInk(p, wl, ofText))
			}
		} else {
			lines = append(lines, ofWhisperText(p, "按 n 添加备注 · 按 e 编辑名称 · 按 g 调整分组"))
		}
	}

	if len(m.snap.Groups) > 0 && len(lines)+4 < maxH {
		lines = append(lines, "", ofRuleLine(p, innerW), ofBold(p, "分组闭环进度"))
		counts := map[string][2]int{}
		for _, t := range m.snap.Tasks {
			c := counts[t.GroupID]
			c[1]++
			if t.Done {
				c[0]++
			}
			counts[t.GroupID] = c
		}
		for _, g := range m.snap.Groups {
			if len(lines) >= maxH-1 {
				break
			}
			c := counts[g.ID]
			ratio := 0.0
			if c[1] > 0 {
				ratio = float64(c[0]) / float64(c[1])
			}
			bar := ofSmoothProgressBar(p, ratio, 12, ofGood, reveal)
			right := bar + " " + ofDimText(p, fmt.Sprintf("%d/%d", c[0], c[1]))
			lines = append(lines, ofEnds(ofCut(g.Name, maxInt(8, innerW-20)), right, innerW))
		}
	}
	return lines
}
