package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	goruntime "runtime"
	"strings"
	"syscall"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/remotefs"
	connectorclient "github.com/madou1217/ai_home/internal/adapters/workspaceconnector"
	connectorapi "github.com/madou1217/ai_home/internal/adapters/workspaceconnectorapi"
	"github.com/madou1217/ai_home/internal/remoteconnector"
	"github.com/madou1217/ai_home/internal/runtime/workspacelink"
	"github.com/madou1217/ai_home/internal/runtime/wslhost"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

// runWorkspaceCommand owns the local Workspace Connector command surface. The
// connector runs no provider or model; it only exposes one selected root.
func runWorkspaceCommand(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "workspace" {
		return false, nil
	}
	if len(arguments) < 2 || arguments[1] == "--help" || arguments[1] == "-h" {
		writeWorkspaceUsage(runtime.stdout)
		return true, nil
	}
	action := strings.ToLower(strings.TrimSpace(arguments[1]))
	switch action {
	case "ssh-link":
		return true, runWorkspaceSSHLink(ctx, arguments[2:], runtime)
	case "pty":
		return true, runWorkspacePTY(ctx, arguments[2:], runtime)
	case "watch":
		return true, runWorkspaceWatch(ctx, arguments[2:], runtime)
	case "native":
		return true, runWorkspaceNative(ctx, arguments[2:], runtime)
	case "recovery":
		return true, runWorkspaceRecovery(ctx, arguments[2:], runtime)
	case "storage":
		return true, runWorkspaceStorage(arguments[2:], runtime)
	case "wsl":
		return true, runWorkspaceWSL(ctx, arguments[2:], runtime)
	case "connect", "ls", "list", "revoke", "enroll", "status", "approvals":
	case "__job-runner":
		if len(arguments) < 3 || strings.TrimSpace(arguments[2]) == "" {
			return true, errors.New("用法: aih workspace __job-runner <spoolDir>")
		}
		return true, connectorclient.RunJobRunner(strings.TrimSpace(arguments[2]))
	default:
		return true, fmt.Errorf("unknown workspace command: %s", action)
	}
	options, positionals, err := parseWorkspaceOptions(arguments[2:])
	if err != nil {
		return true, err
	}
	if options.help {
		writeWorkspaceUsage(runtime.stdout)
		return true, nil
	}
	if options.sshLink && action != "connect" {
		return true, errors.New("--ssh-link applies to workspace connect")
	}
	if options.codeStdin {
		if action != "connect" {
			return true, errors.New("--code-stdin applies to workspace connect")
		}
		options.code, err = readWorkspaceEnrollmentCode(ctx, runtime.stdin)
		if err != nil {
			return true, err
		}
	}
	client, profile, profileID, err := newWorkspaceClient(ctx, runtime, options.server)
	if err != nil {
		return true, err
	}
	switch action {
	case "connect":
		return true, runWorkspaceConnect(ctx, client, profile, profileID, options, runtime)
	case "ls", "list", "status":
		return true, runWorkspaceList(ctx, client, options, runtime)
	case "revoke":
		if len(positionals) != 1 || strings.TrimSpace(positionals[0]) == "" {
			return true, errors.New("用法: aih workspace revoke <workspaceId>")
		}
		return true, runWorkspaceRevoke(ctx, client, positionals[0], runtime)
	case "enroll":
		return true, runWorkspaceEnroll(ctx, client, options, runtime)
	case "approvals":
		return true, runWorkspaceApprovals(ctx, client, positionals, options, runtime)
	default:
		return true, fmt.Errorf("unknown workspace command: %s", action)
	}
}

type workspaceOptions struct {
	server      string
	root        string
	label       string
	code        string
	codeStdin   bool
	approval    string
	jsonOutput  bool
	noReconnect bool
	noCommand   bool
	sshLink     bool

	native                bool
	isolatedPTY           bool
	stateDir              string
	wslDistribution       string
	wslWorkspaceRootLinux string
	wslStateDirLinux      string
	wslSupervisorRoot     string

	help bool
}

