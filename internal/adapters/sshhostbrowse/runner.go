// Package sshhostbrowse 把 sshremote 的远端执行能力接到 WebUI 目录浏览的 Runner 端口。
//
// 支持 POSIX 与 Windows PowerShell 远端浏览（含空路径 / ~ / 相对路径解析远端家目录），
// 也支持已配置 reverseTunnel 或 egressConnectionId 跳板链的连接。
package sshhostbrowse

import (
	"context"
	"errors"
	"path"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/sshhost"
	"github.com/madou1217/ai_home/internal/adapters/sshremote"
	"github.com/madou1217/ai_home/internal/transport/http/webuisshhostbrowseapi"
	"golang.org/x/crypto/ssh"
)

const posixDetectAndHomeCommand = `uname -s && printf 'AIH_POSIX\n%s\n' "$HOME"`

var windowsDetectAndHomeCommand = sshhost.WindowsBrowseHomeCommand()

type remoteCommandRunner interface {
	Run(context.Context, string, int) (sshremote.Result, error)
	RunArgv(context.Context, []string, int) (sshremote.Result, error)
}

// detectRemoteHome probes POSIX first. The Windows command can start from
// either cmd.exe or PowerShell and explicitly returns a UTF-8 profile path.
func detectRemoteHome(ctx context.Context, runner remoteCommandRunner) (dialect, home string, ok bool, err error) {
	result, err := runner.Run(ctx, posixDetectAndHomeCommand, 64*1024)
	if err != nil {
		return "", "", false, err
	}
	if result.Code == 0 {
		dialect, home, ok = parseDetectAndHome(string(result.Stdout))
		if ok && dialect == sshhost.DialectPOSIX {
			if strings.TrimSpace(home) == "" {
				home = "/"
			}
			return dialect, home, true, nil
		}
	}
	result, err = runner.Run(ctx, windowsDetectAndHomeCommand, 64*1024)
	if err != nil {
		return "", "", false, err
	}
	if result.Code != 0 {
		return "", "", false, nil
	}
	dialect, home, ok = parseDetectAndHome(string(result.Stdout))
	if !ok || dialect != sshhost.DialectPowerShell || strings.TrimSpace(home) == "" {
		return "", "", false, nil
	}
	return dialect, home, true, nil
}

func powerShellArgvScript(argv []string, marker string) (string, error) {
	if len(argv) == 0 || strings.TrimSpace(argv[0]) == "" {
		return "", errors.New("远端命令不能为空")
	}
	if strings.TrimSpace(marker) == "" {
		return "", errors.New("PowerShell 执行标记不能为空")
	}
	commandTokens := make([]string, 0, len(argv))
	commandTokens = append(commandTokens, sshhost.PSQuote(argv[0]))
	for _, argument := range argv[1:] {
		if isPowerShellParameterToken(argument) {
			commandTokens = append(commandTokens, argument)
		} else {
			commandTokens = append(commandTokens, sshhost.PSQuote(argument))
		}
	}
	invocation := "& " + strings.Join(commandTokens, " ")
	return "[Console]::Error.WriteLine(" + sshhost.PSQuote(marker) + ")\n" +
		"$ErrorActionPreference = 'Stop'\n" +
		"$aihInvocation = " + sshhost.PSQuote(invocation) + "\n" +
		"Invoke-Expression $aihInvocation\n" +
		"$aihSucceeded = $?\n" +
		"$aihExitCode = $LASTEXITCODE\n" +
		"if ($null -ne $aihExitCode) { exit $aihExitCode }\n" +
		"if (-not $aihSucceeded) { exit 1 }\n" +
		"exit 0\n", nil
}

func isPowerShellParameterToken(argument string) bool {
	if len(argument) < 2 || argument[0] != '-' {
		return false
	}
	index := 0
	for index < len(argument) && argument[index] == '-' {
		index++
	}
	if index == len(argument) || !isASCIIAlpha(argument[index]) {
		return false
	}
	for ; index < len(argument); index++ {
		character := argument[index]
		if !isASCIIAlpha(character) && !isASCIIDigit(character) && character != '-' && character != '_' && character != ':' && character != '\\' {
			return false
		}
	}
	return true
}

func isASCIIAlpha(character byte) bool {
	return character >= 'a' && character <= 'z' || character >= 'A' && character <= 'Z'
}

