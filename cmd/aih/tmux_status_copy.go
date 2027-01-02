package main

import (
	"context"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
)

// Internal helpers invoked by statusline mouse bindings:
//   - __tmux-status-select: selection lifecycle (select / highlight / clear)
//   - __tmux-status-copy:   copy the selected columns to the tmux buffer and
//     system clipboard, then briefly keep the selection highlighted.
const (
	tmuxStatusCopyCommand   = "__tmux-status-copy"
	tmuxStatusSelectCommand = "__tmux-status-select"
)

var (
	safeStatusSessionTargetPattern = regexp.MustCompile(`^[A-Za-z0-9._$-]{1,160}$`)
	safeStatusClientPattern        = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
)

type tmuxStatusSelection struct {
	Side   string
	StartX int
	EndX   int
	Token  string
}

func (s tmuxStatusSelection) encode() string {
	return s.Side + ":" + strconv.Itoa(s.StartX) + ":" + strconv.Itoa(s.EndX) + ":" + s.Token
}

func parseStatusSelection(raw string) (tmuxStatusSelection, bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 4 {
		return tmuxStatusSelection{}, false
	}
	side := parts[0]
	if side != "left" && side != "right" {
		return tmuxStatusSelection{}, false
	}
	start, errStart := strconv.Atoi(parts[1])
	end, errEnd := strconv.Atoi(parts[2])
	if errStart != nil || errEnd != nil || parts[3] == "" {
		return tmuxStatusSelection{}, false
	}
	return tmuxStatusSelection{Side: side, StartX: start, EndX: end, Token: parts[3]}, true
}

func newStatusSelectionToken(prefix string) string {
	return prefix + strconv.FormatInt(time.Now().UnixNano(), 36)
}

// selectionTokenAge extracts the creation time encoded in a selection token.
func selectionTokenAge(token string, now time.Time) (time.Duration, bool) {
	if len(token) < 2 {
		return 0, false
	}
	stamp, err := strconv.ParseInt(token[1:], 36, 64)
	if err != nil {
		return 0, false
	}
	return now.Sub(time.Unix(0, stamp)), true
}

type tmuxStatusRunner struct {
	tmuxPath string
	socket   string
}

func (r tmuxStatusRunner) run(args ...string) (string, bool) {
	ctx, cancel := context.WithTimeout(context.Background(), 900*time.Millisecond)
	defer cancel()
	full := append([]string{"-L", r.socket}, args...)
	out, err := exec.CommandContext(ctx, r.tmuxPath, full...).Output()
	if err != nil {
		return "", false
	}
	return strings.TrimRight(string(out), "\r\n"), true
}

func (r tmuxStatusRunner) option(session, name string) string {
	out, ok := r.run("show-options", "-t", session, "-qv", name)
	if !ok {
		return ""
	}
	return out
}

func (r tmuxStatusRunner) setOptions(session string, pairs ...string) bool {
	if len(pairs) < 2 || len(pairs)%2 != 0 {
		return false
	}
	args := make([]string, 0, len(pairs)*3)
	for i := 0; i < len(pairs); i += 2 {
		if i > 0 {
			args = append(args, ";")
		}
		args = append(args, "set-option", "-t", session, pairs[i], pairs[i+1])
	}
	_, ok := r.run(args...)
	return ok
}

// statusSelectionColumns maps absolute status-bar columns onto display columns
// of the side's plain text.
func statusSelectionColumns(side string, clientWidth, startX, endX, plainWidth int) (int, int) {
	offset := 0
	if side == "right" {
		offset = clientWidth - plainWidth
		if offset < 0 {
			offset = 0
		}
	}
	lo, hi := startX, endX
	if lo > hi {
		lo, hi = hi, lo
	}
	relLo, relHi := lo-offset, hi-offset+1
	if relLo < 0 {
		relLo = 0
	}
	if relHi > plainWidth {
		relHi = plainWidth
	}
	if relHi <= relLo {
		return 0, 0
	}
	return relLo, relHi
}

func highlightedStatusText(sel tmuxStatusSelection, clientWidth int, raw string) string {
	plainWidth := tmuxstatus.TextWidth(tmuxstatus.PlainText(raw))
	relLo, relHi := statusSelectionColumns(sel.Side, clientWidth, sel.StartX, sel.EndX, plainWidth)
	if relHi <= relLo {
		return raw
	}
	return tmuxstatus.HighlightColumns(raw, relLo, relHi)
}

func restoreStatusSelection(r tmuxStatusRunner, session string, sel tmuxStatusSelection) {
	args := make([]string, 0, 8)
	if raw := r.option(session, "@aih_status_"+sel.Side+"_raw"); raw != "" {
		args = append(args, "set-option", "-t", session, "status-"+sel.Side, raw, ";")
	}
	args = append(args, "set-option", "-t", session, "-u", "@aih_status_sel")
	_, _ = r.run(args...)
}

