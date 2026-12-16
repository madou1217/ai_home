package main

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"slices"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/managementproxy"
	"github.com/madou1217/ai_home/internal/runtime/commandproxy"
	"github.com/madou1217/ai_home/internal/runtime/completion"
)

const commandProxyUsage = `用法：
  aih <PATH 命令> [参数...] [--proxy [选择器]]
  aih exec [--proxy=选择器] -- <命令或路径> [原生参数...]
  aih -- <命令或路径> [原生参数...]

  aih git pull --proxy
  aih brew install wget
  aih apt update
  aih npm view react version --proxy=us,sg
  aih winget search --source msstore --id 9P7VBBBC49RB --proxy
  aih exec --proxy=auto -- ssh -T git@github.com
  aih exec --proxy=jp -- curl -I https://example.com

默认自动选可用出口；--proxy 等同 auto，可指定 pool、节点 ID、名称、地区或 HTTP(S) URL。
可用 AIH_COMMAND_PROXY 设置默认选择器或代理地址。内置命令优先。
简写遇到 -- 时保留它和后续参数；exec -- 后连 --proxy 也原样传给工具。
只给本次命令及其子进程配置代理，不提权、不改系统配置、不重跑命令。
不读取代理环境变量的程序或独立守护进程不一定经过代理。受管出口限公网 80/443。
`

// Keep this fallback on the interactive CLI boundary, not in runCLI: provider
// sessions, native terminal envelopes and management verbs are not shell input.
func externalCommandEntry(args []string) (int, bool) {
	if len(args) == 0 {
		return 0, false
	}
	switch args[0] {
	case commandproxy.ConnectCommand:
		return executeWithSignals(args, defaultCommandRuntime(), func(ctx context.Context, args []string, _ commandRuntime) error {
			return commandproxy.Connect(ctx, args[1:])
		}), true
	case "exec", "--":
	default:
		if isMarkdownDocumentArgument(args[0]) || !completion.ExternalCommand(args[0]) {
			return 0, false
		}
	}
	return executeWithSignals(args, defaultCommandRuntime(), runExternalCommand), true
}

// parseExternalCommand keeps native argv byte-for-byte, including an external
// command's own -- (git paths, npm run, etc.). Only the exec form consumes it.
func parseExternalCommand(args []string) ([]string, proxySelection, error) {
	var selection proxySelection
	var argv []string
	usage := errors.New("用法: aih exec [--proxy=选择器] -- <命令> [参数...]")
	shorthand := args[0] != "exec" && args[0] != "--"
	if shorthand {
		argv, args = []string{args[0]}, args[1:]
	} else {
		i := slices.Index(args, "--")
		if i < 0 {
			return nil, selection, usage
		}
		argv, args = args[i+1:], args[:i]
		if i > 0 {
			args = args[1:] // exec
		}
	}
	for len(args) > 0 {
		if args[0] == "--" {
			argv = append(argv, args...)
			break
		}
		n, err := selection.consume(args)
		if err != nil {
			return nil, selection, err
		}
		if n == 0 {
			if !shorthand {
				return nil, selection, usage
			}
			argv = append(argv, args[0])
			n = 1
		}
		args = args[n:]
	}
	if len(argv) == 0 || argv[0] == "" {
		return nil, selection, usage
	}
	if !selection.explicitProxy {
		value := strings.TrimSpace(os.Getenv("AIH_COMMAND_PROXY"))
		if value == "" {
			value = "auto"
		}
		if _, err := selection.consume([]string{"--proxy=" + value}); err != nil {
			return nil, selection, err
		}
	}
	return argv, selection, nil
}

func runExternalCommand(ctx context.Context, args []string, runtime commandRuntime) error {
	if args[0] == "exec" && (len(args) == 1 || isRootHelp(args[1])) {
		_, _ = fmt.Fprint(runtime.stdout, commandProxyUsage)
		return nil
	}
	argv, selection, err := parseExternalCommand(args)
	if err != nil {
		return err
	}
	executable, err := exec.LookPath(argv[0])
	if err != nil {
		_, _ = fmt.Fprintln(runtime.stderr, "aih:", err)
		return cliExitCode{code: 127}
	}
	// Resolve sudo's AIH home only for the parent. The command itself keeps the
	// original caller environment, not AIH's management or account defaults.
	base := environMap(os.Environ())
	endpoint, name := selection.proxy, "自定义代理"
	if !strings.Contains(endpoint, "://") {
		adoptSudoUserHome(os.Getenv, os.Setenv)
		lease, err := acquireCommandLease(ctx, withLocalGatewayDefaults(ctx, runtime), selection, commandproxy.IsWinGet(executable))
		if err != nil {
			return fmt.Errorf("代理不可用，未运行命令: %w", err)
		}
		defer lease.Close()
		endpoint, name = lease.httpURL, lease.leaseName()
		// Stop on a broken lease, without retrying the command or changing IP.
		var cancel context.CancelCauseFunc
		ctx, cancel = context.WithCancelCause(ctx)
		defer cancel(nil)
		stop := func(err error) { cancel(fmt.Errorf("代理租约中断，已停止命令: %w", err)) }
		go lease.keepAlive(ctx, time.Minute, func(_ string, err error) { stop(err) })
		go func() {
			select {
			case <-ctx.Done():
			case loss := <-lease.lost:
				stop(loss.err)
			}
		}()
	}
	cmd, err := commandproxy.Prepare(ctx, argv, base, endpoint)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(runtime.stderr, "[aih] 代理出口：%s（仅本次命令）\n", displayEgressName(name))
	// Use original descriptors for terminal control, binary pipes and prompts.
	cmd.Stdin, cmd.Stdout, cmd.Stderr = os.Stdin, os.Stdout, os.Stderr
	err = cmd.Run()
	if cause := context.Cause(ctx); cause != nil {
		return cause
	}
	var exit *exec.ExitError
	if errors.As(err, &exit) {
		if status, ok := exit.Sys().(syscall.WaitStatus); ok && status.Signaled() {
			return cliExitCode{code: 128 + int(status.Signal())}
		}
		return cliExitCode{code: exit.ExitCode()}
	}
	return err
}

// Only automatic and regional selections can rotate before launch. A named
// node or pool is pinned: never silently replace it with a different egress.
func acquireCommandLease(ctx context.Context, runtime commandRuntime, selection proxySelection, anonymous bool) (*serveLease, error) {
	client, err := managementProxyClient(runtime)
	if err != nil {
		return nil, err
	}
	var raw managementproxy.Lease
	if selection.scoped || strings.EqualFold(selection.proxy, "auto") {
		raw, err = client.LeaseWorking(ctx, selection.proxy, 8)
	} else {
		raw, err = client.Lease(ctx, selection.proxy)
	}
	if err != nil {
		return nil, err
	}
	// A random loopback port, no published service or userinfo in child argv.
	return startServeLease(ctx, client, proxyServeOptions{
		selector: selection.proxy, command: true, privateHTTP: !anonymous, anonymous: anonymous, noSocks: true,
	}, raw)
}
