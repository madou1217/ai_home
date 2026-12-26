//go:build windows

package distributioninstall

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf16"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
)

func psQuote(x string) string { return "'" + strings.ReplaceAll(x, "'", "''") + "'" }
func startWindowsService(ctx context.Context, o Options) error {
	// WMI owns the process independently of an SSH session. The autostart
	// adapter owns a VBS launcher; wscript.exe is a GUI-subsystem host and the
	// script starts the serve script with a hidden window, so WMI activation
	// never opens a console in the interactive session.
	launcher := autostart.WindowsServerLauncherScript(o.Home)
	commandLine := ""
	if _, err := os.Stat(launcher); err == nil {
		commandLine = `wscript.exe //nologo "` + launcher + `"`
	} else {
		// Pre-launcher installs only have the serve script; keep the fallback
		// (a command prompt window may flash) rather than failing to restart.
		commandLine = `cmd.exe /d /s /c ""` + filepath.Join(o.Home, "run", "aih-server-serve.cmd") + `""`
	}
	// 调用方可能是安装/回滚进程，环境里带着本次尝试的 AIH_NODE_BIN、AIH_PACKAGE_ROOT
	// 等覆盖值；被恢复的旧服务必须用它自己的启动环境，否则会因无效 node 路径
	// 在启动阶段直接退出。
	code := `$ErrorActionPreference='Stop';` +
		`Remove-Item Env:AIH_NODE_BIN,Env:AIH_PACKAGE_ROOT,Env:AIH_EXECUTABLE,Env:AIH_PACKAGED,Env:AIH_SERVER_NODE_EXEC,Env:AIH_SERVER_ENTRY_FILE -ErrorAction SilentlyContinue;` +
		`$cmd=` + psQuote(commandLine) + `;$r=Invoke-CimMethod -ClassName Win32_Process -MethodName Create -Arguments @{CommandLine=$cmd};if($r.ReturnValue -ne 0){throw 'AIH background start failed'}`
	words := utf16.Encode([]rune(code))
	raw := make([]byte, len(words)*2)
	for i, w := range words {
		binary.LittleEndian.PutUint16(raw[i*2:], w)
	}
	_, err := command(ctx, "powershell.exe", "-NoProfile", "-EncodedCommand", base64.StdEncoding.EncodeToString(raw))
	return err
}