func restoreStatusSelectionIfToken(r tmuxStatusRunner, session, token string) {
	current, ok := parseStatusSelection(r.option(session, "@aih_status_sel"))
	if !ok || current.Token != token {
		return
	}
	restoreStatusSelection(r, session, current)
}

func clearStatusSelection(r tmuxStatusRunner, session string) {
	if sel, ok := parseStatusSelection(r.option(session, "@aih_status_sel")); ok {
		if strings.HasPrefix(sel.Token, "w") {
			// Whole-side flash is owned by the copy helper; a trailing mouse-up
			// from the same double-click must not cut it short.
			return
		}
		restoreStatusSelection(r, session, sel)
	}
}

const (
	statusClickOption     = "@aih_status_click"
	statusDoubleClickGap  = 450 * time.Millisecond
	statusDoubleClickCols = 1
)

// parseStatusClick decodes the last press recorded by the select action.
func parseStatusClick(raw string) (side string, x int, at time.Time, ok bool) {
	parts := strings.Split(strings.TrimSpace(raw), ":")
	if len(parts) != 3 || (parts[0] != "left" && parts[0] != "right") {
		return "", 0, time.Time{}, false
	}
	parsedX, errX := strconv.Atoi(parts[1])
	if errX != nil || len(parts[2]) < 2 {
		return "", 0, time.Time{}, false
	}
	stamp, errStamp := strconv.ParseInt(parts[2][1:], 36, 64)
	if errStamp != nil {
		return "", 0, time.Time{}, false
	}
	return parts[0], parsedX, time.Unix(0, stamp), true
}

// runTmuxStatusSelect handles selection start, drag highlight and cancel.
// Args: select|highlight socket session side clientWidth mouseX clientName
//
//	clear socket session
func runTmuxStatusSelect(args []string) int {
	if len(args) < 3 {
		return 0
	}
	action := strings.TrimSpace(args[0])
	socket := strings.TrimSpace(args[1])
	session := strings.TrimSpace(args[2])
	if !safeStatusPartPattern.MatchString(socket) || !safeStatusSessionTargetPattern.MatchString(session) {
		return 0
	}
	r := tmuxStatusRunner{tmuxPath: resolveStatusTmuxPath(), socket: socket}
	switch action {
	case "clear":
		if len(args) != 3 {
			return 0
		}
		clearStatusSelection(r, session)
		return 0
	case "select", "highlight":
		if len(args) != 7 {
			return 0
		}
		side := strings.TrimSpace(args[3])
		if side != "left" && side != "right" {
			return 0
		}
		clientWidth, errW := strconv.Atoi(strings.TrimSpace(args[4]))
		mouseX, errX := strconv.Atoi(strings.TrimSpace(args[5]))
		clientName := strings.TrimSpace(args[6])
		if errW != nil || errX != nil || clientWidth < 0 ||
			!safeStatusClientPattern.MatchString(clientName) || strings.Contains(clientName, "..") {
			return 0
		}
		if action == "select" {
			now := time.Now()
			if prev, ok := parseStatusSelection(r.option(session, "@aih_status_sel")); ok {
				restoreStatusSelection(r, session, prev)
			}
			doubleClick := false
			if clickSide, clickX, clickAt, clickOK := parseStatusClick(r.option(session, statusClickOption)); clickOK {
				age := now.Sub(clickAt)
				doubleClick = clickSide == side && absInt(clickX-mouseX) <= statusDoubleClickCols && age >= 0 && age < statusDoubleClickGap
			}
			if doubleClick {
				r.run("set-option", "-t", session, "-u", statusClickOption)
				// Copy the whole side in a detached helper so the press returns
				// immediately and the click timing stays deterministic.
				if exe, exeErr := os.Executable(); exeErr == nil {
					cmd := exec.Command(exe, tmuxStatusCopyCommand, socket, session, clientName, strconv.Itoa(clientWidth), "0", side)
					if startErr := cmd.Start(); startErr == nil {
						go func() { _ = cmd.Wait() }()
					}
				}
				return 0
			}
			raw := r.option(session, "status-"+side)
			if strings.TrimSpace(raw) == "" {
				return 0
			}
			sel := tmuxStatusSelection{Side: side, StartX: mouseX, EndX: mouseX, Token: newStatusSelectionToken("s")}
			r.setOptions(session,
				"@aih_status_"+side+"_raw", raw,
				"@aih_status_sel", sel.encode(),
				"status-"+side, highlightedStatusText(sel, clientWidth, raw),
				statusClickOption, side+":"+strconv.Itoa(mouseX)+":c"+strconv.FormatInt(now.UnixNano(), 36),
			)
			return 0
		}
		sel, ok := parseStatusSelection(r.option(session, "@aih_status_sel"))
		if !ok || sel.Side != side {
			return 0
		}
		raw := r.option(session, "@aih_status_"+side+"_raw")
		if raw == "" {
			raw = r.option(session, "status-"+side)
		}
		if strings.TrimSpace(raw) == "" {
			return 0
		}
		sel.EndX = mouseX
		r.setOptions(session,
			"@aih_status_sel", sel.encode(),
			"status-"+side, highlightedStatusText(sel, clientWidth, raw),
		)
		return 0
	}
	return 0
}

