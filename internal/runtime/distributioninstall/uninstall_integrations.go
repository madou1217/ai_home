package distributioninstall

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/runtime/shellsetup"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

func (p *removalPlan) integrations() error {
	if err := p.codexHooks(); err != nil {
		return err
	}
	cat, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return err
	}
	opts := apps.Options{HostHomeDir: p.HostHome, HookDryRun: true, Catalog: cat}
	for _, def := range cat.List() {
		if !providers.DeriveHookProfile(def).Supported {
			continue
		}
		check := apps.UninstallProviderHooks(def.ID, opts)
		if !check.OK {
			return fmt.Errorf("无法核对 %s Hook：%s", def.ID, check.Error)
		}
		if !check.Changed {
			continue
		}
		if err := p.safeIntegration(check.TargetPath); err != nil {
			return err
		}
		p.add("移除 "+def.ID+" 的 AIH Hook："+check.TargetPath, func() error {
			if err := p.safeIntegration(check.TargetPath); err != nil {
				return err
			}
			write := opts
			write.HookDryRun = false
			if out := apps.UninstallProviderHooks(def.ID, write); !out.OK {
				return errors.New(out.Error)
			}
			after := apps.UninstallProviderHooks(def.ID, opts)
			if !after.OK || after.Changed {
				return errors.New("Hook 未清理完成")
			}
			return nil
		})
	}
	seen := map[string]bool{}
	for _, shell := range shellsetup.SupportedShells() {
		paths := []string{shellsetup.RcFile(shell, p.HostHome, os.Getenv), shellsetup.RcFile(shell, p.HostHome, nil)}
		if shell == "bash" {
			paths = append(paths, filepath.Join(p.HostHome, ".bash_profile"))
		}
		for _, path := range paths {
			if path == "" || seen[path] {
				continue
			}
			seen[path] = true
			if _, err := os.Lstat(path); os.IsNotExist(err) {
				continue
			}
			real, err := canonical(path)
			if err != nil || !within(p.HostHome, real) {
				p.keep("宿主目录外的 Shell 配置 " + path)
				continue
			}
			if seen[real] && path != real {
				continue
			}
			seen[real] = true
			if fi, e := os.Stat(real); e != nil || !fi.Mode().IsRegular() || fi.Size() > 2<<20 {
				return errors.New("无法安全核对 Shell 配置 " + path)
			}
			snapshot, e := shellsetup.ReadSnapshot(path)
			if e != nil {
				return e
			}
			next, found, e := shellsetup.RemoveManagedBlock(snapshot.Text)
			if e != nil {
				return e
			}
			if !found {
				continue
			}
			p.keep("已解除引用的 Shell 片段（可能包含个人修改）：" + filepath.Join(p.Home, "shell"))
			p.add("备份并移除 "+shell+" 的 AIH 集成："+path, func() error {
				if _, err := shellsetup.WriteSnapshot(snapshot, next, "", "", true); err != nil {
					return err
				}
				after, e := shellsetup.ReadSnapshot(path)
				if e != nil {
					return e
				}
				if _, found, e := shellsetup.ReadManagedBlock(after.Text); e != nil || found {
					return errors.New("仍有 Shell 集成残留")
				}
				return nil
			})
		}
	}
	return nil
}
func (p *removalPlan) safeIntegration(path string) error {
	real, e := canonical(path)
	if e != nil || !within(p.HostHome, real) || strings.TrimSpace(path) == "" {
		return errors.New("配置指向宿主目录外，请手动核对：" + path)
	}
	return nil
}
