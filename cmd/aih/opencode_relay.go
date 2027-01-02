package main

// opencode 的网关 relay 启动：让官方 CLI 作为本机 AIH 网关的客户端。
//
// 与 native 启动的区别：不读/不切 opencode 自己的凭据库，也不应用账号出口；
// 请求走 127.0.0.1:9527 的网关，由网关做账号调度/冷却换号。可选的账号参数
// （acct_… 或 provider:id）通过 X-Account-Ref 固定到单个账号。
//
//	aih opencode relay [codex:48|acct_ref] --model <model> [-- <opencode args>]
//	aih opencode relay codex 48 --model <model> [-- <opencode args>]
//	aih opencode relay --model <model> [-- <opencode args>]
//	aih opencode relay codex:48 --model <model> --effort high[:xhigh] [-- <opencode args>]

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"regexp"
	"strconv"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/effortbinding"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/opencode/clilaunch"
	"github.com/madou1217/ai_home/internal/host/aihcli"
	opencodecontent "github.com/madou1217/ai_home/internal/host/aihdefault/content/opencode"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const opencodeRelayProviderID = "opencode"

var opencodeRelayAccountRefPattern = regexp.MustCompile(`acct_[0-9a-f]{20}`)

// runOpenCodeRelay 解析参数并启动 opencode（网关客户端形态）。
func runOpenCodeRelay(args []string) int {
	home := bareLaunchHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
	defer cancel()
	defaults, ok, err := aihcli.ReadLocalGatewayDefaults(ctx, home, resolveServerBaseURL())
	if err != nil || !ok || strings.TrimSpace(defaults.ClientKey) == "" {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 本机 AIH Server 未运行或未配置客户端 Key，无法 relay")
		return 1
	}

	parsedArgs, parseErr := parseOpenCodeRelayArgs(args)
	if parseErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", parseErr)
		return 2
	}
	accountToken, model, forwarded := parsedArgs.accountToken, parsedArgs.model, parsedArgs.forwarded
	effortSpec := parsedArgs.effort
	explicitModel := model != ""
	if effortSpec != "" {
		if _, specErr := effortbinding.ParseSpec(effortSpec); specErr != nil {
			_, _ = fmt.Fprintln(os.Stderr, "aih: --effort", specErr)
			return 2
		}
	}
	// 兼容补全产出的两段式账号：relay <provider> <id>。
	if accountToken == "" && len(forwarded) >= 2 && isProviderNameToken(forwarded[0]) && isRelayCLIAccountID(forwarded[1]) {
		accountToken = strings.ToLower(forwarded[0]) + ":" + forwarded[1]
		forwarded = forwarded[2:]
	}
	// 不指定 --model 时按 AIH Server 的模型目录选默认型号（复用宿主网关配置的
	// 选择规则：家族优先 + 版本号最大），与 aih 托管的 opencode 网关配置一致。
	models, modelsErr := fetchOpenCodeRelayModels(ctx, defaults)
	if modelsErr != nil && model == "" {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 读取 AIH Server 模型目录失败:", modelsErr)
		return 1
	}
	if model == "" {
		model = opencodecontent.DefaultModel(models)
	}
	if model == "" {
		_, _ = fmt.Fprintln(os.Stderr, "aih: AIH Server 没有可用模型，无法 relay")
		return 1
	}
	accountRef, refErr := resolveOpenCodeRelayAccount(ctx, defaults, accountToken)
	if refErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", refErr)
		return 2
	}

	content, buildErr := openCodeRelayConfig(openCodeRelayConfigInput{
		baseURL:       defaults.BaseURL,
		clientKey:     defaults.ClientKey,
		model:         model,
		accountRef:    accountRef,
		effortSpec:    effortSpec,
		models:        models,
		explicitModel: explicitModel,
	})
	if buildErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", buildErr)
		return 1
	}
	binary, binaryErr := providercli.ResolveBinary(opencodeRelayProviderID, opencodeRelayProviderID)
	if binaryErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih: opencode 官方 CLI 不存在:", binaryErr)
		return 1
	}
	environment := openCodeRelayEnvironment(content)
	commandArgs := append([]string{"--standalone"}, forwarded...)
	command := exec.Command(binary, commandArgs...)
	command.Env = environment
	command.Stdin = os.Stdin
	command.Stdout = os.Stdout
	command.Stderr = os.Stderr
	if cwd, cwdErr := os.Getwd(); cwdErr == nil {
		command.Dir = cwd
	}
	return exitCode(command.Run())
}