func parseWorkspaceOptions(args []string) (workspaceOptions, []string, error) {
	options := workspaceOptions{}
	positionals := make([]string, 0)
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		switch {
		case token == "--code-stdin":
			options.codeStdin = true
		case token == "--json":
			options.jsonOutput = true
		case token == "--no-reconnect":
			options.noReconnect = true
		case token == "--no-command":
			options.noCommand = true
		case token == "--ssh-link":
			options.sshLink = true
		case token == "--native":
			options.native = true
		case token == "--isolated-pty":
			options.isolatedPTY = true
		case token == "--help" || token == "-h":
			options.help = true
		case strings.HasPrefix(token, "--"):
			name, value, consumed, err := parseWorkspaceOption(args, index)
			if err != nil {
				return workspaceOptions{}, nil, err
			}
			index += consumed - 1
			switch name {
			case "--server":
				options.server = value
			case "--root":
				options.root = value
			case "--label":
				options.label = value
			case "--code":
				options.code = value
			case "--approval":
				options.approval = strings.ToLower(value)
			case "--state-dir":
				options.stateDir = value
			case "--wsl-distribution":
				options.wslDistribution = value
			default:
				return workspaceOptions{}, nil, fmt.Errorf("unknown option: %s", name)
			}
		default:
			positionals = append(positionals, token)
		}
	}
	if options.codeStdin && options.code != "" {
		return workspaceOptions{}, nil, errors.New("--code and --code-stdin are mutually exclusive")
	}
	switch options.approval {
	case "", "never", "destructive", "all":
	default:
		return workspaceOptions{}, nil, errors.New("--approval must be never, destructive or all")
	}
	return options, positionals, nil
}

// parseWorkspaceOption accepts a token that begins with '-' for --code because
// base64url enrollment codes and session tokens may legitimately start with '-'.
func parseWorkspaceOption(args []string, index int) (string, string, int, error) {
	token := strings.TrimSpace(args[index])
	if equal := strings.IndexByte(token, '='); equal > 0 {
		name := token[:equal]
		value := strings.TrimSpace(token[equal+1:])
		if value == "" {
			return "", "", 0, fmt.Errorf("%s requires a value", name)
		}
		return name, value, 1, nil
	}
	if index+1 >= len(args) {
		return "", "", 0, fmt.Errorf("%s requires a value", token)
	}
	value := strings.TrimSpace(args[index+1])
	if value == "" {
		return "", "", 0, fmt.Errorf("%s requires a value", token)
	}
	if token != "--code" && strings.HasPrefix(value, "-") {
		return "", "", 0, fmt.Errorf("%s requires a value", token)
	}
	return token, value, 2, nil
}

func newWorkspaceClient(ctx context.Context, runtime commandRuntime, requestedServer string) (*connectorapi.Client, map[string]any, string, error) {
	home, err := resolveAIHome(runtime)
	if err != nil {
		return nil, nil, "", err
	}
	store, err := webuicontrolplaneapi.ListProfiles(ctx, home)
	if err != nil {
		return nil, nil, "", fmt.Errorf("read server profiles: %w", err)
	}
	profile, profileID, err := selectRemoteProfile(store, requestedServer)
	if err != nil {
		return nil, nil, "", err
	}
	client, err := connectorapi.New(runtime.managementAPI, connectorapi.Config{
		BaseURL:       textValueFromMap(profile, "endpoint"),
		ManagementKey: textValueFromMap(profile, "managementKey"),
	})
	if err != nil {
		return nil, nil, "", errors.New("selected Server profile has no usable management connection")
	}
	return client, profile, profileID, nil
}

