package main

import (
	"context"
	"fmt"
	"sort"
	"strings"

	"github.com/madou1217/ai_home/application/providerlaunch"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/managementapi"
	codebuddyfamilystorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/codebuddyfamily"
	"github.com/madou1217/ai_home/internal/host/aihaccount"
)

// rewriteFamilySessionVerb 把 `aih <family> [<账号>] resume|fork ...` 统一动词
// 翻译成官方 CLI 参数；handled=false 表示没有动词，调用方照常解析启动意图。
func rewriteFamilySessionVerb(
	ctx context.Context, providerID string, arguments []string, runtime commandRuntime,
) ([]string, bool, error) {
	return rewriteGoLaunchSessionVerb(ctx, providerID, arguments, runtime)
}

// stripNativeEscapeMarker 去掉 aih 的 `--` 逃生门标记：它只告诉 aih「后面的参数
// 不要再解析」，官方 CLI 不该收到这个标记本身。账号位保留（与 Node 丢弃账号位
// 的旧行为不同，这里以账号钉选为准）。
func stripNativeEscapeMarker(arguments []string) ([]string, bool) {
	for index := 1; index < len(arguments); index++ {
		if arguments[index] != "--" {
			continue
		}
		stripped := make([]string, 0, len(arguments)-1)
		stripped = append(stripped, arguments[:index]...)
		stripped = append(stripped, arguments[index+1:]...)
		return stripped, true
	}
	return arguments, false
}

// resolveResumeAccountID 选择 resume 使用的账号：显式目标优先，其次 Provider
// 默认账号，最后取列表里第一个启用账号（与 Node resume 的当前账号语义一致）。
func resolveResumeAccountID(
	ctx context.Context,
	providerID string,
	target string,
	runtime commandRuntime,
) (accountcore.CLIAccountID, error) {
	explicitID, explicitRef, err := parseResumeAccountTarget(target)
	if err != nil {
		return 0, err
	}
	// 显式数字别名不需要再读账号列表：启动参数本来就只吃 CLI 别名。
	if explicitRef == "" && explicitID != 0 {
		return explicitID, nil
	}
	view, err := resolveProviderAccountView(ctx, providerID, target, runtime)
	if err != nil {
		return 0, err
	}
	return view.CLIAccountID, nil
}

// resolveProviderAccountView 是 resume/home 共用的账号解析：显式数字别名、
// AccountRef，或回退到 Provider 默认/首个启用账号。返回完整视图是为了同时拿到
// CLI 别名与 AccountRef（投影目录需要后者）。
func resolveProviderAccountView(
	ctx context.Context,
	providerID string,
	target string,
	runtime commandRuntime,
) (managementapi.AccountView, error) {
	explicitID, explicitRef, err := parseResumeAccountTarget(target)
	if err != nil {
		return managementapi.AccountView{}, err
	}
	client, err := newAccountManagementClient(runtime)
	if err != nil {
		return managementapi.AccountView{}, err
	}
	accounts, err := listProviderAccounts(ctx, client, providerID)
	if err != nil {
		return managementapi.AccountView{}, err
	}
	if explicitRef != "" {
		for _, account := range accounts {
			if account.AccountRef == explicitRef {
				return account, nil
			}
		}
		return managementapi.AccountView{}, fmt.Errorf(
			"%w: %s 没有账号 %s",
			errInvalidCommand,
			providerID,
			explicitRef,
		)
	}
	if explicitID != 0 {
		for _, account := range accounts {
			if account.CLIAccountID == explicitID {
				return account, nil
			}
		}
		return managementapi.AccountView{}, fmt.Errorf(
			"%w: %s 没有账号 #%d",
			errInvalidCommand,
			providerID,
			explicitID.Int64(),
		)
	}
	if len(accounts) == 0 {
		return managementapi.AccountView{}, fmt.Errorf("%w: %s 没有可用账号", errInvalidCommand, providerID)
	}
	if snapshot, defaultErr := client.GetProviderDefault(ctx, providerID); defaultErr == nil {
		for _, account := range accounts {
			if account.AccountRef == snapshot.AccountRef {
				return account, nil
			}
		}
	}
	// 没有默认账号时按健康度/余量挑，而不是"第一个启用账号"：固定落回 #1 会让
	// 额度用尽的账号每次都续聊即 429 退出，用户看到的就是"一发消息就退出"。
	if displayID, picked := pickHealthyAccountDisplayID(providerID); picked {
		for _, account := range accounts {
			if account.CLIAccountID.String() == displayID {
				return account, nil
			}
		}
	}
	for _, account := range accounts {
		if account.Enabled {
			return account, nil
		}
	}
	return managementapi.AccountView{}, fmt.Errorf(
		"%w: %s 没有启用账号",
		errInvalidCommand,
		strings.TrimSpace(providerID),
	)
}

