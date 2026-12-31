package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"sort"
	"strconv"
	"strings"
	"text/tabwriter"
	"time"

	"github.com/madou1217/ai_home/internal/host/aihcli"
)

const effortBindingAPIPath = "/v1/management/webui/effort-bindings"

// runEffortBinding 提供 aih effort-binding（别名 effort-bindings）管理命令。
func runEffortBinding(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) == 0 || (arguments[0] != "effort-binding" && arguments[0] != "effort-bindings") {
		return false, nil
	}
	sub := "list"
	rest := arguments[1:]
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		sub = strings.ToLower(strings.TrimSpace(rest[0]))
		rest = rest[1:]
	}
	for _, flag := range rest {
		if flag == "--help" || flag == "-h" {
			printEffortBindingHelp(runtime.stdout)
			return true, nil
		}
	}
	switch sub {
	case "--help", "-h", "help":
		printEffortBindingHelp(runtime.stdout)
		return true, nil
	case "list", "ls":
		return true, runEffortBindingList(ctx, rest, runtime.stdout)
	case "add":
		return true, runEffortBindingAdd(ctx, rest, runtime.stdout)
	case "update":
		return true, runEffortBindingUpdate(ctx, rest, runtime.stdout)
	case "rm", "remove", "delete":
		return true, runEffortBindingRemove(ctx, rest, runtime.stdout)
	case "replace":
		return true, runEffortBindingReplace(ctx, rest, runtime.stdout)
	case "clear":
		return true, runEffortBindingClear(ctx, rest, runtime.stdout)
	case "preview":
		return true, runEffortBindingPreview(ctx, rest, runtime.stdout)
	default:
		return true, fmt.Errorf("未知 effort-binding 子命令 %q（运行 aih effort-binding --help 查看用法）", sub)
	}
}

func printEffortBindingHelp(w io.Writer) {
	w, helpDone := ofHelpOutput(w)
	defer helpDone()
	lines := []string{
		"aih effort-binding — 配置客户端推理档位到目标档位/账号的显式绑定",
		"",
		"语义:",
		"  --effort high        客户端意图 high：有持久绑定按分层选路，无绑定走现有自动阶梯对齐",
		"  --effort high:xhigh  本次显式映射：客户端 high 映射为目标 xhigh，不静默降档",
		"  Priority 数值越大越先尝试，同 Priority 同一层合池；整层不可用才落下一层（显式画出的回退层）。",
		"  同一 Priority 内重叠目标不允许绑定两个不同档位（防止歧义）。ultra 仅匹配声明了 ultra 的目标，线上安全收敛为 max。",
		"",
		"用法:",
		"  aih effort-binding list [--json]",
		"  aih effort-binding add --source max --target ultra [--account codex:48] [--provider codex] [--priority 10] [--note 文本] [--disabled]",
		"  aih effort-binding update (--id <id> | <id>) [--source ...] [--target ...] [--account ...] [--provider ...] [--priority N] [--note ...] [--enabled true|false]",
		"  aih effort-binding rm (--id <id> | <id>)",
		"  aih effort-binding replace --source max --json-rules '[{\"target\":\"ultra\",\"account\":\"codex:48\",\"priority\":10},{\"target\":\"max\",\"account\":\"codex:41\",\"priority\":5}]'",
		"  aih effort-binding clear --source max",
		"  aih effort-binding preview --effort max[:ultra] [--model gpt-6.1-sol] [--account codex:48] [--provider codex] [--json]",
		"",
		"配合 OpenCode relay 使用:",
		"  aih opencode relay codex:48 --model gpt-6.1-sol --effort high",
		"  aih opencode relay --model gpt-6.1-sol --effort max:xhigh",
	}
	_, _ = fmt.Fprintln(w, strings.Join(lines, "\n"))
}

type effortFlagSpec map[string]bool

func parseEffortFlags(args []string, spec effortFlagSpec) (map[string]string, map[string]bool, []string, error) {
	values := make(map[string]string)
	seen := make(map[string]bool)
	positionals := []string{}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		if arg == "--" {
			positionals = append(positionals, args[index+1:]...)
			break
		}
		if !strings.HasPrefix(arg, "-") {
			positionals = append(positionals, arg)
			continue
		}
		name := arg
		inline := ""
		hasInline := false
		if eq := strings.Index(arg, "="); eq > 0 {
			name = arg[:eq]
			inline = arg[eq+1:]
			hasInline = true
		}
		takesValue, known := spec[name]
		if !known {
			return nil, nil, nil, fmt.Errorf("未知参数 %s", name)
		}
		seen[name] = true
		if takesValue {
			if hasInline {
				values[name] = inline
			} else {
				if index+1 >= len(args) {
					return nil, nil, nil, fmt.Errorf("参数 %s 缺少取值", name)
				}
				values[name] = args[index+1]
				index++
			}
		} else {
			values[name] = "true"
		}
	}
	return values, seen, positionals, nil
}