func runWorkspaceConnect(ctx context.Context, client *connectorapi.Client, profile map[string]any, profileID string, options workspaceOptions, runtime commandRuntime) error {
	connectCtx, stop := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)
	defer stop()
	root := strings.TrimSpace(options.root)
	if root == "" {
		root = "."
	}
	absoluteRoot, err := filepath.Abs(root)
	if err != nil {
		return errors.New("workspace root is invalid")
	}
	if options.isolatedPTY && (!options.native || options.noCommand) {
		return errors.New("--isolated-pty requires native command execution")
	}
	if options.native {
		if options.root == "" || (options.approval != "" && options.approval != "all") {
			return errors.New("native connector requires explicit root and all-command approval")
		}
		absoluteRoot, err = filepath.EvalSymlinks(absoluteRoot)
		if err != nil {
			return err
		}
		options.stateDir, err = validateNativeState(absoluteRoot, options.stateDir)
		if err != nil {
			return err
		}
		storage, err := remotefs.InspectNativeStorage(absoluteRoot, options.stateDir)
		if err != nil {
			return err
		}
		_, _ = fmt.Fprintf(runtime.stderr, "[aih] native storage runtime=%s backend=%s filesystem=%s\n", storage.Runtime, storage.Backend, storage.Filesystem)
	} else if options.stateDir != "" {
		return errors.New("--state-dir requires --native")
	}
	label := strings.TrimSpace(options.label)
	if label == "" {
		label = filepath.Base(absoluteRoot)
	}
	endpoint := textValueFromMap(profile, "endpoint")
	home, err := resolveAIHome(runtime)
	if err != nil {
		return err
	}
	sessions, err := openWorkspaceSessionStore(home)
	if err != nil {
		return err
	}
	token := strings.TrimSpace(options.code)
	workspaceID := ""
	connectorID := ""
	if token == "" {
		if saved, found := sessions.FindModeWSL(profileID, endpoint, absoluteRoot, options.native, options.stateDir, options.wslDistribution); found {
			token, workspaceID, connectorID = saved.Token, saved.WorkspaceID, saved.ConnectorID
			if options.wslDistribution == "" {
				options.wslDistribution = saved.WSLDistribution
			}
		}
	}
	isolatedPTYHostSupported := goruntime.GOOS == "darwin" || goruntime.GOOS == "linux" ||
		(goruntime.GOOS == "windows" && strings.TrimSpace(options.wslDistribution) != "")
	if options.isolatedPTY && !isolatedPTYHostSupported {
		return errors.New("--isolated-pty requires macOS/Linux or Windows with --wsl-distribution")
	}
	if options.wslDistribution != "" {
		if goruntime.GOOS != "windows" || !options.native || options.noCommand {
			return errors.New("--wsl-distribution requires a Windows native connector with command execution enabled")
		}
		info, inspectErr := wslhost.InspectWorkspace(connectCtx, options.wslDistribution, absoluteRoot, options.stateDir)
		if inspectErr != nil {
			return fmt.Errorf("WSL2 preflight failed: %w", inspectErr)
		}
		if !info.ExecutionReady || !info.DrvFSVerified || !info.WorkspaceBindProbe {
			return errors.New("selected WSL distribution does not satisfy the isolated execution preflight")
		}
		if !info.ExecutionBoundaryReady {
			return errors.New("selected WSL distribution cannot grant RemoteExec: " + info.ExecutionBoundaryBlocker)
		}
		options.wslWorkspaceRootLinux = info.WorkspaceRootLinux
		options.wslStateDirLinux = info.StateDirLinux
		options.wslSupervisorRoot, err = wslhost.Prepare(connectCtx, options.wslDistribution)
		if err != nil {
			return fmt.Errorf("prepare WSL ext4 supervisor state: %w", err)
		}
		_, _ = fmt.Fprintf(runtime.stderr, "[aih] WSL2 backend distribution=%s workspace=%s filesystem=%s supervisor=%s\n", options.wslDistribution, options.wslWorkspaceRootLinux, info.WorkspaceFilesystem, options.wslSupervisorRoot)
	}
	var link *workspacelink.Authority
	var linkHTTP *http.Client
	if options.sshLink {
		if goruntime.GOOS != "linux" {
			return errors.New("--ssh-link requires a Linux Workspace Connector with a private Unix socket; run workspace ssh-link on the Hub host")
		}
		address, err := workspacelink.LoopbackAddress(endpoint)
		if err != nil {
			return err
		}
		cfg := workspaceLinkConfig(profile)
		link, err = workspacelink.Listen(connectCtx, address, cfg.ManagementKey, workspaceID, connectorID, workspaceLinkVerify(cfg))
		if err != nil {
			return err
		}
		defer link.Close()
		_, _ = fmt.Fprintln(runtime.stderr, "[aih] workspace SSH link socket:", link.Socket())
		if err = link.WaitReady(connectCtx); err != nil {
			return err
		}
		linkHTTP = link.Client()
		defer linkHTTP.CloseIdleConnections()
		client, err = connectorapi.New(linkHTTP, cfg)
		if err != nil {
			return err
		}
	}
	enrollmentToken := ""
	resumeEnrollment := false
	if options.native && workspaceID == "" {
		receipt, err := nativeEnrollmentReceiptFor(connectCtx, profileID, endpoint, absoluteRoot, options.stateDir, token)
		if err != nil {
			return err
		}
		enrollmentToken = receipt.Token
		if token == "" {
			token = enrollmentToken
			resumeEnrollment = true
		}
	}
	if token == "" {
		var enrollment connectorapi.Enrollment
		var enrollErr error
		if options.native {
			return errors.New("native enrollment requires --code or --code-stdin from aih workspace enroll --native, or a saved native session")
		}
		enrollment, enrollErr = client.CreateEnrollment(connectCtx, label, 0)
		if enrollErr != nil {
			return workspaceCLIError(enrollErr)
		}
		token = enrollment.Code
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] workspace enrollment created for %s (expires %s)\n",
			label, time.UnixMilli(enrollment.ExpiresAt).Format(time.RFC3339))
	}
	config := connectorclient.Config{
		Endpoint: endpoint, Root: absoluteRoot, Label: label, HTTPClient: linkHTTP,
		Token: token, WorkspaceID: workspaceID, ConnectorID: connectorID,
		EnrollmentToken: enrollmentToken, ResumeEnrollment: resumeEnrollment,
		StateDir:       filepath.Join(home, "run", "workspace-jobs"),
		ApprovalMode:   options.approval,
		DisableCommand: options.noCommand,

		ExperimentalWriteStateDir: options.stateDir,
		EnableRemoteWatch:         options.native,
		EnableRemoteExec:          options.native && !options.noCommand && (goruntime.GOOS != "windows" || options.wslDistribution != ""),
		RequireRemoteExecSandbox:  options.native && !options.noCommand && (goruntime.GOOS != "windows" || options.wslDistribution != ""),
		EnableBinaryRead:          options.native, EnableRemotePTY: options.isolatedPTY,
		WSLDistribution: options.wslDistribution, WSLWorkspaceRootLinux: options.wslWorkspaceRootLinux,
		WSLStateDirLinux: options.wslStateDirLinux, WSLSupervisorRoot: options.wslSupervisorRoot,

		OnSession: func(session connectorclient.Session) error {
			err := sessions.Save(workspaceSession{
				ServerProfileID: profileID, Endpoint: endpoint, Root: absoluteRoot,
				Label: session.Label, WorkspaceID: session.WorkspaceID,
				ConnectorID: session.ConnectorID, Token: session.SessionToken,
				UpdatedAt: time.Now().UnixMilli(), Native: options.native, StateDir: options.stateDir, WSLDistribution: options.wslDistribution,
			})
			if err == nil && link != nil {
				link.SetIdentity(session.WorkspaceID, session.ConnectorID)
			}
			return err
		},
	}
	err = connectorclient.Supervise(connectCtx, config, connectorclient.SuperviseOptions{
		NoReconnect: options.noReconnect,
		OnReady:     func(session connectorclient.Session) { printWorkspaceConnected(runtime.stdout, session) },
		OnRetry: func(err error, delay time.Duration) {
			_, _ = fmt.Fprintf(runtime.stderr, "[aih] workspace disconnected: %v; reconnecting in %s\n", err, delay.Round(time.Millisecond))
		},
	})
	if connectCtx.Err() != nil {
		return cliExitCode{code: 130}
	}
	return workspaceCLIError(err)
}

