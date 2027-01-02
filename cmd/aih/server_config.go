package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/core/secretkey"
	corepolicy "github.com/madou1217/ai_home/core/upstreamretry"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
	"github.com/madou1217/ai_home/internal/transport/http/webuiserverconfigapi"
)

func showServerConfigUsage(runtime commandRuntime) {
	helpOut, helpDone := ofHelpOutput(runtime.stdout)
	defer helpDone()
	for _, line := range serverConfigHelpLines() {
		_, _ = fmt.Fprintln(helpOut, line)
	}
}

func runServerConfig(ctx context.Context, arguments []string, runtime commandRuntime) (bool, error) {
	if len(arguments) < 2 || arguments[0] != "server" || arguments[1] != "config" {
		return false, nil
	}
	for _, argument := range arguments[2:] {
		if argument == "--help" || argument == "-h" || argument == "help" {
			showServerConfigUsage(runtime)
			return true, nil
		}
	}
	home, err := resolveAIHome(runtime)
	if err != nil {
		return true, err
	}
	action := "show"
	rest := arguments[2:]
	if len(rest) > 0 && !strings.HasPrefix(rest[0], "-") {
		action = strings.ToLower(rest[0])
		rest = rest[1:]
	}
	switch action {
	case "show", "get", "set", "unset", "list", "ls", "-l":
		if action == "ls" || action == "-l" {
			action = "list"
		}
	default:
		if strings.HasPrefix(action, "-") {
			action = "show"
			rest = arguments[2:]
		} else {
			return true, fmt.Errorf("unknown server config action: %s", action)
		}
	}
	switch action {
	case "show":
		// 用户直觉是 `server config --api-key <k>` 直接生效；显式带设置类 flag 时
		// 走 set，而不是只读展示后静默忽略（2026-11-21 真机：flag 无任何效果）。
		if containsConfigMutationFlag(rest) {
			return true, setServerConfig(ctx, home, rest, runtime)
		}
		return true, showServerConfig(ctx, home, rest, runtime)
	case "get":
		if len(rest) == 0 {
			return true, errors.New("server config get requires a key")
		}
		return true, getServerConfig(ctx, home, rest[0], rest[1:], runtime)
	case "set":
		return true, setServerConfig(ctx, home, rest, runtime)
	case "unset":
		return true, unsetServerConfig(ctx, home, rest, runtime)
	case "list":
		return true, listServerConfig(ctx, home, rest, runtime)
	}
	return true, nil
}

func resolveAIHome(runtime commandRuntime) (string, error) {
	return projectedhome.ResolveAIHome(runtime.lookupEnv, runtime.userHomeDir)
}

func showServerConfig(ctx context.Context, home string, args []string, runtime commandRuntime) error {
	flags := parseDisplayFlags(args)
	includeSecrets, jsonOutput, oneLine, filter := flags.showSecrets, flags.json, flags.oneLine, flags.filter
	if flags.qr {
		if !includeSecrets {
			return errors.New("--qr 需要同时传 --show-secrets")
		}
		if jsonOutput || oneLine {
			return errors.New("--qr 仅用于终端显示，不能与 --json/--one-line 一起使用")
		}
		return printServerConfigQR(ctx, home, flags.qrURL, runtime)
	}
	if flags.qrURL != "" {
		return errors.New("--qr-url 需要同时传 --qr")
	}
	config, err := webuiserverconfigapi.ReadFullConfig(ctx, home)
	if err != nil {
		return err
	}
	if !includeSecrets {
		config = webuiserverconfigapi.PublicConfig(config)
	} else {
		config.APIKeyConfigured = strings.TrimSpace(config.APIKey) != ""
		config.ManagementKeyConfigured = strings.TrimSpace(config.ManagementKey) != ""
	}
	if jsonOutput || oneLine {
		encoded, err := json.Marshal(config)
		if err != nil {
			return err
		}
		if !oneLine {
			encoded, err = json.MarshalIndent(config, "", "  ")
			if err != nil {
				return err
			}
		}
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
		return nil
	}
	values := configToValues(config)
	if handled, wbErr := runServerConfigWorkbench(ctx, runtime, values, filter, includeSecrets); handled {
		return wbErr
	}
	if renderServerConfigHUD(runtime, values, filter, includeSecrets) {
		return nil
	}
	keys := sortedKeys(values)
	_, _ = fmt.Fprintln(runtime.stdout, "[aih] server config")
	for _, key := range keys {
		if filter != "" && !strings.Contains(strings.ToLower(key), strings.ToLower(filter)) {
			continue
		}
		suffix := ""
		if field := serverconfig.FieldByKey(key); field != nil && field.LegacyReason != "" {
			suffix = " [legacy]" // 已无运行时读方，仅兼容旧配置
		}
		_, _ = fmt.Fprintf(runtime.stdout, "  %s: %s%s\n", key, formatConfigValue(values[key]), suffix)
	}
	return nil
}

