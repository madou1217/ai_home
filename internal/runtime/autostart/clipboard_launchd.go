package autostart

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// A GUI domain is shared by all AIH homes owned by the user. Check the saved
// role and the path launchd actually loaded before controlling a label.
func clipboardLaunchdRegistration(ctx context.Context, options Options) (Status, error) {
	if filepath.Base(options.Label) != options.Label {
		return Status{}, fmt.Errorf("invalid launchd label %q", options.Label)
	}
	status, loaded := readLaunchdStatus(ctx, options)
	if !status.Installed && !status.Loaded {
		return status, nil
	}
	if !status.Installed {
		return Status{}, fmt.Errorf("loaded clipboard service %s belongs to another registration", options.Label)
	}
	raw, err := run(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", status.File)
	if err != nil {
		return Status{}, fmt.Errorf("read installed clipboard service %s: %w", options.Label, err)
	}
	var plist struct {
		Label                string
		ProgramArguments     []string
		EnvironmentVariables struct {
			AIHHome string `json:"AIH_HOME_DIR"`
		}
	}
	if err := json.Unmarshal(raw, &plist); err != nil {
		return Status{}, err
	}
	args := plist.ProgramArguments
	app := filepath.Join(plist.EnvironmentVariables.AIHHome, "apps", "AI Home.app", "Contents", "MacOS", "ai-home")
	launcher := filepath.Join(plist.EnvironmentVariables.AIHHome, "bin", "aih-launch")
	if len(args) >= 3 && args[0] == app && args[1] == "--service" && args[2] == "--" {
		args = args[3:]
	} else if len(args) >= 2 && args[0] == launcher && args[1] == "--" {
		args = args[2:]
	}
	if plist.Label != options.Label || !sameLaunchdPath(plist.EnvironmentVariables.AIHHome, options.Home) ||
		len(args) < 5 || !filepath.IsAbs(args[0]) || !slices.Equal(args[1:4], []string{"network", "clipboard-e2ee", "resident-run"}) || args[4] == "" {
		return Status{}, fmt.Errorf("installed job %s does not describe this clipboard service", options.Label)
	}
	if status.Loaded && !matchesLoadedClipboardJob(string(loaded), status.File, plist.EnvironmentVariables.AIHHome, plist.ProgramArguments) {
		return Status{}, fmt.Errorf("loaded clipboard service %s differs from its installed definition", options.Label)
	}
	return status, nil
}

// launchctl print includes inherited variables and nested resource domains.
// Only compare the top-level arguments, job environment and registration.
func matchesLoadedClipboardJob(raw, path, home string, args []string) bool {
	var loadedPath, program, loadedHome, section string
	var loadedArgs []string
	for _, line := range strings.Split(raw, "\n") {
		switch line {
		case "\targuments = {", "\tenvironment = {":
			section = line
		case "\t}":
			section = ""
		default:
			if value, ok := strings.CutPrefix(line, "\tpath = "); ok {
				loadedPath = value
			} else if value, ok := strings.CutPrefix(line, "\tprogram = "); ok {
				program = value
			} else if section == "\targuments = {" && strings.HasPrefix(line, "\t\t") {
				loadedArgs = append(loadedArgs, line[2:])
			} else if section == "\tenvironment = {" && strings.HasPrefix(line, "\t\tAIH_HOME_DIR => ") {
				loadedHome = strings.TrimPrefix(line, "\t\tAIH_HOME_DIR => ")
			}
		}
	}
	return sameLaunchdPath(loadedPath, path) && sameLaunchdPath(program, args[0]) &&
		sameLaunchdPath(loadedHome, home) && slices.Equal(loadedArgs, args)
}

func sameLaunchdPath(actual, expected string) bool {
	if actual == expected {
		return true
	}
	a, errA := os.Stat(actual)
	b, errB := os.Stat(expected)
	return errA == nil && errB == nil && os.SameFile(a, b)
}

func startClipboardLaunchd(ctx context.Context, options Options, restart bool) (Status, error) {
	status, err := clipboardLaunchdRegistration(ctx, options)
	if err != nil {
		return Status{}, err
	}
	if !status.Installed {
		return Status{}, fmt.Errorf("clipboard service %s is not installed", options.Label)
	}
	if restart && status.Loaded {
		previous := status.PID
		if err := StopWithMode(ctx, options, false); err != nil {
			return Status{}, err
		}
		status, err = statusLaunchd(ctx, options)
		if err != nil {
			return Status{}, err
		}
		if status.Loaded || (previous > 0 && processAlive(previous)) {
			return Status{}, fmt.Errorf("clipboard service %s is still stopping", options.Label)
		}
	}
	if status.PID > 0 {
		return status, nil
	}
	if status.Loaded {
		_, err = run(ctx, "launchctl", "kickstart", launchdDomain()+"/"+options.Label)
	} else {
		_, err = run(ctx, "launchctl", "bootstrap", launchdDomain(), status.File)
	}
	if err != nil {
		return Status{}, err
	}
	started, err := waitClipboardLaunchd(ctx, options)
	if restart && err == nil {
		started.Strategy = "reinstall"
	}
	return started, err
}

// Observe the one requested launch. A job can be loaded after its worker has
// already returned a preflight error. Never issue a second start while waiting.
func waitClipboardLaunchd(ctx context.Context, options Options) (Status, error) {
	waitCtx, cancel := context.WithTimeout(ctx, launchdBootstrapWindow)
	defer cancel()
	tick := time.NewTicker(250 * time.Millisecond)
	defer tick.Stop()
	lastPID := 0
	for {
		status, raw := readLaunchdStatus(waitCtx, options)
		if !status.Loaded {
			return Status{}, fmt.Errorf("clipboard service %s is not loaded", options.Label)
		}
		if status.PID > 0 {
			if status.PID == lastPID {
				return status, nil
			}
			lastPID = status.PID
		} else {
			lastPID = 0
			for _, line := range strings.Split(string(raw), "\n") {
				if code, ok := strings.CutPrefix(line, "\tlast exit code = "); ok && code != "(never exited)" {
					return Status{}, fmt.Errorf("clipboard service %s exited (%s), see %s", options.Label, code, options.LogFile)
				}
			}
		}
		select {
		case <-waitCtx.Done():
			return Status{}, fmt.Errorf("waiting for clipboard service %s: %w", options.Label, waitCtx.Err())
		case <-tick.C:
		}
	}
}
