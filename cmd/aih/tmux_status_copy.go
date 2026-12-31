package main

import (
	"context"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/tmuxstatus"
)

// tmuxStatusCopyCommand is the internal helper invoked by statusline mouse
// bindings to copy selected status columns to the tmux buffer and clipboard.
const tmuxStatusCopyCommand = "__tmux-status-copy"

var (
	safeStatusSessionTargetPattern = regexp.MustCompile(`^[A-Za-z0-9._$-]{1,160}$`)
	safeStatusClientPattern        = regexp.MustCompile(`^[A-Za-z0-9._/-]{1,200}$`)
)

func runTmuxStatusCopy(args []string) int {
	if len(args) != 4 && len(args) != 5 {
		return 0
	}
	socket := strings.TrimSpace(args[0])
	sessionTarget := strings.TrimSpace(args[1])
	clientName := strings.TrimSpace(args[2])
	endX, err := strconv.Atoi(strings.TrimSpace(args[3]))
	if err != nil || !safeStatusPartPattern.MatchString(socket) ||
		!safeStatusSessionTargetPattern.MatchString(sessionTarget) ||
		!safeStatusClientPattern.MatchString(clientName) || strings.Contains(clientName, "..") {
		return 0
	}
	wholeSide := ""
	if len(args) == 5 {
		wholeSide = strings.ToLower(strings.TrimSpace(args[4]))
		if wholeSide != "left" && wholeSide != "right" {
			return 0
		}
	}

	tmuxPath := resolveStatusTmuxPath()
	query := func(queryArgs ...string) (string, bool) {
		runCtx, cancel := context.WithTimeout(context.Background(), 800*time.Millisecond)
		defer cancel()
		full := append([]string{"-L", socket}, queryArgs...)
		out, runErr := exec.CommandContext(runCtx, tmuxPath, full...).Output()
		if runErr != nil {
			return "", false
		}
		return strings.TrimRight(string(out), "\r\n"), true
	}

	side := wholeSide
	startX := 0
	if side == "" {
		sel, ok := query("show-options", "-t", sessionTarget, "-qv", "@aih_status_sel")
		if !ok {
			return 0
		}
		sidePart, startPart, found := strings.Cut(strings.TrimSpace(sel), ":")
		if !found || (sidePart != "left" && sidePart != "right") {
			return 0
		}
		parsed, convErr := strconv.Atoi(strings.TrimSpace(startPart))
		if convErr != nil {
			return 0
		}
		side, startX = sidePart, parsed
	}

	// Prefer the live status option so selection always matches what the
	// ticker currently displays; fall back to the plain-text mirror.
	plain, ok := query("show-options", "-t", sessionTarget, "-qv", "status-"+side)
	if ok && strings.TrimSpace(plain) != "" {
		plain = tmuxstatus.PlainText(plain)
	} else {
		plain, ok = query("show-options", "-t", sessionTarget, "-qv", "@aih_status_"+side)
	}
	if !ok || strings.TrimSpace(plain) == "" {
		return 0
	}
	selected := strings.TrimSpace(plain)
	if wholeSide == "" {
		clientWidth := 0
		if clients, listOK := query("list-clients", "-F", "#{client_name} #{client_width}"); listOK {
			for _, line := range strings.Split(clients, "\n") {
				fields := strings.Fields(line)
				if len(fields) >= 2 && fields[0] == clientName {
					clientWidth, _ = strconv.Atoi(fields[1])
					break
				}
			}
		}
		if clientWidth <= 0 {
			return 0
		}
		textWidth := tmuxstatus.TextWidth(plain)
		offset := 0
		if side == "right" {
			offset = clientWidth - textWidth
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
		if relHi > textWidth {
			relHi = textWidth
		}
		selected = strings.TrimSpace(tmuxstatus.SliceColumns(plain, relLo, relHi))
		if selected == "" {
			return 0
		}
	}

	if _, copied := query("set-buffer", "-w", "-b", "aih-status", "-t", clientName, "--", selected); !copied {
		if _, buffered := query("set-buffer", "-b", "aih-status", "-t", clientName, "--", selected); !buffered {
			return 0
		}
	}
	preview := selected
	if runes := []rune(preview); len(runes) > 60 {
		preview = string(runes[:60]) + "…"
	}
	preview = strings.ReplaceAll(preview, "#", "##")
	preview = strings.ReplaceAll(preview, "\n", " ")
	_, _ = query("display-message", "-c", clientName, "-d", "1500", "已复制: "+preview)
	return 0
}
