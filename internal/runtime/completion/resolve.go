package completion

import (
	"regexp"
	"strings"

	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/internal/runtime/mcpselection"
)

var (
	inlineAssignmentPattern = regexp.MustCompile(`(?s)^(--[^=]+)=(.*)$`)
	accountTokenPattern     = regexp.MustCompile(`^(?:\d+|acct_[a-f0-9]{20})$`)
)

var accountPositionActions = map[string]bool{
	"usage": true, "home": true, "delete": true, "sessions": true, "set-default": true, "set-mobile": true,
	"relay": true, "models": true,
}

var sessionPositionActions = map[string]bool{"resume": true, "fork": true}

var modelValueFlags = map[string]string{"--model": "model", "-m": "model", "--model-alias": "alias"}

var shellValueCandidates = []string{"zsh", "bash", "fish", "powershell", "sh", "cmd"}

func at(values []string, index int) string {
	if index < 0 || index >= len(values) {
		return ""
	}
	return values[index]
}

func lastIndexOf(values []string, wanted string) int {
	for index := len(values) - 1; index >= 0; index-- {
		if values[index] == wanted {
			return index
		}
	}
	return -1
}

func containsString(values []string, wanted string) bool {
	for _, value := range values {
		if value == wanted {
			return true
		}
	}
	return false
}

func isServerHead(head string) bool {
	return head == "server" || head == "daemon" || head == "serve"
}

// isManagedValueFlag 判断某个旗标的取值是否由 aih 自己解析。
func isManagedValueFlag(flag string, prior []string) bool {
	head := at(prior, 0)
	if flag == "--proxy" {
		return managesProxyFlag(prior)
	}
	switch flag {
	case "--provider", "--scope", "--account", "--model", "-m", "--model-alias":
		return true
	case "--effort":
		if opencodeGatewayAction(prior) {
			return true
		}
		return head == "effort-binding" || head == "effort-bindings"
	case "--mcp":
		// 只有 Provider 启动位上的 --mcp 是 aih 自己解析的名单。
		return isProviderName(head) && mcpselection.Supports(head)
	}
	if head == "shell" && flag == "--shell" {
		return true
	}
	if flag == "--server" && managesReadOnlyServerFlag(prior) {
		return true
	}
	if head == "workspace" && flag == "--server" {
		return true
	}
	if head == "clip" && (flag == "--kind" || flag == "--server") {
		return true
	}
	if isServerHead(head) && at(prior, 1) == "config" && at(prior, 2) == "set" {
		return true
	}
	return false
}

// Only AIH-owned read views accept this shortcut, not native Provider flags.
func managesReadOnlyServerFlag(prior []string) bool {
	head, action := at(prior, 0), at(prior, 1)
	if head == "ls" || head == "list" || head == "models" {
		return true
	}
	if knownProvider(head) && (action == "ls" || action == "list" || action == "models") {
		return true
	}
	if head == "provider" && action == "models" || head == "harness" && at(prior, 2) == "models" {
		return true
	}
	_, harness := harnesses.Get(head)
	return harness && action == "models"
}

// normalizePriorValues 只归一化「已经敲下的词」，不碰当前词。
func normalizePriorValues(prior []string) []string {
	out := make([]string, 0, len(prior))
	for index := 0; index < len(prior); index++ {
		word := prior[index]
		if word == "--" {
			return append(out, prior[index:]...)
		}
		if match := inlineAssignmentPattern.FindStringSubmatch(word); match != nil && isManagedValueFlag(match[1], prior) {
			out = append(out, match[1], match[2])
			continue
		}
		if isManagedValueFlag(word, prior) && at(prior, index+1) == "=" {
			out = append(out, word)
			index++
			if index+1 < len(prior) {
				out = append(out, prior[index+1])
				index++
			}
			continue
		}
		out = append(out, word)
	}
	return out
}

func opencodeGatewayAction(prior []string) bool {
	return at(prior, 0) == "opencode" && (at(prior, 1) == "relay" || at(prior, 1) == "pool")
}

