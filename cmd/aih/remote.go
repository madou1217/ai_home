package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"

	"github.com/madou1217/ai_home/internal/adapters/remoteexecutionapi"
	"github.com/madou1217/ai_home/internal/remoteexecution"
	"github.com/madou1217/ai_home/internal/transport/http/webuicontrolplaneapi"
)

// runRemoteCommand owns only the CLI grammar. It delegates transport, target
// selection and preflight semantics to the remote execution API adapter/domain.
func runRemoteCommand(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || arguments[0] != "remote" {
		return false, nil
	}
	if len(arguments) < 2 || arguments[1] == "--help" || arguments[1] == "-h" {
		writeRemoteUsage(runtime.stdout)
		return true, nil
	}
	if arguments[1] != "target" {
		return true, fmt.Errorf("unknown remote command: %s", arguments[1])
	}
	if len(arguments) < 3 || arguments[2] == "--help" || arguments[2] == "-h" {
		writeRemoteUsage(runtime.stdout)
		return true, nil
	}
	action := strings.ToLower(strings.TrimSpace(arguments[2]))
	switch action {
	case "ls", "list", "resolve", "doctor", "preflight":
	default:
		return true, fmt.Errorf("unknown remote target command: %s", action)
	}
	options, err := parseRemoteTargetOptions(arguments[3:])
	if err != nil {
		return true, err
	}
	if options.help {
		writeRemoteUsage(runtime.stdout)
		return true, nil
	}
	client, selector, err := newRemoteTargetClient(ctx, runtime, options)
	if err != nil {
		return true, err
	}
	switch action {
	case "ls", "list":
		return true, runRemoteTargetList(ctx, client, selector, options, runtime)
	case "resolve":
		return true, runRemoteTargetResolve(ctx, client, selector, options, runtime, false)
	case "doctor", "preflight":
		return true, runRemoteTargetResolve(ctx, client, selector, options, runtime, true)
	default:
		return true, fmt.Errorf("unknown remote target command: %s", action)
	}
}

type remoteTargetOptions struct {
	server           string
	workspace        string
	workspaceBinding string
	connection       string
	harness          string
	provider         string
	account          string
	model            string
	serverID         string
	jsonOutput       bool
	help             bool
}

func parseRemoteTargetOptions(args []string) (remoteTargetOptions, error) {
	options := remoteTargetOptions{}
	for index := 0; index < len(args); index++ {
		token := strings.TrimSpace(args[index])
		switch {
		case token == "--json":
			options.jsonOutput = true
		case token == "--help" || token == "-h":
			options.help = true
		case strings.HasPrefix(token, "--"):
			name, value, consumed, err := parseRemoteOption(args, index)
			if err != nil {
				return remoteTargetOptions{}, err
			}
			index += consumed - 1
			switch name {
			case "--server":
				options.server = value
			case "--workspace":
				options.workspace = value
			case "--workspace-binding":
				options.workspaceBinding = value
			case "--connection":
				options.connection = value
			case "--harness":
				options.harness = value
			case "--provider":
				options.provider = value
			case "--account":
				options.account = value
			case "--model":
				options.model = value
			case "--server-id":
				options.serverID = value
			default:
				return remoteTargetOptions{}, fmt.Errorf("unknown option: %s", name)
			}
		default:
			return remoteTargetOptions{}, fmt.Errorf("unexpected argument: %s", token)
		}
	}
	return options, nil
}

func parseRemoteOption(args []string, index int) (string, string, int, error) {
	token := strings.TrimSpace(args[index])
	if equal := strings.IndexByte(token, '='); equal > 0 {
		name := token[:equal]
		value := strings.TrimSpace(token[equal+1:])
		if value == "" {
			return "", "", 0, fmt.Errorf("%s requires a value", name)
		}
		return name, value, 1, nil
	}
	if index+1 >= len(args) || strings.HasPrefix(strings.TrimSpace(args[index+1]), "-") {
		return "", "", 0, fmt.Errorf("%s requires a value", token)
	}
	return token, strings.TrimSpace(args[index+1]), 2, nil
}

func newRemoteTargetClient(ctx context.Context, runtime commandRuntime, options remoteTargetOptions) (*remoteexecutionapi.Client, remoteexecution.TargetSelector, error) {
	home, err := resolveAIHome(runtime)
	if err != nil {
		return nil, remoteexecution.TargetSelector{}, err
	}
	store, err := webuicontrolplaneapi.ListProfiles(ctx, home)
	if err != nil {
		return nil, remoteexecution.TargetSelector{}, fmt.Errorf("read server profiles: %w", err)
	}
	profile, profileID, err := selectRemoteProfile(store, options.server)
	if err != nil {
		return nil, remoteexecution.TargetSelector{}, err
	}
	client, err := remoteexecutionapi.New(runtime.managementAPI, remoteexecutionapi.Config{
		BaseURL:       textValueFromMap(profile, "endpoint"),
		ManagementKey: textValueFromMap(profile, "managementKey"),
	})
	if err != nil {
		return nil, remoteexecution.TargetSelector{}, errors.New("selected Server profile has no usable management connection")
	}
	selector := remoteexecution.TargetSelector{
		ServerProfileID:  profileID,
		ServerID:         options.serverID,
		WorkspaceID:      options.workspace,
		WorkspaceBinding: options.workspaceBinding,
		ConnectionID:     options.connection,
		Harness:          options.harness,
		Provider:         options.provider,
		AccountRef:       options.account,
		Model:            options.model,
	}
	return client, selector, nil
}

