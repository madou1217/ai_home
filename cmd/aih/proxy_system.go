package main

import (
	"context"
	"errors"
	"fmt"
	"net"
	goruntime "runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/systemproxy"
)

// The existing serveEntryUnit owns func() cleanup hooks. The serve loop
// invokes them synchronously, including on lease rebuilds. Carry one baseline
// through those calls and surface any cleanup failure to the CLI caller.
type takeoverContextKey struct{}

type serveTakeover struct {
	system     *systemproxy.Takeover
	cleanupErr error
	cancel     context.CancelFunc
}

func (t *serveTakeover) cleanupFailed(err error) {
	t.cleanupErr = errors.Join(t.cleanupErr, err)
	t.cancel() // Don't rebuild on top of an unconfirmed teardown.
}

func (t *serveTakeover) planSystemProxy(ctx context.Context, port int, service string, force bool) (systemproxy.Result, error) {
	service = strings.TrimSpace(service)
	if service == "" && goruntime.GOOS == "darwin" {
		services, listErr := systemproxy.ListServices(ctx)
		if listErr != nil {
			return systemproxy.Result{}, listErr
		}
		names := make([]string, 0, len(services))
		for _, item := range services {
			if item.Enabled {
				names = append(names, item.Name)
			}
		}
		return systemproxy.Result{}, fmt.Errorf("--system 需要显式 --system-service；可选：%s", strings.Join(names, "、"))
	}
	session, err := systemproxy.PrepareTakeover(ctx, service, systemproxy.Endpoint{Host: "127.0.0.1", Port: port}, force)
	if err != nil {
		return systemproxy.Result{}, err
	}
	t.system = session
	return session.Apply(ctx, true)
}

// The preflight session, not a fresh --system-force decision on each rebuild,
// determines which original settings this command may replace.
func applySystemProxy(ctx context.Context, cmdRuntime commandRuntime, address, service string, dryRun, _ bool) (func(), error) {
	t, _ := ctx.Value(takeoverContextKey{}).(*serveTakeover)
	if dryRun || t == nil || t.system == nil || t.cleanupErr != nil {
		return nil, errors.New("未确认系统代理接管计划，未写入")
	}
	host, portText, err := net.SplitHostPort(address)
	if err != nil {
		return nil, errors.New("代理入口地址无效")
	}
	port, err := strconv.Atoi(portText)
	if err != nil || port <= 0 || port > 65535 {
		return nil, errors.New("代理入口端口无效")
	}
	home, err := resolveAIHomeDir(cmdRuntime)
	if err != nil {
		return nil, err
	}
	result, restore, err := t.system.ApplyTracked(ctx, home, systemproxy.Endpoint{Host: host, Port: port})
	if err != nil {
		return nil, fmt.Errorf("系统代理应用未确认: %w", err)
	}
	_, _ = fmt.Fprintf(cmdRuntime.stderr, "[aih] 已核对系统代理设置：%s %s（未验证应用流量）\n", result.Scope, service)
	return func() {
		restoreCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if err := restore(restoreCtx); err != nil {
			t.cleanupFailed(fmt.Errorf("系统代理恢复未确认，请核对 %s %s 是否仍指向 %s: %w", result.Scope, service, address, err))
			return
		}
		note := ""
		if result.Scope == systemproxy.ScopeMacOSNetworksetup {
			note = "（原地址为空时，停用项可能保留本次地址）"
		}
		_, _ = fmt.Fprintf(cmdRuntime.stderr, "[aih] 已核对代理开关、有效地址和绕过列表恢复：%s %s%s\n", result.Scope, service, note)
	}, nil
}

func writeSystemProxyActions(runtime commandRuntime, result systemproxy.Result) {
	for _, action := range result.Actions {
		_, _ = fmt.Fprintf(runtime.stdout, "[aih]   %s %s %s\n", action.Kind, action.Command, strings.Join(action.Args, " "))
	}
}