func isASCIIDigit(character byte) bool {
	return character >= '0' && character <= '9'
}

const powerShellExecMarker = "AIH_POWERSHELL_EXEC_MARKER_9F2C1B8A"

// runRemoteArgv tries PowerShell first. Its stderr marker distinguishes a
// started PowerShell process from a POSIX "powershell not found" error, so
// Windows command execution avoids a separate OS-detection round trip.
func runRemoteArgv(ctx context.Context, runner remoteCommandRunner, argv []string, maxOutputBytes int) (sshremote.Result, error) {
	script, err := powerShellArgvScript(argv, powerShellExecMarker)
	if err != nil {
		return sshremote.Result{}, err
	}
	result, err := runner.Run(ctx, sshhost.EncodePowerShellScript(script), maxOutputBytes)
	if err != nil {
		return sshremote.Result{}, err
	}
	if strings.Contains(string(result.Stderr), powerShellExecMarker) {
		return result, nil
	}
	return runner.RunArgv(ctx, argv, maxOutputBytes)
}

// Runner 实现 webuisshhostbrowseapi.Runner 与 webuisshhostbrowseapi.DirectoryBrowser。
type Runner struct {
	HomeDir         string
	HostKeyCallback ssh.HostKeyCallback
}

// Run 在指定连接上执行 argv，返回远端 stdout。
func (runner Runner) Run(ctx context.Context, connection webuisshhostbrowseapi.Conn, argv []string) ([]byte, error) {
	if strings.TrimSpace(connection.EgressConnectionID) != "" && connection.Jump == nil {
		return nil, &webuisshhostbrowseapi.RemoteFailure{
			Code:    "ssh_egress_unresolved",
			Message: "该连接的出口连接不存在或跳板链无效。",
		}
	}
	client, err := sshremote.Dial(ctx, configForWithHostKeyPolicy(connection, runner.HomeDir, runner.HostKeyCallback), 0)
	if err != nil {
		return nil, translate(err)
	}
	defer func() { _ = client.Close() }()
	result, err := runRemoteArgv(ctx, client, argv, 0)
	if err != nil {
		return nil, translate(err)
	}
	if result.Code != 0 {
		cause := sshhost.ClassifyBrowseFailure(result.Code, string(result.Stderr))
		return nil, &webuisshhostbrowseapi.RemoteFailure{Code: cause.Code, Message: cause.Message}
	}
	return result.Stdout, nil
}

// BrowseDirectory 在单次 SSH 会话中解析远端家目录/方言并列出目标目录。
func (runner Runner) BrowseDirectory(
	ctx context.Context,
	connection webuisshhostbrowseapi.Conn,
	subDir string,
	maxOutputBytes int,
) (webuisshhostbrowseapi.DirectoryResult, error) {
	return runner.browseDirectory(ctx, connection, subDir, maxOutputBytes, false)
}

// BrowseDirectoryNames supplies the child directories needed by the picker.
func (runner Runner) BrowseDirectoryNames(ctx context.Context, connection webuisshhostbrowseapi.Conn, subDir string, maxOutputBytes int) (webuisshhostbrowseapi.DirectoryResult, error) {
	return runner.browseDirectory(ctx, connection, subDir, maxOutputBytes, true)
}

func (runner Runner) browseDirectory(ctx context.Context, connection webuisshhostbrowseapi.Conn, subDir string, maxOutputBytes int, namesOnly bool) (webuisshhostbrowseapi.DirectoryResult, error) {
	if strings.TrimSpace(connection.EgressConnectionID) != "" && connection.Jump == nil {
		return webuisshhostbrowseapi.DirectoryResult{}, &webuisshhostbrowseapi.RemoteFailure{
			Code:    "ssh_egress_unresolved",
			Message: "该连接的出口连接不存在或跳板链无效。",
		}
	}
	client, err := sshremote.Dial(ctx, configForWithHostKeyPolicy(connection, runner.HomeDir, runner.HostKeyCallback), 0)
	if err != nil {
		return webuisshhostbrowseapi.DirectoryResult{}, translate(err)
	}
	defer func() { _ = client.Close() }()

	if strings.HasPrefix(subDir, "/") && !sshhost.IsWindowsPath(subDir) {
		cleanDir := path.Clean(subDir)
		return runPOSIXListing(ctx, client, cleanDir, maxOutputBytes)
	}

	dialect, home, ok, err := detectRemoteHome(ctx, client)
	if err != nil {
		return webuisshhostbrowseapi.DirectoryResult{}, translate(err)
	}
	if !ok {
		return webuisshhostbrowseapi.DirectoryResult{}, &webuisshhostbrowseapi.RemoteFailure{
			Code:    "remote_io_error",
			Message: "无法识别远端操作系统或读取用户家目录。",
		}
	}
	currentDir := sshhost.ResolveBrowsePath(subDir, home, dialect)
	if dialect == sshhost.DialectPowerShell {
		return runPowerShellListing(ctx, client, currentDir, maxOutputBytes, namesOnly)
	}
	cleanDir := path.Clean(currentDir)
	if !strings.HasPrefix(cleanDir, "/") {
		cleanDir = "/"
	}
	return runPOSIXListing(ctx, client, cleanDir, maxOutputBytes)
}

