package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/runtime/agentinstructions"
	"github.com/madou1217/ai_home/internal/runtime/completion"
	"github.com/madou1217/ai_home/internal/runtime/distributioninstall"
	"github.com/madou1217/ai_home/internal/runtime/manual"
)

const installUsage = `用法:
  aih install [--bin-dir DIR] [--no-service] [--keep-backup] [--json]
  aih install rollback [--list] [--id TX_ID] [--restore-data] [--no-service] [--force] [--json]

安装当前发行包，并注册后台服务。安装器会先备份当前版本和数据，失败时自动回滚；
使用 --keep-backup 可保留验证过的历史回滚点，并通过 aih install rollback 执行升级后回滚。
`

// runInstallCommand 暴露发行包的产品安装器。发行包自解包后通过
// `aih install --bin-dir ~/.local/bin` 激活；缺这个入口时 install.sh 只能得到
// “未识别命令”，用户无法完成首次安装。
func runInstallCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	if len(arguments) > 0 && strings.EqualFold(strings.TrimSpace(arguments[0]), "rollback") {
		return runInstallRollbackCommand(ctx, arguments[1:], runtime)
	}
	flags := flag.NewFlagSet("aih install", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(runtime.stderr)
	flags.Usage = func() {
		_, _ = fmt.Fprint(runtime.stdout, installUsage)
	}
	home := flags.String("home", readEnv(runtime.lookupEnv, "AIH_HOME_DIR"), "AIH data directory")
	hostHome := flags.String("host-home", readEnv(runtime.lookupEnv, "AIH_HOST_HOME"), "host user home")
	packageRoot := flags.String("package-root", readEnv(runtime.lookupEnv, "AIH_PACKAGE_ROOT"), "complete distribution directory")
	launcher := flags.String("launcher", readEnv(runtime.lookupEnv, "AIH_EXECUTABLE"), "distribution launcher")
	binDir := flags.String("bin-dir", "", "command directory")
	noService := flags.Bool("no-service", false, "install command/data without enabling a background server")
	keepBackup := flags.Bool("keep-backup", false, "retain verified rollback backup points after upgrade")
	asJSON := flags.Bool("json", false, "print structured installation result")
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unknown installation arguments")
	}
	// 双击安装默认不是管理员：网卡/服务操作需要提权，这里用 UAC 重新拉起自己。
	if handled, code, elevationErr := relaunchInstallElevated(runtime.stderr); elevationErr != nil {
		return elevationErr
	} else if handled {
		if code != 0 {
			return fmt.Errorf("提权安装未成功（exit code %d）", code)
		}
		return nil
	}
	if *packageRoot == "" {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		*packageRoot = filepath.Dir(filepath.Dir(filepath.Dir(filepath.Dir(executable))))
	}
	result, err := distributioninstall.Install(
		ctx,
		distributioninstall.Options{
			Home:        *home,
			HostHome:    *hostHome,
			PackageRoot: *packageRoot,
			Launcher:    *launcher,
			BinDir:      *binDir,
			Service:     !*noService,
			KeepBackup:  *keepBackup,
			Output:      runtime.stderr,
		},
	)
	// 安装期就把各 AI 的全局指令文件接到 <hostHome>/AGENTS.md。server 启动时
	// 还会自愈一次；这里做是为了 --no-service 的安装也能立即生效。
	if err == nil {
		installHostHome := strings.TrimSpace(*hostHome)
		if installHostHome == "" {
			installHostHome = strings.TrimSpace(result.Receipt.HostHome)
		}
		ensureHostAgentInstructions(ctx, runtime, installHostHome)
	}
	// 安装成功后把命令手册落到安装目录；它不是发布包里手写的 HTML，
	// 而是由补全命令树在安装现场生成的构建产物。
	if err == nil && strings.TrimSpace(result.Receipt.Home) != "" {
		meta := manual.Meta{
			Model:       "agy/gemini-4-neon-xhigh",
			Server:      "aws",
			Version:     result.Receipt.ReleaseVersion,
			GeneratedAt: time.Now().Format("2006-01-02 15:04"),
		}
		entries := completion.DocumentationEntries()
		notes := completion.DocumentationGroupNotes()
		pagePath := filepath.Join(result.Receipt.Home, "man", "aih.html")
		if pageErr := manual.Write(entries, notes, meta, pagePath); pageErr != nil {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] 命令手册生成失败（%v），可稍后运行 aih man\n", pageErr)
		}
		if strings.TrimSpace(result.Receipt.Launcher) != "" {
			if manPath, manErr := installUserManPage(runtime, entries, notes, meta, filepath.Dir(result.Receipt.Launcher)); manErr != nil {
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] man 手册页生成失败（%v），可稍后运行 aih man\n", manErr)
			} else if manPath != "" {
				_, _ = fmt.Fprintf(runtime.stderr, "[aih] 终端手册已安装：man aih（%s）\n", manPath)
			}
		}
	}
	if *asJSON {
		_ = json.NewEncoder(runtime.stdout).Encode(result)
	} else if err == nil {
		_, _ = fmt.Fprintln(runtime.stdout, "AIH 已安装，可运行 aih help 或打开 WebUI。")
		if *keepBackup && strings.TrimSpace(result.Receipt.Transaction) != "" {
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] 回滚点已保留（可用 aih install rollback 回退）：%s\n", filepath.Base(filepath.Dir(result.Receipt.Transaction)))
		}
	}
	return err
}

