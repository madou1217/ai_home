package webuitoolkitenvapi

import (
	"context"
	"encoding/base64"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/runtime/toolkit/environment"
	"github.com/madou1217/ai_home/internal/webuiremoteworkspace"
	"github.com/madou1217/ai_home/internal/wintext"
)

// remoteDialTimeout 与 Node 远端通道的单次连接上限一致（12s 量级）。
const remoteDialTimeout = 20 * time.Second

// remoteFacts 是远端探测得到的事实；同一请求 / 作业内缓存。
type remoteFacts struct {
	Platform   string
	HomeDir    string
	Arch       string
	OS         string
	SystemRoot string
}

// sshTarget 是一条 SSH 连接上的执行目标。
//
// 复用 webuiremoteworkspace.Transports 的连接池与跳板链：同一连接上的工作区、
// 终端与 toolkit 探测共享一条已认证 SSH 连接，每个命令走独立 channel；连接配置了
// egressConnectionId 时会先经过跳板机。未注入共享池时退化为每次操作独立连接。
type sshTarget struct {
	key         string
	label       string
	connection  webuiremoteworkspace.Connection
	aiHomeDir   string
	hostHomeDir string
	transports  *webuiremoteworkspace.Transports

	mu    sync.Mutex
	bound *webuiremoteworkspace.BoundTransport
	facts *remoteFacts
}

func newSSHTarget(connection webuiremoteworkspace.Connection, aiHomeDir, hostHomeDir string, transports *webuiremoteworkspace.Transports) *sshTarget {
	label := connection.Label
	if label == "" {
		label = connection.Host
	}
	return &sshTarget{
		key:         "ssh:" + connection.ID,
		label:       label,
		connection:  connection,
		aiHomeDir:   aiHomeDir,
		hostHomeDir: hostHomeDir,
		transports:  transports,
	}
}

func (target *sshTarget) Key() string   { return target.key }
func (target *sshTarget) Kind() string  { return "ssh" }
func (target *sshTarget) Label() string { return target.label }

func (target *sshTarget) ensureBound(ctx context.Context) (*webuiremoteworkspace.BoundTransport, error) {
	target.mu.Lock()
	bound := target.bound
	target.mu.Unlock()
	if bound != nil {
		return bound, nil
	}
	created, err := webuiremoteworkspace.BindTransport(ctx, target.transports, target.aiHomeDir, target.hostHomeDir, target.connection)
	if err != nil {
		return nil, err
	}
	target.mu.Lock()
	if target.bound == nil {
		target.bound = created
	} else {
		created = target.bound
	}
	target.mu.Unlock()
	return created, nil
}

// withRunner 借出一条连接通道执行操作；共享池里同一连接可并发开多个 channel。
func (target *sshTarget) withRunner(ctx context.Context, execute func(webuiremoteworkspace.SessionRunner) (sshremote.Result, error)) (sshremote.Result, error) {
	bound, err := target.ensureBound(ctx)
	if err != nil {
		return sshremote.Result{}, err
	}
	runner, err := bound.Dial(ctx, target.connection, target.hostHomeDir)
	if err != nil {
		return sshremote.Result{}, err
	}
	defer runner.Close()
	return execute(runner)
}

// runCommand 借出一条连接通道执行单条命令。
func (target *sshTarget) runCommand(ctx context.Context, command string, limit int) (sshremote.Result, error) {
	return target.runCommandWithInput(ctx, command, nil, limit)
}

func (target *sshTarget) runCommandWithInput(ctx context.Context, command string, input []byte, limit int) (sshremote.Result, error) {
	return target.withRunner(ctx, func(runner webuiremoteworkspace.SessionRunner) (sshremote.Result, error) {
		if len(input) > 0 {
			if toolRunner, ok := runner.(webuiremoteworkspace.ToolRunner); ok {
				return toolRunner.RunWithInput(ctx, command, input, limit)
			}
		}
		return runner.Run(ctx, command, limit)
	})
}

func (target *sshTarget) ExistingFacts() *remoteFacts {
	target.mu.Lock()
	defer target.mu.Unlock()
	if target.facts == nil {
		return nil
	}
	copied := *target.facts
	return &copied
}

func normalizeRemoteArch(value string) string {
	text := strings.ToLower(strings.TrimSpace(value))
	switch text {
	case "x86_64", "amd64", "x64":
		return "x64"
	case "arm64", "aarch64":
		return "arm64"
	default:
		return text
	}
}