type openCodeRelayCLIOptions struct {
	accountToken string
	model        string
	effort       string
	forwarded    []string
}

// parseOpenCodeRelayArgs 拆出可选账号、--model、--effort 与转发给 opencode 的参数。
// --effort 是 AIH 网关侧参数（客户端意图/显式映射），不会作为未知旗标透传给官方 opencode。
func parseOpenCodeRelayArgs(args []string) (openCodeRelayCLIOptions, error) {
	out := openCodeRelayCLIOptions{forwarded: make([]string, 0, len(args))}
	accountPositionOpen := true
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--":
			out.forwarded = append(out.forwarded, args[index+1:]...)
			index = len(args)
		case argument == "--model" || argument == "-m":
			accountPositionOpen = false
			if index+1 >= len(args) {
				return openCodeRelayCLIOptions{}, errors.New("relay 的 --model 缺少取值")
			}
			out.model = strings.TrimSpace(args[index+1])
			index++
		case strings.HasPrefix(argument, "--model="):
			accountPositionOpen = false
			out.model = strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
		case strings.HasPrefix(argument, "-m="):
			accountPositionOpen = false
			out.model = strings.TrimSpace(strings.TrimPrefix(argument, "-m="))
		case argument == "--effort":
			accountPositionOpen = false
			if index+1 >= len(args) {
				return openCodeRelayCLIOptions{}, errors.New("relay 的 --effort 缺少取值（支持 high 或 high:xhigh）")
			}
			out.effort = strings.TrimSpace(args[index+1])
			index++
		case strings.HasPrefix(argument, "--effort="):
			accountPositionOpen = false
			out.effort = strings.TrimSpace(strings.TrimPrefix(argument, "--effort="))
		case out.accountToken == "" && accountPositionOpen && isProviderNameToken(argument) && index+1 < len(args) && isRelayCLIAccountID(args[index+1]):
			out.accountToken = argument + ":" + args[index+1]
			index++
		case out.accountToken == "" && accountPositionOpen && !strings.HasPrefix(argument, "-") && isOpenCodeRelayAccountToken(argument):
			out.accountToken = argument
		case !strings.HasPrefix(argument, "-"):
			accountPositionOpen = false
			out.forwarded = append(out.forwarded, argument)
		default:
			out.forwarded = append(out.forwarded, argument)
		}
	}
	return out, nil
}

// isProviderNameToken 报告 token 是否是已知 Provider 名（relay 两段式账号的第一段）。
func isProviderNameToken(value string) bool {
	normalized := strings.ToLower(strings.TrimSpace(value))
	if normalized == "" || normalized != value {
		return false
	}
	return launchProviders[normalized]
}

// isRelayCLIAccountID 报告两段式账号的第二段是否是数字别名或 acct_ 引用。
func isRelayCLIAccountID(value string) bool {
	trimmed := strings.TrimSpace(value)
	if trimmed == "" || trimmed != value {
		return false
	}
	if opencodeRelayAccountRefPattern.MatchString(trimmed) {
		return true
	}
	_, err := accountcore.ParseCLIAccountID(trimmed)
	return err == nil
}

// isOpenCodeRelayAccountToken 只把明确像账号的 token 当成账号参数，
// 其余位置参数是 opencode 自己的子命令/目录。
func isOpenCodeRelayAccountToken(value string) bool {
	if opencodeRelayAccountRefPattern.MatchString(value) {
		return true
	}
	provider, id, found := strings.Cut(value, ":")
	if !found || provider == "" || id == "" {
		return false
	}
	if provider != strings.ToLower(provider) || strings.ContainsAny(provider, " /\\") {
		return false
	}
	_, err := accountcore.ParseCLIAccountID(id)
	return err == nil
}

