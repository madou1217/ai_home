package main

import (
	"fmt"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
)

func renderWorkspaceStorageHUD(runtime commandRuntime, profile remotefs.NativeStorageProfile) bool {
	return renderOperationHUD(runtime, "工作区存储诊断", "本机预检", []cliKV{{"运行时", profile.Runtime}, {"后端", profile.Backend}, {"文件系统", profile.Filesystem}, {"Mount ID", fmt.Sprint(profile.MountID)}}, []string{"这是本机存储诊断，不是写入或运行时验收结果。"})
}

func renderWorkspaceWSLListHUD(runtime commandRuntime, items []wslhost.Distribution) bool {
	h, ok := newCLIHUD(runtime, "WSL 发行版", fmt.Sprint(len(items)))
	if !ok {
		return false
	}
	if len(items) == 0 {
		h.Empty("没有安装 WSL 发行版")
	}
	for _, item := range items {
		state := item.State
		if item.Default {
			state += " · 默认"
		}
		h.Section(item.Name, state)
		h.ReportFields([]cliKV{{"发行版", item.Name}, {"状态", item.State}, {"WSL 版本", fmt.Sprint(item.Version)}})
	}
	h.WriteTo(runtime.stdout)
	return true
}

func renderWorkspaceWSLInspectHUD(runtime commandRuntime, info wslhost.RuntimeInfo) bool {
	h, ok := newCLIHUD(runtime, "WSL 预检", info.Distribution.Name)
	if !ok {
		return false
	}
	h.Section("运行时", "")
	h.ReportFields([]cliKV{{"发行版", info.Distribution.Name}, {"检查前状态", info.Distribution.State}, {"WSL 版本", fmt.Sprint(info.Distribution.Version)}, {"运行时", info.Runtime}, {"内核", info.KernelRelease}, {"架构", info.Architecture}})
	h.Section("执行边界", "")
	h.ReportFields([]cliKV{{"用户命名空间", fmt.Sprint(info.UserNamespaces)}, {"进程组工具可信", fmt.Sprint(info.ProcessGroupControl)}, {"系统布局可信", fmt.Sprint(info.SystemLayoutTrusted)}, {"Bubblewrap", info.BubblewrapPath}, {"Bubblewrap 可信", fmt.Sprint(info.BubblewrapTrusted)}, {"沙箱探针", fmt.Sprint(info.BubblewrapSandbox)}, {"执行预检", fmt.Sprint(info.ExecutionReady)}, {"FUSE 前提就绪", fmt.Sprint(info.ExecutionBoundaryReady)}, {"FUSE 设备", fmt.Sprint(info.FUSEDeviceReady)}, {"Interop 已禁用", fmt.Sprint(info.InteropDisabled)}, {"WSL Gateway", info.WSLGateway}})
	if info.ExecutionBoundaryBlocker != "" {
		h.ReportText("RemoteExec blocker: " + info.ExecutionBoundaryBlocker)
	}
	h.Section("存储", "")
	h.ReportFields([]cliKV{{"DrvFS 已验证", fmt.Sprint(info.DrvFSVerified)}, {"工作区 Linux 路径", info.WorkspaceRootLinux}, {"状态 Linux 路径", info.StateDirLinux}, {"工作区文件系统", info.WorkspaceFilesystem}})
	if info.StartedForInspection {
		h.ReportText("本次检查启动了此前停止的发行版；检查后未自动终止。")
	}
	h.WriteTo(runtime.stdout)
	return true
}
