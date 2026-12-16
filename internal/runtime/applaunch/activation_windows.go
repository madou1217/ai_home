package applaunch

import (
	"fmt"
	"runtime"
	"strings"
	"syscall"
	"time"
	"unsafe"

	"golang.org/x/sys/windows"
)

// IApplicationActivationManager::ActivateApplication returns the actual PID
// of a packaged app, including when Windows reuses a suspended instance.
// Neither a shell launcher PID nor the '!App' part of an AUMID identifies it.
func activatePackage(target string, result *Activation) error {
	id := target[len(`shell:AppsFolder\`):]
	name, err := windows.UTF16PtrFromString(id)
	if err != nil {
		return err
	}
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if err := windows.CoInitializeEx(0, windows.COINIT_APARTMENTTHREADED); err != nil && err != syscall.Errno(1) {
		return fmt.Errorf("初始化 Windows 应用激活服务失败: %w", err)
	}
	defer windows.CoUninitialize()
	clsid, _ := windows.GUIDFromString("{45BA127D-10A8-46EA-8AB7-56EA9078943C}")
	iid, _ := windows.GUIDFromString("{2E941141-7F97-4756-BA1D-9DECDE894A3D}")
	type activationManager struct {
		vtable *struct{ query, addRef, release, activate uintptr }
	}
	var manager *activationManager
	const localServer = 4
	hr, _, _ := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance").Call(
		uintptr(unsafe.Pointer(&clsid)), 0, localServer, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&manager)))
	if int32(hr) < 0 || manager == nil {
		return fmt.Errorf("创建 Windows 应用激活服务失败: 0x%08x", uint32(hr))
	}
	defer syscall.SyscallN(manager.vtable.release, uintptr(unsafe.Pointer(manager)))
	started := time.Now().UnixMicro()
	var pid uint32
	hr, _, _ = syscall.SyscallN(manager.vtable.activate, uintptr(unsafe.Pointer(manager)), uintptr(unsafe.Pointer(name)), 0, 0, uintptr(unsafe.Pointer(&pid)))
	if int32(hr) < 0 || pid < 2 {
		return fmt.Errorf("Windows 未能激活应用: 0x%08x", uint32(hr))
	}
	// The desk can stop an instance. Verify the AUMID and creation time on
	// the same kernel handle before giving it ownership of this process.
	handle, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return fmt.Errorf("应用已发起启动，无法核实进程: %w", err)
	}
	defer windows.CloseHandle(handle)
	var actual [512]uint16
	length := uint32(len(actual))
	status, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetApplicationUserModelId").Call(
		uintptr(handle), uintptr(unsafe.Pointer(&length)), uintptr(unsafe.Pointer(&actual[0])))
	if status != 0 || !strings.EqualFold(windows.UTF16ToString(actual[:]), id) {
		return fmt.Errorf("应用已发起启动，无法核实 Windows 包身份 (%d)", status)
	}
	var created, exited, kernel, user windows.Filetime
	if err := windows.GetProcessTimes(handle, &created, &exited, &kernel, &user); err != nil || exited != (windows.Filetime{}) {
		return fmt.Errorf("应用已发起启动，但进程已退出或无法核实")
	}
	var image [32768]uint16
	length = uint32(len(image))
	if err := windows.QueryFullProcessImageName(handle, 0, &image[0], &length); err != nil {
		return fmt.Errorf("应用已发起启动，无法读取进程路径: %w", err)
	}
	stamp := created.Nanoseconds() / 1000
	*result = Activation{PID: int(pid), StartedMicro: stamp, Adopted: stamp < started, Image: windows.UTF16ToString(image[:length])}
	return nil
}
