package main

import (
	"strings"

	"github.com/madou1217/ai_home/internal/host/sessioninventory"
	"github.com/madou1217/ai_home/internal/runtime/persistent"
	"github.com/madou1217/ai_home/internal/sessionscan/sessionread"
)

func normalizeSessionProjectPath(value string) string {
	return sessioninventory.NormalizeProjectPath(value)
}
func sessionUpdatedMillis(session sessionread.Session) int64 {
	return sessioninventory.UpdatedMillis(session)
}
func usableSessionTitle(value string) string { return sessioninventory.UsableTitle(value) }
func shortSessionID(id string) string        { return sessioninventory.ShortID(id) }
func filterExternalSessionRows(rows []persistent.SessionRow) []persistent.SessionRow {
	return sessioninventory.FilterExternal(rows)
}

// mainSessionRows 用于非交互列表：subagent 默认折叠，不单独占一行。
// 交互 picker 仍保留它们，只是默认不进入 visibleRows。
// foldedSessionTitle 给有 subagent 的主行加折叠标记，非交互列表也能看出
// 这一行下面还有隐藏会话；没有子会话时保持原标题。
func foldedSessionTitle(rows []persistent.SessionRow, row persistent.SessionRow) string {
	for _, candidate := range rows {
		if candidate.Subagent && strings.TrimSpace(candidate.ParentID) == strings.TrimSpace(row.NativeID) {
			return "▸ " + globalSessionTitle(row)
		}
	}
	return globalSessionTitle(row)
}

func mainSessionRows(rows []persistent.SessionRow) []persistent.SessionRow {
	selected := make([]persistent.SessionRow, 0, len(rows))
	for _, row := range rows {
		if row.Subagent || row.Origin == persistent.SessionOriginExternalCodex {
			continue
		}
		selected = append(selected, row)
	}
	return selected
}

func sessionOriginLabel(row persistent.SessionRow) string {
	switch row.Origin {
	case persistent.SessionOriginTmux:
		return "tmux"
	case persistent.SessionOriginAIHNative:
		return "aih-native"
	case persistent.SessionOriginAIHEnded:
		return "aih-ended"
	case persistent.SessionOriginExternalCodex:
		return "external-codex"
	}
	if strings.TrimSpace(row.Socket) != "" {
		return "tmux"
	}
	if row.NativeOnly {
		return "aih-native"
	}
	return "-"
}
