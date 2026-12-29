package autostart

import (
	"context"
	"errors"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

// TestRealOSServiceManagementE2E 在真实 OS 服务管理器（systemd --user / Task Scheduler / launchd）上
// 验证生命周期与单元文件读写，使用独立隔离 label 与临时目录，测试结束自动卸载清理。
// 默认跳过，只有显式设置 AIH_SERVICE_E2E=1 才运行。
func TestRealOSServiceManagementE2E(t *testing.T) {
	if os.Getenv("AIH_SERVICE_E2E") != "1" {
		t.Skip("set AIH_SERVICE_E2E=1 to run real OS service manager E2E")
	}
	aihgo := strings.TrimSpace(os.Getenv("AIH_SERVICE_E2E_AIHEGO"))
	if aihgo == "" {
		t.Fatal("AIH_SERVICE_E2E_AIHEGO must point to a built aih-go binary for target OS")
	}
	if abs, err := filepath.Abs(aihgo); err == nil {
		aihgo = abs
	}
	if info, err := os.Stat(aihgo); err != nil || info.IsDir() {
		t.Fatalf("aih-go binary unavailable at %s: %v", aihgo, err)
	}

	workRoot, err := os.MkdirTemp("", "aih-svc-e2e-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(workRoot) })

	hostHome := filepath.Join(workRoot, "hosthome")
	home := filepath.Join(workRoot, "aih_home")
	if err := os.MkdirAll(hostHome, 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(filepath.Join(home, "run", "proxy"), 0700); err != nil {
		t.Fatal(err)
	}
	keyFile := filepath.Join(home, "run", "proxy", "management.key")
	if err := os.WriteFile(keyFile, []byte("e2e-test-management-key-123456\n"), 0600); err != nil {
		t.Fatal(err)
	}

	if runtime.GOOS == "linux" {
		// systemctl --user 从真实用户 home（passwd/Manager 环境）发现 unit 目录；
		// 因此单元文件写入真实用户目录但使用带 PID 的独立 label，Home/日志仍全隔离在临时目录，测完卸载清理。
		realHome := strings.TrimSpace(os.Getenv("AIH_SERVICE_E2E_HOST_HOME"))
		if realHome == "" {
			if rh, err := os.UserHomeDir(); err == nil {
				realHome = rh
			}
		}
		// os.UserHomeDir 读取进程 HOME（未改 HOME），返回真实 /home/model。
		hostHome = realHome
		if hostHome == "" {
			t.Fatal("cannot resolve real host home for Linux systemd --user E2E")
		}
		uid := os.Getuid()
		if os.Getenv("XDG_RUNTIME_DIR") == "" {
			t.Setenv("XDG_RUNTIME_DIR", fmt.Sprintf("/run/user/%d", uid))
		}
		if os.Getenv("DBUS_SESSION_BUS_ADDRESS") == "" {
			t.Setenv("DBUS_SESSION_BUS_ADDRESS", fmt.Sprintf("unix:path=/run/user/%d/bus", uid))
		}
	}

	hp := freeLoopbackPort(t)
	sp := freeLoopbackPort(t)
	label := fmt.Sprintf("com.meadeo.ai_home.svcverify%d", os.Getpid())

	args := []string{
		"proxy", "serve",
		"--selector", "auto",
		"--management-key-file", keyFile,
		"--exit-with-parent",
		"--http-port", fmt.Sprint(hp),
		"--socks-port", fmt.Sprint(sp),
	}
	opts := Options{
		Label:               label,
		Home:                home,
		HostHome:            hostHome,
		ServerBinary:        aihgo,
		PreferTaskScheduler: true,
		Args:                args,
		Description:         "AIH proxy service management E2E (isolated)",
		LogFile:             filepath.Join(home, "logs", "e2e-proxy.log"),
		WorkingDir:          filepath.Dir(aihgo),
	}

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
	defer cancel()

	t.Cleanup(func() {
		cctx, ccancel := context.WithTimeout(context.Background(), 25*time.Second)
		defer ccancel()
		_ = StopWithMode(cctx, opts, true)
		_ = Uninstall(cctx, opts)
		cleanupE2EStrayProcesses(workRoot, serveScriptForOptions(opts))
	})

	t.Logf("platform=%s label=%s httpPort=%d socksPort=%d", runtime.GOOS, label, hp, sp)

	// 1. Install real OS service unit
	st, err := Install(ctx, opts)
	if err != nil {
		t.Fatalf("Install failed: %v", err)
	}
	t.Logf("after Install: backend=%s installed=%t loaded=%t pid=%d file=%s", st.Backend, st.Installed, st.Loaded, st.PID, st.File)
	if !st.Installed {
		t.Fatalf("expected Installed=true after Install: %+v", st)
	}

	// 2. Read unit file
	uview, err := ReadUnitFile(ctx, opts)
	if err != nil {
		t.Fatalf("ReadUnitFile failed: %v", err)
	}
	if !uview.Exists || strings.TrimSpace(uview.Content) == "" {
		t.Fatalf("unit file missing or empty: %+v", uview)
	}
	t.Logf("unit file: kind=%s format=%s path=%s len=%d", uview.UnitKind, uview.Format, uview.Path, len(uview.Content))

	// 3. enable autostart
	info, err := ControlService(ctx, opts, "enable")
	if err != nil {
		t.Fatalf("enable failed: %v", err)
	}
	if !info.AutoStartEnabled {
		t.Fatalf("expected AutoStartEnabled=true after enable: %+v", info)
	}

	// 4. start and verify real listening socket
	info, err = ControlService(ctx, opts, "start")
	if err != nil {
		t.Fatalf("start failed: %v", err)
	}
	t.Logf("after start: running=%t pid=%d autoStart=%t", info.Running, info.PID, info.AutoStartEnabled)
	if !info.Running {
		t.Fatalf("expected Running=true after start: %+v", info)
	}
	if !waitTCPPort(hp, true, 12*time.Second) {
		logTail, _ := os.ReadFile(opts.LogFile)
		t.Fatalf("service started but TCP %d not listening; log tail=%s", hp, string(logTail[-min(len(logTail), 1500):]))
	}

	// 5. restart -> still running and listening
	info2, err := ControlService(ctx, opts, "restart")
	if err != nil {
		t.Fatalf("restart failed: %v", err)
	}
	if !info2.Running || !waitTCPPort(hp, true, 12*time.Second) {
		logTail, _ := os.ReadFile(opts.LogFile)
		if len(logTail) > 3000 {
			logTail = logTail[len(logTail)-3000:]
		}
		t.Fatalf("service not running/listening after restart: %+v; LOG TAIL:\n%s", info2, string(logTail))
	}
	t.Logf("after restart: running=%t pid=%d (previous pid=%d)", info2.Running, info2.PID, info.PID)

	// 6. disable autostart must NOT kill running process
	info, err = ControlService(ctx, opts, "disable")
	if err != nil {
		t.Fatalf("disable failed: %v", err)
	}
	if info.AutoStartEnabled {
		t.Fatalf("expected AutoStartEnabled=false after disable: %+v", info)
	}
	if !info.Running {
		t.Fatalf("disable killed running process, must keep running: %+v", info)
	}

	// 7. unit file write with apply=true while running -> reloads & keeps running
	marker := e2eUnitMarker(runtime.GOOS)
	updatedContent := injectUnitMarker(runtime.GOOS, uview.Content, marker)
	if _, err := WriteUnitFile(ctx, opts, updatedContent, true); err != nil {
		t.Fatalf("WriteUnitFile apply=true failed: %v", err)
	}
	afterU, err := ReadUnitFile(ctx, opts)
	if err != nil || !strings.Contains(afterU.Content, marker) {
		t.Fatalf("unit marker not persisted on disk: err=%v", err)
	}
	if !waitTCPPort(hp, true, 15*time.Second) {
		t.Fatal("service port not listening after WriteUnitFile apply=true reload")
	}
	t.Log("WriteUnitFile apply=true persisted and reloaded service cleanly")

	// 8. stop -> not running, port released, unit file preserved on disk (non-destructive!)
	info, err = ControlService(ctx, opts, "stop")
	if err != nil {
		t.Fatalf("stop failed: %v", err)
	}
	if info.Running {
		t.Fatalf("expected Running=false after stop: %+v", info)
	}
	if !waitTCPPort(hp, false, 10*time.Second) {
		t.Fatalf("TCP port %d still accepting connections after stop", hp)
	}
	uAfterStop, err := ReadUnitFile(ctx, opts)
	if err != nil || !uAfterStop.Exists {
		t.Fatalf("stop deleted unit file — must preserve unit/config: err=%v exists=%v", err, uAfterStop.Exists)
	}

	// 9. start again from stopped state -> works
	info, err = ControlService(ctx, opts, "start")
	if err != nil {
		t.Fatalf("second start after stop failed: %v", err)
	}
	if !info.Running || !waitTCPPort(hp, true, 12*time.Second) {
		t.Fatalf("service did not run/listen after restart from stop: %+v", info)
	}

	// 10. stop + disable -> clean final state before cleanup
	if _, err := ControlService(ctx, opts, "stop"); err != nil {
		t.Fatalf("final stop failed: %v", err)
	}
	finalInfo, err := ControlService(ctx, opts, "disable")
	if err != nil {
		t.Fatalf("final disable failed: %v", err)
	}
	if finalInfo.Running || finalInfo.AutoStartEnabled {
		t.Fatalf("expected final stopped+disabled: %+v", finalInfo)
	}
	if !waitTCPPort(hp, false, 10*time.Second) {
		t.Fatalf("TCP port %d still open at end of test", hp)
	}

	// 11. uninstall lifecycle must be rejected by ControlService (non-destructive guard)
	if _, err := ControlService(ctx, opts, "uninstall"); !errors.Is(err, ErrInvalidServiceAction) {
		t.Fatalf("expected ErrInvalidServiceAction for uninstall action, got %v", err)
	}

	// 12. explicit Uninstall removes isolated unit only
	if err := Uninstall(ctx, opts); err != nil {
		t.Fatalf("cleanup Uninstall failed: %v", err)
	}
	t.Log("ALL REAL OS SERVICE MANAGEMENT STEPS PASSED")
}

func freeLoopbackPort(t *testing.T) int {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	p := ln.Addr().(*net.TCPAddr).Port
	_ = ln.Close()
	return p
}

func waitTCPPort(port int, wantOpen bool, budget time.Duration) bool {
	deadline := time.Now().Add(budget)
	for {
		conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 500*time.Millisecond)
		open := err == nil
		if open {
			_ = conn.Close()
		}
		if open == wantOpen {
			return true
		}
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(200 * time.Millisecond)
	}
}

func serveScriptForOptions(options Options) string {
	serveScript, _, _, _, _, _ := windowsPaths(options)
	return serveScript
}

func e2eUnitMarker(goos string) string {
	switch goos {
	case "darwin", "linux":
		return "# e2e-unit-marker-ok"
	default:
		return "rem e2e-unit-marker-ok"
	}
}

func injectUnitMarker(goos, content, marker string) string {
	switch goos {
	case "darwin":
		// Put XML comment under root <plist> so plutil -lint accepts it.
		return strings.Replace(content, "</plist>", "  <!-- "+marker+" -->\n</plist>", 1)
	case "linux":
		return content + "\n" + marker + "\n"
	default:
		return strings.Replace(content, "@echo off", "@echo off\r\n@"+marker, 1)
	}
}