func getServerConfig(ctx context.Context, home string, key string, args []string, runtime commandRuntime) error {
	flags := parseDisplayFlags(args)
	includeSecrets, jsonOutput := flags.showSecrets, flags.json
	if flags.qr {
		if !includeSecrets {
			return errors.New("--qr 需要同时传 --show-secrets")
		}
		return printServerConfigQR(ctx, home, flags.qrURL, runtime)
	}
	if flags.qrURL != "" {
		return errors.New("--qr-url 需要同时传 --qr")
	}
	config, err := webuiserverconfigapi.ReadFullConfig(ctx, home)
	if err != nil {
		return err
	}
	if !includeSecrets {
		config = webuiserverconfigapi.PublicConfig(config)
	} else {
		config.APIKeyConfigured = strings.TrimSpace(config.APIKey) != ""
		config.ManagementKeyConfigured = strings.TrimSpace(config.ManagementKey) != ""
	}
	values := configToValues(config)
	name := normalizeConfigKey(key)
	value, found := values[name]
	if !found {
		return fmt.Errorf("unknown server config option: %s", key)
	}
	if jsonOutput {
		encoded, _ := json.Marshal(value)
		_, _ = fmt.Fprintln(runtime.stdout, string(encoded))
		return nil
	}
	_, _ = fmt.Fprintln(runtime.stdout, formatConfigValue(value))
	return nil
}

func listServerConfig(ctx context.Context, home string, args []string, runtime commandRuntime) error {
	return showServerConfig(ctx, home, args, runtime)
}

func unsetServerConfig(ctx context.Context, home string, args []string, runtime commandRuntime) error {
	if len(args) == 0 {
		return errors.New("server config unset requires a key, e.g. proxy-url")
	}
	patch := map[string]any{}
	for _, raw := range args {
		option, ok := configOptionForUnset(raw)
		if !ok {
			return fmt.Errorf("server config unset does not support: %s", raw)
		}
		setConfigPath(patch, option.Path, option.UnsetValue)
	}
	if _, err := webuiserverconfigapi.ApplyConfigPatch(ctx, home, patch); err != nil {
		return err
	}
	_, _ = fmt.Fprintln(runtime.stdout, "[aih] proxy pool cleared; takes effect without restarting the server.")
	return nil
}

func setServerConfig(ctx context.Context, home string, args []string, runtime commandRuntime) error {
	patch, generated, err := parseConfigSetArgs(args)
	if err != nil {
		return err
	}
	if err := validateServerKeyPatch(patch); err != nil {
		return err
	}
	if _, err := webuiserverconfigapi.ApplyConfigPatch(ctx, home, patch); err != nil {
		return err
	}
	for _, name := range []string{"apiKey", "managementKey"} {
		if value, ok := generated[name]; ok {
			_, _ = fmt.Fprintf(runtime.stdout, "[aih] generated %s: %s\n", name, value)
		}
	}
	if serverConfigPatchRequiresRestart(patch) {
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] server config saved; run aih server restart to apply it.")
	} else {
		_, _ = fmt.Fprintln(runtime.stdout, "[aih] server config saved; proxy pool and upstream 429 retry changes take effect automatically without restarting the server.")
	}
	return nil
}

func parseUpstream429BackoffCSV(raw string, flagName string) ([]int, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("%s requires comma-separated integer seconds (e.g. 30 or 10,30,60)", flagName)
	}
	parts := strings.Split(trimmed, ",")
	steps := make([]int, 0, len(parts))
	for _, part := range parts {
		token := strings.TrimSpace(part)
		if !isASCIIUnsignedDigits(token) {
			return nil, fmt.Errorf("%s contains invalid integer %q", flagName, token)
		}
		value, err := strconv.Atoi(token)
		if err != nil {
			return nil, fmt.Errorf("%s contains invalid integer %q", flagName, token)
		}
		steps = append(steps, value)
	}
	return corepolicy.ValidateBackoffSeconds(steps)
}

