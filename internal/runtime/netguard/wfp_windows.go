//go:build windows

package netguard

import (
	"bufio"
	"context"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"sync"
	"syscall"

	"golang.org/x/sys/windows"
	"time"
)

const (
	wfpDevicePath       = `\\.\AihNetGuard`
	wfpIoctlSetPIDs     = 0x222004
	wfpIoctlGetStatus   = 0x222008
	wfpIoctlSetRedirect = 0x22200C
	// SIO_QUERY_WFP_CONNECTION_REDIRECT_CONTEXT from mstcpip.h.
	wfpQueryRedirectContext = 0x980000DD
	wfpQueryRedirectRecords = 0x980000DC
	wfpSetRedirectRecords   = 0x980000DE
	wfpMaxPIDs              = 512
	wfpProcessPollInterval  = 250 * time.Millisecond
)

// WFPGuard is the strict Windows backend. It talks to the aih-netguard WFP
// callout driver, which blocks ALE_AUTH_CONNECT for the supplied PIDs while
// permitting loopback (the instance's proxy listener and AIH's local
// gateway/OAuth callbacks).
//
// DNS note: Windows resolves names through Dnscache (svchost); those queries
// carry svchost's PID, not the instance's. Per-process enforcement therefore
// cannot stop resolver traffic at this layer — that belongs to the Phase 5
// DNS policy.
//
// The driver keeps one global PID set, so the process-wide controller unions
// the process trees of every live guard and pushes the union on each change.
type WFPGuard struct {
	options Options

	mu        sync.Mutex
	pids      map[int]uint64
	roots     map[int]uint64
	watcher   context.CancelFunc
	active    bool
	status    GuardStatus
	dnsBridge *DoHBridge

	redirectListener net.Listener
	redirectPort     uint16
}

type wfpController struct {
	mu     sync.Mutex
	handle syscall.Handle
	guards map[*WFPGuard]struct{}
}

var (
	wfpControllerMu   sync.Mutex
	wfpControllerInst *wfpController
)

// NewWFPGuard creates a strict guard backed by the WFP callout driver. It
// fails when the driver device is not present (driver not installed, not
// started, or AIH is not running as administrator).
func NewWFPGuard(options Options) (Guard, error) {
	if options.Policy.Mode != ModeStrict {
		return NewNoop(options), nil
	}
	if err := options.Policy.Validate(options.ProxyURL); err != nil {
		return nil, err
	}
	controller, err := sharedWFPController()
	if err != nil {
		return nil, err
	}
	guard := &WFPGuard{
		options: options,
		pids:    make(map[int]uint64),
		roots:   make(map[int]uint64),
		status: GuardStatus{
			Mode:    ModeStrict,
			Backend: "wfp",
			DNSMode: options.Policy.DNS,
		},
	}
	controller.register(guard)
	return guard, nil
}

// sharedWFPController returns the process-wide driver handle, opening it on
// first use. The handle stays open for the process lifetime: an empty PID set
// means the driver blocks nothing, and keeping it avoids reopen races while
// multiple guards start and stop.
func sharedWFPController() (*wfpController, error) {
	wfpControllerMu.Lock()
	defer wfpControllerMu.Unlock()
	if wfpControllerInst != nil {
		return wfpControllerInst, nil
	}
	handle, err := openWFPDevice()
	if err != nil {
		return nil, err
	}
	wfpControllerInst = &wfpController{
		handle: handle,
		guards: make(map[*WFPGuard]struct{}),
	}
	return wfpControllerInst, nil
}

func currentWFPController() *wfpController {
	wfpControllerMu.Lock()
	defer wfpControllerMu.Unlock()
	return wfpControllerInst
}

func openWFPDevice() (syscall.Handle, error) {
	path, err := syscall.UTF16PtrFromString(wfpDevicePath)
	if err != nil {
		return 0, err
	}
	handle, err := syscall.CreateFile(
		path,
		syscall.GENERIC_READ|syscall.GENERIC_WRITE,
		0,
		nil,
		syscall.OPEN_EXISTING,
		0,
		0,
	)
	if err != nil {
		return 0, fmt.Errorf("打开 %s 失败（驱动未安装/未启动或缺少管理员权限）: %w", wfpDevicePath, err)
	}
	return handle, nil
}