func runInstallRollbackCommand(ctx context.Context, arguments []string, runtime commandRuntime) error {
	flags := flag.NewFlagSet("aih install rollback", flag.ContinueOnError)
	ofFlagUsage(flags, "")
	flags.SetOutput(runtime.stderr)
	home := flags.String("home", readEnv(runtime.lookupEnv, "AIH_HOME_DIR"), "AIH data directory")
	hostHome := flags.String("host-home", readEnv(runtime.lookupEnv, "AIH_HOST_HOME"), "host user home")
	txID := flags.String("id", "", "specific install transaction ID to roll back")
	listOnly := flags.Bool("list", false, "list available verified rollback points")
	restoreData := flags.Bool("restore-data", false, "also restore pre-upgrade aih.db snapshot")
	noService := flags.Bool("no-service", false, "skip stopping/restarting background service during rollback")
	force := flags.Bool("force", false, "proceed even when active background tasks are reported")
	asJSON := flags.Bool("json", false, "print structured JSON result")
	if err := flags.Parse(arguments); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if flags.NArg() != 0 {
		return errors.New("unknown rollback arguments")
	}
	if *listOnly {
		points, err := distributioninstall.ListRollbackPoints(*home)
		if err != nil {
			return err
		}
		if *asJSON {
			return writeJSONDocument(runtime.stdout, map[string]any{"ok": true, "rollbackPoints": points})
		}
		if len(points) == 0 {
			_, _ = fmt.Fprintln(runtime.stdout, "[aih] 暂无可用的安装回滚点。")
			return nil
		}
		for _, pt := range points {
			status := "verified"
			if !pt.Verified {
				status = "corrupt: " + pt.VerifyError
			}
			_, _ = fmt.Fprintf(runtime.stdout, "  %-42s prev=%-10s dataBackup=%-5t %s\n",
				pt.ID, pt.PreviousVersion, pt.HasDataBackup, status)
		}
		return nil
	}
	opts := distributioninstall.RollbackOptions{
		Home:          *home,
		HostHome:      *hostHome,
		TransactionID: *txID,
		RestoreData:   *restoreData,
		Force:         *force,
		Output:        runtime.stderr,
	}
	if *noService {
		disabled := false
		opts.Service = &disabled
	}
	result, err := distributioninstall.Rollback(ctx, opts)
	if *asJSON {
		if err != nil {
			_ = writeJSONDocument(runtime.stdout, map[string]any{"ok": false, "error": err.Error()})
		} else {
			_ = writeJSONDocument(runtime.stdout, result)
		}
		return err
	}
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] %s（恢复前快照：%s）\n", result.Message, result.PreRollbackBackupDir)
	return nil
}

// ensureHostAgentInstructions 把各 AI 的全局指令文件统一到 <hostHome>/AGENTS.md。
// 失败只提示，不影响安装结果。
func ensureHostAgentInstructions(ctx context.Context, runtime commandRuntime, hostHome string) {
	hostHome = strings.TrimSpace(hostHome)
	if hostHome == "" {
		return
	}
	result, err := agentinstructions.Ensure(ctx, agentinstructions.Options{
		HostHome: hostHome,
		Logf: func(format string, args ...any) {
			_, _ = fmt.Fprintf(runtime.stderr, format+"\n", args...)
		},
	})
	if err != nil {
		_, _ = fmt.Fprintln(runtime.stderr, "[aih] 全局 AI 指令文件同步失败（不影响安装）："+err.Error())
		return
	}
	if len(result.Linked) > 0 || len(result.Migrated) > 0 {
		_, _ = fmt.Fprintf(
			runtime.stderr,
			"[aih] 全局 AI 指令文件已统一到 %s（链接 %d，迁移 %d）\n",
			result.Canonical, len(result.Linked), len(result.Migrated),
		)
	}
}
