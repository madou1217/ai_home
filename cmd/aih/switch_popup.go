package main

import (
	"context"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/switchhub"
)

const (
	switchPopupSubcommand     = switchhub.PopupCommand
	switchPopupOpenSubcommand = switchhub.OpenPopupCommand
	switchMonitorSubcommand   = "__switch-monitor"
)

func runSwitchPopupOpenSubcommand(args []string) int {
	fs := flag.NewFlagSet(switchPopupOpenSubcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	home := fs.String("home", defaultSwitchHome(), "aih home dir")
	socket := fs.String("socket", "", "tmux socket")
	session := fs.String("session", "", "tmux session")
	paneID := fs.String("pane", "", "tmux pane id")
	panePID := fs.Int("pane-pid", 0, "tmux pane pid")
	client := fs.String("client", "", "tmux client tty or name")
	reason := fs.String("reason", "", "popup reason")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if strings.TrimSpace(*socket) == "" || strings.TrimSpace(*session) == "" {
		return 2
	}
	return switchhub.OpenPopupDirect(*home, *socket, *session, *paneID, *panePID, *client, *reason)
}

func defaultSwitchHome() string {
	if v := strings.TrimSpace(os.Getenv("AIH_HOME_DIR")); v != "" {
		return v
	}
	if v := strings.TrimSpace(os.Getenv("AIH_SERVER_HOME")); v != "" {
		return v
	}
	home, _ := os.UserHomeDir()
	return home + "/.ai_home"
}

func runSwitchPopupSubcommand(args []string) int {
	fs := flag.NewFlagSet(switchPopupSubcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	home := fs.String("home", defaultSwitchHome(), "aih home dir")
	socket := fs.String("socket", "", "tmux socket")
	session := fs.String("session", "", "tmux session")
	paneID := fs.String("pane", "", "tmux pane id")
	panePID := fs.Int("pane-pid", 0, "tmux pane pid")
	client := fs.String("client", "", "tmux client tty or name")
	reason := fs.String("reason", "", "popup reason")
	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aih: %v\n", err)
		return 2
	}
	hostHome := strings.TrimSpace(os.Getenv("AIH_HOST_HOME"))
	if hostHome == "" {
		hostHome, _ = os.UserHomeDir()
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	return switchhub.RunPopup(ctx, switchhub.PopupOptions{
		Home:     *home,
		HostHome: hostHome,
		Socket:   *socket,
		Session:  *session,
		PaneID:   *paneID,
		PanePID:  *panePID,
		Client:   *client,
		Reason:   *reason,
	})
}

func runSwitchMonitorSubcommand(args []string) int {
	fs := flag.NewFlagSet(switchMonitorSubcommand, flag.ContinueOnError)
	fs.SetOutput(io.Discard)
	home := fs.String("home", defaultSwitchHome(), "aih home dir")
	once := fs.Bool("once", false, "run one scan tick")
	openPopups := fs.Bool("open", false, "allow opening popups in --once mode")
	onlySession := fs.String("only-session", "", "restrict scan to one tmux session name")
	thresholdSec := fs.Int("threshold-sec", 0, "override stall threshold seconds")
	intervalMS := fs.Int("interval-ms", 0, "override loop interval ms")
	if err := fs.Parse(args); err != nil {
		_, _ = fmt.Fprintf(os.Stderr, "aih: %v\n", err)
		return 2
	}
	opts := switchhub.DefaultMonitorOptions(*home)
	opts.OnlySession = *onlySession
	if *thresholdSec > 0 {
		opts.Threshold = time.Duration(*thresholdSec) * time.Second
	}
	if *intervalMS > 0 {
		opts.Interval = time.Duration(*intervalMS) * time.Millisecond
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()
	if !*once {
		switchhub.RunMonitor(ctx, opts)
		return 0
	}
	results := switchhub.RunMonitorOnce(ctx, opts, *openPopups)
	enc := json.NewEncoder(os.Stdout)
	for _, r := range results {
		_ = enc.Encode(r)
	}
	return 0
}