func selectRemoteProfile(store map[string]any, requested string) (map[string]any, string, error) {
	requested = strings.TrimSpace(requested)
	activeID := textValueFromMap(store, "activeProfileId")
	if requested == "" {
		requested = activeID
	}
	if requested == "" {
		return nil, "", errors.New("no active Server profile; use --server or aih server use")
	}
	profile := findServerProfile(store, requested)
	if profile == nil {
		return nil, "", fmt.Errorf("server profile not found: %s", requested)
	}
	id := textValueFromMap(profile, "id")
	if id == "" {
		return nil, "", errors.New("selected Server profile has no stable id")
	}
	return profile, id, nil
}

func runRemoteTargetList(ctx context.Context, client *remoteexecutionapi.Client, selector remoteexecution.TargetSelector, options remoteTargetOptions, runtime commandRuntime) error {
	response, err := client.List(ctx)
	if err != nil {
		return remoteTargetCLIError(err)
	}
	inventory := filterRemoteInventory(response.Inventory, selector)
	if options.jsonOutput {
		return writeRemoteJSON(runtime, remoteexecutionapi.ListResponse{OK: response.OK, ServerID: response.ServerID, Inventory: inventory})
	}
	if renderRemoteTargetListHUD(runtime, response.ServerID, inventory) {
		return nil
	}
	effectiveModels := 0
	for _, model := range inventory.Models {
		if model.Effective {
			effectiveModels++
		}
	}
	_, _ = fmt.Fprintf(runtime.stdout, "remote target facts: server=%s workspace=%d runner=%d account=%d model=%d effective_model=%d\n",
		response.ServerID, len(inventory.Workspaces), len(inventory.Runners), len(inventory.Accounts), len(inventory.Models), effectiveModels)
	for _, workspace := range inventory.Workspaces {
		root := strings.TrimSpace(workspace.RemoteRoot)
		if root == "" {
			root = strings.TrimSpace(workspace.RootLabel)
		}
		transport := strings.TrimSpace(workspace.Transport)
		if transport == "" {
			transport = remoteexecution.TransportSSH
		}
		_, _ = fmt.Fprintf(runtime.stdout, "workspace  id=%s transport=%s state=%s label=%s root=%s\n",
			workspace.ID, transport, workspace.State, workspace.Label, root)
	}
	for _, runner := range inventory.Runners {
		_, _ = fmt.Fprintf(runtime.stdout, "runner     id=%s provider=%s kind=%s status=%s remote_tools=%t\n",
			runner.ID, runner.Provider, runner.Kind, runner.Status, runner.SupportsRemoteTools)
	}
	for _, account := range inventory.Accounts {
		_, _ = fmt.Fprintf(runtime.stdout, "account    ref=%s provider=%s enabled=%t credential=%t effective_models=%d\n",
			account.AccountRef, account.Provider, account.Enabled, account.CredentialKnown, account.EffectiveModels)
	}
	_, _ = fmt.Fprintln(runtime.stdout, "models     使用 --json 查看完整模型事实；不再平铺工作区 × Harness × 账号 × 模型 的候选")
	return nil
}

func filterRemoteInventory(inventory remoteexecutionapi.InventorySummary, selector remoteexecution.TargetSelector) remoteexecutionapi.InventorySummary {
	filtered := inventory
	filtered.Workspaces = make([]remoteexecution.WorkspaceFact, 0, len(inventory.Workspaces))
	for _, workspace := range inventory.Workspaces {
		if selector.WorkspaceID != "" && workspace.ID != selector.WorkspaceID {
			continue
		}
		if selector.WorkspaceBinding != "" && workspace.Binding != selector.WorkspaceBinding {
			continue
		}
		if selector.ConnectionID != "" && workspace.ConnectionID != selector.ConnectionID {
			continue
		}
		filtered.Workspaces = append(filtered.Workspaces, workspace)
	}
	filtered.Runners = make([]remoteexecution.RunnerFact, 0, len(inventory.Runners))
	for _, runner := range inventory.Runners {
		if selector.Harness != "" && !strings.EqualFold(strings.TrimSpace(runner.ID), selector.Harness) {
			continue
		}
		if selector.Provider != "" && strings.TrimSpace(runner.Provider) != "" && !strings.EqualFold(strings.TrimSpace(runner.Provider), selector.Provider) {
			continue
		}
		filtered.Runners = append(filtered.Runners, runner)
	}
	filtered.Accounts = make([]remoteexecution.AccountFact, 0, len(inventory.Accounts))
	for _, account := range inventory.Accounts {
		if selector.Provider != "" && !strings.EqualFold(strings.TrimSpace(account.Provider), selector.Provider) {
			continue
		}
		if selector.AccountRef != "" && account.AccountRef != selector.AccountRef {
			continue
		}
		filtered.Accounts = append(filtered.Accounts, account)
	}
	filtered.Models = make([]remoteexecution.ModelFact, 0, len(inventory.Models))
	for _, model := range inventory.Models {
		if selector.Provider != "" && !strings.EqualFold(strings.TrimSpace(model.Provider), selector.Provider) {
			continue
		}
		if selector.AccountRef != "" && model.AccountRef != selector.AccountRef {
			continue
		}
		if selector.Model != "" && !strings.EqualFold(strings.TrimSpace(model.CatalogModelID), selector.Model) && !strings.EqualFold(strings.TrimSpace(model.CLIModelName), selector.Model) {
			continue
		}
		filtered.Models = append(filtered.Models, model)
	}
	filtered.WorkspaceCount = len(filtered.Workspaces)
	filtered.RunnerCount = len(filtered.Runners)
	filtered.AccountCount = len(filtered.Accounts)
	filtered.ModelCount = len(filtered.Models)
	return filtered
}

