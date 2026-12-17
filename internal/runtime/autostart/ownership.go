package autostart

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"slices"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
)

// A label belongs to the login session, not a particular AIH home. Check the
// registered job AND the file before stopping it, and the file again before
// removing it. Never issue an unconditional bootout or schtasks /Delete.
type Registration struct {
	Status
	digest      [32]byte
	Binary      string
	SystemProxy bool
}

func (r Registration) OwnsProcess(ctx context.Context, pid int) bool {
	if !r.Loaded || r.PID <= 1 || pid <= 1 {
		return false
	}
	if r.PID == pid {
		return true
	}
	// On macOS the TCC owner is the job's parent, not the Go process
	// publishing the server / proxy record. Never signal either PID.
	if runtime.GOOS != "darwin" {
		return false
	}
	data, err := run(ctx, "/bin/ps", "-p", strconv.Itoa(pid), "-o", "ppid=,comm=")
	if err != nil {
		return false
	}
	fields := strings.Fields(string(data))
	return len(fields) >= 2 && fields[0] == strconv.Itoa(r.PID) && sameLaunchdPath(strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(string(data)), fields[0])), r.Binary)
}

func serviceCommandMatches(o Options, args []string) bool {
	if len(args) < 2 || !filepath.IsAbs(args[0]) {
		return false
	}
	base := filepath.Base(args[0])
	var prefix []string
	switch o.Label {
	case DefaultLabel + ".proxy":
		prefix = []string{"proxy", "serve"}
	case ConnectorLabel:
		prefix = []string{"workspace", "connect"}
	case ClipboardLabel:
		prefix = []string{"network", "clipboard-e2ee", "resident-run"}
	default:
		return base == "aih-server" && args[1] == "--host"
	}
	return (base == "aih-go" || base == "aih") && len(args) > len(prefix) && slices.Equal(args[1:1+len(prefix)], prefix)
}

func OwnedRegistration(ctx context.Context, o Options) (Registration, error) {
	var result Registration
	o, err := normalizeBase(o)
	if err != nil {
		return result, err
	}
	if filepath.Base(o.Label) != o.Label || strings.ContainsAny(o.Label, "/\\\n\r") {
		return result, ErrServiceLabelRequired
	}
	if runtime.GOOS == "windows" {
		// The status UI permits a scheduler fallback on SCM access denial. A
		// destructive uninstall must never interpret that fallback as absence.
		_, exists, e := QueryWindowsSCMService(o)
		blocked := errors.New("无法排除 Windows 受管服务，请先用原注册入口卸载并核实权限：" + o.Label)
		if e != nil || exists {
			return result, blocked
		}
		script, marker, _, startup, legacy, launcher := windowsPaths(o)
		scm := filepath.Join(o.Home, "run", "windows-scm-"+sanitizeWindowsLabel(o.Label)+".json")
		for _, p := range []string{scm, marker, script, startup, legacy, launcher} {
			if _, e := os.Lstat(p); !os.IsNotExist(e) {
				return result, blocked
			}
		}
		return result, nil
	}
	status, err := StatusFor(ctx, o)
	result.Status = status
	if err != nil || (!status.Installed && !status.Loaded) {
		return result, err
	}
	conflict := errors.New("无法确认服务注册归属，请先核对并卸载对应服务：" + o.Label)
	if !status.Installed || status.File == "" {
		return result, conflict
	}
	file, err := configsnapshot.Read(status.File)
	if err != nil || file.Path != status.File || !file.Exists || len(file.Content) > 256<<10 {
		return result, conflict
	}
	result.digest = sha256.Sum256(file.Content)
	var args []string
	switch runtime.GOOS {
	case "darwin":
		raw, e := run(ctx, "/usr/bin/plutil", "-convert", "json", "-o", "-", "--", status.File)
		var plist struct {
			Label                string
			ProgramArguments     []string
			EnvironmentVariables map[string]string
		}
		if e != nil || json.Unmarshal(raw, &plist) != nil || plist.Label != o.Label || !sameLaunchdPath(plist.EnvironmentVariables["AIH_HOME_DIR"], o.Home) || len(plist.ProgramArguments) == 0 {
			return result, conflict
		}
		raw, e = run(ctx, "/bin/launchctl", "print", launchdDomain()+"/"+o.Label)
		if status.Loaded {
			if e != nil || !matchesLoadedClipboardJob(string(raw), status.File, o.Home, plist.ProgramArguments) {
				return result, conflict
			}
		} else if e == nil || !missingClipboardLaunchdJob(raw, e, o.Label) {
			return result, conflict
		}
		args = plist.ProgramArguments
		if len(args) > 3 && args[0] == stableApp(o) && args[1] == "--service" && args[2] == "--" {
			args = args[3:]
		} else if len(args) > 2 && args[0] == stableLauncher(o) && args[1] == "--" {
			args = args[2:]
		}
	case "linux":
		// AIH writes one quoted token per argument. Reject overrides and
		// ambiguous syntax rather than interpreting arbitrary systemd commands.
		path, e := run(ctx, "systemctl", "--user", "show", "-p", "FragmentPath", "--value", o.Label+".service")
		if e != nil || strings.TrimSpace(string(path)) != status.File {
			return result, conflict
		}
		extra, e := run(ctx, "systemctl", "--user", "show", "-p", "DropInPaths", "--value", o.Label+".service")
		if e != nil || len(bytes.TrimSpace(extra)) != 0 {
			return result, conflict
		}
		for _, property := range []string{"NeedDaemonReload", "ExecStart"} {
			value, e := run(ctx, "systemctl", "--user", "show", "-p", property, "--value", o.Label+".service")
			if e != nil || property == "NeedDaemonReload" && strings.TrimSpace(string(value)) != "no" {
				return result, conflict
			}
			if property == "ExecStart" && !strings.HasPrefix(strings.TrimSpace(string(value)), "{ path="+o.ServerBinary+" ;") {
				return result, conflict
			}
		}
		effective, e := run(ctx, "systemctl", "--user", "show", "-p", "Environment", "--value", o.Label+".service")
		if e != nil || strings.Count(string(effective), "AIH_HOME_DIR=") != 1 || !slices.Contains(strings.Fields(string(effective)), "AIH_HOME_DIR="+o.Home) {
			return result, conflict
		}
		found := false
		for line := range strings.SplitSeq(string(file.Content), "\n") {
			key, _, _ := strings.Cut(line, "=")
			switch strings.TrimSpace(key) {
			case "EnvironmentFile", "PassEnvironment", "UnsetEnvironment", "ExecStartPre", "ExecStartPost", "ExecStop", "ExecStopPost":
				return result, conflict
			case "Environment":
				value, ok := strings.CutPrefix(line, "Environment=")
				if !ok {
					return result, conflict
				}
				decoded, e := strconv.Unquote(value)
				if e != nil || strings.Contains(decoded, "AIH_HOME_DIR=") && line != "Environment="+systemdQuote("AIH_HOME_DIR="+o.Home) {
					return result, conflict
				}
			}
			if strings.HasPrefix(line, `Environment="AIH_HOME_DIR=`) {
				if found || line != "Environment="+systemdQuote("AIH_HOME_DIR="+o.Home) {
					return result, conflict
				}
				found = true
			}
			if cmd, ok := strings.CutPrefix(line, "ExecStart="); ok {
				if args != nil {
					return result, conflict
				}
				for cmd != "" {
					q, e := strconv.QuotedPrefix(cmd)
					if e != nil {
						return result, conflict
					}
					arg, e := strconv.Unquote(q)
					if e != nil {
						return result, conflict
					}
					args = append(args, strings.ReplaceAll(arg, "%%", "%"))
					cmd = strings.TrimSpace(cmd[len(q):])
				}
			}
		}
		if !found {
			return result, conflict
		}
	default:
		return result, ErrUnsupportedPlatform
	}
	if !serviceCommandMatches(o, args) || args[0] != o.ServerBinary {
		return result, conflict
	}
	result.Binary = args[0]
	result.SystemProxy = slices.Contains(args, "--system")
	return result, nil
}

