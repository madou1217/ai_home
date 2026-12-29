package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"golang.org/x/term"
)

func runLSList(ctx context.Context, runtime commandRuntime, options lsOptions) error {
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil {
		return err
	}
	palette := paletteFor(runtime.stdout)
	load := func() (*lsData, error) {
		return loadLSData(ctx, runtime, options)
	}
	if options.JSON {
		data, loadErr := load()
		if loadErr != nil {
			return loadErr
		}
		return writeLSJSON(runtime.stdout, data)
	}
	if isInteractiveLS(runtime) {
		// 首帧只读 Go 账号库；Node 凭据镜像与完整额度在后台补算后刷新。
		basic, basicErr := loadLSDataMode(ctx, runtime, options, false)
		if basicErr == nil && basic != nil {
			if handled, animErr := runLSAnimated(ctx, runtime, basic, load, aiHomeDir, palette); handled {
				return animErr
			}
		}
	}
	data, err := load()
	if err != nil {
		return err
	}
	// 非交互快照保持纯文本，管道/脚本解析稳定，也不会在浅底终端混入硬编码 ANSI 色。
	writeLSStatic(runtime.stdout, data, terminalPalette{enabled: false})
	return nil
}

func isInteractiveLS(runtime commandRuntime) bool {
	stdin, ok := runtime.stdin.(*os.File)
	if !ok {
		return false
	}
	return term.IsTerminal(int(stdin.Fd())) && terminalWriterIsTTY(runtime.stdout)
}

func writeLSStatic(output io.Writer, data *lsData, palette terminalPalette) {
	now := time.Now()
	rows := buildLSRows(data, "", palette, false, now, now)
	for _, row := range rows {
		_, _ = fmt.Fprintln(output, row.render("  - "))
	}
	_, _ = fmt.Fprintln(output)
}

func writeLSHelp(output io.Writer, palette terminalPalette, target string) {
	if strings.TrimSpace(target) == "" {
		target = "aih ls"
	}
	p := staticCommandPalette(os.Stdin, output)
	accent := p.seg("AI Home Accounts · 列表模式", p.fgPrefix([3]int{110, 225, 255}, 51, 36), true)
	head := p.seg("Usage:", lsFgHeading(p), true)
	behavior := p.seg("Behavior:", lsFgHeading(p), true)
	examples := p.seg("Examples:", lsFgHeading(p), true)
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, accent)
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, head)
	_, _ = fmt.Fprintf(output, "  %s\n", target)
	_, _ = fmt.Fprintf(output, "  %s <id>\n", target)
	_, _ = fmt.Fprintln(output, "  aih ls --scope <provider...>")
	_, _ = fmt.Fprintln(output, "  aih ls --json")
	_, _ = fmt.Fprintln(output, "  aih <name|glob> ls [id]")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, behavior)
	_, _ = fmt.Fprintln(output, "  - TTY 下显示自适应底色圆角面板；首帧只清一次屏，之后逐行增量重绘。")
	_, _ = fmt.Fprintln(output, "  - 首帧只读账号索引；凭据/额度/运行态在后台异步补算，不阻塞首屏。")
	_, _ = fmt.Fprintln(output, "  - / 筛选：输入即窄化（支持粘贴），Enter 保留，Esc 清空；无筛选时 Esc/q 退出。")
	_, _ = fmt.Fprintln(output, "  - ↑/↓ 逐行滚动，PgUp/PgDn 翻页，Home/End 到顶/到底；r 立即刷新；? 打开键位速查。")
	_, _ = fmt.Fprintln(output, "  - 状态/套餐/身份徽章按全局节拍一次只轮换一行；仅请求中的账号显示 Braille 转圈。")
	_, _ = fmt.Fprintln(output, "  - 非 TTY（管道/重定向）输出纯文本快照；Ctrl+C 退出返回 130。")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, examples)
	_, _ = fmt.Fprintln(output, "  aih ls")
	_, _ = fmt.Fprintln(output, "  aih codex ls")
	_, _ = fmt.Fprintln(output, "  aih codex ls 41")
	_, _ = fmt.Fprintln(output, "  aih ls --scope codebuddy workbuddy")
	_, _ = fmt.Fprintln(output, "  aih buddy ls")
	_, _ = fmt.Fprintln(output, "  aih '*buddy*' ls")
	_ = palette
}