func effortDefaults() (aihcli.LocalGatewayDefaults, error) {
	home := bareLaunchHomeDir()
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	defaults, ok, err := aihcli.ReadLocalGatewayDefaults(ctx, home, resolveServerBaseURL())
	if err != nil || !ok || strings.TrimSpace(defaults.ManagementKey) == "" {
		return aihcli.LocalGatewayDefaults{}, errors.New("本机 AIH Server 未运行或未配置管理 Key")
	}
	return defaults, nil
}

func effortAPIRequest(ctx context.Context, method string, subPath string, payload any, out any) error {
	defaults, err := effortDefaults()
	if err != nil {
		return err
	}
	var body io.Reader
	if payload != nil {
		raw, marshalErr := json.Marshal(payload)
		if marshalErr != nil {
			return marshalErr
		}
		body = bytes.NewReader(raw)
	}
	endpoint := strings.TrimSuffix(defaults.BaseURL, "/") + effortBindingAPIPath + subPath
	request, err := http.NewRequestWithContext(ctx, method, endpoint, body)
	if err != nil {
		return err
	}
	request.Header.Set("Authorization", "Bearer "+defaults.ManagementKey)
	if payload != nil {
		request.Header.Set("Content-Type", "application/json")
	}
	client := &http.Client{Timeout: 20 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return fmt.Errorf("请求本机 AIH Server 失败: %w", err)
	}
	defer response.Body.Close()
	raw, readErr := io.ReadAll(io.LimitReader(response.Body, 8<<20))
	if readErr != nil {
		return readErr
	}
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		var errDoc struct {
			Message string `json:"message"`
		}
		if json.Unmarshal(raw, &errDoc) == nil && strings.TrimSpace(errDoc.Message) != "" {
			return errors.New(strings.TrimSpace(errDoc.Message))
		}
		return fmt.Errorf("管理接口返回 %s: %s", response.Status, strings.TrimSpace(string(raw)))
	}
	if out != nil {
		if err := json.Unmarshal(raw, out); err != nil {
			return fmt.Errorf("解析管理接口响应失败: %w", err)
		}
	}
	return nil
}

type effortRuleDTO struct {
	ID             string `json:"id"`
	Source         string `json:"source"`
	TargetEffort   string `json:"targetEffort"`
	TargetProvider string `json:"targetProvider"`
	AccountRef     string `json:"accountRef"`
	Priority       int32  `json:"priority"`
	Enabled        bool   `json:"enabled"`
	Note           string `json:"note"`
}

func resolveEffortCLIAccount(ctx context.Context, token string, providerFlag string) (string, error) {
	trimmed := strings.TrimSpace(token)
	if trimmed == "" {
		return "", nil
	}
	if strings.HasPrefix(trimmed, "acct_") {
		return trimmed, nil
	}
	provider := strings.ToLower(strings.TrimSpace(providerFlag))
	if strings.Contains(trimmed, ":") {
		defaults, err := effortDefaults()
		if err != nil {
			return "", err
		}
		return resolveOpenCodeRelayAccount(ctx, defaults, trimmed)
	}
	if isAllDigitsString(trimmed) && provider != "" && provider != "auto" {
		defaults, err := effortDefaults()
		if err != nil {
			return "", err
		}
		return resolveOpenCodeRelayAccount(ctx, defaults, provider+":"+trimmed)
	}
	return "", fmt.Errorf("无法识别的账号 %q：请使用 codex:48、acct_…，或纯数字编号配合 --provider", token)
}

func isAllDigitsString(value string) bool {
	if value == "" {
		return false
	}
	for _, ch := range value {
		if ch < '0' || ch > '9' {
			return false
		}
	}
	return true
}

func fetchEffortAccountLabels(ctx context.Context) map[string]string {
	labels := map[string]string{}
	var resp struct {
		Accounts []struct {
			AccountRef string `json:"accountRef"`
			Label      string `json:"label"`
		} `json:"accounts"`
	}
	if err := effortAPIRequest(ctx, http.MethodGet, "/meta", nil, &resp); err != nil {
		return labels
	}
	for _, account := range resp.Accounts {
		labels[account.AccountRef] = account.Label
	}
	return labels
}