func runWorkspaceList(ctx context.Context, client *connectorapi.Client, options workspaceOptions, runtime commandRuntime) error {
	response, err := client.List(ctx)
	if err != nil {
		return workspaceCLIError(err)
	}
	if options.jsonOutput {
		return writeWorkspaceJSON(runtime, response)
	}
	if renderWorkspaceListHUD(runtime, response) {
		return nil
	}
	if len(response.Workspaces) == 0 {
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] no workspace connectors enrolled")
		return nil
	}
	for _, workspace := range response.Workspaces {
		lastSeen := ""
		if workspace.LiveLastSeenAt > 0 {
			lastSeen = " lastSeen=" + time.UnixMilli(workspace.LiveLastSeenAt).Format(time.RFC3339)
		} else if workspace.LastSeenAt > 0 {
			lastSeen = " lastSeen=" + time.UnixMilli(workspace.LastSeenAt).Format(time.RFC3339)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "%s  state=%s  label=%s  root=%s  platform=%s%s\n",
			workspace.ID, workspace.State, workspace.Label, workspace.RootLabel, workspace.Platform, lastSeen)
	}
	return nil
}

func runWorkspaceRevoke(ctx context.Context, client *connectorapi.Client, workspaceID string, runtime commandRuntime) error {
	workspaceID = strings.TrimSpace(workspaceID)
	if err := client.Revoke(ctx, workspaceID); err != nil {
		return workspaceCLIError(err)
	}
	if home, err := resolveAIHome(runtime); err == nil {
		if sessions, storeErr := openWorkspaceSessionStore(home); storeErr == nil {
			_, _ = sessions.RemoveByWorkspaceID(workspaceID)
		}
	}
	_, _ = fmt.Fprintf(runtime.stdout, "[aih] workspace revoked: %s\n", workspaceID)
	return nil
}

