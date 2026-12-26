package main

// opencode 的网关 relay 启动：让官方 CLI 作为本机 AIH 网关的客户端。
//
// 与 native 启动的区别：不读/不切 opencode 自己的凭据库，也不应用账号出口；
// 请求走 127.0.0.1:9527 的网关，由网关做账号调度/冷却换号。可选的账号参数
// （acct_… 或 provider:id）通过 X-Account-Ref 固定到单个账号。
//
//	aih opencode relay --model <model> [-- <opencode args>]
//	aih opencode relay <acct_ref|provider:id> --model <model> [-- <opencode args>]

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"regexp"
	"strings"
	"time"

	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/host/aihcli"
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

	accountToken, model, forwarded, parseErr := parseOpenCodeRelayArgs(args)
	if parseErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", parseErr)
		return 2
	}
	if model == "" {
		_, _ = fmt.Fprintln(os.Stderr, "aih: relay 需要 --model 指定网关模型（例如 --model glm-5.3；网关模型清单见 /v1/models）")
		return 2
	}
	accountRef, refErr := resolveOpenCodeRelayAccount(ctx, defaults, accountToken)
	if refErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", refErr)
		return 2
	}

	content, buildErr := openCodeRelayConfig(defaults.BaseURL, defaults.ClientKey, model, accountRef)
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

// parseOpenCodeRelayArgs 拆出可选账号、--model 与转发给 opencode 的参数。
func parseOpenCodeRelayArgs(args []string) (string, string, []string, error) {
	accountToken := ""
	model := ""
	forwarded := make([]string, 0, len(args))
	for index := 0; index < len(args); index++ {
		argument := args[index]
		switch {
		case argument == "--":
			forwarded = append(forwarded, args[index+1:]...)
			index = len(args)
		case argument == "--model" || argument == "-m":
			if index+1 >= len(args) {
				return "", "", nil, errors.New("relay 的 --model 缺少取值")
			}
			model = strings.TrimSpace(args[index+1])
			index++
		case strings.HasPrefix(argument, "--model="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
		case strings.HasPrefix(argument, "-m="):
			model = strings.TrimSpace(strings.TrimPrefix(argument, "-m="))
		case accountToken == "" && !strings.HasPrefix(argument, "-") && isOpenCodeRelayAccountToken(argument):
			accountToken = argument
		default:
			forwarded = append(forwarded, argument)
		}
	}
	return accountToken, model, forwarded, nil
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

// openCodeRelayConfig 生成 opencode 的自定义 provider 配置（OpenAI 兼容指向本机网关）。
func openCodeRelayConfig(baseURL, clientKey, model, accountRef string) (string, error) {
	options := map[string]any{
		"baseURL": strings.TrimSuffix(baseURL, "/") + "/v1",
		"apiKey":  clientKey,
	}
	if accountRef != "" {
		options["headers"] = map[string]string{"X-Account-Ref": accountRef}
	}
	document := map[string]any{
		"model": "aih/" + model,
		"provider": map[string]any{
			"aih": map[string]any{
				"npm":     "@ai-sdk/openai-compatible",
				"name":    "AIH Server",
				"options": options,
				"models":  map[string]any{model: map[string]any{}},
			},
		},
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return "", err
	}
	// 合并宿主已有的 OPENCODE_CONFIG_CONTENT（保留用户的其它配置）。
	existing := strings.TrimSpace(os.Getenv("OPENCODE_CONFIG_CONTENT"))
	if existing == "" {
		return string(encoded), nil
	}
	var merged map[string]any
	if json.Unmarshal([]byte(existing), &merged) != nil {
		return string(encoded), nil
	}
	var ours map[string]any
	_ = json.Unmarshal(encoded, &ours)
	for key, value := range ours {
		merged[key] = value
	}
	// provider 需要逐项合并，避免覆盖宿主其它自定义 provider。
	if existingProviders, ok := merged["provider"].(map[string]any); ok {
		if oursProviders, ok := ours["provider"].(map[string]any); ok {
			for key, value := range oursProviders {
				existingProviders[key] = value
			}
			merged["provider"] = existingProviders
		}
	}
	combined, err := json.Marshal(merged)
	if err != nil {
		return "", err
	}
	return string(combined), nil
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
