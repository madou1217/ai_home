package distributioninstall

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/accountwriterlease"
	"github.com/madou1217/ai_home/internal/runtime/autostart"
)

type UninstallOptions struct {
	Home, HostHome, Link string
	Apply                bool
}

type RemovalStep struct {
	Detail string `json:"detail"`
	State  string `json:"state"`
}
type UninstallResult struct {
	OK       bool          `json:"ok"`
	DryRun   bool          `json:"dryRun"`
	Message  string        `json:"message"`
	Steps    []RemovalStep `json:"steps"`
	Retained []string      `json:"retained"`
}
type removalPlan struct {
	Options
	nativeDir    string
	releaseProof func()
	proxyProof   string
	managedProxy autostart.Registration
	writerAt     int // the live server alone may own the writer until its removal
	result       *UninstallResult
	run          []func() error
}

func (p *removalPlan) add(detail string, run func() error) {
	p.result.Steps = append(p.result.Steps, RemovalStep{detail, "planned"})
	p.run = append(p.run, run)
}
func (p *removalPlan) keep(note string) { p.result.Retained = append(p.result.Retained, note) }

// Uninstall plans the entire operation before mutating the host. Keep the
// launcher and receipt until every external integration has been verified.
func Uninstall(ctx context.Context, opts UninstallOptions) (result UninstallResult, err error) {
	result.DryRun = !opts.Apply
	result.Steps = []RemovalStep{}
	defer func() {
		result.OK = err == nil
		if err != nil {
			result.Message = "未完成卸载：" + err.Error()
		}
	}()
	home, host, err := resolveRollbackHome(opts.Home, opts.HostHome)
	if err != nil {
		return result, err
	}
	if home == host || filepath.Dir(home) == home || filepath.Dir(host) == host || strings.Contains(filepath.ToSlash(host), "/run/auth-projections/") {
		return result, errors.New("请在宿主用户目录中执行卸载")
	}
	p := removalPlan{Options: Options{Home: home, HostHome: host}, result: &result}
	p.keep(home + "（账号、凭据、会话、配置、缓存与备份）")
	p.keep("共享 AGENTS.md、个人指令与第三方 CLI；不会修改其它设备")
	if opts.Apply {
		if real, e := canonical(filepath.Join(home, "run")); e != nil || real != filepath.Join(home, "run") {
			return result, errors.New("运行目录不可信")
		}
		if _, e := os.Stat(home); e != nil && !os.IsNotExist(e) {
			return result, e
		} else if e == nil {
			if e = privateDir(filepath.Join(home, "run")); e != nil {
				return result, e
			}
			lock, e := os.OpenFile(filepath.Join(home, "run", "distribution-install.lock"), os.O_CREATE|os.O_RDWR, 0600)
			if e != nil {
				return result, e
			}
			defer lock.Close()
			if lockFile(lock) != nil {
				return result, errors.New("另一次安装、卸载或更新正在进行")
			}
			defer unlockFile(lock)
		}
	}
	if _, e := os.Lstat(filepath.Join(home, "run", "distribution-install-pending.json")); !os.IsNotExist(e) {
		return result, errors.New("请先完成或恢复中断的安装")
	}
	retire, err := p.launcher(opts.Link)
	if err != nil {
		return result, err
	}
	if err = p.services(ctx); err != nil {
		return result, err
	}
	if home == filepath.Join(host, ".ai_home") {
		if err = p.integrations(); err != nil {
			return result, err
		}
	} else {
		p.keep("自定义数据目录不接管宿主共享 Hook 和 Shell 配置")
	}
	retire()
	if !opts.Apply {
		result.Message = "仅预览，未执行。确认后运行 aih uninstall --yes；请先关闭依赖 AIH 代理的应用。"
		return result, nil
	}
	// Fence both proxy protocols before stopping their upstream. Keep the
	// proof until the proxy itself is stopped, including on a failed uninstall.
	if p.managedProxy.Loaded && p.managedProxy.PID > 0 {
		name, cleanup, e := p.reserveFile()
		if e != nil {
			return result, e
		}
		defer cleanup()
		p.proxyProof = name
		if err = p.proxyIdle(ctx, name); err != nil {
			return result, err
		}
	}
	for i, run := range p.run {
		if err = ctx.Err(); err != nil {
			return result, err
		}
		if i == p.writerAt && fileExists(home) {
			writer, e := accountwriterlease.Acquire(home)
			if e != nil {
				return result, errors.New("仍有 AIH 数据写入者，请停止后重试")
			}
			defer writer.Close()
		}
		if err = run(); err != nil {
			result.Steps[i].State = "failed"
			return result, fmt.Errorf("%s：%w", result.Steps[i].Detail, err)
		}
		result.Steps[i].State = "done"
	}
	result.Message = "已移除本机受管集成与命令入口。请重新打开终端；手动配置的代理和远端服务未更改。"
	return result, nil
}

