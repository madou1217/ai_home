package main

import "context"

// Copy is an explicit user action. Only the registry's fixed command path is
// copied, never query text, secrets, suggested arguments or shell syntax.
func copyNavigatorCommand(ctx context.Context, entry *navigatorEntry) string {
	if entry == nil {
		return "没有选中的命令"
	}
	value := "aih " + entry.key
	if err := copyTerminalText(ctx, value); err != nil {
		return err.Error()
	}
	return "已复制  " + value
}