// wfpDeviceAvailable reports whether the driver device can be opened. It is
// used to choose the strict backend without forcing the WFP path.
func wfpDeviceAvailable() bool {
	handle, err := openWFPDevice()
	if err != nil {
		return false
	}
	_ = syscall.CloseHandle(handle)
	return true
}

func (controller *wfpController) register(guard *WFPGuard) {
	controller.mu.Lock()
	controller.guards[guard] = struct{}{}
	controller.mu.Unlock()
}

func (controller *wfpController) unregister(guard *WFPGuard) {
	controller.mu.Lock()
	delete(controller.guards, guard)
	controller.mu.Unlock()
	_ = controller.applyUnion()
}

// applyUnion pushes the union of all guard process sets to the driver.
func (controller *wfpController) applyUnion() error {
	controller.mu.Lock()
	union := make(map[int]struct{})
	for guard := range controller.guards {
		guard.mu.Lock()
		for pid := range guard.pids {
			union[pid] = struct{}{}
		}
		guard.mu.Unlock()
	}
	pids := make([]int, 0, len(union))
	for pid := range union {
		pids = append(pids, pid)
	}
	controller.mu.Unlock()
	return controller.setPIDs(pids)
}

func (controller *wfpController) setPIDs(pids []int) error {
	if len(pids) > wfpMaxPIDs {
		pids = pids[:wfpMaxPIDs]
	}
	input := make([]byte, 4+4*len(pids))
	binary.LittleEndian.PutUint32(input[:4], uint32(len(pids)))
	for index, pid := range pids {
		binary.LittleEndian.PutUint32(input[4+4*index:], uint32(pid))
	}
	if err := deviceIoControl(controller.handle, wfpIoctlSetPIDs, input, nil); err != nil {
		return fmt.Errorf("设置 WFP PID 集合失败: %w", err)
	}
	return nil
}

func (controller *wfpController) status() (count uint32, blocked uint32, err error) {
	output := make([]byte, 28)
	if err := deviceIoControl(controller.handle, wfpIoctlGetStatus, nil, output); err != nil {
		return 0, 0, err
	}
	count = binary.LittleEndian.Uint32(output[:4])
	blocked = binary.LittleEndian.Uint32(output[4:8])
	if strings.TrimSpace(os.Getenv("AIH_NETGUARD_DEBUG")) != "" {
		fmt.Fprintf(os.Stderr, "wfp dbg remoteType=%d remote=%08x localType=%d local=%08x pid=%d\n",
			binary.LittleEndian.Uint32(output[8:12]), binary.LittleEndian.Uint32(output[12:16]),
			binary.LittleEndian.Uint32(output[16:20]), binary.LittleEndian.Uint32(output[20:24]),
			binary.LittleEndian.Uint32(output[24:28]))
	}
	return count, blocked, nil
}

func deviceIoControl(handle syscall.Handle, code uint32, input []byte, output []byte) error {
	var inPtr *byte
	if len(input) > 0 {
		inPtr = &input[0]
	}
	var outPtr *byte
	if len(output) > 0 {
		outPtr = &output[0]
	}
	var returned uint32
	if err := syscall.DeviceIoControl(handle, code, inPtr, uint32(len(input)), outPtr, uint32(len(output)), &returned, nil); err != nil {
		return err
	}
	if len(output) > 0 && returned < uint32(len(output)) {
		return fmt.Errorf("设备返回数据不足: %d < %d", returned, len(output))
	}
	return nil
}

func (guard *WFPGuard) Start(context.Context) error {
	if guard == nil {
		return errors.New("netguard: nil guard")
	}
	guard.mu.Lock()
	guard.active = true
	guard.status.Active = true
	if os.Getenv("AIH_NETGUARD_TRANSPARENT") == "1" && guard.options.ProxyURL != "" {
		if err := guard.startRedirect(); err != nil {
			guard.status.Active = false
			return err
		}
	}
	if guard.options.Policy.DNS == DNSBridge && guard.options.ProxyURL != "" {
		bridge, err := NewDoHBridge(guard.options.ProxyURL, "https://1.1.1.1/dns-query")
		if err != nil {
			guard.status.Active = false
			if guard.dnsBridge != nil {
				_ = guard.dnsBridge.Close()
				guard.dnsBridge = nil
			}
			return err
		}
		guard.dnsBridge = bridge
		guard.status.DNSAddr = bridge.Addr()
	}
	guard.mu.Unlock()
	return nil
}

