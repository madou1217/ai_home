package main

import (
	"context"
	"os/exec"
	"strings"
	"time"
)

// Copy is an explicit user action. Only the registry's fixed command path is
// copied, never query text, secrets, suggested arguments or shell syntax.
func copyNavigatorCommand(ctx context.Context, entry *navigatorEntry) string {
	if entry == nil {
		return "没有选中的命令"
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	value := "aih " + entry.key
	for _, args := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"clip.exe"}} {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		command := exec.CommandContext(ctx, path, args[1:]...)
		command.Stdin = strings.NewReader(value)
		if command.Run() == nil {
			return "已复制  " + value
		}
		if ctx.Err() != nil {
			return "复制超时；可在命令详情中使用终端文本选择"
		}
	}
	return "没有可用的系统剪贴板命令；可在详情中使用终端文本选择"
}