func runPOSIXListing(
	ctx context.Context,
	client *sshremote.Client,
	directory string,
	maxOutputBytes int,
) (webuisshhostbrowseapi.DirectoryResult, error) {
	result, err := client.RunArgv(ctx, webuisshhostbrowseapi.ListArgv(directory), maxOutputBytes+1)
	if err != nil {
		return webuisshhostbrowseapi.DirectoryResult{}, translate(err)
	}
	if result.Code != 0 {
		cause := sshhost.ClassifyBrowseFailure(result.Code, string(result.Stderr))
		return webuisshhostbrowseapi.DirectoryResult{}, &webuisshhostbrowseapi.RemoteFailure{Code: cause.Code, Message: cause.Message}
	}
	stdout := result.Stdout
	truncated := false
	if maxOutputBytes > 0 && len(stdout) > maxOutputBytes {
		stdout = webuisshhostbrowseapi.TruncateAtLine(stdout, maxOutputBytes)
		truncated = true
	}
	entries := webuisshhostbrowseapi.ParseListing(string(stdout), directory)
	directories := make([]webuisshhostbrowseapi.Directory, 0, len(entries))
	for _, entry := range entries {
		if entry.IsDirectory {
			directories = append(directories, webuisshhostbrowseapi.Directory{Name: entry.Name, Path: entry.Path})
		}
	}
	return webuisshhostbrowseapi.DirectoryResult{
		CurrentDir:  directory,
		ParentDir:   webuisshhostbrowseapi.ParentRemotePath(directory),
		Entries:     entries,
		Directories: directories,
		Truncated:   truncated,
	}, nil
}

func runPowerShellListing(
	ctx context.Context,
	client *sshremote.Client,
	directory string,
	maxOutputBytes int,
	namesOnly bool,
) (webuisshhostbrowseapi.DirectoryResult, error) {
	var command string
	if namesOnly {
		command = sshhost.WindowsDirectoriesOnlyCommand(directory)
	} else {
		command = sshhost.ListDirCommand(sshhost.DialectPowerShell, directory)
	}
	result, err := client.Run(ctx, command, maxOutputBytes+1)
	if err != nil {
		return webuisshhostbrowseapi.DirectoryResult{}, translate(err)
	}
	if result.Code != 0 {
		cause := sshhost.ClassifyBrowseFailure(result.Code, string(result.Stderr))
		return webuisshhostbrowseapi.DirectoryResult{}, &webuisshhostbrowseapi.RemoteFailure{Code: cause.Code, Message: cause.Message}
	}
	stdout := result.Stdout
	truncated := false
	if maxOutputBytes > 0 && len(stdout) > maxOutputBytes {
		stdout = webuisshhostbrowseapi.TruncateAtLine(stdout, maxOutputBytes)
		truncated = true
	}
	rawEntries := sshhost.ParseListDirOutput(string(stdout))
	entries := make([]webuisshhostbrowseapi.Entry, 0, len(rawEntries))
	directories := make([]webuisshhostbrowseapi.Directory, 0, len(rawEntries))
	for _, raw := range rawEntries {
		fullPath := sshhost.JoinRemotePath(directory, raw.Name, sshhost.DialectPowerShell)
		isDir := raw.Type == "d"
		entryType := raw.Type
		if entryType == "f" {
			entryType = "-"
		}
		var modified string
		if raw.Mtime > 0 {
			modified = strconv.FormatInt(raw.Mtime, 10)
		}
		entries = append(entries, webuisshhostbrowseapi.Entry{
			Name:        raw.Name,
			Path:        fullPath,
			Type:        entryType,
			IsDirectory: isDir,
			Size:        raw.Size,
			Modified:    modified,
		})
		if isDir {
			directories = append(directories, webuisshhostbrowseapi.Directory{Name: raw.Name, Path: fullPath})
		}
	}
	sort.SliceStable(entries, func(i, j int) bool { return entries[i].Name < entries[j].Name })
	sort.SliceStable(directories, func(i, j int) bool { return directories[i].Name < directories[j].Name })
	return webuisshhostbrowseapi.DirectoryResult{
		CurrentDir:  directory,
		ParentDir:   sshhost.ParentRemotePath(directory, sshhost.DialectPowerShell),
		Entries:     entries,
		Directories: directories,
		Truncated:   truncated,
	}, nil
}