func (guard *WFPGuard) startRedirect() error {
	listener, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		return err
	}
	port := uint16(listener.Addr().(*net.TCPAddr).Port)
	controller, err := sharedWFPController()
	if err != nil {
		_ = listener.Close()
		return err
	}
	input := make([]byte, 8)
	binary.LittleEndian.PutUint32(input[0:4], uint32(port))
	binary.LittleEndian.PutUint32(input[4:8], uint32(os.Getpid()))
	if err := deviceIoControl(controller.handle, wfpIoctlSetRedirect, input, nil); err != nil {
		_ = listener.Close()
		return err
	}
	guard.redirectListener = listener
	guard.redirectPort = port
	go guard.acceptRedirects(listener)
	return nil
}

// redirectDestination reads the original destination stored by the driver in
// localRedirectContext (address/port/family, 8 bytes).
func redirectDestination(conn net.Conn) (net.IP, uint16, bool) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return nil, 0, false
	}
	raw, err := tcpConn.SyscallConn()
	if err != nil {
		return nil, 0, false
	}
	context := make([]byte, 8)
	var returned uint32
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = windows.WSAIoctl(windows.Handle(fd), wfpQueryRedirectContext, nil, 0, &context[0], uint32(len(context)), &returned, nil, 0)
	}); err != nil {
		return nil, 0, false
	}
	if ioctlErr != nil || returned < 8 {
		return nil, 0, false
	}
	ip := net.IPv4(context[3], context[2], context[1], context[0])
	port := binary.LittleEndian.Uint16(context[4:6])
	return ip, port, true
}

func redirectRecords(conn net.Conn) ([]byte, error) {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return nil, errors.New("not a TCP connection")
	}
	raw, err := tcpConn.SyscallConn()
	if err != nil {
		return nil, err
	}
	var size uint32
	var firstErr error
	if err := raw.Control(func(fd uintptr) {
		firstErr = windows.WSAIoctl(windows.Handle(fd), wfpQueryRedirectRecords, nil, 0, nil, 0, &size, nil, 0)
	}); err != nil {
		return nil, err
	}
	if size == 0 {
		size = 65536
	}
	buffer := make([]byte, size)
	var returned uint32
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = windows.WSAIoctl(windows.Handle(fd), wfpQueryRedirectRecords, nil, 0, &buffer[0], uint32(len(buffer)), &returned, nil, 0)
	}); err != nil {
		return nil, err
	}
	if ioctlErr != nil {
		return nil, fmt.Errorf("query records: %w (size probe: %v)", ioctlErr, firstErr)
	}
	if returned == 0 {
		return nil, errors.New("empty redirect records")
	}
	return buffer[:returned], nil
}

func dialProxyConnectWithRecords(proxyURL, target string, records []byte) (net.Conn, error) {
	endpoint, err := url.Parse(proxyURL)
	if err != nil || endpoint.Host == "" {
		return nil, errors.New("代理 URL 无效")
	}
	conn, err := dialProxySocket(endpoint.Host, records)
	if err != nil {
		return nil, err
	}
	request := "CONNECT " + target + " HTTP/1.1\r\nHost: " + target + "\r\n\r\n"
	if _, err := conn.Write([]byte(request)); err != nil {
		_ = conn.Close()
		return nil, err
	}
	reader := bufio.NewReader(conn)
	response, err := http.ReadResponse(reader, &http.Request{Method: http.MethodConnect})
	if err != nil {
		_ = conn.Close()
		return nil, err
	}
	if response.StatusCode != http.StatusOK {
		_ = conn.Close()
		return nil, fmt.Errorf("代理 CONNECT 返回 %s", response.Status)
	}
	return conn, nil
}