// listProviderAccounts 分页读取该 Provider 的全部账号视图（按 CLI 别名升序）。
func listProviderAccounts(
	ctx context.Context,
	client *managementapi.Client,
	providerID string,
) ([]managementapi.AccountView, error) {
	accounts := make([]managementapi.AccountView, 0)
	afterRef := ""
	for page := 0; page < 10; page++ {
		result, err := client.ListAccounts(ctx, managementapi.ListOptions{
			AfterRef: afterRef,
			Limit:    200,
		})
		if err != nil {
			return nil, fmt.Errorf("读取 Server 账号列表失败: %w", err)
		}
		for _, account := range result.Accounts {
			if account.ProviderID == providerID {
				accounts = append(accounts, account)
			}
		}
		if !result.HasMore || result.NextAfterRef == "" {
			break
		}
		afterRef = result.NextAfterRef
	}
	sort.SliceStable(accounts, func(left, right int) bool {
		return accounts[left].CLIAccountID < accounts[right].CLIAccountID
	})
	return accounts, nil
}

// parseResumeAccountTarget 解析 `resume <账号>` 的账号位：数字 CLI 别名或
// AccountRef（provider:id 形式的前缀在 launch 参数里不适用，这里只认数字）。
func parseResumeAccountTarget(target string) (accountcore.CLIAccountID, accountcore.AccountRef, error) {
	text := strings.TrimSpace(target)
	if text == "" {
		return 0, "", nil
	}
	if cliAccountID, err := accountcore.ParseCLIAccountID(text); err == nil {
		return cliAccountID, "", nil
	}
	parsed, err := aihaccount.ParseAccountTarget(text)
	if err != nil {
		return 0, "", fmt.Errorf("%w: 账号目标无效: %s", errInvalidCommand, text)
	}
	if parsed.AccountRef != "" {
		accountRef, refErr := accountcore.ParseAccountRef(parsed.AccountRef)
		if refErr != nil {
			return 0, "", fmt.Errorf("%w: 账号目标无效: %s", errInvalidCommand, text)
		}
		return 0, accountRef, nil
	}
	cliAccountID, idErr := accountcore.NewCLIAccountID(parsed.CLIAccountID)
	if idErr != nil {
		return 0, "", fmt.Errorf("%w: 账号目标无效: %s", errInvalidCommand, text)
	}
	return cliAccountID, "", nil
}

// isSessionVerbToken 只认 aih 的统一会话动词。
func isSessionVerbToken(value string) bool {
	return value == "resume" || value == "fork"
}

// providerOptionRequiresValue 返回「该 Provider 的旗标必须吃掉下一个 token」的
// 判定函数。只有选项表已按官方 --help 实测覆盖的 Provider（claude 与 CodeBuddy
// 家族共用 Claude 兼容表面）才返回非 nil：其它 Provider 保持旧的「动词只能在
// 账号位之后第一个 token」判定，不猜测未知旗标是否带值，避免把某个旗标取值
// 误当成统一动词。
func providerOptionRequiresValue(providerID string) func(string) bool {
	if providerID == "claude" || codebuddyfamilystorage.IsFamilyProvider(providerID) {
		return providerlaunch.ClaudeOptionRequiresValue
	}
	return nil
}