func runWorkspaceApprovals(ctx context.Context, client *connectorapi.Client, positionals []string, options workspaceOptions, runtime commandRuntime) error {
	if len(positionals) == 0 {
		return errors.New("用法: aih workspace approvals <ls|approve|deny> <workspaceId> [approvalId]")
	}
	action := strings.ToLower(strings.TrimSpace(positionals[0]))
	switch action {
	case "ls", "list":
		if len(positionals) != 2 {
			return errors.New("用法: aih workspace approvals ls <workspaceId>")
		}
		response, err := client.ListApprovals(ctx, positionals[1])
		if err != nil {
			return workspaceCLIError(err)
		}
		if options.jsonOutput {
			return writeWorkspaceJSON(runtime, response)
		}
		if renderWorkspaceApprovalsHUD(runtime, response) {
			return nil
		}
		_, _ = fmt.Fprintf(runtime.stdout, "mode: %s\n", response.Mode)
		if len(response.Approvals) == 0 {
			_, _ = fmt.Fprintln(runtime.stdout, "[aih] no pending approvals")
			return nil
		}
		for _, approval := range response.Approvals {
			_, _ = fmt.Fprintf(runtime.stdout, "%s  state=%s  cwd=%s\n  %s\n", approval.ID, approval.State, approval.Cwd, approval.Command)
		}
		return nil
	case "approve", "deny":
		if len(positionals) != 3 {
			return fmt.Errorf("用法: aih workspace approvals %s <workspaceId> <approvalId>", action)
		}
		approval, err := client.DecideApproval(ctx, positionals[1], positionals[2], action == "approve")
		if err != nil {
			return workspaceCLIError(err)
		}
		_, _ = fmt.Fprintf(runtime.stdout, "[aih] approval %s: %s\n", approval.ID, approval.State)
		return nil
	default:
		return fmt.Errorf("unknown approvals command: %s", action)
	}
}
func runWorkspaceEnroll(ctx context.Context, client *connectorapi.Client, options workspaceOptions, runtime commandRuntime) error {
	label := strings.TrimSpace(options.label)
	if label == "" {
		label = "workspace"
	}
	var enrollment connectorapi.Enrollment
	var err error
	if options.native {
		enrollment, err = client.CreateNativeEnrollment(ctx, label, 0)
	} else {
		enrollment, err = client.CreateEnrollment(ctx, label, 0)
	}
	if err != nil {
		return workspaceCLIError(err)
	}
	if options.jsonOutput {
		return writeWorkspaceJSON(runtime, map[string]any{"ok": true, "enrollment": enrollment})
	}
	_, _ = fmt.Fprintf(runtime.stdout, "workspace enrollment: %s\n", enrollment.ID)
	_, _ = fmt.Fprintf(runtime.stdout, "code: %s\n", enrollment.Code)
	_, _ = fmt.Fprintf(runtime.stdout, "expires: %s\n", time.UnixMilli(enrollment.ExpiresAt).Format(time.RFC3339))
	_, _ = fmt.Fprintln(runtime.stdout, "code 只显示一次；使用 aih workspace connect --server <profile> --code-stdin 从私有管道读取，避免出现在进程参数中")
	return nil
}

func printWorkspaceConnected(output io.Writer, session connectorclient.Session) {
	command := "off"
	if session.Capabilities.RemoteExec {
		command = "structured-approved"
	}
	if remoteconnector.NormalizeCapabilities(session.Capabilities).RunCommand {
		command = "on"
	}
	_, _ = fmt.Fprintf(output, "[aih] workspace connected: %s connector=%s root=%s platform=%s command=%s\n",
		session.WorkspaceID, session.ConnectorID, session.Root, session.Platform, command)
}