func parseDetectAndHome(stdout string) (dialect string, home string, ok bool) {
	lines := strings.Split(strings.ReplaceAll(stdout, "\r\n", "\n"), "\n")
	for idx, rawLine := range lines {
		line := strings.TrimSpace(rawLine)
		if line == "AIH_POSIX" {
			homeDir := ""
			if idx+1 < len(lines) {
				homeDir = strings.TrimSpace(lines[idx+1])
			}
			return sshhost.DialectPOSIX, homeDir, true
		}
		if line == "AIH_WINDOWS" {
			homeDir := ""
			if idx+1 < len(lines) {
				homeDir = strings.TrimSpace(lines[idx+1])
			}
			return sshhost.DialectPowerShell, homeDir, true
		}
	}
	return "", "", false
}

func configFor(connection webuisshhostbrowseapi.Conn, homeDir string) sshremote.Config {
	return configForWithHostKeyPolicy(connection, homeDir, nil)
}

func configForWithHostKeyPolicy(connection webuisshhostbrowseapi.Conn, homeDir string, hostKeyCallback ssh.HostKeyCallback) sshremote.Config {
	config := sshremote.Config{
		Host:         connection.Host,
		Port:         connection.Port,
		User:         connection.User,
		AuthType:     connection.AuthType,
		Password:     connection.Password,
		PrivateKey:   connection.PrivateKey,
		IdentityFile: connection.IdentityFile,
		HomeDir:      homeDir,
	}
	if connection.Jump != nil {
		jump := configForWithHostKeyPolicy(*connection.Jump, homeDir, hostKeyCallback)
		config.Jump = &jump
	}
	return sshremote.WithHostKeyPolicy(config, hostKeyCallback)
}

var identityMessages = map[string]string{
	sshhost.IdentityFileRequired:           "SSH identity file path is required.",
	sshhost.IdentityFileMustBeAbsolute:     "SSH identity file path must be absolute or start with ~/.",
	sshhost.IdentityFileOutsideSSHDir:      "SSH identity file must be inside the current server user SSH directory.",
	sshhost.IdentityFileNotFound:           "SSH identity file was not found.",
	sshhost.IdentityFileNotRegularFile:     "SSH identity file must be a regular file.",
	sshhost.IdentityFilePermissionsTooOpen: "SSH identity file permissions must not allow group or other access.",
}

func translate(err error) error {
	var remoteError *sshremote.Error
	if errors.As(err, &remoteError) && remoteError != nil {
		var idErr *sshhost.IdentityFileError
		if errors.As(remoteError.Err, &idErr) && idErr != nil {
			msg := identityMessages[idErr.Code]
			if msg == "" {
				msg = remoteError.Message
			}
			return &webuisshhostbrowseapi.RemoteFailure{
				Code:    "invalid_identity_file",
				Reason:  idErr.Code,
				Message: msg,
			}
		}
		return &webuisshhostbrowseapi.RemoteFailure{Code: remoteError.Code, Message: remoteError.Message}
	}
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, context.Canceled) {
		return &webuisshhostbrowseapi.RemoteFailure{Code: "ssh_timeout", Message: "读取远端目录超时。"}
	}
	return &webuisshhostbrowseapi.RemoteFailure{Code: "remote_execution_failed", Message: err.Error()}
}
