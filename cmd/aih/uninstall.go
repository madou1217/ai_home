package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os/exec"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
	"github.com/madou1217/ai_home/internal/runtime/shellsetup"
)

const uninstallUsage = `用法：aih uninstall [--dry-run | --yes] [--json]
不带参数只预览。--yes 才会停止本机托管服务、恢复受管系统代理、移除受管 Hook、Shell 集成和命令入口。
保留数据目录、账号、密钥、会话、发行缓存和共享指令。不会删除第三方 CLI、源码、远端实例或手动代理。
活动任务、无法确认归属或恢复失败会中止卸载。请先退出使用 AIH 代理的应用并在卸载后重开终端。
`

func runUninstallCommand(ctx context.Context, args []string, rt commandRuntime) error {
	flags := flag.NewFlagSet("aih uninstall", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(rt.stderr)
	flags.Usage = func() { out, done := ofHelpOutput(rt.stdout); fmt.Fprint(out, uninstallUsage); done() }
	yes := flags.Bool("yes", false, "确认卸载")
	dry := flags.Bool("dry-run", false, "只预览")
	asJSON := flags.Bool("json", false, "输出计划与完成项")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 || (*dry && *yes) {
		return errors.New(uninstallUsage)
	}
	host := shellsetup.ResolveHostHomeDir(func(k string) string { return readEnv(rt.lookupEnv, k) }, rt.userHomeDir)
	link, _ := exec.LookPath("aih")
	ctx, cancel := context.WithTimeout(ctx, 2*time.Minute)
	defer cancel()
	result, err := distributioninstall.Uninstall(ctx, distributioninstall.UninstallOptions{HostHome: host, Home: readEnv(rt.lookupEnv, "AIH_HOME_DIR"), Link: link, Apply: *yes})
	if *asJSON {
		if e := json.NewEncoder(rt.stdout).Encode(result); e != nil {
			return e
		}
	} else if !renderUninstallHUD(rt, result) {
		fmt.Fprintln(rt.stdout, result.Message)
		for _, step := range result.Steps {
			fmt.Fprintf(rt.stdout, "  [%s] %s\n", step.State, step.Detail)
		}
		for _, note := range result.Retained {
			fmt.Fprintln(rt.stdout, "  保留："+note)
		}
	}
	return err
}