func runEffortBindingList(ctx context.Context, args []string, w io.Writer) error {
	values, _, _, err := parseEffortFlags(args, effortFlagSpec{"--json": false})
	if err != nil {
		return err
	}
	var resp struct {
		OK         bool            `json:"ok"`
		Rules      []effortRuleDTO `json:"rules"`
		Generation int64           `json:"generation"`
	}
	if err := effortAPIRequest(ctx, http.MethodGet, "", nil, &resp); err != nil {
		return err
	}
	if _, asJSON := values["--json"]; asJSON {
		encoded, _ := json.MarshalIndent(map[string]any{"rules": resp.Rules, "generation": resp.Generation}, "", "  ")
		_, _ = fmt.Fprintln(w, string(encoded))
		return nil
	}
	var labels map[string]string
	if len(resp.Rules) > 0 {
		labels = fetchEffortAccountLabels(ctx)
	}
	if renderEffortBindingListHUD(w, resp.Rules, resp.Generation, labels) {
		return nil
	}
	if len(resp.Rules) == 0 {
		_, _ = fmt.Fprintln(w, "当前没有 effort 绑定规则（所有档位走现有自动阶梯对齐）。可用 aih effort-binding add 添加，或在 WebUI「设置 → Effort 绑定」连线配置。")
		return nil
	}
	sort.Slice(resp.Rules, func(i, j int) bool {
		if resp.Rules[i].Source != resp.Rules[j].Source {
			return resp.Rules[i].Source < resp.Rules[j].Source
		}
		if resp.Rules[i].Priority != resp.Rules[j].Priority {
			return resp.Rules[i].Priority > resp.Rules[j].Priority
		}
		return resp.Rules[i].ID < resp.Rules[j].ID
	})
	tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
	_, _ = fmt.Fprintln(tw, "ID	SOURCE	TARGET	PROVIDER	ACCOUNT	PRIORITY	ENABLED	NOTE")
	for _, rule := range resp.Rules {
		accountText := "* (池)"
		if rule.AccountRef != "" {
			if label, ok := labels[rule.AccountRef]; ok {
				accountText = label
			} else {
				accountText = rule.AccountRef
			}
		}
		provider := rule.TargetProvider
		if provider == "" {
			provider = "auto"
		}
		_, _ = fmt.Fprintf(tw, "%s\t%s\t%s\t%s\t%s\t%d\t%t\t%s\n",
			rule.ID, rule.Source, rule.TargetEffort, provider, accountText, rule.Priority, rule.Enabled, rule.Note)
	}
	return tw.Flush()
}

var effortAddFlagSpec = effortFlagSpec{
	"--source": true, "--target": true, "--account": true, "--provider": true,
	"--priority": true, "--note": true, "--disabled": false,
}

func runEffortBindingAdd(ctx context.Context, args []string, w io.Writer) error {
	values, seen, _, err := parseEffortFlags(args, effortAddFlagSpec)
	if err != nil {
		return err
	}
	source := strings.TrimSpace(values["--source"])
	target := strings.TrimSpace(values["--target"])
	if source == "" || target == "" {
		return errors.New("add 需要 --source 与 --target")
	}
	provider := strings.TrimSpace(values["--provider"])
	accountRef, err := resolveEffortCLIAccount(ctx, values["--account"], provider)
	if err != nil {
		return err
	}
	priority := int64(0)
	if raw := strings.TrimSpace(values["--priority"]); raw != "" {
		priority, err = strconv.ParseInt(raw, 10, 32)
		if err != nil {
			return fmt.Errorf("--priority 必须是整数: %s", raw)
		}
	}
	enabled := !seen["--disabled"]
	payload := map[string]any{
		"source":         source,
		"targetEffort":   target,
		"targetProvider": provider,
		"accountRef":     accountRef,
		"priority":       int32(priority),
		"enabled":        enabled,
		"note":           values["--note"],
	}
	var resp struct {
		Rule effortRuleDTO `json:"rule"`
	}
	if err := effortAPIRequest(ctx, http.MethodPost, "", payload, &resp); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "已添加 effort 连线 %s（%s → %s，priority=%d）\n", resp.Rule.ID, resp.Rule.Source, resp.Rule.TargetEffort, resp.Rule.Priority)
	return nil
}