// resolveModelTarget 从「旗标之前的词」里定位 provider 与账号位。
func resolveModelTarget(prior []string) (string, string) {
	// pool 是网关账号池，没有固定账号位：模型候选来自网关可路由的全部模型。
	if len(prior) > 1 && isProviderName(prior[0]) && prior[1] == "pool" {
		return "", ""
	}
	// relay：模型必须由网关路由，与客户端 Provider 无关。没有固定账号时按账号池
	// 出候选（全部 Provider 的账号模型）；固定账号为 provider:id 时收窄到该
	// Provider，acct_… 引用则按账号取。
	if relayIndex := lastIndexOf(prior, "relay"); relayIndex > 0 && isProviderName(prior[0]) {
		head := strings.ToLower(strings.TrimSpace(prior[0]))
		token := strings.TrimSpace(at(prior, relayIndex+1))
		if token != "" && !strings.HasPrefix(token, "-") {
			if provider, id, found := strings.Cut(token, ":"); found {
				if isProviderName(provider) && isRelayAccountID(id) {
					return strings.ToLower(provider), id
				}
			}
			if isProviderName(token) {
				next := strings.TrimSpace(at(prior, relayIndex+2))
				if next != "" && !strings.HasPrefix(next, "-") {
					return strings.ToLower(token), next
				}
				return strings.ToLower(token), ""
			}
			if accountTokenPattern.MatchString(token) {
				// acct_… 自带 Provider 归属；Provider 留空按账号模型出候选。
				return "", token
			}
			return head, token
		}
		// 账号池：网关可路由的全部模型。
		return "", ""
	}
	providerIndex := lastIndexOf(prior, "--provider")
	provider := ""
	providerAt := -1
	if providerIndex >= 0 {
		provider = strings.ToLower(strings.TrimSpace(at(prior, providerIndex+1)))
		providerAt = providerIndex
	}
	if !isProviderName(provider) {
		provider = ""
		providerAt = -1
		for index := 0; index < len(prior); index++ {
			token := strings.ToLower(prior[index])
			if isProviderName(token) {
				provider = token
				providerAt = index
				break
			}
		}
	}
	if !isProviderName(provider) {
		return "", ""
	}
	if accountIndex := lastIndexOf(prior, "--account"); accountIndex >= 0 {
		explicit := strings.TrimSpace(at(prior, accountIndex+1))
		if accountTokenPattern.MatchString(explicit) {
			return provider, explicit
		}
		return provider, ""
	}
	if providerIndex >= 0 && providerAt == providerIndex {
		return provider, ""
	}
	next := strings.TrimSpace(at(prior, providerAt+1))
	if accountTokenPattern.MatchString(next) {
		return provider, next
	}
	return provider, ""
}

func isRelayAccountID(value string) bool {
	return accountTokenPattern.MatchString(value)
}

func resolveAccountRef(context *resolverContext, provider, accountToken string) string {
	if accountToken == "" || context.accountLister == nil {
		return ""
	}
	for _, account := range context.accountLister(provider) {
		if account.CLIAccountID == accountToken || account.AccountRef == accountToken {
			return account.AccountRef
		}
	}
	return ""
}

