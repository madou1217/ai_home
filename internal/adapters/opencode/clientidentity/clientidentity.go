// Package clientidentity 提供 OpenCode 官方 CLI 的客户端标识。
//
// OpenCode 免费层会校验出站请求是否来自官方客户端：User-Agent 需要是
// opencode/<channel>/<semver>/<client>（v2 起主版本必须 >= 2），并配合
// TLS ClientHello 密文列表与 x-opencode-* 头。版本号从本机已安装的官方
// CLI 自动探测，避免写死版本随官方升级而过时；探测不到时回落到一个
// 已知可用的 v2 版本快照，保证指纹仍符合官方形状。
package clientidentity

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"sync"
	"time"
)

const (
	// fallbackVersion 是探测不到本机 CLI 时的已知可用 v2 快照。
	fallbackVersion = "2.7.0"
	probeInterval   = time.Hour
	probeTimeout    = 3 * time.Second
)

var versionPattern = regexp.MustCompile(`[0-9]+[.][0-9]+[.][0-9]+`)

var cache struct {
	sync.Mutex
	version   string
	probedAt  time.Time
	attempted bool
}

// UserAgent 返回官方 OpenCode CLI 形状的 User-Agent。
func UserAgent() string {
	return "opencode/latest/" + Detect() + "/cli"
}

// Detect 返回本机 opencode CLI 自报的版本；探测不到返回已知可用快照。
func Detect() string {
	cache.Lock()
	defer cache.Unlock()
	if cache.attempted && time.Since(cache.probedAt) < probeInterval {
		return cache.version
	}
	version := detect()
	if version == "" {
		version = fallbackVersion
	}
	cache.version = version
	cache.probedAt = time.Now()
	cache.attempted = true
	return cache.version
}

func detect() string {
	for _, command := range probeCommands() {
		commandContext, cancel := context.WithTimeout(context.Background(), probeTimeout)
		output, err := exec.CommandContext(commandContext, command, "--version").Output()
		cancel()
		if err != nil {
			continue
		}
		if version := versionPattern.FindString(string(output)); version != "" {
			return version
		}
	}
	return ""
}

// probeCommands 列出本机可能的官方 opencode 位置。服务进程的 PATH 往往只有
// 系统目录，不包含 nvm/用户安装目录，因此同时探测常见落点。
func probeCommands() []string {
	commands := make([]string, 0, 12)
	if resolved, err := exec.LookPath("opencode"); err == nil {
		commands = append(commands, resolved)
	}
	for _, command := range []string{"/opt/homebrew/bin/opencode", "/usr/local/bin/opencode"} {
		if _, err := os.Stat(command); err == nil {
			commands = append(commands, command)
		}
	}
	home, _ := os.UserHomeDir()
	home = strings.TrimSpace(home)
	if home == "" {
		return commands
	}
	for _, relative := range []string{
		filepath.Join(".opencode", "bin", "opencode"),
		filepath.Join(".local", "bin", "opencode"),
		filepath.Join(".bun", "bin", "opencode"),
	} {
		candidate := filepath.Join(home, relative)
		if _, err := os.Stat(candidate); err == nil {
			commands = append(commands, candidate)
		}
	}
	// nvm 下按版本从新到旧探测。
	matches, _ := filepath.Glob(filepath.Join(home, ".nvm", "versions", "node", "*", "bin", "opencode"))
	sort.Sort(sort.Reverse(sort.StringSlice(matches)))
	commands = append(commands, matches...)
	return commands
}
