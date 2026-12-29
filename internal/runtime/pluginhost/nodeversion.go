package pluginhost

import (
	"context"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/runtimebin"
)

// nodeVersionProbeTimeout 限制探测 node 版本的最长时间，探测失败不阻断任何宿主操作。
const nodeVersionProbeTimeout = 3 * time.Second

// ResolveNodeVersion 返回本机 JS 运行时版本（去掉 "v" 前缀）。
//
// 宿主事实只有一个来源：宿主显式注入的 AIH_NODE_VERSION 优先（部署侧已知版本时
// 不必为探测再起进程），否则对与插件宿主相同的可执行文件执行 --version。失败返回空串，
// 由调用方按「未知版本」处理——manifest 的 engines.node 约束不能被无根据地放行。
func ResolveNodeVersion(lookupEnv func(string) (string, bool)) string {
	var binary string
	if lookupEnv != nil {
		binary, _ = lookupEnv("AIH_NODE_BIN")
	}
	return resolveHostNodeVersion(lookupEnv, binary)
}

func resolveHostNodeVersion(lookupEnv func(string) (string, bool), binary string) string {
	if version := configuredNodeVersion(lookupEnv); version != "" {
		return version
	}
	return probeNodeVersion(runtimebin.ResolveNode(binary))
}

func configuredNodeVersion(lookupEnv func(string) (string, bool)) string {
	if lookupEnv != nil {
		if value, ok := lookupEnv("AIH_NODE_VERSION"); ok {
			return strings.TrimPrefix(strings.TrimSpace(value), "v")
		}
	}
	return ""
}

func probeNodeVersion(binary string) string {
	ctx, cancel := context.WithTimeout(context.Background(), nodeVersionProbeTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, binary, "--version")
	cmd.WaitDelay = 100 * time.Millisecond
	output, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimPrefix(strings.TrimSpace(string(output)), "v")
}

// A ready message is only a hint for doctor, never an admission decision.
// Runtime managers can launch a different interpreter than the executable on
// PATH. In that case, or with an older host, retain the normal version probe.
type hostInterpreter struct {
	file    os.FileInfo
	version string
}

func interpreterFromReady(line string, cmd *exec.Cmd, file os.FileInfo) hostInterpreter {
	var ready struct {
		Event, ExecPath, NodeVersion string
		PID                          int
	}
	if file == nil || len(line) > 64*1024 || json.Unmarshal([]byte(line), &ready) != nil || ready.Event != "plugin_host_ready" ||
		ready.PID != cmd.Process.Pid || !ValidSemver(ready.NodeVersion) {
		return hostInterpreter{}
	}
	path, err := filepath.EvalSymlinks(cmd.Path)
	if err != nil || path != ready.ExecPath {
		return hostInterpreter{}
	}
	// A package upgrade may have switched the launcher during startup.
	if current, err := os.Stat(path); err != nil || !sameNodeBinary(file, current) {
		return hostInterpreter{}
	}
	return hostInterpreter{file: file, version: ready.NodeVersion}
}

func sameNodeBinary(a, b os.FileInfo) bool {
	return a != nil && b != nil && os.SameFile(a, b) && a.Size() == b.Size() && a.ModTime().Equal(b.ModTime())
}

// Only doctor shares this observation. Never cache reports, signature checks,
// or the version used when admitting a plugin. Recheck PATH and the executable
// on every report and bound reuse in case node is a runtime manager shim.
type nodeVersionCache struct {
	mu      sync.Mutex
	current *nodeVersionProbe
}

type nodeVersionProbe struct {
	path    string
	file    os.FileInfo
	ready   chan struct{}
	version string
	at      time.Time
}

func (c *nodeVersionCache) resolve(ctx context.Context, binary string, host *HostStatusResult) string {
	if version := configuredNodeVersion(os.LookupEnv); version != "" {
		return version
	}
	if ctx == nil {
		ctx = context.Background()
	}
	if ctx.Err() != nil {
		return ""
	}
	path, err := exec.LookPath(runtimebin.ResolveNode(binary))
	if err != nil {
		return ""
	}
	file, err := os.Stat(path)
	if err != nil {
		return ""
	}
	if host != nil && sameNodeBinary(host.interpreter.file, file) {
		return host.interpreter.version
	}
	c.mu.Lock()
	p := c.current
	if p == nil || p.path != path || !sameNodeBinary(p.file, file) || time.Since(p.at) >= time.Minute {
		p = &nodeVersionProbe{path: path, file: file, ready: make(chan struct{}), at: time.Now()}
		c.current = p
		go func() {
			p.version = probeNodeVersion(path)
			c.mu.Lock()
			if p.version == "" && c.current == p {
				c.current = nil // share a failure with waiters, not future reports
			}
			close(p.ready)
			c.mu.Unlock()
		}()
	}
	c.mu.Unlock()
	select {
	case <-p.ready:
		return p.version
	case <-ctx.Done():
		return ""
	}
}