func runEffortBindingUpdate(ctx context.Context, args []string, w io.Writer) error {
	spec := effortFlagSpec{
		"--id": true, "--source": true, "--target": true, "--account": true,
		"--provider": true, "--priority": true, "--note": true, "--enabled": true,
	}
	values, seen, positionals, err := parseEffortFlags(args, spec)
	if err != nil {
		return err
	}
	id := strings.TrimSpace(values["--id"])
	if id == "" && len(positionals) > 0 {
		id = strings.TrimSpace(positionals[0])
	}
	if id == "" {
		return errors.New("update 需要 --id（或直接跟规则 ID）")
	}
	payload := map[string]any{}
	if seen["--source"] {
		payload["source"] = values["--source"]
	}
	if seen["--target"] {
		payload["targetEffort"] = values["--target"]
	}
	if seen["--provider"] {
		payload["targetProvider"] = values["--provider"]
	}
	if seen["--account"] {
		accountRef, resolveErr := resolveEffortCLIAccount(ctx, values["--account"], values["--provider"])
		if resolveErr != nil {
			return resolveErr
		}
		payload["accountRef"] = accountRef
	}
	if seen["--priority"] {
		priority, parseErr := strconv.ParseInt(strings.TrimSpace(values["--priority"]), 10, 32)
		if parseErr != nil {
			return errors.New("--priority 必须是整数")
		}
		payload["priority"] = int32(priority)
	}
	if seen["--note"] {
		payload["note"] = values["--note"]
	}
	if seen["--enabled"] {
		enabled, parseErr := strconv.ParseBool(strings.TrimSpace(values["--enabled"]))
		if parseErr != nil {
			return errors.New("--enabled 只能是 true 或 false")
		}
		payload["enabled"] = enabled
	}
	var resp struct {
		Rule effortRuleDTO `json:"rule"`
	}
	if err := effortAPIRequest(ctx, http.MethodPut, "/"+id, payload, &resp); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "已更新连线 %s（%s → %s，priority=%d）\n", resp.Rule.ID, resp.Rule.Source, resp.Rule.TargetEffort, resp.Rule.Priority)
	return nil
}

func runEffortBindingRemove(ctx context.Context, args []string, w io.Writer) error {
	values, _, positionals, err := parseEffortFlags(args, effortFlagSpec{"--id": true})
	if err != nil {
		return err
	}
	id := strings.TrimSpace(values["--id"])
	if id == "" && len(positionals) > 0 {
		id = strings.TrimSpace(positionals[0])
	}
	if id == "" {
		return errors.New("rm 需要 --id（或直接跟规则 ID）")
	}
	if err := effortAPIRequest(ctx, http.MethodDelete, "/"+id, nil, nil); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "已删除连线 %s\n", id)
	return nil
}

func buildReplaceRules(ctx context.Context, rawJSON string) ([]map[string]any, error) {
	if strings.TrimSpace(rawJSON) == "" {
		return []map[string]any{}, nil
	}
	var items []map[string]any
	if err := json.Unmarshal([]byte(rawJSON), &items); err != nil {
		return nil, fmt.Errorf("--json-rules 不是合法 JSON 数组: %w", err)
	}
	out := make([]map[string]any, 0, len(items))
	for _, item := range items {
		norm := map[string]any{}
		for k, v := range item {
			norm[k] = v
		}
		if target, ok := norm["target"]; ok {
			if _, hasTargetEffort := norm["targetEffort"]; !hasTargetEffort {
				norm["targetEffort"] = target
			}
			delete(norm, "target")
		}
		if provider, ok := norm["provider"]; ok {
			if _, hasTP := norm["targetProvider"]; !hasTP {
				norm["targetProvider"] = provider
			}
			delete(norm, "provider")
		}
		if account, ok := norm["account"]; ok {
			token, _ := account.(string)
			provider, _ := norm["targetProvider"].(string)
			accountRef, resolveErr := resolveEffortCLIAccount(ctx, token, provider)
			if resolveErr != nil {
				return nil, resolveErr
			}
			norm["accountRef"] = accountRef
			delete(norm, "account")
		}
		out = append(out, norm)
	}
	return out, nil
}

func runEffortBindingReplace(ctx context.Context, args []string, w io.Writer) error {
	values, _, _, err := parseEffortFlags(args, effortFlagSpec{"--source": true, "--json-rules": true})
	if err != nil {
		return err
	}
	source := strings.TrimSpace(values["--source"])
	if source == "" {
		return errors.New("replace 需要 --source")
	}
	rules, err := buildReplaceRules(ctx, values["--json-rules"])
	if err != nil {
		return err
	}
	var resp struct {
		Generation int64 `json:"generation"`
	}
	payload := map[string]any{"source": source, "rules": rules}
	if err := effortAPIRequest(ctx, http.MethodPost, "/replace", payload, &resp); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "已原子替换源档位 %s 的连线（共 %d 条，generation=%d）\n", source, len(rules), resp.Generation)
	return nil
}

