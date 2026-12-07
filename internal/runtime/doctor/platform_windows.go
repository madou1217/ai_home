//go:build windows

package doctor

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"

	"golang.org/x/sys/windows"
)

func queryWinFspLauncher() (uint32, error) {
	manager, err := windows.OpenSCManager(nil, nil, windows.SC_MANAGER_CONNECT)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(manager)
	name, _ := windows.UTF16PtrFromString("WinFsp.Launcher")
	service, err := windows.OpenService(manager, name, windows.SERVICE_QUERY_STATUS)
	if err != nil {
		return 0, err
	}
	defer windows.CloseServiceHandle(service)
	var status windows.SERVICE_STATUS
	err = windows.QueryServiceStatus(service, &status)
	return status.CurrentState, err
}

// A slow local service manager must not hold up the rest of the doctor report.
func winFspLauncherStatus(ctx context.Context) (uint32, error) {
	type result struct {
		state uint32
		err   error
	}
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	done := make(chan result, 1)
	go func() {
		state, err := queryWinFspLauncher()
		done <- result{state, err}
	}()
	select {
	case info := <-done:
		return info.state, info.err
	case <-ctx.Done():
		return 0, ctx.Err()
	}
}

func checkPlatformWorkspaceReadiness(ctx context.Context, _ string) CheckResult {
	res := CheckResult{
		ID:       "workspace.fuse_sandbox",
		Category: "workspace",
		Name:     "Workspace Connector / WinFsp & WSL2",
		Status:   StatusPass,
	}
	winfspDLL := ""
	for _, candidate := range []string{
		`C:\Program Files (x86)\WinFsp\bin\winfsp-x64.dll`,
		`C:\Program Files\WinFsp\bin\winfsp-x64.dll`,
	} {
		if _, err := os.Stat(candidate); err == nil {
			winfspDLL = candidate
			break
		}
	}
	wslPath, wslErr := exec.LookPath("wsl.exe")
	res.Details = map[string]any{"winfspDll": winfspDLL, "wslPath": wslPath}
	var notes []string
	var hints []string
	state, queryErr := winFspLauncherStatus(ctx)
	switch {
	case errors.Is(queryErr, windows.ERROR_SERVICE_DOES_NOT_EXIST):
		res.Details["winfspLauncherRunning"] = false
		notes = append(notes, "WinFsp.Launcher not installed")
		hints = append(hints, "install WinFsp (winget install WinFsp.WinFsp) for Windows FUSE mounts")
	case queryErr != nil:
		res.Details["winfspLauncherQueryError"] = queryErr.Error()
		notes = append(notes, "WinFsp.Launcher status could not be queried: "+queryErr.Error())
		hints = append(hints, "check service status with an account that can query WinFsp.Launcher")
	default:
		res.Details["winfspLauncherState"] = state
		res.Details["winfspLauncherRunning"] = state == windows.SERVICE_RUNNING
		if state == windows.SERVICE_STOPPED {
			notes = append(notes, "WinFsp.Launcher service stopped")
			hints = append(hints, "start WinFsp.Launcher service (sc start WinFsp.Launcher)")
		} else if state != windows.SERVICE_RUNNING {
			notes = append(notes, fmt.Sprintf("WinFsp.Launcher service state %d", state))
			hints = append(hints, "check WinFsp.Launcher service status")
		}
	}
	if wslErr != nil {
		notes = append(notes, "wsl.exe unavailable")
		hints = append(hints, "enable WSL2 (wsl --install) for isolated RemoteExec/RemotePTY")
	}
	if len(notes) > 0 {
		res.Status = StatusWarn
		res.Summary = strings.Join(notes, ", ")
		res.Remediation = strings.Join(hints, "; ")
		return res
	}
	res.Summary = fmt.Sprintf("WinFsp.Launcher running, wsl.exe ready (%s)", wslPath)
	return res
}