// resolveOpenCodeRelayAccount 把 acct_ 或 provider:id 解析成稳定账号引用。
func resolveOpenCodeRelayAccount(ctx context.Context, defaults aihcli.LocalGatewayDefaults, token string) (string, error) {
	if token == "" {
		return "", nil
	}
	if opencodeRelayAccountRefPattern.MatchString(token) {
		ref, err := accountcore.ParseAccountRef(token)
		if err != nil {
			return "", fmt.Errorf("账号引用无效: %w", err)
		}
		return ref.String(), nil
	}
	provider, id, _ := strings.Cut(token, ":")
	endpoint := strings.TrimSuffix(defaults.BaseURL, "/") + "/v1/management/account-aliases/" + provider + "/" + id
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return "", err
	}
	request.Header.Set("Authorization", "Bearer "+defaults.ManagementKey)
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return "", fmt.Errorf("解析账号别名失败: %w", err)
	}
	defer response.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode != http.StatusOK {
		return "", fmt.Errorf("解析账号别名失败: %s %s", response.Status, strings.TrimSpace(string(body)))
	}
	var payload struct {
		Data struct {
			AccountRef string `json:"accountRef"`
		} `json:"data"`
	}
	if json.Unmarshal(body, &payload) == nil && payload.Data.AccountRef != "" {
		return payload.Data.AccountRef, nil
	}
	if match := opencodeRelayAccountRefPattern.Find(body); match != nil {
		return string(match), nil
	}
	return "", errors.New("解析账号别名失败: 响应里没有 accountRef")
}

// fetchOpenCodeRelayModels 读取 AIH Server 的模型目录（OpenAI /v1/models）。
func fetchOpenCodeRelayModels(ctx context.Context, defaults aihcli.LocalGatewayDefaults) ([]string, error) {
	endpoint := strings.TrimSuffix(defaults.BaseURL, "/") + "/v1/models"
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("Authorization", "Bearer "+defaults.ClientKey)
	client := &http.Client{Timeout: 15 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("模型目录返回 %s", response.Status)
	}
	var payload struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(io.LimitReader(response.Body, 4<<20)).Decode(&payload); err != nil {
		return nil, err
	}
	models := make([]string, 0, len(payload.Data))
	for _, entry := range payload.Data {
		if id := strings.TrimSpace(entry.ID); id != "" {
			models = append(models, id)
		}
	}
	return models, nil
}

type openCodeRelayConfigInput struct {
	baseURL       string
	clientKey     string
	model         string
	accountRef    string
	effortSpec    string
	models        []string
	explicitModel bool
}