func workspaceCLIError(err error) error {
	if err == nil {
		return nil
	}
	var protocolErr *remoteconnector.ProtocolError
	if errors.As(err, &protocolErr) {
		hint := ""
		if remoteconnector.IsPermanent(protocolErr.Code) {
			hint = "; 重新运行 aih workspace connect，或先用 aih workspace enroll 生成新的 enrollment code"
		}
		return fmt.Errorf("%s: %s%s", protocolErr.Code, protocolErr.Message, hint)
	}
	var remoteErr connectorapi.RemoteError
	if errors.As(err, &remoteErr) {
		return fmt.Errorf("%s: %s", remoteErr.Code, remoteErr.Message)
	}
	return fmt.Errorf("workspace_connector_unavailable: %w", err)
}

func workspacePermanent(err error) bool {
	var protocolErr *remoteconnector.ProtocolError
	if errors.As(err, &protocolErr) {
		return remoteconnector.IsPermanent(protocolErr.Code)
	}
	var remoteErr connectorapi.RemoteError
	if errors.As(err, &remoteErr) {
		return remoteErr.StatusCode == 401 || remoteErr.StatusCode == 403 || remoteErr.StatusCode == 409
	}
	return false
}

func workspaceBackoff(attempts int) time.Duration {
	delay := time.Second
	for index := 1; index < attempts && delay < 30*time.Second; index++ {
		delay *= 2
	}
	if delay > 30*time.Second {
		delay = 30 * time.Second
	}
	return delay
}

func writeWorkspaceJSON(runtime commandRuntime, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
	return nil
}

func writeWorkspaceUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "用法:")
	_, _ = fmt.Fprintln(output, "  aih workspace connect [--server <profile>] [--root <dir>] [--label <name>] [--code <code> | --code-stdin] [--no-reconnect] [--no-command] [--ssh-link] [--isolated-pty] [--approval=destructive|never|all] [--wsl-distribution <name>]")
	_, _ = fmt.Fprintln(output, "  Linux Connector: aih workspace connect --ssh-link --server PROFILE --root DIR\n  Hub: aih workspace ssh-link --connection ID --server PROFILE --socket PRIVATE_CONTROL_SOCKET")
	_, _ = fmt.Fprintln(output, "  aih workspace ls [--server <profile>] [--json]")
	_, _ = fmt.Fprintln(output, "  aih workspace enroll [--server <profile>] [--label <name>] [--json]")
	_, _ = fmt.Fprintln(output, "  aih workspace revoke <workspaceId> [--server <profile>]")
	_, _ = fmt.Fprintln(output, "  aih workspace approvals ls|approve|deny <workspaceId> [approvalId] [--server <profile>] [--json]")
	_, _ = fmt.Fprintln(output, "  aih workspace pty --help  (isolated persistent terminal management)")
	_, _ = fmt.Fprintln(output, "  aih workspace watch --help  (JSON cursor stream, rescan on reset)")
	_, _ = fmt.Fprintln(output, "  aih workspace native --help  (explicit AWS native AGY session)")
	_, _ = fmt.Fprintln(output, "  aih workspace enroll --native; connect --native --root DIR --state-dir PRIVATE_DIR --code CODE [--isolated-pty]")
	_, _ = fmt.Fprintln(output, "  Windows WSL2 RemoteExec/RemotePTY: connect --native --root DIR --state-dir PRIVATE_DIR --wsl-distribution Ubuntu --isolated-pty --code CODE")
	_, _ = fmt.Fprintln(output, "  aih workspace storage --root DIR --state-dir PRIVATE_DIR [--json]  (local native storage preflight; WSL2/DrvFS detection)")
	writeWorkspaceWSLUsage(output)
	_, _ = fmt.Fprintln(output, "  aih workspace recovery --help  (local offline uncertain-mutation recovery)")
	_, _ = fmt.Fprintln(output, "说明:")
	_, _ = fmt.Fprintln(output, "  connect 只暴露显式选中的本地目录；不启动任何 Provider、模型或 Agent。")
	_, _ = fmt.Fprintln(output, "  --code 使用一次性 enrollment code；--code-stdin 从管道或文件有界读取，避免命令行泄露；均不传时复用已保存会话（native 首次须显式 enrollment）。")
	_, _ = fmt.Fprintln(output, "  --no-command 关闭 run_command：Agent 只能读写文件，不能在本机执行命令。")
	_, _ = fmt.Fprintln(output, "  --approval 高危命令审批模式：destructive（默认）只拦危险命令，all 全拦，never 不拦。")
}