func parsePOSIXFacts(stdout string) (remoteFacts, bool) {
	lines := splitLines(stdout)
	if len(lines) < 3 {
		return remoteFacts{}, false
	}
	osName := lines[1]
	platform := ""
	switch strings.ToLower(osName) {
	case "darwin":
		platform = environment.PlatformMacOS
	case "linux":
		platform = environment.PlatformLinux
	default:
		return remoteFacts{}, false
	}
	return remoteFacts{
		Platform: platform,
		HomeDir:  lines[0],
		OS:       osName,
		Arch:     normalizeRemoteArch(lines[2]),
	}, true
}

func parseWindowsFacts(stdout string) (remoteFacts, bool) {
	lines := splitLines(stdout)
	if len(lines) < 3 || lines[0] == "" {
		return remoteFacts{}, false
	}
	facts := remoteFacts{
		Platform: environment.PlatformWindows,
		HomeDir:  lines[0],
		OS:       "Windows",
		Arch:     normalizeRemoteArch(lines[2]),
	}
	if len(lines) >= 4 {
		facts.SystemRoot = lines[3]
	}
	return facts, true
}

// describe 探测远端平台 / 家目录 / 架构。复用共享连接池已识别的 shell 方言：
// POSIX 走 sh，Windows（默认 shell 可能是 cmd/PowerShell）走 PowerShell。
func (target *sshTarget) describe(ctx context.Context) (remoteFacts, error) {
	if facts := target.ExistingFacts(); facts != nil {
		return *facts, nil
	}
	runCtx, cancel := context.WithTimeout(ctx, remoteDialTimeout)
	defer cancel()
	var facts remoteFacts
	result, err := target.withRunner(runCtx, func(runner webuiremoteworkspace.SessionRunner) (sshremote.Result, error) {
		dialect, dialectErr := webuiremoteworkspace.DetectDialect(runCtx, runner)
		if dialectErr != nil {
			return sshremote.Result{}, dialectErr
		}
		if dialect == webuiremoteworkspace.DialectPowerShell {
			windowsScript := strings.Join([]string{
				"$ErrorActionPreference='SilentlyContinue'",
				"$homeDir=[Environment]::GetFolderPath('UserProfile'); if (-not $homeDir) { $homeDir=$env:USERPROFILE }; if (-not $homeDir) { $homeDir=$HOME }",
				"[Console]::Out.WriteLine($homeDir)",
				"[Console]::Out.WriteLine('Windows')",
				"[Console]::Out.WriteLine($env:PROCESSOR_ARCHITECTURE)",
				"[Console]::Out.WriteLine($env:SystemRoot)",
			}, "; ")
			probe, probeErr := runner.Run(runCtx, sshhost.EncodePowerShellScript(windowsScript), 16*1024)
			if probeErr == nil && probe.Code == 0 {
				if parsed, ok := parseWindowsFacts(string(probe.Stdout)); ok {
					facts = parsed
					return probe, nil
				}
			}
			return probe, probeErr
		}
		posixScript := "printf '%s\\n' \"$HOME\"; uname -s 2>/dev/null || echo unknown; uname -m 2>/dev/null || echo unknown"
		probe, probeErr := runner.Run(runCtx, "sh -lc "+shellQuote(posixScript), 16*1024)
		if probeErr == nil && probe.Code == 0 {
			if parsed, ok := parsePOSIXFacts(string(probe.Stdout)); ok {
				facts = parsed
				return probe, nil
			}
		}
		return probe, probeErr
	})
	if err != nil {
		return remoteFacts{}, err
	}
	if result.Code != 0 || facts.Platform == "" {
		return remoteFacts{}, errUnsupportedRemote
	}
	target.mu.Lock()
	target.facts = &facts
	target.mu.Unlock()
	return facts, nil
}

// host 返回绑定当前 SSH 连接的探测视图。
func (target *sshTarget) host(ctx context.Context) (environment.Host, error) {
	facts, err := target.describe(ctx)
	if err != nil {
		return environment.Host{}, err
	}
	executor := &sshExecutor{target: target, platform: facts.Platform, homeDir: facts.HomeDir}
	return environment.Host{
		Platform: facts.Platform,
		HomeDir:  facts.HomeDir,
		Exists:   func(path string) bool { return target.remotePathExists(ctx, facts.Platform, path) },
		ReadDir:  func(path string) ([]string, error) { return target.remoteListDirectories(ctx, facts.Platform, path) },
		Exec:     executor,
		LookupEnv: func(name string) string {
			if facts.Platform == environment.PlatformWindows && strings.EqualFold(strings.TrimSpace(name), "SystemRoot") {
				return facts.SystemRoot
			}
			return ""
		},
	}, nil
}