func (r Registration) Remove(ctx context.Context, o Options, beforeStop, afterStop func() error) error {
	current, err := OwnedRegistration(ctx, o)
	if err != nil {
		return err
	}
	if current.digest != r.digest || current.Loaded != r.Loaded || current.PID != r.PID || current.File != r.File {
		return errors.New("服务身份发生变化，请重新预览")
	}
	// Take any short-lived work reservation only after the potentially slow
	// service manager lookups. No external changes precede this callback.
	if beforeStop != nil {
		if err = beforeStop(); err != nil {
			return err
		}
	}
	if current.Loaded {
		if err = StopWithMode(ctx, o, false); err != nil {
			return err
		}
	}
	if afterStop != nil {
		if err := afterStop(); err != nil {
			return err
		}
	}
	stopped, err := OwnedRegistration(ctx, o)
	if err != nil {
		return err
	}
	if stopped.Loaded || stopped.PID > 0 || stopped.digest != r.digest || stopped.File != r.File || r.PID > 0 && processAlive(r.PID) {
		return errors.New("服务仍在运行或已变化，未移除注册")
	}
	if runtime.GOOS == "linux" {
		if _, err = run(ctx, "systemctl", "--user", "disable", o.Label+".service"); err != nil {
			return err
		}
	}
	_, err = configsnapshot.Update(r.File, func(s configsnapshot.Snapshot) ([]byte, bool, error) {
		if s.Path != r.File || sha256.Sum256(s.Content) != r.digest {
			return nil, false, configsnapshot.ErrChanged
		}
		return nil, true, nil
	})
	if err != nil {
		return err
	}
	if runtime.GOOS == "linux" {
		if _, err = run(ctx, "systemctl", "--user", "daemon-reload"); err != nil {
			return err
		}
	}
	after, err := StatusFor(ctx, o)
	if err != nil {
		return err
	}
	if after.Loaded || after.Installed {
		return errors.New("服务仍然存在")
	}
	return nil
}
