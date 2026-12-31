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
	if h, ok := newCLIHUD(commandRuntime{stdin: os.Stdin, stdout: output}, "AI HOME · aih ls", "ACCOUNT POOL HUD"); ok {
		h.Section("用法", "USAGE")
		h.KVGrid([]cliKV{
			{Key: target, Value: h.p.dim("打开自适应账号池 HUD")},
			{Key: target + " <id>", Value: h.p.dim("查看指定账号详情")},
			{Key: "aih ls --scope <p...>", Value: h.p.dim("按 Provider 筛选作用域")},
			{Key: "aih ls --json", Value: h.p.dim("导出稳定 JSON 快照")},
			{Key: "aih <name|glob> ls", Value: h.p.dim("通配符快速匹配 Provider")},
		})
		h.Section("交互与行为", "BEHAVIOR")
		h.Row(h.p.dim("· 首帧只读本地账号索引；凭据镜像、额度与运行态在后台异步补算，不阻塞首屏。"))
		h.Row(h.p.dim("· 按 Provider 分卡片：状态点、#id、身份、套餐与 5 小时 / 周期两条细线额度条，紧张账号卡片转暖色。"))
		h.Row(h.p.dim("· 非 TTY 管道 / NO_COLOR=1 自动回退纯文本快照；Ctrl+C 退出返回 130。"))
		h.Section("示例", "EXAMPLES")
		h.KVGrid([]cliKV{
			{Key: "aih ls", Value: h.p.dim("全部账号总览")},
			{Key: "aih codex ls", Value: h.p.dim("仅 Codex 账号")},
			{Key: "aih codex ls 41", Value: h.p.dim("Codex #41 详情")},
			{Key: "aih '*buddy*' ls", Value: h.p.dim("通配符分组筛选")},
		})
		h.KeycapFooter([][2]string{
			{"/", "实时筛选"},
			{"↑↓", "滚动"},
			{"r", "刷新"},
			{"?", "快捷键速查"},
			{"q", "退出"},
		})
		h.WriteTo(output)
		return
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