func runRemoteTargetResolve(ctx context.Context, client *remoteexecutionapi.Client, selector remoteexecution.TargetSelector, options remoteTargetOptions, runtime commandRuntime, preflight bool) error {
	resolve := client.Resolve
	if preflight {
		resolve = client.Preflight
	}
	response, err := resolve(ctx, selector)
	if err != nil {
		return remoteTargetCLIError(err)
	}
	if options.jsonOutput {
		return writeRemoteJSON(runtime, response)
	}
	if renderRemoteTargetResolveHUD(runtime, response) {
		return nil
	}
	target := response.Resolution.Target
	_, _ = fmt.Fprintf(runtime.stdout, "target=%s server=%s workspace=%s harness=%s provider=%s account=%s model=%s\n",
		target.ID, target.ServerID, target.WorkspaceID, target.Harness, target.Provider,
		target.AccountRef, displayTargetModel(target))
	_, _ = fmt.Fprintf(runtime.stdout, "preflight=%s\n", response.Resolution.Preflight.Status())
	for _, stage := range response.Resolution.Preflight.Stages {
		if stage.Status == remoteexecution.StatusOK {
			if stage.Detail != "" {
				_, _ = fmt.Fprintf(runtime.stdout, "  %s: ok (%s)\n", stage.Name, stage.Detail)
			} else {
				_, _ = fmt.Fprintf(runtime.stdout, "  %s: ok\n", stage.Name)
			}
			continue
		}
		_, _ = fmt.Fprintf(runtime.stdout, "  %s: %s (%s) %s\n", stage.Name, stage.Status, stage.Code, stage.Detail)
	}
	return nil
}

func remoteTargetCLIError(err error) error {
	var remoteErr remoteexecutionapi.RemoteError
	if errors.As(err, &remoteErr) {
		if remoteErr.Code == "" {
			return errors.New("remote_catalog_unavailable")
		}
		return fmt.Errorf("%s: %s", remoteErr.Code, remoteErr.Message)
	}
	return fmt.Errorf("remote_catalog_unavailable: %w", err)
}

func writeRemoteJSON(runtime commandRuntime, payload any) error {
	encoded, err := json.Marshal(payload)
	if err != nil {
		return err
	}
	_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
	return nil
}

func displayTargetModel(target remoteexecution.ExecutionTarget) string {
	if target.CLIModelName != "" && target.CLIModelName != target.CatalogModelID {
		return target.CatalogModelID + " (cli=" + target.CLIModelName + ")"
	}
	return target.CatalogModelID
}

func writeRemoteUsage(output io.Writer) {
	output, helpDone := ofHelpOutput(output)
	defer helpDone()
	_, _ = fmt.Fprintln(output, "用法:")
	_, _ = fmt.Fprintln(output, "  aih remote target ls [selectors] [--json]  # 列出执行事实，不生成笛卡尔积候选")
	_, _ = fmt.Fprintln(output, "  aih remote target resolve [selectors]")
	_, _ = fmt.Fprintln(output, "  aih remote target doctor [selectors]")
	_, _ = fmt.Fprintln(output, "选择器:")
	_, _ = fmt.Fprintln(output, "  --server <profile>      本地 Server Profile；默认当前 active profile")
	_, _ = fmt.Fprintln(output, "  --server-id <id>        远端 AIH Server durable identity")
	_, _ = fmt.Fprintln(output, "  --workspace <id>        SSH workspace identity")
	_, _ = fmt.Fprintln(output, "  --workspace-binding <id> 要求工作区位置与列表中的 workspace.binding 一致")
	_, _ = fmt.Fprintln(output, "  --connection <id>       SSH connection identity")
	_, _ = fmt.Fprintln(output, "  --harness <id>          远端 Agent/Harness")
	_, _ = fmt.Fprintln(output, "  --provider <id>         远端 Provider")
	_, _ = fmt.Fprintln(output, "  --account <ref>         远端 account ref")
	_, _ = fmt.Fprintln(output, "  --model <id|cli-name>   远端 catalog/runtime model")
	_, _ = fmt.Fprintln(output, "  --json                  输出机器可读 JSON")
}
