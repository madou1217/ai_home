package tools

import (
	"context"
	"os"
	"os/user"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
)

// runningBrewAgent 只为状态展示读取已运行的用户服务。brew services info
// 会启动 Ruby 并加载配方；标准 LaunchAgent 可直接向 launchd 核对。
// 无法确认时回退 brew，尤其不能把查不到的服务当作已停止。
func runningBrewAgent(ctx context.Context, brew, formula, executable string, o Options) *brewServiceInfo {
	if runtime.GOOS != "darwin" || o.nodePlatform() != "darwin" || os.Getuid() <= 0 || os.Geteuid() != os.Getuid() {
		return nil
	}
	// brew 启动脚本才会导出 HOMEBREW_*，SSH/sudo 下可能实际使用 user/<uid> 域。
	if o.envValue("SSH_TTY") != "" || o.envValue("SUDO_USER") != "" ||
		o.envValue("HOMEBREW_SSH_TTY") != "" || o.envValue("HOMEBREW_SUDO_USER") != "" {
		return nil
	}
	label := "sh.brew." + formula
	target := "gui/" + strconv.Itoa(os.Getuid()) + "/" + label
	res := o.Exec.Run(ctx, "/bin/launchctl", []string{"print", target}, environment.ExecOptions{Timeout: 100 * time.Millisecond})
	if !res.OK || res.Truncated || !strings.HasPrefix(res.Stdout, target+" = {\n") {
		return nil
	}
	// 只接受顶层的 job 字段，不从嵌套的环境变量、参数或资源域推断状态。
	fields := make(map[string]string)
	for line := range strings.SplitSeq(res.Stdout, "\n") {
		if !strings.HasPrefix(line, "\t") || strings.HasPrefix(line, "\t\t") {
			continue
		}
		if k, v, ok := strings.Cut(line[1:], " = "); ok {
			fields[k] = v
		}
	}
	owner, err := user.Current()
	if err != nil || owner.Uid != strconv.Itoa(os.Getuid()) || !filepath.IsAbs(owner.HomeDir) ||
		fields["path"] != filepath.Join(owner.HomeDir, "Library", "LaunchAgents", label+".plist") {
		return nil
	}
	pid, err := strconv.Atoi(fields["pid"])
	if err != nil || pid <= 0 || fields["state"] != "running" || fields["type"] != "LaunchAgent" {
		return nil
	}
	prefix := filepath.Dir(filepath.Dir(brew))
	program := fields["program"]
	if program != filepath.Join(prefix, "opt", formula, "bin", formula) && program != filepath.Join(prefix, "opt", formula, "sbin", formula) {
		return nil
	}
	want, err := os.Stat(executable)
	actual, statErr := os.Stat(program)
	if err != nil || statErr != nil || !actual.Mode().IsRegular() || !os.SameFile(want, actual) {
		return nil
	}
	info := &brewServiceInfo{Running: true, Loaded: true, PID: pid}
	if code, err := strconv.Atoi(fields["last exit code"]); err == nil && code >= 0 {
		info.ExitCode = &code
	}
	// 仅用于 LogAvailable；不写入 brewCache。读日志仍只使用 brew 返回的路径。
	info.LogPath, info.ErrorLogPath = fields["stdout path"], fields["stderr path"]
	return info
}
