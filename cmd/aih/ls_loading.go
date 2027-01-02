package main

import "context"

// A nil result means the user returned before the first account snapshot.
func loadLSInitial(ctx context.Context, runtime commandRuntime, terminal *terminalSession, label string, back bool, load func(context.Context) (*lsData, error)) (*lsData, error) {
	data, _, err := loadTerminalRead(ctx, runtime, terminal, "账号", label, "正在读取账号快照…", back, load)
	return data, err
}
