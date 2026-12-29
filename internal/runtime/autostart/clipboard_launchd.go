package autostart

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"slices"
	"strings"
	"time"
)

const clipboardLaunchdLabelEnv = "AIH_CLIPBOARD_LAUNCHD_LABEL"

// ClipboardLaunchdDemand is the launchd restart hint for one managed worker.
// Its zero value leaves foreground runs and other service managers alone.
type ClipboardLaunchdDemand struct{ path string }

func clipboardLaunchdDemand(home, label string) ClipboardLaunchdDemand {
	sum := sha256.Sum256([]byte(label))
	name := fmt.Sprintf(".launchd-clipboard-%x.active", sum[:16])
	return ClipboardLaunchdDemand{path: filepath.Join(home, "network-fabric", name)}
}

// PrepareClipboardLaunchdRun drops the previous process's hint before any
// preflight can reject this launch. Only the native worker receives this label.
func PrepareClipboardLaunchdRun() (ClipboardLaunchdDemand, error) {
	label := os.Getenv(clipboardLaunchdLabelEnv)
	if runtime.GOOS != "darwin" || label == "" {
		return ClipboardLaunchdDemand{}, nil
	}
	home := os.Getenv("AIH_HOME_DIR")
	if !filepath.IsAbs(home) || os.Getenv("XPC_SERVICE_NAME") != label {
		return ClipboardLaunchdDemand{}, errors.New("clipboard launchd environment does not identify its job")
	}
	// The job may run directly under launchd (ppid 1) or under the canonical
	// AI Home.app service wrapper; both keep com.meadeo.aihome as TCC owner.
	if ppid := os.Getppid(); ppid != 1 {
		out, err := exec.Command("/bin/ps", "-p", fmt.Sprint(ppid), "-o", "comm=").Output()
		if err != nil || !strings.HasSuffix(strings.TrimSpace(string(out)), "/AI Home.app/Contents/MacOS/ai-home") {
			return ClipboardLaunchdDemand{}, nil
		}
	}
	demand := clipboardLaunchdDemand(home, label)
	return demand, setClipboardLaunchdDemand(demand.path, false)
}

// Run requests another launch only while a durably admitted worker still
// has a start available. An abrupt exit leaves the hint for launchd.
func (d ClipboardLaunchdDemand) Run(canRestart bool, work func() error) error {
	if d.path == "" || !canRestart {
		return work()
	}
	if err := setClipboardLaunchdDemand(d.path, true); err != nil {
		return err
	}
	err := work()
	return errors.Join(err, setClipboardLaunchdDemand(d.path, false))
}

// Other errors from launchctl, including an unavailable GUI domain, cannot
// establish that it is safe to retire the files of this registration.
func missingClipboardLaunchdJob(raw []byte, err error, label string) bool {
	var exit *exec.ExitError
	if !errors.As(err, &exit) || exit.ExitCode() != 113 {
		return false
	}
	prefix := fmt.Sprintf("Could not find service %q in domain ", label)
	for _, line := range strings.Split(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return true
		}
	}
	return false
}

func stopClipboardLaunchd(ctx context.Context, options Options, force bool) error {
	registered, err := clipboardLaunchdRegistration(ctx, options)
	if err != nil {
		return err
	}
	if registered.Loaded {
		target := launchdDomain() + "/" + options.Label
		if _, err := run(ctx, launchctlBinary(options), "bootout", target); err != nil {
			return err
		}
		waitCtx, cancel := context.WithTimeout(ctx, launchdShutdownWait)
		defer cancel()
		tick := time.NewTicker(100 * time.Millisecond)
		defer tick.Stop()
		for {
			status, _, err := readLaunchdStatus(waitCtx, options)
			if err != nil {
				return err
			}
			if !status.Loaded {
				if registered.PID <= 0 || !processAlive(registered.PID) {
					break
				}
				if force {
					p, err := os.FindProcess(registered.PID)
					if err != nil {
						return err
					}
					err = p.Kill()
					if err != nil && !errors.Is(err, os.ErrProcessDone) {
						return err
					}
					force = false
				}
			}
			select {
			case <-waitCtx.Done():
				return fmt.Errorf("waiting for clipboard service %s to stop: %w", options.Label, waitCtx.Err())
			case <-tick.C:
			}
		}
	}
	return setClipboardLaunchdDemand(clipboardLaunchdDemand(options.Home, options.Label).path, false)
}

// A GUI domain is shared by all AIH homes owned by the user. Check the saved
// role and the path launchd actually loaded before controlling a label.
func clipboardLaunchdRegistration(ctx context.Context, options Options) (Status, error) {
	if filepath.Base(options.Label) != options.Label {
		return Status{}, fmt.Errorf("invalid launchd label %q", options.Label)
	}
	status, loaded, err := readLaunchdStatus(ctx, options)
	if err != nil {
		return Status{}, err
	}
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
	args := unwrapManagedServiceArgs(plist.ProgramArguments)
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
		_, err = run(ctx, launchctlBinary(options), "kickstart", launchdDomain()+"/"+options.Label)
	} else {
		_, err = run(ctx, launchctlBinary(options), "bootstrap", launchdDomain(), status.File)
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
		status, raw, err := readLaunchdStatus(waitCtx, options)
		if err != nil {
			return Status{}, err
		}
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
