package distributioninstall

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/autostart"
	"github.com/madou1217/ai_home/internal/runtime/configsnapshot"
	"github.com/madou1217/ai_home/internal/runtime/platform"
	"github.com/madou1217/ai_home/internal/runtime/serveridentity"
	"github.com/madou1217/ai_home/internal/runtime/systemproxy"
)

func (p *removalPlan) services(ctx context.Context) error {
	// The service manager is user-wide even if HOME points at a staging area.
	// Never touch a registration without its matching, verified definition.
	// Never dismantle egress before verifying that its consumer has stopped.
	labels := []string{serviceName(p.Options), autostart.DefaultLabel + ".proxy", autostart.ConnectorLabel, autostart.ClipboardLabel}
	if p.Home != filepath.Join(p.HostHome, ".ai_home") {
		labels = labels[:1]
	}
	var proxy, server autostart.Registration
	for _, label := range labels {
		o := autostart.Options{Label: label, Home: p.Home, HostHome: p.HostHome}
		o.ServerBinary = filepath.Join(p.nativeDir, "aih-go")
		if label == serviceName(p.Options) {
			o.ServerBinary = filepath.Join(p.nativeDir, "aih-server")
		}
		if label == autostart.ConnectorLabel {
			o.Role = autostart.RoleConnector
		}
		if label == autostart.ClipboardLabel {
			o.Role = autostart.RoleClipboard
		}
		switch runtime.GOOS {
		case "darwin", "linux":
			path := filepath.Join(p.HostHome, "Library", "LaunchAgents", label+".plist")
			if runtime.GOOS == "linux" {
				path = filepath.Join(p.HostHome, ".config", "systemd", "user", label+".service")
			}
			if _, e := os.Lstat(path); os.IsNotExist(e) {
				continue
			} else if e != nil {
				return e
			}
			if real, e := canonical(path); e != nil || real != path {
				return errors.New("服务注册路径已变化")
			}
		}
		status, e := autostart.OwnedRegistration(ctx, o)
		if e != nil {
			return e
		}
		if !status.Installed {
			continue
		}
		switch label {
		case serviceName(p.Options):
			server = status
			if status.PID > 0 {
				p.writerAt = 1
			}
		case autostart.DefaultLabel + ".proxy":
			proxy = status
			p.managedProxy = status
		}
		var afterStop func() error
		detail := "停用并核对自启服务 " + label
		if label == autostart.DefaultLabel+".proxy" {
			afterStop = func() error { _, e := systemproxy.RecoverStopped(ctx, p.Home, nil); return e }
			detail = "停止代理、核对并恢复系统代理后移除注册 " + label
		}
		p.add(detail, func() error {
			var beforeStop func() error
			if label == serviceName(p.Options) {
				defer func() {
					if p.releaseProof != nil {
						p.releaseProof()
					}
				}()
				beforeStop = func() error {
					if err := p.checkProxyHold(ctx); err != nil {
						return err
					}
					return p.idle(ctx, server, true)
				}
			} else if label == autostart.DefaultLabel+".proxy" {
				beforeStop = func() error { return p.checkProxyHold(ctx) }
			}
			return status.Remove(ctx, o, beforeStop, afterStop)
		})
	}
	if err := p.idle(ctx, server, false); err != nil {
		return err
	}
	if err := p.proxyProcesses(ctx, proxy); err != nil {
		return err
	}
	if err := p.proxyIdle(ctx, ""); err != nil {
		return err
	}
	verify := func(pid int) bool { return proxy.OwnsProcess(ctx, pid) }
	if found, e := systemproxy.RecoverStopped(ctx, p.Home, verify); e != nil {
		return e
	} else if found {
		if proxy.Installed {
			return nil
		}
		p.add("恢复并核对 AIH 接管前的系统代理", func() error { _, e := systemproxy.RecoverStopped(ctx, p.Home, nil); return e })
	} else if proxy.Loaded && proxy.SystemProxy {
		return errors.New("正在运行的旧版服务使用系统代理但无恢复记录，请先正常停止代理并核对系统网络设置")
	} else {
		p.keep("没有接管快照，不清空手动代理；旧版本请核对系统代理与 HTTP_PROXY 等环境变量")
	}
	return nil
}

