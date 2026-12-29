package main

import (
	"context"
	"fmt"

	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// globalSessionStore 构造读取持久会话的存储（注册表 + tmux 实时探测）。
func globalSessionStore(runtime commandRuntime) (*persistent.TmuxSessionStore, error) {
	aiHomeDir, err := resolveAIHomeDir(runtime)
	if err != nil {
		return nil, err
	}
	return sessioninventory.NewStore(aiHomeDir)
}

func sessionReader(store *persistent.TmuxSessionStore, runtime commandRuntime) *sessioninventory.Reader {
	hostHome, _ := resolveCodexHostHome(runtime)
	return &sessioninventory.Reader{Store: store, HostHome: hostHome, OnBind: persistSessionBinding(store)}
}

// collectGlobalLabels 为行涉及到的 Provider 批量取账号显示名。
func collectGlobalLabels(
	ctx context.Context,
	rows []persistent.SessionRow,
	runtime commandRuntime,
) map[string]string {
	labels := make(map[string]string)
	seen := make(map[string]bool)
	for _, row := range rows {
		for _, provider := range []string{row.Provider, row.AccountProvider} {
			if provider == "" || seen[provider] {
				continue
			}
			seen[provider] = true
			for ref, label := range sessionAccountLabels(ctx, provider, runtime) {
				labels[ref] = label
			}
		}
	}
	return labels
}

// pickerStore 把 TmuxSessionStore 适配成选择器的读写端口。
type pickerStore struct {
	reader      *sessioninventory.Reader
	runtime     commandRuntime
	allProjects bool
}

// Rows 与 --list 走同一个采集入口，避免选择器和列表的标题/状态/去重
// 规则分叉（关闭会话后的刷新也必须得到同一份行集）。
func (source pickerStore) Rows(ctx context.Context) ([]persistent.SessionRow, error) {
	return listGlobalRows(ctx, source.runtime, source.reader, false, source.allProjects)
}

func (source pickerStore) Close(ctx context.Context, row persistent.SessionRow) error {
	if row.NativeOnly {
		return fmt.Errorf("原生会话不能从 aih ss 关闭；退出该 Provider 进程后再刷新")
	}
	return source.reader.Store.CloseSession(ctx, row)
}

func (source pickerStore) Dismiss(_ context.Context, row persistent.SessionRow) error {
	return sessioninventory.Dismiss(source.reader.Store.AIHomeDir, row.Provider, row.NativeID)
}

// runGlobalSessionPicker 实现 aih ss 的默认形态：TTY 下进入交互选择器，
// 非 TTY（管道/CI）直接打印按项目分组的列表，与 Node 行为一致。
func runGlobalSessionPicker(ctx context.Context, runtime commandRuntime, refresh bool, allProjects ...bool) error {
	store, err := globalSessionStore(runtime)
	if err != nil {
		return err
	}
	if !terminalWriterIsTTY(runtime.stdin) || !terminalWriterIsTTY(runtime.stdout) {
		// 管道/CI 仍输出完整结果。
		rows, err := collectGlobalRowsMode(ctx, runtime, refresh, allProjects...)
		if err != nil {
			return err
		}
		labels := collectGlobalLabels(ctx, rows, runtime)
		writeGlobalSessionGroups(runtime.stdout, rows, labels)
		return nil
	}
	// TTY 首帧先用 30 分钟缓存（或“正在加载”），完整采集在 picker
	// 起来后由 runSessionPicker 的后台刷新接管。
	var initialRows []persistent.SessionRow
	if !refresh {
		initialRows = cachedGlobalRows(store.AIHomeDir)
	}
	if len(initialRows) > 0 {
		visibleAll, _ := resolveSessionScope(initialRows, runtime, allProjectsRequested(allProjects...))
		initialRows, _ = scopeGlobalSessionRows(initialRows, visibleAll)
	}
	return runSessionPicker(ctx, runtime, pickerStore{
		reader:      sessionReader(store, runtime),
		runtime:     runtime,
		allProjects: len(allProjects) > 0 && allProjects[0],
	}, initialRows, map[string]string{})
}