func runEffortBindingClear(ctx context.Context, args []string, w io.Writer) error {
	values, _, _, err := parseEffortFlags(args, effortFlagSpec{"--source": true})
	if err != nil {
		return err
	}
	source := strings.TrimSpace(values["--source"])
	if source == "" {
		return errors.New("clear 需要 --source")
	}
	payload := map[string]any{"source": source, "rules": []any{}}
	if err := effortAPIRequest(ctx, http.MethodPost, "/replace", payload, nil); err != nil {
		return err
	}
	_, _ = fmt.Fprintf(w, "已清空源档位 %s 的持久化绑定，该档位回到默认自动阶梯对齐。\n", source)
	return nil
}

func runEffortBindingPreview(ctx context.Context, args []string, w io.Writer) error {
	values, _, _, err := parseEffortFlags(args, effortFlagSpec{
		"--effort": true, "--model": true, "--account": true, "--provider": true, "--json": false,
	})
	if err != nil {
		return err
	}
	spec := strings.TrimSpace(values["--effort"])
	if spec == "" {
		return errors.New("preview 需要 --effort（如 high 或 high:xhigh）")
	}
	provider := strings.TrimSpace(values["--provider"])
	accountRef, err := resolveEffortCLIAccount(ctx, values["--account"], provider)
	if err != nil {
		return err
	}
	payload := map[string]any{
		"spec":       spec,
		"model":      strings.TrimSpace(values["--model"]),
		"provider":   provider,
		"accountRef": accountRef,
	}
	var raw map[string]any
	if err := effortAPIRequest(ctx, http.MethodPost, "/preview", payload, &raw); err != nil {
		return err
	}
	if _, asJSON := values["--json"]; asJSON {
		encoded, _ := json.MarshalIndent(raw, "", "  ")
		_, _ = fmt.Fprintln(w, string(encoded))
		return nil
	}
	if renderEffortBindingPreviewHUD(w, spec, raw) {
		return nil
	}
	_, _ = fmt.Fprintf(w, "意图: %s | 分层契约生效: %v\n", strings.TrimSpace(spec), raw["active"])
	if note, ok := raw["note"].(string); ok && note != "" {
		_, _ = fmt.Fprintf(w, "说明: %s\n", note)
	}
	if tiers, ok := raw["tiers"].([]any); ok && len(tiers) > 0 {
		_, _ = fmt.Fprintln(w, "分层顺序（Priority 越大越先）:")
		for i, t := range tiers {
			tm, _ := t.(map[string]any)
			_, _ = fmt.Fprintf(w, "  第 %d 层 (P%v): %s\n", i+1, tm["priority"], formatPreviewRules(tm["rules"]))
		}
	}
	candidates, _ := raw["candidates"].([]any)
	if len(candidates) > 0 {
		tw := tabwriter.NewWriter(w, 0, 0, 2, ' ', 0)
		_, _ = fmt.Fprintln(tw, "候选账号\t首选层索引\t线上档位\t各层匹配")
		for _, item := range candidates {
			cm, _ := item.(map[string]any)
			matches, _ := cm["matches"].([]any)
			parts := make([]string, 0, len(matches))
			for _, m := range matches {
				mm, _ := m.(map[string]any)
				mark := "x"
				if mm["eligible"] == true {
					mark = "ok"
				}
				parts = append(parts, fmt.Sprintf("P%v:%v→%v[%s]", mm["priority"], mm["targetEffort"], mm["wireEffort"], mark))
			}
			_, _ = fmt.Fprintf(tw, "%v\t%v\t%v\t%s\n", cm["label"], cm["firstEligibleTierIndex"], cm["firstWireEffort"], strings.Join(parts, "  "))
		}
		_ = tw.Flush()
	}
	return nil
}

func formatPreviewRules(raw any) string {
	rules, ok := raw.([]any)
	if !ok {
		return ""
	}
	parts := make([]string, 0, len(rules))
	for _, item := range rules {
		rm, _ := item.(map[string]any)
		scope := "pool"
		if ref, ok := rm["accountRef"].(string); ok && ref != "" {
			scope = ref[:minIntCLI(13, len(ref))]
		} else if provider, ok := rm["targetProvider"].(string); ok && provider != "auto" && provider != "" {
			scope = provider
		}
		parts = append(parts, fmt.Sprintf("%s -> %s", scope, rm["targetEffort"]))
	}
	return strings.Join(parts, " | ")
}

func minIntCLI(a, b int) int {
	if a < b {
		return a
	}
	return b
}
