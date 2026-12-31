package manual

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/completion"
)

// RenderMan 把同一棵命令树渲染为传统的 Unix man(1) roff 手册页。
// man aih 与 aih man（离线 Web 手册）使用完全相同的数据源，避免维护第二份清单。
func RenderMan(entries []completion.DocEntry, notes map[string]string, meta Meta) []byte {
	var builder strings.Builder
	writeManHeader(&builder, meta)
	writeManSynopsis(&builder)
	writeManDescription(&builder)
	writeManCommands(&builder, entries, notes)
	writeManFilesAndMeta(&builder, meta)
	return []byte(builder.String())
}

// WriteMan 渲染并写入 man 手册页（目录 0755、文件 0644）。
func WriteMan(entries []completion.DocEntry, notes map[string]string, meta Meta, path string) error {
	document := RenderMan(entries, notes, meta)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	return os.WriteFile(path, document, 0o644)
}

// ManInstallPath 返回与命令安装目录配套的用户级 man 页路径。
// 例如 ~/.local/bin -> ~/.local/share/man/man1/aih.1，/opt/homebrew/bin ->
// /opt/homebrew/share/man/man1/aih.1；这两个位置都由 PATH 自动进入 manpath。
func ManInstallPath(binDir string) (string, bool) {
	clean := filepath.Clean(strings.TrimSpace(binDir))
	if clean == "" || clean == "." || filepath.Base(clean) != "bin" {
		return "", false
	}
	return filepath.Join(filepath.Dir(clean), "share", "man", "man1", "aih.1"), true
}

func writeManHeader(builder *strings.Builder, meta Meta) {
	date := strings.TrimSpace(meta.GeneratedAt)
	if len(date) > 10 {
		date = date[:10]
	}
	if len(date) != 10 {
		date = time.Now().Format("2006-01-02")
	}
	source := strings.TrimSpace(meta.Version)
	if source == "" {
		source = "aih"
	}
	fmt.Fprintf(builder, ".TH AIH 1 %q %q %q\n", date, source, "User Commands")
	builder.WriteString(".SH NAME\n")
	builder.WriteString("aih \\- AI Home 多 Provider 账号、会话与网关命令行\n")
}

func writeManSynopsis(builder *strings.Builder) {
	builder.WriteString(".SH SYNOPSIS\n")
	builder.WriteString(".B aih\n")
	builder.WriteString(".RI [ command \" \" [ options ] ]\n")
	builder.WriteString(".br\n")
	builder.WriteString(".B aih man\n")
	builder.WriteString(".br\n")
	builder.WriteString(".B man aih\n")
	builder.WriteString(".br\n")
	builder.WriteString(".B aih\n")
	builder.WriteString(".RI < provider > \" \" [ options ]\n")
}

func writeManDescription(builder *strings.Builder) {
	builder.WriteString(".SH DESCRIPTION\n")
	builder.WriteString("\\fBaih\\fP 是 AI Home 的统一命令行入口，用于管理 Provider 账号、")
	builder.WriteString("会话、用量、代理、远程节点与本地服务。\n")
	builder.WriteString(".PP\n")
	builder.WriteString("本手册页由命令树在构建或安装时生成，与 TAB 补全、")
	builder.WriteString("\n.B aih help\n")
	builder.WriteString("以及离线 Web 手册使用同一份数据。\n")
	builder.WriteString(".PP\n")
	builder.WriteString("浏览器版的交互式离线手册可运行\n")
	builder.WriteString(".B aih man\n")
	builder.WriteString("打开；它提供搜索、分组阅读与一键复制示例。\n")
}

func writeManCommands(builder *strings.Builder, entries []completion.DocEntry, notes map[string]string) {
	builder.WriteString(".SH COMMANDS\n")
	if len(entries) == 0 {
		builder.WriteString(".PP\n暂无命令条目。\n")
		return
	}
	groups := make([]string, 0, 16)
	byGroup := make(map[string][]completion.DocEntry, 16)
	for _, entry := range entries {
		group := strings.TrimSpace(entry.Group)
		if group == "" {
			group = "其它命令"
		}
		if _, exists := byGroup[group]; !exists {
			groups = append(groups, group)
		}
		byGroup[group] = append(byGroup[group], entry)
	}
	for _, group := range groups {
		builder.WriteString(".SS ")
		builder.WriteString(roffHeading(group))
		builder.WriteString("\n")
		if note := strings.TrimSpace(notes[group]); note != "" {
			writeRoffText(builder, note)
			builder.WriteString("\n")
		}
		for _, entry := range byGroup[group] {
			writeManEntry(builder, entry)
		}
	}
}

func writeManEntry(builder *strings.Builder, entry completion.DocEntry) {
	builder.WriteString(".TP\n")
	builder.WriteString("\\fB")
	builder.WriteString(roffEscape(strings.TrimSpace(entry.Path)))
	builder.WriteString("\\fP\n")
	writeRoffText(builder, entry.Description)
	riffs := make([]string, 0, 5)
	if usage := strings.TrimSpace(entry.Usage); usage != "" {
		riffs = append(riffs, "用法："+usage)
	}
	if example := strings.TrimSpace(entry.Example); example != "" {
		riffs = append(riffs, "示例："+example)
	}
	if len(entry.Alias) > 0 {
		riffs = append(riffs, "别名："+strings.Join(entry.Alias, "、"))
	}
	if len(entry.Flags) > 0 {
		riffs = append(riffs, "选项："+strings.Join(entry.Flags, " "))
	}
	for _, detail := range entry.Detail {
		if detail = strings.TrimSpace(detail); detail != "" {
			riffs = append(riffs, detail)
		}
	}
	for _, line := range riffs {
		builder.WriteString("\n.br\n")
		writeRoffText(builder, line)
	}
	builder.WriteString("\n")
}

func writeManFilesAndMeta(builder *strings.Builder, meta Meta) {
	builder.WriteString(".SH ENVIRONMENT\n")
	builder.WriteString(".TP\n.B AIH_HOME_DIR\nAIH 数据目录，默认是宿主 HOME 下的 .ai_home。\n")
	builder.WriteString(".TP\n.B MANPATH\nman 手册搜索路径；安装器会把 aih.1 放到与 bin 目录配套的 share/man/man1。\n")
	builder.WriteString(".SH SEE ALSO\n")
	builder.WriteString(".B aih help\n")
	builder.WriteString(".br\n")
	builder.WriteString(".B aih man\n")
	builder.WriteString(".PP\n")
	if generated := strings.TrimSpace(meta.GeneratedAt); generated != "" {
		builder.WriteString("命令条目生成时间：")
		writeRoffText(builder, generated)
		builder.WriteString("\n")
	}
}

func roffHeading(value string) string {
	escaped := roffEscape(strings.TrimSpace(value))
	if strings.HasPrefix(escaped, ".") || strings.HasPrefix(escaped, "'") {
		escaped = "\\&" + escaped
	}
	return escaped
}

func roffEscape(value string) string {
	value = strings.ReplaceAll(value, "\\", "\\e")
	value = strings.ReplaceAll(value, "-", "\\-")
	return value
}

func writeRoffText(builder *strings.Builder, value string) {
	lines := strings.Split(strings.TrimSpace(value), "\n")
	for index, line := range lines {
		line = roffEscape(line)
		if strings.HasPrefix(line, ".") || strings.HasPrefix(line, "'") {
			line = "\\&" + line
		}
		if index > 0 {
			builder.WriteString("\n.br\n")
		}
		builder.WriteString(line)
	}
}
