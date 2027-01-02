//go:build !darwin

package pluginhost

import (
	"os/exec"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

func platformProcessSandboxCheck(_ processSandboxPolicy, _ string) error {
	return pluginerr.New(codeProcessSandboxUnavailable, "当前平台尚无已接线的 process 插件 OS 隔离 backend")
}

func platformProcessSandboxCommand(_ processSandboxPolicy, _ string, _, _ []string) (*exec.Cmd, func() error, error) {
	// Absence of an implemented backend is not successful isolation. Windows
	// and Linux need their own production backend and real OS acceptance.
	return nil, nil, pluginerr.New(codeProcessSandboxUnavailable, "当前平台尚无已接线的 process 插件 OS 隔离 backend")
}
