package main

import (
	"context"
	"strings"
	"time"
	"unicode/utf8"
)

const (
	lsTickInterval     = 120 * time.Millisecond
	lsRefreshInterval  = 2 * time.Second
	lsActivityInterval = 1 * time.Second
	lsMaxQueryRunes    = 160
)

var lsBrailleFrames = []string{"⠋", "⠙", "⠹", "⠸", "⠼", "⠴", "⠦", "⠧", "⠇", "⠏"}

// lsExitCode 是交互列表透传的静默退出码（Ctrl+C=130）。
type lsExitCode int

func (code lsExitCode) Error() string { return "" }
func (code lsExitCode) ExitCode() int { return int(code) }
func (code lsExitCode) SilentExit()   {}

type lsLoadResult struct {
	data       *lsData
	activities map[string]lsActivity
	loadedData bool
	ok         bool
}

// runLSAnimated 在真实 TTY 下以圆角自适应面板展示账号列表；非 TTY 返回 false，由调用方静态输出。
// 重绘遵循 aih ss 同一套底线：首帧只清一次屏，之后只写变化的行并包在 DECSET 2026 中；
// 无活动状态变化时周期 tick 一个字节都不写，绝不整屏重刷导致闪屏。
func runLSAnimated(
	ctx context.Context,
	runtime commandRuntime,
	data *lsData,
	load func() (*lsData, error),
	aiHomeDir string,
	palette terminalPalette,
	terminal *terminalSession,
	returnToServers bool,
) (bool, error) {
	if terminal == nil {
		return false, nil
	}
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	screen, inputCh := terminal.screen, terminal.input

	width, height := terminalSize(runtime.stdout)
	model := &lsScreenModel{
		data:            data,
		returnToServers: returnToServers,
		activities:      make(map[string]lsActivity),
		rotationStart:   time.Now(),
		loadedAt:        time.Now(),
		syncing:         load != nil,
	}

	var paintErr error
	draw := func() {
		lines, off, page := buildLSFrame(model, width, height, time.Now())
		model.offset, model.pageSize = off, page
		if err := screen.Draw(lines, width, height); err != nil {
			paintErr = err
		}
	}

	refreshCh := make(chan lsLoadResult, 1)
	actCh := make(chan map[string]lsActivity, 1)
	refreshInFlight := false
	actInFlight := false

	requestRefresh := func() {
		if load == nil || refreshInFlight {
			return
		}
		refreshInFlight = true
		go func() {
			next, loadErr := load()
			var acts map[string]lsActivity
			if aiHomeDir != "" {
				acts = readLSActivity(aiHomeDir)
			}
			select {
			case refreshCh <- lsLoadResult{data: next, activities: acts, loadedData: true, ok: loadErr == nil && next != nil}:
			case <-ctx.Done():
			}
		}()
	}
	requestActivity := func() {
		if actInFlight || strings.TrimSpace(aiHomeDir) == "" {
			return
		}
		actInFlight = true
		go func() {
			acts := readLSActivity(aiHomeDir)
			select {
			case actCh <- acts:
			case <-ctx.Done():
			}
		}()
	}

	// 首帧先用只读索引立刻画出来，再后台补额度/凭据镜像与请求中活动。
	draw()
	if paintErr != nil {
		return true, paintErr
	}
	requestRefresh()
	requestActivity()

	ticker := time.NewTicker(lsTickInterval)
	defer ticker.Stop()
	refreshEvery := lsRefreshInterval
	if data.Source != nil {
		refreshEvery = 10 * time.Second
	}
	refreshTicker := time.NewTicker(refreshEvery)
	defer refreshTicker.Stop()
	actTicker := time.NewTicker(lsActivityInterval)
	defer actTicker.Stop()
	lastRotationStep := 0

	hasActiveAccount := func() bool {
		for _, activity := range model.activities {
			if activity.InFlight > 0 {
				return true
			}
		}
		return false
	}
	appendQuery := func(text string) {
		text = lsCleanLine(text)
		if text == "" {
			return
		}
		runes := []rune(model.query + text)
		if len(runes) > lsMaxQueryRunes {
			runes = runes[:lsMaxQueryRunes]
		}
		model.query = string(runes)
		model.offset = 0
	}

	for {
		select {
		case <-ctx.Done():
			return true, paintErr
		case <-terminal.signals:
			return true, errTerminalInputClosed
		case res := <-refreshCh:
			refreshInFlight = false
			model.syncing = false
			model.loadFailed = !res.ok
			if res.ok && res.data != nil {
				model.data = res.data
				model.loadedAt = time.Now()
			}
			if res.activities != nil {
				model.activities = res.activities
			}
			draw()
		case acts := <-actCh:
			actInFlight = false
			if acts != nil {
				model.activities = acts
			}
			draw()
		case ev, open := <-inputCh:
			if !open || ev.err != nil {
				return true, errTerminalInputClosed
			}
			if ev.pasted {
				// 括号粘贴只在筛选输入态进搜索词；非输入态整体忽略，绝不触发 q 等快捷键。
				if model.editing {
					appendQuery(ev.text)
					draw()
				}
				continue
			}
			if ev.mouse != nil {
				model.handleMouse(*ev.mouse, width, height)
				if model.returnRequested {
					return true, paintErr
				}
				draw()
				continue
			}
			if ev.key == "" {
				continue
			}
			switch ev.key {
			case "ctrl-c":
				return true, lsExitCode(130)
			case "enter":
				if model.editing {
					model.editing = false
				}
			case "esc":
				switch {
				case model.help:
					model.help = false
				case model.editing:
					model.editing = false
					model.query = ""
					model.offset = 0
				case model.query != "":
					model.query = ""
					model.offset = 0
				default:
					draw()
					return true, paintErr
				}
			case "q", "Q":
				if model.editing {
					appendQuery(ev.key)
				} else {
					draw()
					return true, paintErr
				}
			case "/":
				if model.editing {
					appendQuery("/")
				} else {
					model.help = false
					model.editing = true
				}
			case "?":
				if model.editing {
					appendQuery("?")
				} else {
					model.help = !model.help
					model.offset = 0
				}
			case "backspace":
				if model.editing && model.query != "" {
					_, size := utf8.DecodeLastRuneInString(model.query)
					if size <= 0 {
						size = 1
					}
					model.query = model.query[:len(model.query)-size]
				}
			case "ctrl-u":
				model.query = ""
				model.offset = 0
			case "up":
				model.offset--
			case "down":
				model.offset++
			case "pgup":
				model.offset -= maxInt(1, model.pageSize)
			case "pgdown":
				model.offset += maxInt(1, model.pageSize)
			case "home":
				model.offset = 0
			case "end":
				model.offset = model.scrollTotal
			case "r":
				if !model.editing {
					model.syncing = true
					requestRefresh()
				}
			case "tab", "shift-tab":
				if !model.editing {
					delta := 1
					if ev.key == "shift-tab" {
						delta = -1
					}
					model.changeTab(delta)
				}
			case "left", "right":
				if !model.editing {
					delta := 1
					if ev.key == "left" {
						delta = -1
					}
					model.offset += delta * maxInt(1, model.pageSize)
				}
			case "other":
			default:
				if model.editing && len([]rune(ev.key)) == 1 {
					appendQuery(ev.key)
				}
			}
			draw()
		case <-ticker.C:
			newWidth, newHeight := terminalSize(runtime.stdout)
			if newWidth != width || newHeight != height {
				width, height = newWidth, newHeight
				draw()
				continue
			}
			needDraw := false
			if terminalMotionEnabled() && (hasActiveAccount() || model.syncing) {
				model.animFrame++
				needDraw = true
			}
			step := int(time.Since(model.rotationStart) / lsRotationStep)
			if step != lastRotationStep {
				lastRotationStep = step
				needDraw = true
			}
			if needDraw {
				draw()
			}
		case <-refreshTicker.C:
			model.syncing = true
			requestRefresh()
			draw()
		case <-actTicker.C:
			requestActivity()
		}
	}
}