// findSessionVerb 定位统一动词：aih <provider> [账号] [原生旗标…] resume|fork …
// 只有第一个非旗标 token 才可能是动词，旗标取值按实测选项表跳过；会话旗标
// （--resume / --continue / --session-id / --fork-session）出现在动词之前时，
// 用户已经在走原生会话语义，这里不再二次解释。
func findSessionVerb(providerID string, arguments []string, sessions providers.NativeSessions) int {
	if len(arguments) < 2 {
		return -1
	}
	if isSessionVerbToken(arguments[1]) {
		return 1
	}
	requiresValue := providerOptionRequiresValue(providerID)
	if requiresValue == nil {
		if len(arguments) > 2 && !strings.HasPrefix(arguments[1], "-") && isSessionVerbToken(arguments[2]) {
			return 2
		}
		return -1
	}
	start := 1
	if !strings.HasPrefix(arguments[1], "-") {
		start = 2 // 账号位：即使拼错也交给 resolveResumeAccountID 报错，不降级成提示词
	}
	nativeSessionFlags := make(map[string]bool, len(sessions.Flags))
	for _, flag := range sessions.Flags {
		nativeSessionFlags[flag] = true
	}
	for index := start; index < len(arguments); index++ {
		argument := arguments[index]
		if argument == "--" {
			return -1
		}
		if !strings.HasPrefix(argument, "-") {
			if isSessionVerbToken(argument) {
				return index
			}
			return -1
		}
		if nativeSessionFlags[argument] {
			return -1
		}
		if strings.Contains(argument, "=") {
			continue
		}
		if requiresValue(argument) {
			index++
		}
	}
	return -1
}

// rewriteGoLaunchSessionVerb 把非家族 Provider（已由 Go 承接原生启动）的
// resume/fork 统一动词翻译成合同声明的官方旗标。
//
// 与 Node 共用 Provider 合同 argv 模板；先校验能力/身份，再解析账号，
// 不从任意 flags 列表推断参数顺序或猜测缺失的恢复入口。
func rewriteGoLaunchSessionVerb(
	ctx context.Context,
	providerID string,
	arguments []string,
	runtime commandRuntime,
) ([]string, bool, error) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return nil, true, err
	}
	definition, found := catalog.Get(providerID)
	if !found {
		return arguments, false, nil
	}
	var sessions providers.NativeSessions
	if definition.NativeBoundary != nil {
		sessions = definition.NativeBoundary.Sessions
	}
	verbIndex := findSessionVerb(providerID, arguments, sessions)
	if verbIndex < 0 {
		return arguments, false, nil
	}
	verb := arguments[verbIndex]
	rest := arguments[verbIndex+1:]
	identity := ""
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		identity = rest[0]
		rest = rest[1:]
	}
	// 动词之前的原生旗标（--model、--permission-mode …）必须原样带到官方
	// CLI，不能因为重排而丢掉；账号位只有在它确实是账号 token 时才属于 aih。
	target := ""
	prefix := arguments[1:verbIndex]
	if verbIndex > 1 && !strings.HasPrefix(arguments[1], "-") {
		target = arguments[1]
		prefix = arguments[2:verbIndex]
	}
	nativeArgs, err := providerlaunch.BuildSessionVerb(sessions, verb, identity, rest)
	if err != nil {
		return nil, true, fmt.Errorf("%s %s: %w", providerID, verb, err)
	}
	// 家族 resume 默认自动续聊：有未完成 /goal 时恢复 goal，否则发送 continue。
	// 只在没有显式提示词时注入；旗标及其取值不算提示词。
	if codebuddyfamilystorage.IsFamilyProvider(providerID) &&
		strings.EqualFold(verb, "resume") &&
		!sessionVerbHasExplicitPrompt(rest) {
		if prompt, ok := familyContinuationPromptForRuntime(providerID, identity, runtime); ok {
			nativeArgs = append(nativeArgs, prompt)
		}
	}
	accountID, err := resolveResumeAccountID(ctx, providerID, target, runtime)
	if err != nil {
		return nil, true, err
	}
	rewritten := make([]string, 0, 2+len(prefix)+len(nativeArgs))
	rewritten = append(rewritten, providerID, fmt.Sprintf("%d", accountID.Int64()))
	rewritten = append(rewritten, prefix...)
	return append(rewritten, nativeArgs...), true, nil
}
