//go:build !windows

package profileprobe

import (
	"context"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"github.com/creack/pty"
)

func probeViaPTY(ctx context.Context, binaryPath, runtimeDir string) string {
	cmd := exec.CommandContext(ctx, binaryPath)
	cmd.Env = isolatedProbeEnv(runtimeDir)

	ptmx, err := pty.StartWithSize(cmd, &pty.Winsize{Rows: 40, Cols: 160})
	if err != nil {
		return ""
	}

	readDone := make(chan string, 1)
	go func() {
		var sb strings.Builder
		buf := make([]byte, 8192)
		for {
			n, rerr := ptmx.Read(buf)
			if n > 0 {
				sb.Write(buf[:n])
				if name := ParseAccountNameFromBanner(sb.String()); name != "" {
					readDone <- name
					return
				}
				if sb.Len() > 256*1024 {
					// 防止异常输出无限累积内存，只保留最近窗口继续匹配。
					tail := sb.String()
					sb.Reset()
					sb.WriteString(tail[len(tail)-32*1024:])
				}
			}
			if rerr != nil {
				readDone <- ""
				return
			}
		}
	}()

	var found string
	select {
	case found = <-readDone:
	case <-ctx.Done():
	}

	// 只优雅终止当前 TUI 前端进程（不 kill 进程组），保留官方 doubao 共享后台服务完好。
	if cmd.Process != nil {
		_ = cmd.Process.Signal(syscall.SIGTERM)
	}
	_ = ptmx.Close()

	waitDone := make(chan struct{})
	go func() {
		_ = cmd.Wait()
		close(waitDone)
	}()
	select {
	case <-waitDone:
	case <-time.After(1500 * time.Millisecond):
		if cmd.Process != nil {
			_ = cmd.Process.Kill()
		}
		<-waitDone
	}
	return found
}

func isolatedProbeEnv(rootDir string) []string {
	stripped := map[string]struct{}{
		"HOME":                       {},
		"USERPROFILE":                {},
		"CFFIXED_USER_HOME":          {},
		"TMPDIR":                     {},
		"TERM":                       {},
		"COLUMNS":                    {},
		"LINES":                      {},
		"DOUBAO_USER_ID":             {},
		"DOUBAO_CLI_EVAL_UID":        {},
		"DOUBAO_CLI_EVAL_SESSION_ID": {},
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+7)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, skip := stripped[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	tmpDir := filepath.Join(rootDir, "tmp") + string(filepath.Separator)
	_ = os.MkdirAll(filepath.Join(rootDir, "tmp"), 0o700)
	out = append(out,
		"HOME="+rootDir,
		"USERPROFILE="+rootDir,
		"CFFIXED_USER_HOME="+rootDir,
		"TMPDIR="+tmpDir,
		"TERM=xterm-256color",
		"COLUMNS=160",
		"LINES=40",
	)
	return out
}
