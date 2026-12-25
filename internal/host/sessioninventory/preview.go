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
	"github.com/madou1217/ai_home/internal/runtime/sessionprotocol"
)

// globalSessionJSONRow 在 aih ss 行上附加卡片实时预览与原生协议能力。
type globalSessionJSONRow struct {
	persistent.SessionRow
	TerminalSessionKey string                          `json:"TerminalSessionKey,omitempty"`
	Protocol           *sessionprotocol.CapabilityView `json:"Protocol,omitempty"`
	Preview            []sessionPreviewEntry           `json:"Preview,omitempty"`
	PreviewSource      string                          `json:"PreviewSource,omitempty"`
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

func (r *Reader) WriteWindowsJSON(ctx context.Context, output io.Writer, rows []persistent.SessionRow, protocol *sessionprotocol.Service) error {
	items := r.cards(ctx, rows, true)
	if protocol != nil {
		annotations := protocol.AnnotateLiveRows(ctx, rows)
		seenNative := make(map[string]bool, len(items))
		for index := range items {
			if capView, ok := annotations[items[index].TerminalSessionKey]; ok {
				items[index].Protocol = capView
			}
			if items[index].NativeID != "" {
				seenNative[strings.ToLower(items[index].Provider)+":"+items[index].NativeID] = true
			}
		}
		for _, extra := range protocol.ListExtraLiveSessions(ctx) {
			if extra.NativeID != "" && seenNative[strings.ToLower(extra.Provider)+":"+extra.NativeID] {
				continue
			}
			protoCopy := extra.Protocol
			items = append(items, globalSessionJSONRow{
				SessionRow: persistent.SessionRow{
					Origin:           extra.Protocol.Protocol,
					Provider:         extra.Provider,
					Name:             extra.TargetKey,
					Label:            extra.Title,
					Title:            extra.Title,
					NativeID:         extra.NativeID,
					NativeOnly:       true,
					Path:             extra.Path,
					TurnState:        extra.TurnState,
					Live:             true,
					LastActivityAtMS: extra.UpdatedAt,
					LastActiveAtMS:   extra.UpdatedAt,
				},
				Protocol: &protoCopy,
			})
		}
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	encoder := json.NewEncoder(output)
	encoder.SetEscapeHTML(false)
	return encoder.Encode(map[string]any{"ok": true, "sessions": items})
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