// Running the installer against an inactive or legacy server is safe only if
// it is provably idle. A missing identity, 404 or malformed reply isn't idle.
func (p *removalPlan) idle(ctx context.Context, server autostart.Registration, reserve bool) error {
	stopped := !server.Loaded || (runtime.GOOS == "darwin" && server.PID == 0)
	id, err := serveridentity.Read(p.Home)
	if os.IsNotExist(err) && stopped {
		return nil
	}
	if err != nil {
		return errors.New("无法确认运行中 Server 的身份，请先安全停止")
	}
	live, known := platform.ProcessState(id.PID)
	if known && !live && stopped {
		return nil
	}
	if !known || !live || !server.OwnsProcess(ctx, id.PID) || id.Verify(ctx, p.Home) != nil || !sameInstallPath(id.Executable, server.Binary) {
		return errors.New("Server 与受管服务不匹配，请确认空闲后用 aih server stop --graceful 停止对应实例")
	}
	c := readConfig(p.Home)
	if c.readError != nil || c.Port != id.Port {
		return errors.New("无法核对本机 Server 配置和端口")
	}
	return p.checkServer(ctx, c, id.PID, reserve)
}

func waitStopped(ctx context.Context, pid int) bool {
	deadline := time.Now().Add(4 * time.Second)
	for {
		if live, known := platform.ProcessState(pid); known && !live {
			return true
		}
		if time.Now().After(deadline) || ctx.Err() != nil {
			return false
		}
		time.Sleep(100 * time.Millisecond)
	}
}
func (p *removalPlan) proxyProcesses(ctx context.Context, managed autostart.Registration) error {
	base := filepath.Join(p.Home, "run", "proxy")
	paths := []string{filepath.Join(base, "entry.json"), filepath.Join(base, "control.json")}
	for _, folder := range []string{"apps", "endpoints"} {
		dir := filepath.Join(base, folder)
		if actual, e := canonical(dir); e != nil || actual != dir {
			return errors.New("代理入口目录已变化")
		}
		entries, err := os.ReadDir(dir)
		if err != nil && !os.IsNotExist(err) {
			return err
		}
		for _, entry := range entries {
			n, e := strconv.Atoi(strings.TrimSuffix(entry.Name(), ".json"))
			if e == nil && n > 0 && filepath.Ext(entry.Name()) == ".json" {
				paths = append(paths, filepath.Join(dir, entry.Name()))
			}
		}
	}
	for _, path := range paths {
		s, err := configsnapshot.Read(path)
		if err != nil {
			return err
		}
		if !s.Exists {
			continue
		}
		var record struct{ Version, PID int }
		if s.Path != path || json.Unmarshal(s.Content, &record) != nil || record.Version != 1 || record.PID <= 1 {
			return errors.New("无法核对本机代理入口")
		}
		if live, known := platform.ProcessState(record.PID); !known || live && !managed.OwnsProcess(ctx, record.PID) {
			return errors.New("仍有独立代理或依赖它的应用，请先正常关闭以释放租约、恢复网络")
		}
		p.add("核对并移除已退出代理的入口 "+filepath.Base(path), func() error {
			if !waitStopped(ctx, record.PID) {
				return errors.New("代理仍在运行")
			}
			_, e := configsnapshot.Update(path, func(current configsnapshot.Snapshot) ([]byte, bool, error) {
				if !current.Exists {
					return nil, false, nil
				}
				if current.Path != path || !bytes.Equal(current.Content, s.Content) {
					return nil, false, configsnapshot.ErrChanged
				}
				return nil, true, nil
			})
			return e
		})
	}
	return nil
}
