package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"github.com/madou1217/ai_home/internal/runtime/collaboration"
)

// runLocalCollabEntry is a local-only, raw stdio entry. It avoids the normal
// CLI bootstrap, which loads management credentials and account state.
func runLocalCollabEntry(args []string) int {
	_ = os.Unsetenv("AIH_SERVER_MANAGEMENT_KEY")
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	rt := defaultCommandRuntime()
	rt.stdout, rt.stderr = os.Stdout, os.Stderr
	done := make(chan struct{})
	defer close(done)
	go func() {
		select {
		case <-ctx.Done():
			_ = os.Stdin.Close()
		case <-done:
		}
	}()
	if err := runCollab(ctx, args, rt); err != nil && ctx.Err() == nil {
		_, _ = fmt.Fprintln(rt.stderr, "aih:", err)
		return 1
	}
	return 0
}

func runCollab(ctx context.Context, args []string, rt commandRuntime) error {
	if len(args) == 0 || args[0] == "--help" || args[0] == "help" || args[0] == "-h" {
		_, err := fmt.Fprintln(rt.stdout, `AIH Collaboration — local Agent session messaging

Local windows (JSON; run inside a managed tmux pane):
  aih collab windows
  aih collab inbox
  aih collab status <message-id>
  aih collab ack <message-id>
  aih collab reply <message-id> <text> [request-id]
  aih collab send <native:key> <text> [request-id]

Use a full key from windows to send. Reply also acknowledges the original
message and can reach webui. Status checks receipt without acknowledging.

Room and bridge commands:
  aih collab catalog
  aih collab init <room-directory>
  aih collab enroll <room-directory> <name> <harness> <session-label>
  aih collab config <membership-file> <pi|codex|claude|codebuddy|codebuddycn|workbuddy|workbuddycn|opencode|gemini|agy|qoder|qodercn|kiro|zcode|grok|cline|kimi|dsh|dsh-tui>
  aih collab pi-extension <membership-file>
  aih collab dsh-extension <membership-file> <native-session-id> <dsh-entry-file> [--auto-turn]
  aih collab mcp <membership-file>
  aih collab codex-bridge <membership-file> <claude-relay-account-id> <model> <working-directory>
  aih collab claude-bridge <membership-file> <account-id> <model> <working-directory>
  aih collab canonical-bridge <membership-file> <session-id> <loopback-origin> <key-file> [--watch]

Native automatic turns and canonical queue admission require explicit opt-in.
The canonical bridge is operator-only; it never grants peer-message approval.`)
		return err
	}
	switch args[0] {
	case "windows", "inbox", "status", "ack", "reply", "send":
		return runCollabWindow(ctx, args, rt)
	case "codex-bridge":
		return runCollabCodex(ctx, args[1:], rt)
	case "claude-bridge":
		return runCollabClaude(ctx, args[1:], rt)
	case "canonical-bridge":
		return runCollabCanonical(ctx, args[1:], rt)
	case "catalog":
		if len(args) != 1 {
			return errInvalidCommand
		}
		return writeJSONDocument(rt.stdout, collaboration.Catalog())
	case "init":
		if len(args) != 2 {
			return errInvalidCommand
		}
		return collaboration.Init(ctx, args[1])
	case "enroll":
		if len(args) != 5 {
			return errInvalidCommand
		}
		s, err := collaboration.Open(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		path, err := s.Enroll(ctx, args[2], args[3], args[4])
		if err != nil {
			return err
		}
		_, err = fmt.Fprintln(rt.stdout, path)
		return err
	case "config":
		if len(args) != 3 {
			return errInvalidCommand
		}
		s, _, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		if err = s.Close(); err != nil {
			return err
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		return collaboration.WriteConfig(rt.stdout, args[2], executable, args[1])
	case "pi-extension":
		if len(args) != 2 {
			return errInvalidCommand
		}
		s, member, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		if err = s.Close(); err != nil {
			return err
		}
		if member.Harness != "pi" {
			return fmt.Errorf("Pi extension requires a Pi enrollment")
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		return collaboration.WritePiExtension(rt.stdout, executable, args[1])
	case "dsh-extension":
		if len(args) != 4 && !(len(args) == 5 && args[4] == "--auto-turn") {
			return errInvalidCommand
		}
		s, member, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		if member.Harness != "dsh" && member.Harness != "dsh-tui" {
			return fmt.Errorf("DSH extension requires a DSH enrollment")
		}
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		return collaboration.WriteDSHExtension(rt.stdout, executable, args[1], args[2], args[3], len(args) == 5)
	case "watch-pi", "watch-dsh", "mcp-live":
		expected := 3
		if args[0] == "mcp-live" {
			expected = 4
		}
		if len(args) != expected {
			return errInvalidCommand
		}
		s, member, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		if args[0] == "watch-pi" || args[0] == "watch-dsh" {
			if (args[0] == "watch-pi" && member.Harness != "pi") || (args[0] == "watch-dsh" && member.Harness != "dsh" && member.Harness != "dsh-tui") {
				return fmt.Errorf("native watcher does not match enrolled harness")
			}
			return s.WatchNative(ctx, member, args[2], rt.stdin, rt.stdout)
		}
		identity := collaboration.NativeIdentity{SessionID: args[2], Generation: args[3]}
		return collaboration.ServeNativeMCP(ctx, s, member, &identity, rt.stdin, rt.stdout)
	case "mcp":
		if len(args) != 2 {
			return errInvalidCommand
		}
		s, member, err := collaboration.Authenticate(ctx, args[1])
		if err != nil {
			return err
		}
		defer s.Close()
		return collaboration.ServeMCP(ctx, s, member, rt.stdin, rt.stdout)
	default:
		return errInvalidCommand
	}
}
