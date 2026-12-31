package main

// `aih md`：用 AIH Markdown 打开本地 Markdown 文档。
//
// 命令只做三件事：校验路径、定位桌面应用、把文件交给它。文档的渲染、
// 默认预览模式与代码高亮都在桌面端完成；CLI 不复制一套预览实现。
// 应用定位顺序：显式 AIH_MARKDOWN_APP → 系统安装位置 → 仓库开发构建。
// 都找不到时 macOS 回落到 LaunchServices 的 bundle id。

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	goruntime "runtime"
	"strings"
)

const markdownBundleID = "com.aihome.markdown"

var markdownExtensions = map[string]struct{}{
	".md": {}, ".markdown": {}, ".mdown": {}, ".mkd": {},
}

// isMarkdownDocumentArgument 识别 `aih 文档.md` 这种把路径当命令的简写。
func isMarkdownDocumentArgument(token string) bool {
	_, allowed := markdownExtensions[strings.ToLower(filepath.Ext(strings.TrimSpace(token)))]
	return allowed
}

// runMarkdown 解析参数并把文档交给 AIH Markdown；没有参数时打开空白窗口。
func runMarkdown(ctx context.Context, args []string, runtime commandRuntime) error {
	files := make([]string, 0, len(args))
	pathsOnly := false
	for _, arg := range args {
		switch {
		case pathsOnly:
			files = append(files, arg)
		case arg == "--":
			pathsOnly = true
		case arg == "-h" || arg == "--help" || arg == "help":
			writeMarkdownUsage(runtime.stdout)
			return nil
		case strings.HasPrefix(arg, "-"):
			return fmt.Errorf("未知参数：%s", arg)
		default:
			files = append(files, arg)
		}
	}
	home, err := runtime.userHomeDir()
	if err != nil {
		home = ""
	}
	resolved := make([]string, 0, len(files))
	for _, file := range files {
		path, err := resolveMarkdownFile(file, home)
		if err != nil {
			return err
		}
		resolved = append(resolved, path)
	}
	return launchMarkdownApp(ctx, resolved, home)
}

func writeMarkdownUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "用法：")
	_, _ = fmt.Fprintln(output, "  aih md [<文档.md> ...]")
	_, _ = fmt.Fprintln(output, "  aih markdown [<文档.md> ...]")
	_, _ = fmt.Fprintln(output, "  aih <文档.md> [<文档.md> ...]")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "说明：")
	_, _ = fmt.Fprintln(output, "  用 AIH Markdown 打开文档，默认进入预览模式；不带参数时打开空白窗口。")
	_, _ = fmt.Fprintln(output, "  文档路径可以直接当命令使用（aih 文档.md），也可以加 md / markdown 前缀。")
	_, _ = fmt.Fprintln(output, "  支持 .md、.markdown、.mdown、.mkd；可一次传入多个文件。")
	_, _ = fmt.Fprintln(output, "  应用路径可用 AIH_MARKDOWN_APP 显式指定。")
}

