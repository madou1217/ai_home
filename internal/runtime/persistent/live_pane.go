package persistent

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"strconv"
	"strings"
)

// The same format is evaluated by list-sessions, display-message, list-clients
// and the final tmux command queue. Nothing here changes on detach, typing,
// resizing, title changes or a new account/NativeID metadata observation.
const paneIdentityFormat = "#{pid}:#{start_time}:#{session_id}:#{session_created}:#{window_id}:#{pane_id}:#{pane_pid}:#{pane_dead}:#{session_name}" +
	":#{destroy-unattached}:#{detach-on-destroy}:#{session_windows}:#{window_panes}" +
	":#{exit-unattached}:#{window_linked}:#{session_grouped}:#{pane_input_off}"

// LivePane pins a single incarnation, not just a reusable socket/name pair.
// All fields are private; never reconstruct a target from a request or cache.
type LivePane struct {
	runner                                                   TmuxRunner
	command, socket, socketPath, sessionID, windowID, paneID string
	name                                                     string
	pid                                                      int
	created                                                  int64
	identity, key                                            string
}

// TmuxWindowPane returns the "@window.%pane" address this process was probed
// with. Harnesses that record their own tmux address (for example Claude's
// sessions/<pid>.json) can be matched against it exactly.
func (p *LivePane) TmuxWindowPane() string {
	if p == nil || p.windowID == "" || p.paneID == "" {
		return ""
	}
	return p.windowID + "." + p.paneID
}

// NativeSessionKey returns the opaque Web Terminal address of a probed pane.
// Native-only, historical, dead and deserialized rows are not attachable.
func NativeSessionKey(row SessionRow) string {
	p := row.Pane
	if p == nil || row.Origin != SessionOriginTmux || row.NativeOnly || row.PaneDead ||
		row.Socket != p.socket || row.Name != p.name || row.PanePID != p.pid || row.CreatedAtMS != p.created {
		return ""
	}
	return p.key
}

func parseLivePane(runner TmuxRunner, command, scope, socket, identity string) (SessionRow, bool) {
	// The safety flags must also hold at the point of use. They restrict
	// eligibility, but must not change existing window/mailbox addresses.
	instance, safe := strings.CutSuffix(identity, ":0:0:0:0")
	fields := strings.Split(instance, ":")
	// Never borrow a client whose disconnect could destroy the session, or
	// whose session disappearing could move the client to a different account.
	if !safe || len(fields) != 13 || fields[7] != "0" || !safePart.MatchString(fields[8]) ||
		fields[9] != "off" || fields[10] != "on" || fields[11] != "1" || fields[12] != "1" {
		return SessionRow{}, false
	}
	for i, prefix := range []string{"", "", "$", "", "@", "%", ""} {
		raw, ok := strings.CutPrefix(fields[i], prefix)
		n, err := strconv.ParseUint(raw, 10, 63)
		if !ok || err != nil || (prefix == "" && n == 0) {
			return SessionRow{}, false
		}
	}
	created, _ := strconv.ParseInt(fields[3], 10, 64)
	pid, err := strconv.Atoi(fields[6])
	if err != nil {
		return SessionRow{}, false
	}
	digest := sha256.Sum256([]byte(scope + "\x00" + socket + "\x00" + instance))
	return SessionRow{
		Origin: SessionOriginTmux, Socket: socket, Name: fields[8], CreatedAtMS: created, PanePID: pid,
		Pane: &LivePane{runner: runner, command: command, socket: socket, sessionID: fields[2], windowID: fields[4], paneID: fields[5],
			name: fields[8], pid: pid, created: created, identity: identity, key: "native:" + hex.EncodeToString(digest[:20])},
	}, true
}

func (p *LivePane) run(ctx context.Context, args ...string) (string, bool) {
	out, _, code, err := p.runner.Run(ctx, p.command, append([]string{"-N", "-u", "-S", p.socketPath}, args...)...)
	return out, err == nil && code == 0
}

// Check the actual target even when a directory read was coalesced. tmux can
// exit successfully with empty fields for a missing display-message target.
func (p *LivePane) Size(ctx context.Context) (width, height int, ok bool) {
	out, ok := p.run(ctx, "display-message", "-p", "-t", p.sessionID+":", paneIdentityFormat+" #{window_width} #{window_height} #{status}")
	dims, matches := strings.CutPrefix(out, p.identity+" ")
	var status string
	if !ok || !matches {
		return 0, 0, false
	}
	if _, err := fmt.Sscan(dims, &width, &height, &status); err != nil || width <= 0 || height <= 0 {
		return 0, 0, false
	}
	if status == "on" {
		height++
	} else if lines, err := strconv.Atoi(status); err == nil && lines > 0 {
		height += lines
	}
	return width, height, true
}

// -F compares formats in the tmux server, without invoking a shell. Guard
// the operation in the same command queue, including a concurrent server restart.
func (p *LivePane) guarded(command, clientCheck string) []string {
	check := "#{==:" + paneIdentityFormat + "," + p.identity + "}"
	if clientCheck != "" {
		check = "#{&&:" + check + "," + clientCheck + "}"
	}
	return []string{"if-shell", "-F", "-t", p.sessionID + ":", check, command}
}

// AttachCommand can only attach an existing session by immutable tmux ID.
// -N never starts a server; -E leaves the provider's environment unchanged.
func (p *LivePane) AttachCommand() (string, []string) {
	args := p.guarded("attach-session -E -f ignore-size -t '"+p.sessionID+"'", "")
	return p.command, append([]string{"-N", "-u", "-S", p.socketPath}, args...)
}

// Capture checks the identity even for an empty screen. Never fall back to
// tmux name/prefix matching when a window vanishes during discovery.
func (p *LivePane) Capture(ctx context.Context) (string, bool) {
	args := p.guarded("display-message -p verified ; capture-pane -p -t '"+p.paneID+"'", "")
	out, ok := p.run(ctx, args...)
	screen, verified := strings.CutPrefix(out, "verified\n")
	return screen, ok && verified
}

// ClientName confirms that the borrowed PTY, not merely a client with the
// same session name, is attached to this precise instance.
func (p *LivePane) ClientName(ctx context.Context, pid int) string {
	if pid <= 0 {
		return ""
	}
	out, ok := p.run(ctx, "list-clients", "-t", p.sessionID, "-F", "#{client_pid}|"+paneIdentityFormat+"|#{client_name}")
	if ok {
		prefix := strconv.Itoa(pid) + "|" + p.identity + "|"
		for line := range strings.SplitSeq(out, "\n") {
			if name, found := strings.CutPrefix(line, prefix); found {
				return name
			}
		}
	}
	return ""
}

// RefreshClient changes the sizing flag of the verified borrowed client only.
func (p *LivePane) RefreshClient(ctx context.Context, pid int, active bool) bool {
	client := p.ClientName(ctx, pid)
	tty, ok := strings.CutPrefix(client, "/dev/")
	if !ok || !safePart.MatchString(strings.TrimPrefix(tty, "pts/")) {
		return false
	}
	flag := "ignore-size"
	if active {
		flag = "!ignore-size"
	}
	command := "refresh-client -t '" + client + "' -f '" + flag + "' ; display-message -p verified"
	// A tty can be recycled after list-clients. Check its PID and actual
	// client_session again in the queue (session_id refers to -t inside L:).
	want := strconv.Itoa(pid) + "|" + client + "|" + p.name
	check := "#{L:#{?#{==:#{client_pid}|#{client_name}|#{client_session}," + want + "},1,}}"
	out, ok := p.run(ctx, p.guarded(command, check)...)
	return ok && strings.TrimSpace(out) == "verified"
}