// Missing launchers can occur on retry. Never accept a pathname or file name
// alone as authority, even for a custom --bin-dir outside the user's home.
func (p *removalPlan) launcher(link string) (func(), error) {
	info, e := os.Lstat(receiptPath(p.Home))
	if os.IsNotExist(e) {
		return p.sourceLink(link)
	}
	if e != nil || !info.Mode().IsRegular() || info.Size() > 64<<10 {
		return nil, errors.New("安装凭证必须是普通文件")
	}
	r, e := ReadReceipt(p.Home)
	if e != nil {
		return nil, e
	}
	p.BinDir = filepath.Dir(r.Launcher)
	p.Launcher = r.Launcher
	p.PackageRoot = r.PackageRoot
	p.nativeDir = filepath.Dir(r.Executable)
	if real, e := canonical(r.Transaction); e != nil || real != r.Transaction {
		return nil, errors.New("安装事务路径已变化")
	}
	if r.HostHome != p.HostHome || !filepath.IsAbs(r.Launcher) || launcherTarget(p.Options) != r.Launcher || !within(filepath.Join(p.Home, "pkg"), r.PackageRoot) || r.Executable != bundleServer(r.PackageRoot) {
		return nil, errors.New("安装凭证与当前用户或路径不匹配")
	}
	if r.Transaction == "" || filepath.Dir(filepath.Dir(r.Transaction)) != transactionRoot(p.Home) || filepath.Base(r.Transaction) != "journal.json" {
		return nil, errors.New("无法验证原安装事务")
	}
	if j, ok := readHistoryJournal(p.Home, filepath.Dir(r.Transaction)); !ok || j.Phase != "complete" || j.Target != r.Launcher || j.PackageRoot != r.PackageRoot {
		return nil, errors.New("安装事务与当前命令不匹配，未移除")
	}
	if dir, err := canonical(p.BinDir); err != nil || dir != p.BinDir {
		return nil, errors.New("命令目录已变化")
	}
	check := func() error {
		info, err := os.Lstat(r.Launcher)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if info.Mode()&os.ModeSymlink != 0 && r.LauncherLink != "" {
			if dest, err := os.Readlink(r.Launcher); err == nil && dest == r.LauncherLink {
				return nil
			}
		}
		if info.Mode().IsRegular() && info.Size() <= 1<<30 && r.LauncherSHA256 != "" {
			if hash, err := hashFile(r.Launcher); err == nil && hash == r.LauncherSHA256 {
				return nil
			}
		}
		return errors.New("命令入口已被替换，未删除")
	}
	binding := r.Launcher + ".package.json"
	checkBinding := func() error {
		var b struct {
			Version                         int
			Home, PackageRoot, ServerSHA256 string
		}
		info, err := os.Lstat(binding)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil || !info.Mode().IsRegular() || info.Size() > 65536 {
			return errors.New("安装绑定文件不可信")
		}
		raw, err := os.ReadFile(binding)
		if err != nil || json.Unmarshal(raw, &b) != nil || b.Version != 1 || b.Home != p.Home || b.PackageRoot != r.PackageRoot || b.ServerSHA256 != r.BinarySHA256 {
			return errors.New("安装绑定已变化")
		}
		return nil
	}
	if err := check(); err != nil {
		return nil, err
	}
	if err := checkBinding(); err != nil {
		return nil, err
	}
	return func() {
		p.add("移除发行版命令与安装绑定 "+r.Launcher, func() error {
			current, err := ReadReceipt(p.Home)
			if err != nil || current != r {
				return errors.New("安装版本已变化")
			}
			if err := check(); err != nil {
				return err
			}
			if err := checkBinding(); err != nil {
				return err
			}
			for _, file := range []string{r.Launcher, binding, receiptPath(p.Home)} {
				if err := os.Remove(file); err != nil && !os.IsNotExist(err) {
					return err
				}
			}
			return nil
		})
	}, nil
}
func (p *removalPlan) sourceLink(link string) (func(), error) {
	exe, err := os.Executable()
	if err != nil {
		return nil, err
	}
	exe, err = filepath.EvalSymlinks(exe)
	if err != nil {
		return nil, err
	}
	p.nativeDir = filepath.Dir(exe)
	bin := filepath.Dir(filepath.Dir(filepath.Dir(exe)))
	source := filepath.Join(bin, "aih")
	valid := func() bool {
		if p.Home != filepath.Join(p.HostHome, ".ai_home") || !filepath.IsAbs(link) || filepath.Base(link) != "aih" || filepath.Base(bin) != "bin" || filepath.Base(exe) != "aih-go" || link == source {
			return false
		}
		if filepath.Dir(exe) != filepath.Join(bin, "native", Target()) {
			return false
		}
		if _, e := os.Readlink(link); e != nil {
			return false
		}
		real, e := filepath.EvalSymlinks(link)
		return e == nil && real == source
	}
	if !valid() {
		return nil, errors.New("没有当前安装凭证或匹配的 aih 软链；未改动宿主，请使用原安装器或包管理器卸载")
	}
	return func() {
		p.add("仅移除指向本版本的软链 "+link, func() error {
			if !valid() {
				return errors.New("软链已变化")
			}
			return os.Remove(link)
		})
	}, nil
}
