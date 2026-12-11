package remotedesktop

import (
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// A running encoder may belong to a different Windows session from AIH and
// the user's RDP desktop. Network health cannot prove those pixels are shared.
func inspectCaptureSession() *CaptureSessionInfo {
	var own uint32
	if windows.ProcessIdToSessionId(windows.GetCurrentProcessId(), &own) != nil {
		return nil
	}
	console := windows.WTSGetActiveConsoleSessionId()
	snapshot, err := windows.CreateToolhelp32Snapshot(windows.TH32CS_SNAPPROCESS, 0)
	if err != nil {
		return nil
	}
	defer windows.CloseHandle(snapshot)
	var entry windows.ProcessEntry32
	entry.Size = uint32(unsafe.Sizeof(entry))
	host, found, ambiguous := uint32(0), false, false
	locked := make(map[uint32]bool)
	for err = windows.Process32First(snapshot, &entry); err == nil; err = windows.Process32Next(snapshot, &entry) {
		name := strings.ToLower(windows.UTF16ToString(entry.ExeFile[:]))
		if name != "sunshine.exe" && name != "apollo.exe" && name != "logonui.exe" {
			continue
		}
		var session uint32
		if windows.ProcessIdToSessionId(entry.ProcessID, &session) != nil {
			continue
		}
		if name == "logonui.exe" {
			locked[session] = true
			continue
		}
		if found && host != session {
			ambiguous = true
		}
		if !found || session == console {
			host = session
		}
		found = true
	}
	if !found {
		return nil
	}
	result := &CaptureSessionInfo{ServerSessionID: own, ConsoleSessionID: console, HostSessionID: host, State: "same-session"}
	switch {
	case ambiguous:
		result.State, result.Detail = "unknown", "检测到多个采集会话，请确认实际宿主进程"
	case locked[host]:
		result.State, result.Detail = "login-screen", "采集会话正在显示登录界面，请在 Windows 控制台登录或解锁后再验收画面"
	case own != 0 && own != host:
		result.State, result.Detail = "different-session", "AIH 与采集宿主位于不同 Windows 会话；当前 RDP 桌面可能不会出现在串流中"
	}
	return result
}