// run 在远端执行一个计划。
func (target *sshTarget) run(ctx context.Context, plan environment.Plan, onOutput func(stream string, chunk string)) environment.RunResult {
	facts, err := target.describe(ctx)
	if err != nil {
		return environment.RunResult{SpawnFailed: true, Message: err.Error()}
	}
	executor := &sshExecutor{target: target, platform: facts.Platform, homeDir: facts.HomeDir}
	timeout := time.Duration(plan.TimeoutMS) * time.Millisecond
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	options := environment.ExecOptions{Env: plan.Env, Timeout: timeout, OnOutput: onOutput}
	if plan.Cwd != nil {
		options.Dir = *plan.Cwd
	}
	return executor.Run(ctx, plan.Command, plan.Args, options)
}

func (target *sshTarget) close() {}

// sshExecutor 把 argv 交给远端登录 shell / PowerShell 执行。
//
// 不把参数拼成未引用的字符串：POSIX 每个 argv 元素都经过单引号引用，Windows 经
// PowerShell 单引号引用后由 -EncodedCommand 传入，不受默认 shell 引号规则影响。
type sshExecutor struct {
	target   *sshTarget
	platform string
	homeDir  string
}

func buildPOSIXRunScript(command string, args []string, options environment.ExecOptions, directory string) string {
	parts := make([]string, 0, len(args)+1)
	parts = append(parts, shellQuote(command))
	for _, arg := range args {
		parts = append(parts, shellQuote(arg))
	}
	// 远端宿主环境变量必须先移除再导出：只 export 不会去掉远端已有的同名
	// 变量，而 Windows 目标上残留的 ALL_PROXY 会让远端 curl 直接失败。
	// 顺序是 unset → export，保证导出值覆盖清理结果。
	var exports []string
	for _, key := range options.UnsetEnv {
		if !environmentNamePattern.MatchString(key) {
			continue
		}
		exports = append(exports, "unset "+key)
	}
	for key, value := range options.Env {
		if !environmentNamePattern.MatchString(key) {
			continue
		}
		exports = append(exports, "export "+key+"="+shellQuote(value))
	}
	script := ""
	if len(exports) > 0 {
		script = strings.Join(exports, "; ") + "; "
	}
	script += "cd " + shellQuote(directory) + " && " + strings.Join(parts, " ")
	return "sh -lc " + shellQuote(script)
}

func buildWindowsRunScript(command string, args []string, options environment.ExecOptions, directory string) string {
	statements := []string{
		"$ProgressPreference='SilentlyContinue'",
		"$ErrorActionPreference='Stop'",
	}
	for _, key := range options.UnsetEnv {
		if !environmentNamePattern.MatchString(key) {
			continue
		}
		statements = append(statements, "Remove-Item -Path ('Env:' + "+environment.PowershellQuote(key)+") -ErrorAction SilentlyContinue")
	}
	envKeys := make([]string, 0, len(options.Env))
	for key := range options.Env {
		if environmentNamePattern.MatchString(key) {
			envKeys = append(envKeys, key)
		}
	}
	sort.Strings(envKeys)
	for _, key := range envKeys {
		statements = append(statements, "$env:"+key+" = "+environment.PowershellQuote(options.Env[key]))
	}
	if strings.TrimSpace(directory) != "" {
		statements = append(statements, "Set-Location -LiteralPath "+environment.PowershellQuote(directory))
	}
	quoted := make([]string, 0, len(args)+1)
	quoted = append(quoted, environment.PowershellQuote(command))
	for _, arg := range args {
		quoted = append(quoted, environment.PowershellQuote(arg))
	}
	statements = append(statements, "& "+strings.Join(quoted, " "))
	statements = append(statements, "exit $LASTEXITCODE")
	return "try { " + strings.Join(statements, "; ") + " } catch { [Console]::Error.WriteLine($_.Exception.Message); exit 127 }"
}

// encodeWindowsScript 对大脚本改用 stdin 引导，避免超过 Windows 命令行长度上限。
func encodeWindowsScript(script string) (string, []byte) {
	const inlineLimit = 8 * 1024
	if len(script) <= inlineLimit {
		return sshhost.EncodePowerShellScript(script), nil
	}
	bootstrap := "$s=[Text.Encoding]::UTF8.GetString([Convert]::FromBase64String([Console]::In.ReadToEnd())); Invoke-Expression $s"
	return sshhost.EncodePowerShellScript(bootstrap), []byte(base64.StdEncoding.EncodeToString([]byte(script)))
}