// openCodeRelayConfig 用宿主网关的同一份配置构造器生成 provider.aih。
//
// 模型清单、默认型号选择（家族优先 + 版本号最大）以及 provider 标记都复用
// internal/host/aihdefault/content/opencode，避免 CLI 与托管配置各写一套规则。
// --effort 通过模型 options.reasoningEffort 让 OpenCode 每轮真实发出客户端档位
// （实测 v2.6.7 写入 Chat Completions 的 reasoning_effort 字段），并用
// X-AIH-Effort-Spec 请求头把完整规格（含 high:xhigh 显式对）交给 AIH 网关做绑定/映射。
func openCodeRelayConfig(input openCodeRelayConfigInput) (string, error) {
	parsed, err := url.Parse(strings.TrimSpace(input.baseURL))
	if err != nil || parsed.Hostname() == "" {
		return "", errors.New("本机网关地址无效")
	}
	port := 80
	if parsed.Scheme == "https" {
		port = 443
	}
	if rawPort := parsed.Port(); rawPort != "" {
		if value, convErr := strconv.Atoi(rawPort); convErr == nil {
			port = value
		}
	}
	list := append([]string(nil), input.models...)
	found := false
	for _, id := range list {
		if id == input.model {
			found = true
			break
		}
	}
	if !found {
		list = append(list, input.model)
	}
	content, err := opencodecontent.BuildGatewayConfig(os.Getenv("OPENCODE_CONFIG_CONTENT"), opencodecontent.Gateway{
		Server: opencodecontent.ServerConfig{Host: parsed.Hostname(), Port: port, ClientKey: input.clientKey},
		Models: list,
	})
	if err != nil {
		return "", fmt.Errorf("生成 opencode 网关配置失败: %w", err)
	}
	if !input.explicitModel && input.accountRef == "" && input.effortSpec == "" {
		// 托管构造器已经把默认型号指向 DefaultModel(models)，无需再改写。
		return content, nil
	}
	var document map[string]any
	if json.Unmarshal([]byte(content), &document) != nil {
		return "", errors.New("宿主 OPENCODE_CONFIG_CONTENT 含注释，无法注入 relay 账号/模型/effort；请先清空该变量")
	}
	document["model"] = opencodecontent.GatewayProviderID + "/" + input.model
	if input.accountRef != "" || input.effortSpec != "" {
		provider, _ := document["provider"].(map[string]any)
		if provider == nil {
			provider = map[string]any{}
			document["provider"] = provider
		}
		aih, _ := provider[opencodecontent.GatewayProviderID].(map[string]any)
		if aih == nil {
			return "", errors.New("opencode 网关配置缺少 provider.aih")
		}
		options, _ := aih["options"].(map[string]any)
		if options == nil {
			options = map[string]any{}
			aih["options"] = options
		}
		headers := mergeRelayHeaderMap(options["headers"])
		if input.accountRef != "" {
			headers["X-Account-Ref"] = input.accountRef
		}
		if input.effortSpec != "" {
			intent, specErr := effortbinding.ParseSpec(input.effortSpec)
			if specErr != nil {
				return "", specErr
			}
			headers[effortbinding.SpecHeaderName] = intent.Spec()
			if err := injectOpenCodeModelEffort(aih, input.model, string(intent.Source)); err != nil {
				return "", err
			}
		}
		options["headers"] = headers
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	return string(encoded), nil
}

func mergeRelayHeaderMap(raw any) map[string]any {
	headers := make(map[string]any)
	switch typed := raw.(type) {
	case map[string]string:
		for key, value := range typed {
			headers[key] = value
		}
	case map[string]any:
		for key, value := range typed {
			headers[key] = value
		}
	}
	return headers
}

func injectOpenCodeModelEffort(aih map[string]any, model string, sourceEffort string) error {
	modelsMap, _ := aih["models"].(map[string]any)
	if modelsMap == nil {
		modelsMap = map[string]any{}
		aih["models"] = modelsMap
	}
	entry, _ := modelsMap[model].(map[string]any)
	if entry == nil {
		entry = map[string]any{"name": model}
	}
	modelOptions, _ := entry["options"].(map[string]any)
	if modelOptions == nil {
		modelOptions = map[string]any{}
	}
	modelOptions["reasoningEffort"] = sourceEffort
	entry["options"] = modelOptions
	modelsMap[model] = entry
	return nil
}

// openCodeRelayEnvironment 只保留宿主基础环境，清掉 opencode 凭据/配置变量后注入 relay 配置。
func openCodeRelayEnvironment(configContent string) []string {
	environment := make([]string, 0, len(os.Environ())+1)
	for _, entry := range os.Environ() {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if strings.HasPrefix(name, "OPENCODE_") {
			continue
		}
		environment = append(environment, entry)
	}
	environment = append(environment, "OPENCODE_CONFIG_CONTENT="+configContent)
	cliConfig, err := clilaunch.MergeCLIConfigDisableSessionTabs("")
	if err == nil {
		environment = append(environment, "OPENCODE_CLI_CONFIG_CONTENT="+cliConfig)
	}
	return environment
}

// exitCode 把进程错误折算成 shell 退出码。
func exitCode(err error) int {
	if err == nil {
		return 0
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		return exitErr.ExitCode()
	}
	_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
	return 1
}