// dialProxySocket uses the legacy connect path so WFP redirect records are
// honored; Go's ConnectEx path is rejected by the redirect association.
func dialProxySocket(address string, records []byte) (net.Conn, error) {
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, err
	}
	port, err := strconv.Atoi(portText)
	if err != nil {
		return nil, err
	}
	ips, err := net.LookupIP(host)
	if err != nil {
		return nil, err
	}
	var target net.IP
	for _, ip := range ips {
		if v4 := ip.To4(); v4 != nil {
			target = v4
			break
		}
	}
	if target == nil {
		return nil, errors.New("代理地址没有 IPv4")
	}
	handle, err := windows.WSASocket(windows.AF_INET, windows.SOCK_STREAM, windows.IPPROTO_TCP, nil, 0, windows.WSA_FLAG_OVERLAPPED)
	if err != nil {
		return nil, err
	}
	if len(records) > 0 {
		var returned uint32
		if err := windows.WSAIoctl(handle, wfpSetRedirectRecords, &records[0], uint32(len(records)), nil, 0, &returned, nil, 0); err != nil {
			_ = windows.Closesocket(handle)
			return nil, fmt.Errorf("set redirect records: %w", err)
		}
	}
	sockaddr := &windows.SockaddrInet4{Port: port}
	copy(sockaddr.Addr[:], target)
	if err := windows.Connect(handle, sockaddr); err != nil {
		_ = windows.Closesocket(handle)
		return nil, fmt.Errorf("connect proxy: %w", err)
	}
	file := os.NewFile(uintptr(handle), "aih-proxy")
	conn, err := net.FileConn(file)
	_ = file.Close()
	if err != nil {
		return nil, err
	}
	return conn, nil
}

func applyRedirectRecords(conn net.Conn, records []byte) error {
	tcpConn, ok := conn.(*net.TCPConn)
	if !ok {
		return errors.New("redirect records 需要 TCP 连接")
	}
	raw, err := tcpConn.SyscallConn()
	if err != nil {
		return err
	}
	var returned uint32
	var ioctlErr error
	if err := raw.Control(func(fd uintptr) {
		ioctlErr = windows.WSAIoctl(windows.Handle(fd), wfpSetRedirectRecords, &records[0], uint32(len(records)), nil, 0, &returned, nil, 0)
	}); err != nil {
		return err
	}
	return ioctlErr
}

func (guard *WFPGuard) acceptRedirects(listener net.Listener) {
	for {
		conn, err := listener.Accept()
		if err != nil {
			return
		}
		if strings.TrimSpace(os.Getenv("AIH_NETGUARD_DEBUG")) != "" {
			fmt.Fprintf(os.Stderr, "wfp redirect accept %s\n", conn.RemoteAddr())
		}
		ip, port, ok := redirectDestination(conn)
		if !ok {
			_ = conn.Close()
			continue
		}
		records, recordErr := redirectRecords(conn)
		if strings.TrimSpace(os.Getenv("AIH_NETGUARD_DEBUG")) != "" {
			fmt.Fprintf(os.Stderr, "wfp redirect records len=%d err=%v\n", len(records), recordErr)
		}
		target := net.JoinHostPort(ip.String(), fmt.Sprintf("%d", port))
		upstream, err := dialProxyConnectWithRecords(guard.options.ProxyURL, target, records)
		if err != nil {
			if strings.TrimSpace(os.Getenv("AIH_NETGUARD_DEBUG")) != "" {
				fmt.Fprintf(os.Stderr, "wfp redirect upstream failed %s: %v\n", target, err)
			}
			_ = conn.Close()
			continue
		}
		go func() {
			_, _ = io.Copy(upstream, conn)
			_ = upstream.Close()
			_ = conn.Close()
		}()
		go func() {
			_, _ = io.Copy(conn, upstream)
		}()
	}
}

func (guard *WFPGuard) SetProcessTree(ctx context.Context, rootPID int, pids []int) error {
	if guard == nil {
		return errors.New("netguard: nil guard")
	}
	guard.mu.Lock()
	if rootPID > 0 {
		created, _ := processCreateTime(rootPID)
		guard.roots[rootPID] = created
		guard.pids[rootPID] = created
	}
	for _, pid := range pids {
		if pid > 0 {
			created, _ := processCreateTime(pid)
			guard.pids[pid] = created
		}
	}
	startWatcher := guard.watcher == nil && (len(guard.roots) > 0 || len(guard.pids) > 0) && ctx != nil
	var watcherCtx context.Context
	var cancel context.CancelFunc
	if startWatcher {
		watcherCtx, cancel = context.WithCancel(ctx)
		guard.watcher = cancel
	}
	guard.status.ProtectedPIDs = len(guard.pids)
	guard.mu.Unlock()

	if startWatcher {
		go guard.trackProcessTree(watcherCtx)
	}
	controller, err := sharedWFPController()
	if err != nil {
		return err
	}
	return controller.applyUnion()
}

