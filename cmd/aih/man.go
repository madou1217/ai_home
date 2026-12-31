package main

import (
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/completion"
	"github.com/madou1217/ai_home/internal/runtime/manual"
)

const manUsage = `用法: aih man [aih|<命令>] [--out <file>] [--no-open] [--json]

  aih man                 生成命令手册并在默认浏览器打开，同时更新 man aih
  aih man aih             同上（兼容 man aih 的习惯写法）
  aih man --out <file>    只写文件，不打开
  aih man --no-open       不打开浏览器，打印路径
  aih man --json          只输出命令条目 JSON（供脚本消费）

页面数据来自 TAB 补全使用的同一棵命令树；模板由 AWS Server 的
agy/gemini-4-neon-xhigh 生成，离线可用，不请求任何外部资源。
`

// runMan 处理 `aih man`：渲染离线命令手册并自动打开。
func runMan(arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "man" {
		return false, nil
	}
	flags := flag.NewFlagSet("man", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(io.Discard)
	out := flags.String("out", "", "输出文件路径")
	noOpen := flags.Bool("no-open", false, "不打开浏览器")
	jsonOutput := flags.Bool("json", false, "输出条目 JSON")
	model := flags.String("model", "agy/gemini-4-neon-xhigh", "页脚展示的生成模型")
	server := flags.String("server", "aws", "页脚展示的生成服务")
	if err := flags.Parse(arguments[1:]); err != nil {
		helpOut, helpDone := ofHelpOutput(runtime.stdout)
		_, _ = fmt.Fprint(helpOut, manUsage)
		helpDone()
		return true, nil
	}
	for _, arg := range flags.Args() {
		if arg == "help" || arg == "--help" || arg == "-h" {
			helpOut, helpDone := ofHelpOutput(runtime.stdout)
			_, _ = fmt.Fprint(helpOut, manUsage)
			helpDone()
			return true, nil
		}
	}
	entries := completion.DocumentationEntries()
	if *jsonOutput {
		encoded, err := json.MarshalIndent(entries, "", "  ")
		if err != nil {
			return true, err
		}
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
		return true, nil
	}
	home, err := resolveAIHomeDir(runtime)
	if err != nil {
		return true, err
	}
	explicitOut := strings.TrimSpace(*out) != ""
	path := strings.TrimSpace(*out)
	if path == "" {
		path = filepath.Join(home, "man", "aih.html")
	}
	notes := completion.DocumentationGroupNotes()
	meta := manual.Meta{Model: *model, Server: *server, GeneratedAt: time.Now().Format("2006-01-02 15:04")}
	if err := manual.Write(entries, notes, meta, path); err != nil {
		return true, fmt.Errorf("生成命令手册失败: %w", err)
	}
	manPath := ""
	if !explicitOut {
		manPath, err = installUserManPage(runtime, entries, notes, meta, "")
		if err != nil {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] man 手册页生成失败（%v），可运行 aih install 重试\n", err)
		}
	}
	if !*noOpen {
		if err := manual.Open(path); err != nil {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] 无法自动打开浏览器（%v），请手动打开: %s\n", err, path)
		}
	}
	_, _ = fmt.Fprintf(runtime.stdout, "命令手册已生成：%s（%d 条）\n", path, len(entries))
	if manPath != "" {
		_, _ = fmt.Fprintln(runtime.stdout, "终端手册已更新：man aih")
	}
	return true, nil
}

// installUserManPage 把同一份命令树渲染成 roff 手册页，安装到 man(1) 默认可发现的
// 用户级目录（<binDir>/../share/man/man1/aih.1）。binDir 为空时按
// ~/.local/bin（发行包默认安装位置）推断；AIH_HOST_HOME 优先于 HOME。
func installUserManPage(runtime commandRuntime, entries []completion.DocEntry, notes map[string]string, meta manual.Meta, binDir string) (string, error) {
	binDir = strings.TrimSpace(binDir)
	if binDir == "" {
		hostHome := ""
		if value, found := runtime.lookupEnv("AIH_HOST_HOME"); found {
			hostHome = strings.TrimSpace(value)
		}
		if hostHome == "" {
			if resolved, err := runtime.userHomeDir(); err == nil {
				hostHome = strings.TrimSpace(resolved)
			}
		}
		if hostHome == "" {
			return "", nil
		}
		binDir = filepath.Join(hostHome, ".local", "bin")
	}
	manPath, ok := manual.ManInstallPath(binDir)
	if !ok {
		return "", nil
	}
	if err := manual.WriteMan(entries, notes, meta, manPath); err != nil {
		return "", err
	}
	return manPath, nil
}