// resolveMarkdownFile 展开 ~、转绝对路径并校验扩展名与文件类型。
func resolveMarkdownFile(raw string, home string) (string, error) {
	text := strings.TrimSpace(raw)
	if text == "" {
		return "", errors.New("文档路径不能为空")
	}
	if text == "~" && home != "" {
		text = home
	} else if home != "" && (strings.HasPrefix(text, "~/") || strings.HasPrefix(text, `~\`)) {
		text = filepath.Join(home, text[2:])
	}
	absolute, err := filepath.Abs(text)
	if err != nil {
		return "", fmt.Errorf("无法解析文档路径 %s：%w", raw, err)
	}
	info, err := os.Stat(absolute)
	if err != nil {
		if os.IsNotExist(err) {
			return "", fmt.Errorf("文档不存在：%s", absolute)
		}
		return "", fmt.Errorf("无法读取文档 %s：%w", absolute, err)
	}
	if !info.Mode().IsRegular() {
		return "", fmt.Errorf("不是普通文件：%s", absolute)
	}
	if _, allowed := markdownExtensions[strings.ToLower(filepath.Ext(absolute))]; !allowed {
		return "", fmt.Errorf("不支持的文档类型 %s；支持 .md、.markdown、.mdown、.mkd", filepath.Ext(absolute))
	}
	return absolute, nil
}

// launchMarkdownApp 按平台把文档交给桌面应用。
func launchMarkdownApp(ctx context.Context, files []string, home string) error {
	executable, err := os.Executable()
	if err != nil {
		executable = ""
	}
	exeDir := ""
	if executable != "" {
		exeDir = filepath.Dir(executable)
	}
	switch goruntime.GOOS {
	case "darwin":
		return launchMarkdownDarwin(ctx, files, home, exeDir)
	case "windows":
		return launchMarkdownWindows(files, home, exeDir)
	default:
		return launchMarkdownUnix(files, home)
	}
}

func launchMarkdownDarwin(ctx context.Context, files []string, home string, exeDir string) error {
	app := firstMarkdownApp([]string{
		os.Getenv("AIH_MARKDOWN_APP"),
		"/Applications/AIH Markdown.app",
		filepath.Join(home, "Applications", "AIH Markdown.app"),
		filepath.Join(exeDir, "..", "..", "..", "markdown-desktop", "src-tauri", "target", "release", "bundle", "macos", "AIH Markdown.app"),
	})
	args := []string{}
	if app != "" {
		args = append(args, "-a", app)
	} else {
		// LaunchServices 按 bundle id 解析已登记的副本。
		args = append(args, "-b", markdownBundleID)
	}
	args = append(args, files...)
	command := exec.CommandContext(ctx, "open", args...)
	output, err := command.CombinedOutput()
	if err != nil {
		message := strings.TrimSpace(string(output))
		if message != "" {
			return fmt.Errorf("打开 AIH Markdown 失败：%s", message)
		}
		return fmt.Errorf("未找到 AIH Markdown 应用；请先安装，或用 AIH_MARKDOWN_APP 指定 .app 路径")
	}
	return nil
}

func launchMarkdownWindows(files []string, home string, exeDir string) error {
	local := os.Getenv("LOCALAPPDATA")
	programFiles := os.Getenv("ProgramFiles")
	binary := firstMarkdownBinary([]string{
		os.Getenv("AIH_MARKDOWN_APP"),
		filepath.Join(exeDir, "aih-markdown.exe"),
		filepath.Join(local, "Programs", "AIH Markdown", "AIH Markdown.exe"),
		filepath.Join(programFiles, "AIH Markdown", "AIH Markdown.exe"),
	})
	if binary == "" {
		if found, err := exec.LookPath("aih-markdown.exe"); err == nil {
			binary = found
		}
	}
	if binary == "" {
		return errors.New("未找到 AIH Markdown；请先安装，或用 AIH_MARKDOWN_APP 指定可执行文件路径")
	}
	command := exec.Command(binary, files...)
	if err := command.Start(); err != nil {
		return fmt.Errorf("打开 AIH Markdown 失败：%w", err)
	}
	return command.Process.Release()
}

func launchMarkdownUnix(files []string, home string) error {
	binary := firstMarkdownBinary([]string{
		os.Getenv("AIH_MARKDOWN_APP"),
		filepath.Join(home, ".local", "bin", "aih-markdown"),
		"/usr/bin/aih-markdown",
		"/usr/local/bin/aih-markdown",
		"/opt/AIH Markdown/aih-markdown",
	})
	if binary == "" {
		if found, err := exec.LookPath("aih-markdown"); err == nil {
			binary = found
		}
	}
	if binary == "" {
		return errors.New("未找到 AIH Markdown；请先安装，或用 AIH_MARKDOWN_APP 指定可执行文件路径")
	}
	command := exec.Command(binary, files...)
	if err := command.Start(); err != nil {
		return fmt.Errorf("打开 AIH Markdown 失败：%w", err)
	}
	return command.Process.Release()
}

func firstMarkdownApp(candidates []string) string {
	for _, candidate := range candidates {
		path := strings.TrimSpace(candidate)
		if path == "" {
			continue
		}
		if info, err := os.Stat(path); err == nil && info.IsDir() {
			return path
		}
	}
	return ""
}

func firstMarkdownBinary(candidates []string) string {
	for _, candidate := range candidates {
		path := strings.TrimSpace(candidate)
		if path == "" {
			continue
		}
		info, err := os.Stat(path)
		if err == nil && info.Mode().IsRegular() {
			return path
		}
	}
	return ""
}
