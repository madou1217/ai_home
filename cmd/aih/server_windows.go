//go:build windows

package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
	"golang.org/x/sys/windows"
)

// windowsServicePID 从服务自己发布的运行态文件里取受管进程 pid。
// 任务计划程序的 /End 只结束任务记录，aih-server 子进程常会继续存活；
// 因此 Windows 的停止/重启必须以进程为单位，而不是以任务为单位。
func windowsServicePID(home string) int {
	raw, err := os.ReadFile(filepath.Join(home, "run", "go-server-runtime.json"))
	if err != nil || len(raw) > 64*1024 {
		return 0
	}
	var identity struct {
		PID int `json:"pid"`
	}
	if json.Unmarshal(raw, &identity) != nil || identity.PID <= 0 {
		return 0
	}
	return identity.PID
}

func windowsProcessAlive(pid int) bool {
	if pid <= 0 {
		return false
	}
	output, err := exec.Command("tasklist", "/FI", fmt.Sprintf("PID eq %d", pid), "/NH").Output()
	if err != nil {
		return false
	}
	return strings.Contains(string(output), strconv.Itoa(pid))
}

// windowsKillPID 强制结束进程树（本机同用户，无提权）。
func windowsKillPID(pid int) {
	if pid <= 0 {
		return
	}
	_ = exec.Command("taskkill", "/PID", strconv.Itoa(pid), "/T", "/F").Run()
}

func windowsWaitPIDGone(pid int, timeout time.Duration) bool {
	if pid <= 0 {
		return true
	}
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if !windowsProcessAlive(pid) {
			return true
		}
		time.Sleep(300 * time.Millisecond)
	}
	return !windowsProcessAlive(pid)
}

// Keep the original process object open across the authenticated shutdown and
// the wait. tasklist can deny a normal user access even to their own server.
func windowsStopServerGracefully(ctx context.Context, home string, configuredPort int, timeout time.Duration) error {
	record, err := serveridentity.Read(home)
	if errors.Is(err, os.ErrNotExist) && !serverReady(ctx, configuredPort) {
		return nil
	}
	if err != nil {
		return fmt.Errorf("cannot confirm the daemon for this AIH_HOME: %w", err)
	}
	host := net.ParseIP(record.Host)
	if host == nil || !host.IsLoopback() || record.Port < 1 || record.Port > 65535 || record.PID < 1 || uint64(record.PID) > 1<<32-1 {
		return errors.New("invalid local daemon identity or listener in runtime record")
	}
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION|windows.SYNCHRONIZE, false, uint32(record.PID))
	if err != nil {
		return fmt.Errorf("cannot open recorded daemon PID %d: %w", record.PID, err)
	}
	defer windows.CloseHandle(handle)
	if err := record.Verify(ctx, home); err != nil {
		return err
	}
	image := make([]uint16, 32768)
	length := uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &length); err != nil {
		return fmt.Errorf("cannot verify recorded daemon image: %w", err)
	}
	if !strings.EqualFold(filepath.Clean(windows.UTF16ToString(image[:length])), filepath.Clean(record.Executable)) {
		return errors.New("running daemon image differs from the AIH_HOME runtime record")
	}
	address := net.JoinHostPort(host.String(), strconv.Itoa(record.Port))
	if err := requestServerShutdown(ctx, address, resolveManagementKey(home)); err != nil {
		return fmt.Errorf("请求服务端优雅退出失败: %w", err)
	}
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	for waitCtx.Err() == nil {
		event, err := windows.WaitForSingleObject(handle, 100)
		if err != nil {
			return fmt.Errorf("wait for daemon PID %d: %w", record.PID, err)
		}
		if event == windows.WAIT_OBJECT_0 {
			return nil
		}
		if event != uint32(windows.WAIT_TIMEOUT) {
			return fmt.Errorf("unexpected process wait result %d for daemon PID %d", event, record.PID)
		}
	}
	return fmt.Errorf("waiting for daemon PID %d: %w", record.PID, waitCtx.Err())
}