// trackProcessTree polls the Windows process snapshot and adds all descendants
// of the root PID, covering helpers spawned after the launch.
func (guard *WFPGuard) trackProcessTree(ctx context.Context) {
	ticker := time.NewTicker(wfpProcessPollInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			guard.refreshDescendants()
		}
	}
}

func (guard *WFPGuard) refreshDescendants() {
	guard.mu.Lock()
	changed := guard.pruneLocked()
	roots := make([]int, 0, len(guard.roots))
	for root := range guard.roots {
		roots = append(roots, root)
	}
	active := guard.active
	guard.mu.Unlock()
	if len(roots) == 0 || !active {
		if changed {
			guard.applyUnion()
		}
		return
	}
	var children []int
	for _, root := range roots {
		children = append(children, descendantPIDs(root)...)
	}
	if len(children) == 0 {
		if changed {
			guard.applyUnion()
		}
		return
	}
	guard.mu.Lock()
	for _, pid := range children {
		if _, exists := guard.pids[pid]; !exists {
			created, _ := processCreateTime(pid)
			guard.pids[pid] = created
			changed = true
		}
	}
	guard.status.ProtectedPIDs = len(guard.pids)
	guard.mu.Unlock()
	if !changed {
		return
	}
	guard.applyUnion()
}

// pruneLocked drops PIDs whose process exited or whose PID was reused. The
// caller holds guard.mu.
func (guard *WFPGuard) pruneLocked() bool {
	changed := false
	for pid, created := range guard.roots {
		if !processStillMatches(pid, created) {
			delete(guard.roots, pid)
			delete(guard.pids, pid)
			changed = true
		}
	}
	for pid, created := range guard.pids {
		if !processStillMatches(pid, created) {
			delete(guard.pids, pid)
			changed = true
		}
	}
	return changed
}

func (guard *WFPGuard) applyUnion() {
	if controller := currentWFPController(); controller != nil {
		if err := controller.applyUnion(); err != nil {
			guard.mu.Lock()
			guard.status.LastError = err.Error()
			guard.mu.Unlock()
		}
	}
}

func (guard *WFPGuard) Stop(context.Context) error {
	if guard == nil {
		return errors.New("netguard: nil guard")
	}
	guard.mu.Lock()
	if guard.watcher != nil {
		guard.watcher()
		guard.watcher = nil
	}
	guard.active = false
	guard.status.Active = false
	if guard.redirectListener != nil {
		_ = guard.redirectListener.Close()
		guard.redirectListener = nil
	}
	if guard.redirectPort != 0 {
		if controller := currentWFPController(); controller != nil {
			input := make([]byte, 8)
			_ = deviceIoControl(controller.handle, wfpIoctlSetRedirect, input, nil)
		}
		guard.redirectPort = 0
	}
	guard.pids = make(map[int]uint64)
	guard.roots = make(map[int]uint64)
	guard.status.ProtectedPIDs = 0
	guard.mu.Unlock()
	if controller := currentWFPController(); controller != nil {
		controller.unregister(guard)
	}
	return nil
}

func (guard *WFPGuard) Status() GuardStatus {
	guard.mu.Lock()
	status := guard.status
	guard.mu.Unlock()
	if controller := currentWFPController(); controller != nil {
		if count, blocked, err := controller.status(); err == nil {
			status.Blocked = uint64(blocked)
			if status.ProtectedPIDs == 0 {
				status.ProtectedPIDs = int(count)
			}
		} else {
			status.LastError = err.Error()
		}
	}
	return status
}

func (guard *WFPGuard) Audit(context.Context) (Audit, error) {
	return Audit{
		DNSMode: guard.options.Policy.DNS,
		Notes: []string{
			"WFP ALE_AUTH_CONNECT blocks external destinations for the instance PID set",
			"loopback is permitted for the instance proxy and AIH local services",
			"Windows Dnscache resolves in svchost; per-PID blocking cannot prove DNS is proxy-side",
		},
	}, nil
}

// strictWindowsBackendName returns the configured backend override.
func strictWindowsBackendName() string {
	return strings.ToLower(strings.TrimSpace(os.Getenv("AIH_NETGUARD_BACKEND")))
}
