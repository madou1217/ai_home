package main

import (
	"bufio"
	"context"
	"encoding/json"
	"os"
	"os/signal"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/nativeterminal"
	"github.com/madou1217/ai_home/internal/runtime/sessionevents"
	"github.com/madou1217/ai_home/internal/runtime/titlehost"
)

// providerTitleSpec is the serializable subset of providerTitleOptions handed
// to the independent title renderer process over stdin.
type providerTitleSpec struct {
	Home          string   `json:"home"`
	HostHome      string   `json:"hostHome,omitempty"`
	Socket        string   `json:"socket,omitempty"`
	Session       string   `json:"session,omitempty"`
	Provider      string   `json:"provider,omitempty"`
	ProjectPath   string   `json:"projectPath,omitempty"`
	AccountRef    string   `json:"accountRef,omitempty"`
	AccountID     string   `json:"accountId,omitempty"`
	Model         string   `json:"model,omitempty"`
	NativeID      string   `json:"nativeId,omitempty"`
	Gateway       bool     `json:"gateway,omitempty"`
	Arguments     []string `json:"arguments,omitempty"`
	BaseURL       string   `json:"baseUrl,omitempty"`
	ManagementKey string   `json:"managementKey,omitempty"`
	LaunchToken   string   `json:"launchToken,omitempty"`
	CorrelationID string   `json:"correlationId,omitempty"`
}

func newProviderTitleSpec(opts providerTitleOptions) providerTitleSpec {
	return providerTitleSpec{
		Home:          opts.Home,
		HostHome:      opts.HostHome,
		Socket:        opts.Socket,
		Session:       opts.Session,
		Provider:      opts.Provider,
		ProjectPath:   opts.ProjectPath,
		AccountRef:    opts.AccountRef,
		AccountID:     opts.AccountID,
		Model:         opts.Model,
		NativeID:      opts.NativeID,
		Gateway:       opts.Gateway,
		Arguments:     append([]string(nil), opts.Arguments...),
		BaseURL:       opts.BaseURL,
		ManagementKey: opts.ManagementKey,
		LaunchToken:   opts.LaunchToken,
		CorrelationID: opts.CorrelationID,
	}
}

func (spec providerTitleSpec) options() providerTitleOptions {
	return providerTitleOptions{
		Home:          spec.Home,
		HostHome:      spec.HostHome,
		Socket:        spec.Socket,
		Session:       spec.Session,
		Provider:      spec.Provider,
		ProjectPath:   spec.ProjectPath,
		AccountRef:    spec.AccountRef,
		AccountID:     spec.AccountID,
		Model:         spec.Model,
		NativeID:      spec.NativeID,
		Gateway:       spec.Gateway,
		Arguments:     append([]string(nil), spec.Arguments...),
		Stdout:        os.Stdout,
		BaseURL:       spec.BaseURL,
		ManagementKey: spec.ManagementKey,
		LaunchToken:   spec.LaunchToken,
		CorrelationID: spec.CorrelationID,
	}
}

type nativeTitleSpec struct {
	Home  string               `json:"home"`
	Entry nativeterminal.Entry `json:"entry"`
}

// runTitleRenderer is the hidden independent renderer entry. It receives one
// JSON config line followed by account-switch event lines on stdin and exits
// when stdin closes (the supervising host stopped or died).
func runTitleRenderer(args []string) int {
	if len(args) != 0 {
		return 2
	}
	// The renderer shares the foreground terminal's process group; Ctrl-C must
	// not kill the title renderer. Shutdown is driven by stdin EOF.
	signal.Ignore(os.Interrupt)
	scanner := bufio.NewScanner(os.Stdin)
	scanner.Buffer(make([]byte, 64<<10), 2<<20)
	if !scanner.Scan() {
		return 1
	}
	var config titlehost.Config
	if err := json.Unmarshal(scanner.Bytes(), &config); err != nil {
		return 1
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	// The renderer loop reads facts from disk and SQLite; a wedged lookup must
	// not freeze the terminal title forever. Exit on stall so the supervising
	// host restarts the renderer with fresh facts.
	heartbeat := titlehost.NewHeartbeat(15*time.Second, time.Second, func() { os.Exit(1) })
	heartbeat.Start(ctx)
	events := make(chan sessionevents.AccountSwitch, 16)
	go func() {
		defer cancel()
		for scanner.Scan() {
			var line titlehost.EventLine
			if json.Unmarshal(scanner.Bytes(), &line) != nil || line.AccountSwitch == nil {
				continue
			}
			select {
			case events <- *line.AccountSwitch:
			case <-ctx.Done():
				return
			}
		}
	}()
	switch config.Mode {
	case "provider":
		var spec providerTitleSpec
		if err := json.Unmarshal(config.Provider, &spec); err != nil {
			return 2
		}
		runProviderTitleRenderer(ctx, spec.options(), events, heartbeat.Beat)
		return 0
	case "native":
		var spec nativeTitleSpec
		if err := json.Unmarshal(config.Native, &spec); err != nil || spec.Home == "" {
			return 2
		}
		nativeterminal.RunTitleRenderer(ctx, spec.Home, spec.Entry, os.Stdout, events, heartbeat.Beat)
		return 0
	default:
		return 2
	}
}
