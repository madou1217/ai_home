package main

import (
	"fmt"
	"io"
)

func renderAGYSessionListHUD(runtime commandRuntime, sessions []agySessionView) bool {
	h, ok := newCLIHUD(runtime, "AGY 会话", fmt.Sprint(len(sessions)))
	if !ok {
		return false
	}
	h.Section("会话", "")
	if len(sessions) == 0 {
		h.Empty("暂无 AGY 会话；用 aih agy session open 开启")
	}
	for _, session := range sessions {
		h.Row(ofBold(h.p, session.Title))
		liveness := "离线"
		if session.Alive {
			liveness = "在线"
		}
		h.ReportText(fmt.Sprintf("%s · %s · %s · %s · %d 轮", session.ID, session.Status, liveness, session.Model, session.TurnCount))
		h.ReportText(session.RemoteRoot)
	}
	h.KeycapFooter([][2]string{{"aih agy session show <id>", "详情"}, {"aih agy session tail <id> --follow", "观察"}})
	h.WriteTo(runtime.stdout)
	return true
}

func renderAGYSessionHUD(runtime commandRuntime, title string, view agySessionView, notes []string) bool {
	pairs := []cliKV{{"会话", view.ID}, {"标题", view.Title}, {"状态", view.Status}, {"存活", fmt.Sprint(view.Alive)}, {"轮数", fmt.Sprint(view.TurnCount)}, {"模型", view.Model}, {"目录", view.RemoteRoot}, {"Conversation", view.ConversationID}}
	if view.LastError != "" {
		notes = append(notes, "最近错误："+view.LastError)
	}
	return renderOperationHUD(runtime, title, "AGY", pairs, notes)
}

// Streaming response text is never buffered or reformatted. Only event notices
// get a compact, palette-aware status line on terminals.
func renderAGYEventNotice(output io.Writer, event agySessionEvent) bool {
	if !terminalWriterIsTTY(output) {
		return false
	}
	p := staticCommandPalette(nil, output)
	if p.depth == depthNone {
		return false
	}
	label, detail, color := event.Kind, "", ofDim
	switch event.Kind {
	case "result":
		label, detail, color = "完成", fmt.Sprintf("第 %d 轮", event.TurnID), ofGood
	case "error":
		label, detail, color = "失败", event.Text, ofBad
	case "turn-start":
		label, detail, color = "开始", fmt.Sprintf("第 %d 轮", event.TurnID), ofPink
	case "process":
		detail = event.Status + " " + event.Tool
	default:
		return false
	}
	fmt.Fprintf(output, "\n  %s %s\n", ofPill(p, label, color), detail)
	return true
}
