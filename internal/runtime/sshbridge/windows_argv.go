package sshbridge

import (
	"encoding/base64"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
)

// windowsNativeCommand launches the requested executable with inherited SSH
// streams. The login shell sees only a fixed command and its encoded payload.
func windowsNativeCommand(parsed ParsedArgs) string {
	native := make([]string, 0, len(parsed.RemoteArgs)-1)
	for _, arg := range parsed.RemoteArgs[1:] {
		native = append(native, quoteWindowsNativeArg(arg))
	}
	data := func(value string) string {
		encoded := base64.StdEncoding.EncodeToString([]byte(value))
		return "[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String('" + encoded + "'))"
	}
	script := "$ErrorActionPreference='Stop'; $start=[Diagnostics.ProcessStartInfo]::new(); " +
		"$start.UseShellExecute=$false; $start.FileName=" + data(parsed.RemoteArgs[0]) + "; " +
		"$start.Arguments=" + data(strings.Join(native, " ")) + "; "
	if parsed.ClipTmux {
		script += "$start.EnvironmentVariables['AIH_SSH_CLIPBOARD']='tmux'; "
	} else if parsed.ClipFrames {
		script += "$start.EnvironmentVariables['AIH_SSH_CLIPBOARD']='frames'; $start.EnvironmentVariables['AIH_NO_TMUX']='1'; "
	}
	script += "$child=[Diagnostics.Process]::Start($start); " +
		"try { $child.WaitForExit(); $code=$child.ExitCode } finally { $child.Dispose() }; exit $code"
	return "powershell -NoLogo -NoProfile -NonInteractive -EncodedCommand " + sshhost.UTF16LEBase64(script)
}

// Windows passes one command line to native executables. In a quoted CRT
// argument, backslashes must be doubled before a literal or closing quote.
func quoteWindowsNativeArg(value string) string {
	var out strings.Builder
	out.WriteByte('"')
	slashes := 0
	for _, ch := range value {
		if ch == '\\' {
			slashes++
			continue
		}
		if ch == '"' {
			slashes = slashes*2 + 1
		}
		out.WriteString(strings.Repeat("\\", slashes))
		out.WriteRune(ch)
		slashes = 0
	}
	out.WriteString(strings.Repeat("\\", slashes*2))
	out.WriteByte('"')
	return out.String()
}
