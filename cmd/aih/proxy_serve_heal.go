package main

import (
	"context"
	"fmt"
	"net/url"
	"strconv"

	"github.com/madou1217/ai_home/internal/runtime/proxyendpoints"
)

// serveEntryUnit 是一个可重建的完整入口：租约 + 可选 TUN/系统代理 + 发布文件。
// Close 必须幂等，且按与创建相反的顺序拆除，避免残留系统代理。
type serveEntryUnit struct {
	lease   *serveLease
	tunDone <-chan struct{}
	// closeTUN 与 restoreSystem 由各自的创建函数返回，可能为 nil。
	closeTUN      func()
	restoreSystem func()
	// unpublish 只删除本次写入的入口文件（核对 PID）。
	unpublish func()
	// unpublishEndpoint 删除本进程发布的 <port>.json geo 记录。
	unpublishEndpoint func()
}

func (unit *serveEntryUnit) Close() error {
	if unit == nil {
		return nil
	}
	// 先恢复系统代理：它指向即将关闭的端口，顺序反了会让宿主短暂指向死端口。
	if unit.restoreSystem != nil {
		unit.restoreSystem()
		unit.restoreSystem = nil
	}
	if unit.closeTUN != nil {
		unit.closeTUN()
		unit.closeTUN = nil
	}
	if unit.unpublish != nil {
		unit.unpublish()
		unit.unpublish = nil
	}
	if unit.unpublishEndpoint != nil {
		unit.unpublishEndpoint()
		unit.unpublishEndpoint = nil
	}
	if unit.lease != nil {
		err := unit.lease.Close()
		unit.lease = nil
		return err
	}
	return nil
}

// newServeEntryUnit 按当前选择器完整建立一次入口。
func newServeEntryUnit(ctx context.Context, runtime commandRuntime, options proxyServeOptions) (*serveEntryUnit, error) {
	lazy := options.inPlace && options.exitWithParent && !options.json && !options.tun && !options.system
	lease, err := acquireServeLease(ctx, runtime, options, lazy)
	if err != nil {
		return nil, err
	}
	unit := &serveEntryUnit{lease: lease}
	// 所有 serve 进程（含临时前台入口）都发布自己的地区元数据；它不含凭据，
	// 只让应用看台按端口显示国家/城市。
	if home, homeErr := resolveAIHomeDir(runtime); homeErr == nil {
		if cleanup, publishErr := proxyendpoints.Publish(home, lease.httpURL, lease.leaseName(), options.selector); publishErr != nil {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] 未能发布代理入口地区信息: %v\n", publishErr)
		} else {
			unit.unpublishEndpoint = cleanup
		}
	}
	fail := func(cause error) (*serveEntryUnit, error) {
		_ = unit.Close()
		return nil, cause
	}
	if options.tun {
		closeTUN, done, tunErr := startTUN(ctx, runtime, lease, options)
		if tunErr != nil {
			return fail(tunErr)
		}
		unit.closeTUN, unit.tunDone = closeTUN, done
	}
	if options.system {
		address, ingressErr := lease.startSystemIngress(ctx)
		if ingressErr != nil {
			return fail(ingressErr)
		}
		restore, applyErr := applySystemProxy(ctx, runtime, address, options.systemService, options.systemDryRun, options.systemForce)
		if applyErr != nil {
			return fail(applyErr)
		}
		unit.restoreSystem = restore
	}
	// 只有受监督的常驻实例发布入口：临时手工启动的 serve 若也写同一路径，
	// 会在退出时删掉常驻服务的入口。
	if options.exitWithParent {
		if home, homeErr := resolveAIHomeDir(runtime); homeErr == nil {
			cleanup, publishErr := publishServeEntry(home, lease)
			if publishErr != nil {
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] 未能发布本机代理入口状态: %v\n", publishErr)
			} else {
				unit.unpublish = cleanup
			}
		}
	}
	return unit, nil
}

// pinListeners freezes the actual addresses for authenticated and TUN rebuilds.
func (o *proxyServeOptions) pinListeners(lease *serveLease) error {
	port := func(raw string) (int, error) {
		u, err := url.Parse(raw)
		if err != nil || u.Port() == "" {
			return 0, fmt.Errorf("代理入口缺少端口")
		}
		return strconv.Atoi(u.Port())
	}
	var err error
	o.httpPort, err = port(lease.httpURL)
	if err != nil {
		return err
	}
	o.httpPortSet = true
	if !o.noSocks {
		o.socksPort, err = port(lease.socksURL)
		o.socksPortSet = true
	}
	return err
}
