package main

import (
	"context"
	"errors"
	"os/exec"
	"strings"
	"time"
)

// Only explicit, caller-selected public text reaches this boundary. No shell,
// OSC52, auto-paste or remote clipboard API is used. The caller owns async UI.
func copyTerminalText(ctx context.Context, value string) error {
	if value == "" || len(value) > 64*1024 {
		return errors.New("没有可复制的文本，或文本超过复制上限")
	}
	ctx, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	for _, args := range [][]string{{"pbcopy"}, {"wl-copy"}, {"xclip", "-selection", "clipboard"}, {"clip.exe"}} {
		path, err := exec.LookPath(args[0])
		if err != nil {
			continue
		}
		command := exec.CommandContext(ctx, path, args[1:]...)
		command.Stdin = strings.NewReader(value)
		if command.Run() == nil {
			return nil
		}
		if ctx.Err() != nil {
			return errors.New("复制超时；可使用终端文本选择")
		}
	}
	return errors.New("没有可用的系统剪贴板命令；可使用终端文本选择")
}