func absInt(value int) int {
	if value < 0 {
		return -value
	}
	return value
}

// runTmuxStatusCopy copies the selection on drag release or the whole side on
// double-click. Args: socket session clientName clientWidth endX [left|right]
func runTmuxStatusCopy(args []string) int {
	if len(args) != 5 && len(args) != 6 {
		return 0
	}
	socket := strings.TrimSpace(args[0])
	session := strings.TrimSpace(args[1])
	clientName := strings.TrimSpace(args[2])
	clientWidth, errW := strconv.Atoi(strings.TrimSpace(args[3]))
	endX, errX := strconv.Atoi(strings.TrimSpace(args[4]))
	if errW != nil || errX != nil || clientWidth < 0 ||
		!safeStatusPartPattern.MatchString(socket) ||
		!safeStatusSessionTargetPattern.MatchString(session) ||
		!safeStatusClientPattern.MatchString(clientName) || strings.Contains(clientName, "..") {
		return 0
	}
	wholeSide := ""
	if len(args) == 6 {
		wholeSide = strings.ToLower(strings.TrimSpace(args[5]))
		if wholeSide != "left" && wholeSide != "right" {
			return 0
		}
	}

	r := tmuxStatusRunner{tmuxPath: resolveStatusTmuxPath(), socket: socket}
	var sel tmuxStatusSelection
	var raw, selected string
	if wholeSide != "" {
		raw = r.option(session, "status-"+wholeSide)
		if strings.TrimSpace(raw) == "" {
			raw = r.option(session, "@aih_status_"+wholeSide+"_raw")
		}
		if strings.TrimSpace(raw) == "" {
			return 0
		}
		plain := tmuxstatus.PlainText(raw)
		width := tmuxstatus.TextWidth(plain)
		offset := 0
		if wholeSide == "right" && clientWidth > width {
			offset = clientWidth - width
		}
		sel = tmuxStatusSelection{
			Side:   wholeSide,
			StartX: offset,
			EndX:   offset + max(0, width-1),
			Token:  newStatusSelectionToken("w"),
		}
		r.setOptions(session,
			"@aih_status_"+wholeSide+"_raw", raw,
			"@aih_status_sel", sel.encode(),
			"status-"+wholeSide, highlightedStatusText(sel, clientWidth, raw),
		)
		selected = strings.TrimSpace(plain)
	} else {
		current, ok := parseStatusSelection(r.option(session, "@aih_status_sel"))
		if !ok {
			return 0
		}
		sel = current
		raw = r.option(session, "@aih_status_"+sel.Side+"_raw")
		if raw == "" {
			raw = r.option(session, "status-"+sel.Side)
		}
		if strings.TrimSpace(raw) == "" {
			return 0
		}
		sel.EndX = endX
		r.setOptions(session,
			"@aih_status_sel", sel.encode(),
			"status-"+sel.Side, highlightedStatusText(sel, clientWidth, raw),
		)
		plain := tmuxstatus.PlainText(raw)
		width := tmuxstatus.TextWidth(plain)
		relLo, relHi := statusSelectionColumns(sel.Side, clientWidth, sel.StartX, sel.EndX, width)
		selected = strings.TrimSpace(tmuxstatus.SliceColumns(plain, relLo, relHi))
	}
	if selected == "" {
		restoreStatusSelectionIfToken(r, session, sel.Token)
		return 0
	}

	if _, copied := r.run("set-buffer", "-w", "-b", "aih-status", "-t", clientName, "--", selected); !copied {
		if _, buffered := r.run("set-buffer", "-b", "aih-status", "-t", clientName, "--", selected); !buffered {
			restoreStatusSelectionIfToken(r, session, sel.Token)
			return 0
		}
	}
	preview := selected
	if runes := []rune(preview); len(runes) > 60 {
		preview = string(runes[:60]) + "…"
	}
	preview = strings.ReplaceAll(preview, "#", "##")
	preview = strings.ReplaceAll(preview, "\n", " ")
	_, _ = r.run("display-message", "-c", clientName, "-d", "1500", "已复制: "+preview)
	// Keep the highlight visible briefly so the user sees what was copied.
	time.Sleep(650 * time.Millisecond)
	restoreStatusSelectionIfToken(r, session, sel.Token)
	return 0
}
