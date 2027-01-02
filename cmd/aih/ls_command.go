package main

import (
	"context"
	"fmt"
	"io"
	"os"
	"strings"
	"time"
)

func runLSList(ctx context.Context, runtime commandRuntime, options lsOptions) error {
	if options.SelectServer {
		if options.JSON || !isInteractiveLS(runtime) {
			return fmt.Errorf("--server 未指定名称；交互选择需要终端且不能使用 --json，请用 aih server ls --json 查看名称后指定 --server <name|id>")
		}
		home, err := resolveAIHomeDir(runtime)
		if err != nil {
			return err
		}
		return runServerBrowser(ctx, home, runtime, options)
	}
	return runLSListOnTerminal(ctx, runtime, options, nil)
}

func runLSListOnTerminal(ctx context.Context, runtime commandRuntime, options lsOptions, terminal *terminalSession) error {
	returnToServers := terminal != nil
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	source, err := newLSListSource(ctx, runtime, options)
	if err != nil {
		return err
	}
	aiHomeDir := source.home
	if source.origin != nil {
		aiHomeDir = "" // Never read local request activity for a remote Server.
	}
	palette := paletteFor(runtime.stdout)
	load := func() (*lsData, error) {
		return source.load(ctx, true)
	}
	if options.JSON {
		data, loadErr := load()
		if loadErr != nil {
			return loadErr
		}
		return writeLSJSON(runtime.stdout, data)
	}
	if isInteractiveLS(runtime) {
		if terminal == nil {
			terminal, err = openTerminalSession(runtime)
			if err == nil && terminal != nil {
				defer terminal.close()
			}
		}
		if terminal != nil {
			label := "本机 · 只读"
			if source.origin != nil {
				label = "Server · " + source.origin.Name + " · 只读"
			}
			basic, basicErr := loadLSInitial(ctx, runtime, terminal, label, returnToServers, func(ctx context.Context) (*lsData, error) {
				basic, basicErr := source.load(ctx, false)
				if basicErr != nil && source.origin == nil {
					// Preserve the local detailed-read recovery path. A remote
					// failure must never fall back to local accounts.
					return source.load(ctx, true)
				}
				return basic, basicErr
			})
			if basicErr != nil {
				return basicErr
			}
			if basic == nil {
				return nil
			}
			if handled, animErr := runLSAnimated(ctx, runtime, basic, load, aiHomeDir, palette, terminal, returnToServers); handled {
				if jumpReq, jumped := ofExtractNavJump(animErr); jumped {
					if returnToServers {
						return ofNavJumpError{Req: jumpReq}
					}
					ofPrepareNavTransition(runtime.stdout, jumpReq)
					terminal.close()
					return runOFNavLoop(ctx, runtime, jumpReq)
				}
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
	return terminalInteractive(runtime.stdin, runtime.stdout)
}

func writeLSStatic(output io.Writer, data *lsData, palette terminalPalette) {
	now := time.Now()
	if data.Source != nil {
		_, _ = fmt.Fprintln(output, "Server · "+data.Source.Name+" · 只读")
	}
	for _, warning := range data.Warnings {
		_, _ = fmt.Fprintln(output, "  "+lsCleanLine(warning))
	}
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
			{Key: target + " --server", Value: h.p.dim("交互选择本机 / Server，保留账号筛选")},
			{Key: target + " --server <name|id>", Value: h.p.dim("只读查看远端；不切换默认 Server")},
			{Key: "aih <name|glob> ls", Value: h.p.dim("通配符快速匹配 Provider")},
		})
		h.Section("交互与行为", "BEHAVIOR")
		behaviors := []string{
			"aih server ls 与无值 --server 共用选择页，Enter / 点击查看，q / Esc 返回；不改默认连接。",
			"默认读取本机；--server 按名称 / ID / 唯一子串选择，active 使用当前已选 Server。",
			"远端直接读取公开额度快照，后台补运行态；失败不回退本机，r 只重读缓存，不打上游。",
			"按 Provider 分卡片：状态点、#id、身份、套餐与 5 小时 / 周期两条细线额度条，紧张账号卡片转暖色。",
			"管道 / TERM=dumb 输出纯文本；NO_COLOR 保留无色交互；Ctrl+C 返回 130。",
		}
		h.Block(func(view *cliHUD) {
			for _, item := range behaviors {
				wrapped := ofWrap(item, maxInt(16, view.inner-2))
				for i, line := range wrapped {
					prefix := "  "
					if i == 0 {
						prefix = "· "
					}
					view.Row(view.p.dim(prefix + line))
				}
			}
		})
		h.Section("示例", "EXAMPLES")
		h.KVGrid([]cliKV{
			{Key: "aih ls", Value: h.p.dim("全部账号总览")},
			{Key: "aih ls --server windows", Value: h.p.dim("Windows 远端账号池（名称唯一匹配）")},
			{Key: "aih codex ls --server windows", Value: h.p.dim("只看远端 Codex")},
			{Key: "aih codex ls", Value: h.p.dim("仅 Codex 账号")},
			{Key: "aih codex ls 41", Value: h.p.dim("Codex #41 详情")},
			{Key: "aih '*buddy*' ls", Value: h.p.dim("通配符分组筛选")},
		})
		h.KeycapFooter([][2]string{
			{"Tab", "切换状态"}, {"鼠标", "点击导航 / 滚轮"}, {"←→", "翻页"}, {"/", "实时筛选"},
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
	_, _ = fmt.Fprintln(output, "  aih ls --server  # 交互选择 Server，q / Esc 返回选择页")
	_, _ = fmt.Fprintln(output, "  aih ls --server <name|id|active> [--scope <provider...>] [--json]")
	_, _ = fmt.Fprintln(output, "  aih <name|glob> ls [id]")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, behavior)
	_, _ = fmt.Fprintln(output, "  - TTY 下显示自适应底色圆角面板；首帧只清一次屏，之后逐行增量重绘。")
	_, _ = fmt.Fprintln(output, "  - 默认读取本机；--server 按完整名称 / ID / 唯一子串选择远端，active 使用当前已选 Server。")
	_, _ = fmt.Fprintln(output, "  - 远端只读公开账号与额度快照，后台补运行态；不会切换默认 Server、导出凭据或回退本机。")
	_, _ = fmt.Fprintln(output, "  - 远端每 10 秒重读；r 立即重读 Server 缓存，不请求上游额度；失败明确标注保留的旧快照。")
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
	_, _ = fmt.Fprintln(output, "  aih ls --server windows")
	_, _ = fmt.Fprintln(output, "  aih codex ls --server windows")
	_, _ = fmt.Fprintln(output, "  aih ls codex 1 --server windows --json")
	_, _ = fmt.Fprintln(output, "  aih buddy ls")
	_, _ = fmt.Fprintln(output, "  aih '*buddy*' ls")
	_ = palette
}
