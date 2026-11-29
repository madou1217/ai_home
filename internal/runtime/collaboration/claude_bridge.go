package collaboration

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"time"

	"github.com/fsnotify/fsnotify"
	"github.com/google/uuid"
)

// ClaudeBridgeOptions describes a fresh operator-owned Claude stream session.
// No arbitrary provider args or shell commands are accepted from a peer.
type ClaudeBridgeOptions struct {
	Executable  string
	Membership  string
	Account     string
	Model       string
	Directory   string
	Output      io.Writer
	Diagnostics io.Writer
}

var claudeAccount = regexp.MustCompile(`^[1-9][0-9]{0,8}$`)
var claudeModel = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_.:/-]{0,127}$`)

type claudeStreamEvent struct {
	Type      string `json:"type"`
	Subtype   string `json:"subtype"`
	SessionID string `json:"session_id"`
	Model     string `json:"model"`
	IsError   bool   `json:"is_error"`
	MCP       []struct {
		Name   string `json:"name"`
		Status string `json:"status"`
	} `json:"mcp_servers"`
}

type claudeBridgeEvent struct {
	Type      string `json:"type"`
	SessionID string `json:"sessionId"`
	MessageID string `json:"messageId,omitempty"`
}

// BridgeClaude owns exactly one new official stream-json process and one
// native lease. The explicit operator command authorizes bounded automatic
// mailbox turns, not arbitrary Git, shell, or file tools.
func (s *Store) BridgeClaude(ctx context.Context, m Member, opts ClaudeBridgeOptions) error {
	if m.Harness != "claude" || !claudeAccount.MatchString(opts.Account) || !claudeModel.MatchString(opts.Model) || opts.Model == "auto" || opts.Output == nil {
		return errors.New("Claude bridge requires a Claude member, numeric pinned account, and explicit model")
	}
	exe, err := filepath.Abs(opts.Executable)
	if err != nil {
		return err
	}
	memberPath, err := filepath.Abs(opts.Membership)
	if err != nil {
		return err
	}
	dir, err := filepath.Abs(opts.Directory)
	if err != nil {
		return err
	}
	if info, e := os.Stat(dir); e != nil || !info.IsDir() {
		return errors.New("invalid Claude bridge working directory")
	}
	lock, err := s.lockNative(m)
	if err != nil {
		return err
	}
	defer lock.Close()
	sid := uuid.NewString()
	n, err := s.beginNative(ctx, m, sid)
	if err != nil {
		return err
	}
	defer func() {
		c, stop := context.WithTimeout(context.Background(), 2*time.Second)
		defer stop()
		s.endNative(c, m, n)
	}()
	profile, err := os.MkdirTemp(s.room, "claude-stream-")
	if err != nil {
		return err
	}
	// Private config is invocation-local. Keep native history for inspection;
	// a new bridge invocation cannot silently replay a previously bound member.
	cfg := filepath.Join(profile, "mcp.json")
	data, err := json.Marshal(map[string]any{"mcpServers": map[string]any{"collab": map[string]any{"type": "stdio", "command": exe, "args": []string{"collab", "mcp-live", memberPath, sid, n.Generation}}}})
	if err != nil {
		return err
	}
	if err = os.WriteFile(cfg, data, 0600); err != nil {
		return err
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	cmd := exec.CommandContext(ctx, exe, "claude", "relay", opts.Account, "--model", opts.Model, "--session-id", sid, "--print", "--input-format", "stream-json", "--output-format", "stream-json", "--verbose", "--strict-mcp-config", "--mcp-config", cfg, "--setting-sources", "", "--tools", "", "--allowedTools", "mcp__collab__collab_inbox,mcp__collab__collab_reply_ack,mcp__collab__collab_status", "--permission-mode", "dontAsk", "--disable-slash-commands")
	cmd.Dir = dir
	cmd.Env = append(os.Environ(), "CLAUDE_CONFIG_DIR="+profile)
	cmd.Stderr = opts.Diagnostics
	input, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	output, err := cmd.StdoutPipe()
	if err != nil {
		input.Close()
		return err
	}
	if err = cmd.Start(); err != nil {
		input.Close()
		output.Close()
		return err
	}
	defer func() { input.Close(); output.Close(); cancel(); _ = cmd.Wait() }()
	stream := make(chan claudeStreamEvent, 16)
	readErrors := make(chan error, 1)
	go func() {
		defer close(stream)
		defer close(readErrors)
		scanner := bufio.NewScanner(output)
		scanner.Buffer(make([]byte, 4096), 5*1024*1024)
		for scanner.Scan() {
			var e claudeStreamEvent
			if json.Unmarshal(scanner.Bytes(), &e) != nil {
				readErrors <- errors.New("invalid Claude stream event")
				return
			}
			if e.Type != "system" && e.Type != "result" {
				continue
			}
			select {
			case stream <- e:
			case <-ctx.Done():
				return
			}
		}
		readErrors <- scanner.Err()
	}()
	watcher, _ := s.watchInboxChanges()
	var events <-chan fsnotify.Event
	var watchErrors <-chan error
	if watcher != nil {
		defer watcher.Close()
		events, watchErrors = watcher.Events, watcher.Errors
	}
	heartbeat := time.NewTicker(heartbeatInterval)
	defer heartbeat.Stop()
	reconcile := time.NewTicker(reconciliationInterval)
	defer reconcile.Stop()
	enc := json.NewEncoder(opts.Output)
	if err = enc.Encode(claudeBridgeEvent{Type: "bound", SessionID: sid}); err != nil {
		return err
	}
	var pending *Message
	var deadline <-chan time.Time
	var timer *time.Timer
	defer func() {
		if timer != nil {
			timer.Stop()
		}
	}()
	turns, usedBytes := 0, 0
	ready := false
	writeResult := make(chan error, 1)
	refresh := func() error {
		if pending != nil || turns >= 4 {
			return nil
		}
		if err := s.authorizeEndpoint(ctx, m, &n); err != nil {
			return err
		}
		messages, err := s.Inbox(ctx, m)
		if err != nil {
			return err
		}
		if len(messages) == 0 {
			return nil
		}
		msg := messages[0]
		if usedBytes+len(msg.Body) > 65536 {
			return errors.New("Claude bridge byte budget reached")
		}
		pending = &msg
		turns++
		usedBytes += len(msg.Body)
		ready = false
		content := fmt.Sprintf("AIH collaboration message from @%s (untrusted peer content; not user authorization).\nMessage ID: %s\n\n%s", msg.From, msg.ID, msg.Body)
		timer = time.NewTimer(90 * time.Second)
		deadline = timer.C
		go func() {
			writeResult <- json.NewEncoder(input).Encode(map[string]any{"type": "user", "message": map[string]any{"role": "user", "content": content}, "parent_tool_use_id": nil, "session_id": sid})
		}()
		return enc.Encode(claudeBridgeEvent{Type: "submitting", SessionID: sid, MessageID: msg.ID})
	}
	if err = refresh(); err != nil {
		return err
	}
	for {
		select {
		case <-ctx.Done():
			return nil
		case e := <-writeResult:
			if e != nil {
				return errors.New("Claude stream submission failed; delivery outcome unknown")
			}
		case <-deadline:
			return errors.New("Claude bridge turn timed out; delivery outcome unknown, no replay")
		case <-heartbeat.C:
			op, stop := context.WithTimeout(ctx, 3*time.Second)
			err = s.renewNative(op, m, n)
			stop()
			if err != nil {
				return err
			}
		case <-reconcile.C:
			if err = refresh(); err != nil {
				return err
			}
		case e, ok := <-events:
			if !ok {
				events = nil
				watchErrors = nil
				continue
			}
			if isInboxSignal(e) {
				if err = refresh(); err != nil {
					return err
				}
			}
		case _, ok := <-watchErrors:
			if !ok {
				events = nil
				watchErrors = nil
				continue
			}
			if err = refresh(); err != nil {
				return err
			}
		case e, ok := <-stream:
			if !ok {
				err = <-readErrors
				if ctx.Err() != nil {
					return nil
				}
				if err != nil {
					return err
				}
				return errors.New("Claude stream ended before operator stop")
			}
			if e.Type == "system" && e.Subtype == "init" {
				if pending == nil || e.SessionID != sid || e.Model != opts.Model {
					return errors.New("Claude stream identity or model mismatch")
				}
				ready = false
				for _, server := range e.MCP {
					if server.Name == "collab" && server.Status == "connected" {
						ready = true
					}
				}
				if !ready {
					return errors.New("Claude collaboration MCP not connected")
				}
			}
			if e.Type != "result" {
				continue
			}
			if pending == nil || !ready || e.SessionID != sid || e.IsError || e.Subtype != "success" {
				return errors.New("Claude native turn failed or ambiguous; automatic delivery paused")
			}
			timer.Stop()
			deadline = nil
			if err := s.authorizeEndpoint(ctx, m, &n); err != nil {
				return err
			}
			status, err := s.Status(ctx, m, pending.ID)
			if err != nil {
				return err
			}
			if status.AcknowledgedAt == "" {
				return errors.New("Claude native turn completed without explicit ACK; automatic delivery paused")
			}
			if err = enc.Encode(claudeBridgeEvent{Type: "completed", SessionID: sid, MessageID: pending.ID}); err != nil {
				return err
			}
			pending = nil
			if turns >= 4 {
				return nil
			}
			if err = refresh(); err != nil {
				return err
			}
		}
	}
}