func isASCIIUnsignedDigits(text string) bool {
	if text == "" {
		return false
	}
	for index := 0; index < len(text); index++ {
		if text[index] < '0' || text[index] > '9' {
			return false
		}
	}
	return true
}

func serverConfigPatchRequiresRestart(patch map[string]any) bool {
	hotReload := hotReloadTopLevelKeys()
	for key := range patch {
		if !hotReload[key] {
			return true
		}
	}
	return false
}

type configDisplayFlags struct {
	showSecrets bool
	json        bool
	oneLine     bool
	filter      string
	qr          bool
	qrURL       string
}

func parseDisplayFlags(args []string) configDisplayFlags {
	flags := configDisplayFlags{}
	for index := 0; index < len(args); index++ {
		arg := args[index]
		switch {
		case arg == "--show-secrets":
			flags.showSecrets = true
		case arg == "--json":
			flags.json = true
		case arg == "--one-line":
			flags.oneLine = true
		case arg == "--qr":
			flags.qr = true
		case strings.HasPrefix(arg, "--qr-url="):
			flags.qrURL = strings.TrimPrefix(arg, "--qr-url=")
		case arg == "--qr-url":
			if index+1 < len(args) {
				index++
				flags.qrURL = strings.TrimSpace(args[index])
			}
		case !strings.HasPrefix(arg, "-"):
			flags.filter = arg
		}
	}
	return flags
}

func configToValues(config webuiserverconfigapi.ConfigView) map[string]any {
	encoded, _ := json.Marshal(config)
	var values map[string]any
	_ = json.Unmarshal(encoded, &values)
	if values == nil {
		values = map[string]any{}
	}
	return values
}

func normalizeConfigKey(key string) string {
	trimmed := strings.TrimSpace(key)
	if trimmed == "" {
		return ""
	}
	if strings.EqualFold(trimmed, "upstream_429_retry") {
		return "upstream429Retry"
	}
	parts := strings.Split(trimmed, "-")
	for index := 1; index < len(parts); index++ {
		if parts[index] == "" {
			continue
		}
		parts[index] = strings.ToUpper(parts[index][:1]) + parts[index][1:]
	}
	return strings.Join(parts, "")
}

func sortedKeys(values map[string]any) []string {
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	return keys
}

func formatConfigValue(value any) string {
	switch typed := value.(type) {
	case nil:
		return ""
	case string:
		return typed
	case bool:
		return strconv.FormatBool(typed)
	case float64:
		return strconv.FormatFloat(typed, 'f', -1, 64)
	default:
		encoded, _ := json.Marshal(typed)
		return string(encoded)
	}
}

// displayOnlyConfigFlags 只影响输出，不改变配置。
var displayOnlyConfigFlags = map[string]bool{
	"--show-secrets": true, "--json": true, "--one-line": true, "--verbose": true, "--qr": true,
}

// containsConfigMutationFlag 判断参数里是否带有设置/生成类 flag。
func containsConfigMutationFlag(args []string) bool {
	for _, arg := range args {
		if !strings.HasPrefix(arg, "-") {
			continue
		}
		if displayOnlyConfigFlags[arg] || arg == "--qr-url" || strings.HasPrefix(arg, "--qr-url=") {
			continue
		}
		return true
	}
	return false
}

// validateServerKeyPatch 在落盘前校验人工提供的 key，避免写进去却无法使用。
func validateServerKeyPatch(patch map[string]any) error {
	if raw, ok := patch["apiKey"]; ok {
		key, _ := raw.(string)
		if !validServerKeyValue(key) {
			return errors.New("--api-key 必须是 32–8192 个字符且不含空白或控制字符")
		}
	}
	if raw, ok := patch["managementKey"]; ok {
		key, _ := raw.(string)
		if !validServerKeyValue(key) {
			return errors.New("--management-key 必须是 32–8192 个字符且不含空白或控制字符")
		}
	}
	return nil
}

func validServerKeyValue(value string) bool {
	if !serverconfig.HasValidManagementKeyLength(value) {
		return false
	}
	for _, character := range value {
		if character <= ' ' || character == 0x7f {
			return false
		}
	}
	return true
}

func generateManagementKey() (string, error) {
	return secretkey.Generate("mk-")
}
