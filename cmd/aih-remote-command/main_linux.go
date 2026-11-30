//go:build linux

package main

import (
	"context"
	"fmt"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/remoteworkspace"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	switch filepath.Base(os.Args[0]) {
	case "sh", "bash", "env":
		os.Exit(remoteworkspace.RunStrictShellGate(os.Args, os.Stderr))
	}
	if len(os.Args) >= 3 && os.Args[1] == "agent-bootstrap" {
		if err := remoteworkspace.RunStrictAgentBootstrap(os.Args[2], os.Args[3:]); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 2 && os.Args[1] == "agent-egress-relay" {
		if err := remoteworkspace.RunStrictEgressRelay(ctx); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "claude-mcp" {
		if err := remoteworkspace.RunClaudeAuthorityMCP(ctx, os.Args[2], os.Args[3], os.Stdin, os.Stdout); err != nil {
			fmt.Fprintln(os.Stderr, err)
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 3 && os.Args[1] == "hook" {
		ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
		defer cancel()
		binary, err := os.Executable()
		if err != nil {
			fmt.Println(`{"decision":"deny","reason":"bridge executable unavailable"}`)
			return
		}
		if err = remoteworkspace.RunCommandHook(ctx, binary, os.Args[2], os.Stdin, os.Stdout); err != nil {
			os.Exit(1)
		}
		return
	}
	if len(os.Args) == 4 && os.Args[1] == "run-pty" {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute+15*time.Second)
		defer cancel()
		os.Exit(remoteworkspace.RunBridgedPTY(ctx, os.Args[2], os.Args[3], os.Stdin, os.Stdout, os.Stderr))
	}
	if len(os.Args) == 4 && os.Args[1] == "run-stream" {
		ctx, cancel := context.WithTimeout(ctx, 30*time.Minute+15*time.Second)
		defer cancel()
		os.Exit(remoteworkspace.RunBridgedStream(ctx, os.Args[2], os.Args[3], os.Stdout, os.Stderr))
	}
	if len(os.Args) == 4 && os.Args[1] == "run" {
		ctx, cancel := context.WithTimeout(ctx, 130*time.Second)
		defer cancel()
		os.Exit(remoteworkspace.RunBridgedCommand(ctx, os.Args[2], os.Args[3], os.Stdout, os.Stderr))
	}
	fmt.Fprintln(os.Stderr, "usage: aih-remote-command hook SOCKET | run SOCKET TICKET | run-stream SOCKET TICKET | run-pty SOCKET TICKET")
	os.Exit(2)
}