// resolveCompletion 把「已经敲下的词」映射成候选（值 + 说明 + 分组）。
func resolveCompletion(words []string, context *resolverContext) []Candidate {
	if len(words) == 0 {
		return nil
	}
	current := words[len(words)-1]
	prior := normalizePriorValues(words[:len(words)-1])
	target := newCollector(current)

	// `--` 之后是原生 CLI 的世界：旗标来自该 CLI 自己的 --help 缓存。
	// 当前词不是旗标时返回空，让 shell 继续做路径补全（prompt 里的文件参数）。
	if containsString(prior, "--") {
		head := at(prior, 0)
		if isProviderName(head) {
			if context.nativeFlagLister != nil && strings.HasPrefix(current, "-") {
				for _, flag := range context.nativeFlagLister(head, current) {
					target.add(flag.Value, flag.Description, groupFlag, "")
				}
			}
			if context.nativeFlagValueLister != nil {
				// `--flag=<TAB>` 直接补取值本身，保留已敲的 flag= 前缀。
				if name, prefix, inline := splitOptionToken(current); inline && strings.HasPrefix(current, "-") {
					for _, value := range context.nativeFlagValueLister(head, name) {
						if strings.HasPrefix(value, prefix) {
							target.add(name+"="+value, "允许的取值", groupFlag, "")
						}
					}
				}
				// 旗标之后的下一个词就是它的取值。
				if !strings.HasPrefix(current, "-") && len(prior) > 0 {
					last := at(prior, len(prior)-1)
					if strings.HasPrefix(last, "--") {
						for _, value := range context.nativeFlagValueLister(head, last) {
							target.add(value, "允许的取值", groupFlag, "")
						}
						addNativeDynamicValues(target, context, head, last, prior, current)
					}
				}
			}
		}
		return target.items
	}

	// Shells disagree on whether '=' is a word break; normalize the inline value here.
	if match := inlineAssignmentPattern.FindStringSubmatch(current); match != nil {
		head := at(prior, 0)
		flag := match[1]
		inlineValue := match[2]
		if !isManagedValueFlag(flag, prior) {
			return nil
		}
		if isServerHead(head) && at(prior, 1) == "config" && at(prior, 2) == "set" {
			values, present := serverConfigValues(flag)
			if !present {
				return nil
			}
			result := make([]Candidate, 0, len(values))
			for _, item := range values {
				if !matchesPrefix(item.Value, inlineValue) {
					continue
				}
				result = append(result, Candidate{
					Value:       flag + "=" + item.Value,
					Description: item.Description,
					Group:       groupFlag,
				})
			}
			return result
		}
		children := resolveCompletion(append(append([]string(nil), prior...), flag, inlineValue), context)
		result := make([]Candidate, 0, len(children))
		for _, child := range children {
			child.Value = flag + "=" + child.Value
			result = append(result, child)
		}
		return result
	}

	if len(prior) == 0 {
		addCommandPositionCandidates(target, context, current)
		return target.items
	}

	head := prior[0]
	lastPrior := prior[len(prior)-1]
	if (head == "app" || head == "--app" || head == "--application") && !strings.HasPrefix(current, "-") {
		if context.appLister != nil {
			for _, row := range context.appLister() {
				target.add(row.Value, row.Description, groupOther, "")
			}
		}
		return target.items
	}

	if lastPrior == "--server" && managesReadOnlyServerFlag(prior) && !strings.HasPrefix(current, "-") {
		emitTreeValues(target, context, nil, kindRemoteServer, nil, current)
		target.add("active", "当前默认 Server（只读，不切换）", groupOther, "")
		return target.items
	}
	// Never offer local account numbers as if they belonged to a saved Server.
	if lastPrior == "--account" && managesReadOnlyServerFlag(prior) && containsString(prior, "--server") {
		target.addHint("账号编号在所选 Server 解析；可用 aih <provider> ls --server <name> 查看")
		return target.items
	}
	// Harness shorthands have the same models read view, not native flags.
	if _, harness := harnesses.Get(head); harness && at(prior, 1) == "models" {
		node := n("models", "只读模型目录").withOptions(
			vf("--server", "只读查看 Server；不带名称时交互选择", kindRemoteServer), jsonFlagOnly(),
		)
		return resolveCommandTree(&node, prior[1:], current, context, target)
	}
	// Only resolve proxy choices in a value position, never past a native --.
	if lastPrior == "--proxy" && managesProxyFlag(prior) && !strings.HasPrefix(current, "-") {
		if !strings.Contains(current, "://") {
			emitTreeValues(target, context, nil, kindProxy, nil, current)
		}
		return target.items
	}
	if ExternalCommand(head) {
		// Do not interpret --model, --account etc. from a foreign CLI as AIH flags.
		if strings.HasPrefix(current, "-") && !containsString(prior, "--proxy") {
			target.add("--proxy", "本次命令代理：auto、节点、地区或 HTTP(S) 地址", groupFlag, "")
		}
		return target.items
	}

	switch lastPrior {
	case "--mcp":
		if isProviderName(head) && mcpselection.Supports(head) {
			addMCPNames(target, context, prior, head, current)
			return target.items
		}
	case "--provider":
		for _, provider := range allProviderNames() {
			target.add(provider, describeProvider(provider), groupProvider, "")
		}
		return target.items
	case "--shell":
		if head == "shell" {
			for _, shell := range shellValueCandidates {
				target.add(shell, "目标 shell", groupFlag, "")
			}
			return target.items
		}
	case "--scope":
		for _, provider := range allProviderNames() {
			target.add(provider, describeProvider(provider), groupProvider, "")
		}
		return target.items
	case "--effort":
		if head == "effort-binding" || head == "effort-bindings" ||
			(opencodeGatewayAction(prior) && !containsString(prior, "--")) {
			addRelayEffortCandidates(target, current)
			return target.items
		}
	}

	if lastPrior == "--account" {
		providerIndex := lastIndexOf(prior, "--provider")
		provider := ""
		if providerIndex >= 0 {
			provider = strings.ToLower(strings.TrimSpace(at(prior, providerIndex+1)))
		}
		if !isProviderName(provider) {
			provider = ""
			for index := len(prior) - 1; index >= 0; index-- {
				if isProviderName(prior[index]) {
					provider = strings.ToLower(prior[index])
					break
				}
			}
		}
		if isProviderName(provider) {
			addAccounts(target, context, provider, false)
			return target.items
		}
	}

	if mode, found := modelValueFlags[lastPrior]; found && context.modelLister != nil {
		provider, accountToken := resolveModelTarget(prior)
		accountRef := resolveAccountRef(context, provider, accountToken)
		for _, model := range context.modelLister(modelRequest{
			Provider:     provider,
			AccountRef:   accountRef,
			AccountToken: accountToken,
			Current:      current,
			Mode:         mode,
		}) {
			group := groupModel
			if strings.TrimSpace(model.Group) != "" {
				group = model.Group
			}
			// 模型名里带 `/`（如 cline-pass/xxx）时同时按「包含」匹配，
			// 否则敲了命名空间前缀就再也补不出后面的模型。
			target.add(model.Value, model.Description, group, model.Value)
		}
		return target.items
	}

	// 桌面端 Provider（如 workbuddy）没有 CLI 也能管理账号、额度与会话，
	// 因此这里用 knownProvider 而不是 isProviderName。
	if knownProvider(head) {
		return resolveProviderCompletion(target, context, prior, head, current)
	}

	// server config 的旗标来自 serverconfig schema，不在命令树里重复。
	if head == "server" && at(prior, 1) == "config" && len(prior) >= 3 &&
		(at(prior, 2) == "set" || at(prior, 2) == "get") {
		if at(prior, 2) == "set" && strings.HasPrefix(lastPrior, "--") {
			values, present := serverConfigValues(lastPrior)
			if present {
				for _, item := range values {
					target.add(item.Value, item.Description, groupFlag, "")
				}
				return target.items
			}
		}
		for _, item := range listServerConfigFlags() {
			target.add(item.Value, item.Description, groupFlag, "")
		}
		return target.items
	}

	node, found := findTopLevelCommand(head)
	if !found {
		// 不把合法的别名义项误判成"未知命令"：数字账号、harness 简写、
		// 内部入口都交给各自的解析路径，保持静默。
		if isAllDigits(head) || isHarnessShorthand(head) || strings.HasPrefix(head, "__") {
			return nil
		}
		// 命令后跟了空格但根本没有这个命令：给可执行的近似建议，
		// 不要再回退成文件补全。
		addUnknownCommandHint(target, head)
		return target.items
	}
	return resolveCommandTree(&node, prior[1:], current, context, target)
}
