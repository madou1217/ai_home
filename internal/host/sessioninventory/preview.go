package sessioninventory

import (
	"context"
	"encoding/json"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/persistent"
)

// globalSessionJSONRow 在 aih ss 行上附加卡片实时预览。匿名嵌入保证原有
// JSON 字段完全不变，只在 --preview 时多出 Preview/PreviewSource。
type globalSessionJSONRow struct {
	persistent.SessionRow
	TerminalSessionKey string                `json:"TerminalSessionKey,omitempty"`
	Preview            []sessionPreviewEntry `json:"Preview,omitempty"`
	PreviewSource      string                `json:"PreviewSource,omitempty"`
}

const (
	sessionPreviewEntries = 10
	screenPreviewLines    = 12
	tmuxCaptureTimeout    = 1500 * time.Millisecond
)

// WriteJSON preserves the CLI contract, including [] instead of null when empty.
func (r *Reader) WriteJSON(ctx context.Context, output io.Writer, rows []persistent.SessionRow, withPreview bool) error {
	items := r.cards(ctx, rows, withPreview)
	if err := ctx.Err(); err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(map[string]any{"ok": true, "sessions": items})
}

func (r *Reader) cards(
	ctx context.Context,
	rows []persistent.SessionRow,
	withPreview bool,
) []globalSessionJSONRow {
	result := make([]globalSessionJSONRow, len(rows))
	if !withPreview {
		for index, row := range rows {
			result[index].SessionRow = row
		}
		return result
	}

	options := r.options()
	tmux := findTmuxCommand()
	forRows(ctx, len(rows), func(index int) {
		row := rows[index]
		item := globalSessionJSONRow{SessionRow: row, TerminalSessionKey: persistent.NativeSessionKey(row)}
		// tmux 行展示真实终端画面；原生 CLI（Warp 等持有 PTY）无法读取屏幕，
		// 退化为实时 transcript 内容，避免伪造画面。
		if row.Pane != nil {
			// Revalidate even a cached directory entry. If the pane closed or was
			// replaced, omit its entire card, including its transcript and actions.
			if item.TerminalSessionKey == "" {
				return
			}
			probe, cancel := context.WithTimeout(ctx, tmuxCaptureTimeout)
			screen, verified := row.Pane.Capture(probe)
			cancel()
			if !verified {
				return
			}
			item.Preview = screenEntries(screen, screenPreviewLines)
			item.PreviewSource = "tmux"
		} else if socket := strings.TrimSpace(row.Socket); socket != "" && !row.PaneDead {
			if entries := captureTmuxPreview(ctx, tmux, socket, row.Name, screenPreviewLines); len(entries) > 0 {
				item.Preview = entries
				item.PreviewSource = "tmux"
			}
		}
		if row.Pane == nil && strings.TrimSpace(row.NativeID) != "" {
			entries := r.transcripts.transcriptEntriesForSession(ctx, options, row.Provider, row.NativeID)
			applyLatestMessage(&item.SessionRow, entries)
			if len(item.Preview) == 0 && len(entries) > 0 {
				item.Preview = entries[max(0, len(entries)-sessionPreviewEntries):]
				item.PreviewSource = "transcript"
			}
		}
		result[index] = item
	})
	return slices.DeleteFunc(result, func(item globalSessionJSONRow) bool {
		return item.Name == "" && item.Provider == ""
	})
}

func captureTmuxPreview(
	ctx context.Context,
	tmux, socket, name string,
	maxLines int,
) []sessionPreviewEntry {
	if tmux == "" || socket == "" || name == "" || maxLines <= 0 {
		return nil
	}
	probeCtx, cancel := context.WithTimeout(ctx, tmuxCaptureTimeout)
	defer cancel()
	output, err := exec.CommandContext(probeCtx, tmux, "-u", "-L", socket, "capture-pane", "-p", "-t", name).Output()
	if err != nil {
		return nil
	}
	return screenEntries(string(output), maxLines)
}

func screenEntries(screen string, maxLines int) []sessionPreviewEntry {
	raw := strings.Split(strings.ReplaceAll(screen, "\r", ""), "\n")
	for len(raw) > 0 && strings.TrimSpace(raw[len(raw)-1]) == "" {
		raw = raw[:len(raw)-1]
	}
	start := len(raw) - maxLines
	if start < 0 {
		start = 0
	}
	entries := make([]sessionPreviewEntry, 0, len(raw)-start)
	for _, line := range raw[start:] {
		line = strings.TrimRight(line, " \t")
		if strings.TrimSpace(line) == "" {
			continue
		}
		entries = append(entries, sessionPreviewEntry{
			Kind: "screen",
			Role: "终端",
			Text: compactScreenLine(line),
		})
	}
	return entries
}

func compactScreenLine(value string) string {
	runes := []rune(value)
	if len(runes) > previewTextLimit*2 {
		return string(runes[:previewTextLimit*2]) + "…"
	}
	return value
}

func findTmuxCommand() string {
	if path, err := exec.LookPath("tmux"); err == nil {
		return path
	}
	for _, candidate := range []string{
		"/opt/homebrew/bin/tmux",
		"/usr/local/bin/tmux",
		"/usr/bin/tmux",
	} {
		if info, err := os.Stat(candidate); err == nil && info.Mode().IsRegular() {
			if absolute, absErr := filepath.Abs(candidate); absErr == nil {
				return absolute
			}
			return candidate
		}
	}
	return ""
}