func (executor *sshExecutor) Run(ctx context.Context, command string, args []string, options environment.ExecOptions) environment.RunResult {
	timeout := options.Timeout
	if timeout <= 0 {
		timeout = 30 * time.Minute
	}
	runCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	directory := strings.TrimSpace(options.Dir)
	if directory == "" {
		directory = executor.homeDir
	}
	var remoteCommand string
	var input []byte
	if executor.platform == environment.PlatformWindows {
		remoteCommand, input = encodeWindowsScript(buildWindowsRunScript(command, args, options, directory))
	} else {
		remoteCommand = buildPOSIXRunScript(command, args, options, directory)
	}
	result, err := executor.target.runCommandWithInput(runCtx, remoteCommand, input, maxOutputLimit(options.MaxOutputBytes))
	if err != nil {
		timedOut := runCtx.Err() == context.DeadlineExceeded
		return environment.RunResult{
			TimedOut:    timedOut,
			SpawnFailed: !timedOut,
			Message:     err.Error(),
		}
	}
	code := result.Code
	runResult := environment.RunResult{
		OK:        code == 0,
		ExitCode:  &code,
		Stdout:    wintext.Decode(result.Stdout),
		Stderr:    wintext.Decode(result.Stderr),
		Truncated: result.Truncated,
	}
	if options.OnOutput != nil {
		if len(runResult.Stdout) > 0 {
			options.OnOutput("stdout", runResult.Stdout)
		}
		if len(runResult.Stderr) > 0 {
			options.OnOutput("stderr", runResult.Stderr)
		}
	}
	return runResult
}

func maxOutputLimit(value int) int {
	if value <= 0 {
		return 64 * 1024
	}
	if value < 1024 {
		return 1024
	}
	if value > 1024*1024 {
		return 1024 * 1024
	}
	return value
}

// remotePathExists 判断远端路径是否存在（POSIX test -e / Windows Test-Path）。
func (target *sshTarget) remotePathExists(ctx context.Context, platform string, path string) bool {
	if strings.TrimSpace(path) == "" {
		return false
	}
	runCtx, cancel := context.WithTimeout(ctx, remoteDialTimeout)
	defer cancel()
	var command string
	if platform == environment.PlatformWindows {
		script := "$ErrorActionPreference='SilentlyContinue'; if (Test-Path -LiteralPath " + environment.PowershellQuote(path) + ") { exit 0 } else { exit 1 }"
		command = sshhost.EncodePowerShellScript(script)
	} else {
		command = "sh -lc " + shellQuote("test -e "+shellQuote(path))
	}
	result, err := target.runCommand(runCtx, command, 4096)
	if err != nil {
		return false
	}
	return result.Code == 0
}

// remoteListDirectories 列出远端目录下的子目录名（POSIX ls / Windows Get-ChildItem）。
func (target *sshTarget) remoteListDirectories(ctx context.Context, platform string, path string) ([]string, error) {
	runCtx, cancel := context.WithTimeout(ctx, remoteDialTimeout)
	defer cancel()
	var command string
	if platform == environment.PlatformWindows {
		script := "$ErrorActionPreference='Stop'; try { $p=" + environment.PowershellQuote(path) + "; if (-not (Test-Path -LiteralPath $p -PathType Container)) { exit 3 }; Get-ChildItem -LiteralPath $p -Directory -Force -ErrorAction Stop | ForEach-Object { [Console]::Out.WriteLine($_.Name) } } catch { [Console]::Error.WriteLine($_.Exception.Message); exit 3 }"
		command = sshhost.EncodePowerShellScript(script)
	} else {
		command = "sh -lc " + shellQuote("ls -1Ap "+shellQuote(path))
	}
	result, err := target.runCommand(runCtx, command, 64*1024)
	if err != nil {
		return nil, err
	}
	if result.Code != 0 {
		return nil, errRemoteDirectoryUnavailable
	}
	names := make([]string, 0)
	for _, line := range splitLines(string(result.Stdout)) {
		if platform == environment.PlatformWindows {
			if line == "" || line == "." || line == ".." {
				continue
			}
			names = append(names, line)
			continue
		}
		if !strings.HasSuffix(line, "/") {
			continue
		}
		name := strings.TrimSuffix(line, "/")
		if name == "" || name == "." || name == ".." {
			continue
		}
		names = append(names, name)
	}
	return names, nil
}

func splitLines(value string) []string {
	raw := strings.Split(strings.ReplaceAll(value, "\r\n", "\n"), "\n")
	lines := make([]string, 0, len(raw))
	for _, line := range raw {
		trimmed := strings.TrimSpace(line)
		if trimmed != "" {
			lines = append(lines, trimmed)
		}
	}
	return lines
}
