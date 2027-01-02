package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/sqliteaccount"
	"github.com/madou1217/ai_home/internal/host/aihcli"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const opencodeTestDefaultModel = "opencode/deepseek-v4.1-flash-free"

type opencodeAccountTestOptions struct {
	mode     string
	model    string
	parallel int
	timeout  time.Duration
	targets  []string
	help     bool
}

type opencodeTestResult struct {
	label    string
	account  string
	mode     string
	passed   bool
	duration time.Duration
	detail   string
}

type opencodeTestCase struct {
	label      string
	accountRef string
	mode       string
}

func runOpenCodeAccountTest(arguments []string) int {
	options, err := parseOpenCodeAccountTestArgs(arguments)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
		return 2
	}
	if options.help {
		printOpenCodeAccountTestUsage(os.Stdout)
		return 0
	}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Minute)
	defer cancel()
	home := bareLaunchHomeDir()
	if home == "" {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 无法解析 AIH home")
		return 1
	}
	accounts, labels, err := opencodeTestAccounts(ctx, home, options.targets)
	if err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", err)
		return 1
	}
	if len(accounts) == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 没有匹配的 opencode 账号")
		return 1
	}
	modes := opencodeTestModes(options.mode)
	if len(modes) == 0 {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 无效测试模式:", options.mode)
		return 2
	}
	defaults, ok, defaultsErr := aihcli.ReadLocalGatewayDefaults(ctx, home, resolveServerBaseURL())
	if defaultsErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 读取本机网关配置失败:", defaultsErr)
		return 1
	}
	if !ok && containsString(modes, "relay") {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 本机 AIH Server 未运行或未配置客户端 Key，无法测试 relay")
		return 1
	}
	binary, binaryErr := providercli.ResolveBinary("opencode", "opencode")
	var hostCredentials map[string]hostOpenCodeRecord
	if binaryErr == nil && containsString(modes, "cli") {
		hostCredentials = loadHostOpenCodeCredentials(ctx, binary)
	}
	accountLanes := loadOpenCodeAccountLanes(home)
	catalog, catalogErr := providers.NewCatalog(providers.BuiltinManifest())
	if catalogErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih:", catalogErr)
		return 1
	}
	store, storeErr := sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{AIHomeDir: home, Catalog: catalog})
	if storeErr != nil {
		_, _ = fmt.Fprintln(os.Stderr, "aih: 打开账号库失败:", storeErr)
		return 1
	}
	defer func() { _ = store.Close() }()

	cases := make([]opencodeTestCase, 0, len(accounts)*len(modes))
	for _, account := range accounts {
		label := labels[account.Ref().String()]
		for _, mode := range modes {
			cases = append(cases, opencodeTestCase{label: label, accountRef: account.Ref().String(), mode: mode})
		}
	}
	parallel := options.parallel
	if parallel <= 0 || parallel > len(cases) {
		parallel = len(cases)
	}
	_, _ = fmt.Fprintf(os.Stdout, "opencode 账号测试（model=%s, mode=%s, 账号=%d, 并行=%d）\n", options.model, options.mode, len(accounts), parallel)
	results := runOpenCodeTestCases(cases, parallel, func(testCase opencodeTestCase) opencodeTestResult {
		result := opencodeTestResult{label: testCase.label, account: testCase.accountRef, mode: testCase.mode}
		testCtx, testCancel := context.WithTimeout(ctx, options.timeout)
		defer testCancel()
		started := time.Now()
		switch testCase.mode {
		case "relay":
			result.passed, result.detail = testOpenCodeRelay(testCtx, defaults, testCase.accountRef, options.model)
		case "cli":
			if binaryErr != nil {
				result.detail = "opencode 官方 CLI 不存在: " + binaryErr.Error()
			} else {
				snapshot, snapshotErr := store.GetCredentialSnapshot(testCtx, mustAccountRef(testCase.accountRef))
				if snapshotErr != nil {
					result.detail = "读取账号凭据失败: " + snapshotErr.Error()
				} else {
					result.passed, result.detail = testOpenCodeCLI(testCtx, binary, snapshot.Credential(), hostCredentials, options.model, accountLanes[testCase.accountRef])
				}
			}
		}
		result.duration = time.Since(started)
		return result
	})
	allPassed := true
	sort.SliceStable(results, func(left, right int) bool {
		if results[left].label != results[right].label {
			return results[left].label < results[right].label
		}
		return results[left].mode < results[right].mode
	})
	for _, result := range results {
		status := "PASS"
		if !result.passed {
			status = "FAIL"
			allPassed = false
		}
		_, _ = fmt.Fprintf(os.Stdout, "[%s] %-42s %-5s %6.2fs  %s\n", status, result.label, result.mode, result.duration.Seconds(), result.detail)
	}
	if !allPassed {
		return 1
	}
	return 0
}

func runOpenCodeTestCases(cases []opencodeTestCase, parallel int, run func(opencodeTestCase) opencodeTestResult) []opencodeTestResult {
	results := make([]opencodeTestResult, len(cases))
	if parallel <= 0 {
		parallel = 1
	}
	semaphore := make(chan struct{}, parallel)
	var wait sync.WaitGroup
	for index, testCase := range cases {
		wait.Add(1)
		go func(index int, testCase opencodeTestCase) {
			defer wait.Done()
			semaphore <- struct{}{}
			defer func() { <-semaphore }()
			results[index] = run(testCase)
		}(index, testCase)
	}
	wait.Wait()
	return results
}

func parseOpenCodeAccountTestArgs(arguments []string) (opencodeAccountTestOptions, error) {
	options := opencodeAccountTestOptions{mode: "both", model: opencodeTestDefaultModel, timeout: 90 * time.Second}
	for index := 0; index < len(arguments); index++ {
		argument := arguments[index]
		switch {
		case argument == "--help" || argument == "-h":
			options.help = true
		case argument == "--mode":
			if index+1 >= len(arguments) {
				return options, fmt.Errorf("--mode 缺少值")
			}
			index++
			options.mode = strings.ToLower(strings.TrimSpace(arguments[index]))
		case strings.HasPrefix(argument, "--mode="):
			options.mode = strings.ToLower(strings.TrimSpace(strings.TrimPrefix(argument, "--mode=")))
		case argument == "--model":
			if index+1 >= len(arguments) {
				return options, fmt.Errorf("--model 缺少值")
			}
			index++
			options.model = strings.TrimSpace(arguments[index])
		case strings.HasPrefix(argument, "--model="):
			options.model = strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
		case argument == "--parallel":
			if index+1 >= len(arguments) {
				return options, fmt.Errorf("--parallel 缺少值")
			}
			index++
			value, err := strconv.Atoi(arguments[index])
			if err != nil || value <= 0 {
				return options, fmt.Errorf("--parallel 必须是正整数")
			}
			options.parallel = value
		case strings.HasPrefix(argument, "--parallel="):
			value, err := strconv.Atoi(strings.TrimPrefix(argument, "--parallel="))
			if err != nil || value <= 0 {
				return options, fmt.Errorf("--parallel 必须是正整数")
			}
			options.parallel = value
		case argument == "--timeout":
			if index+1 >= len(arguments) {
				return options, fmt.Errorf("--timeout 缺少值")
			}
			index++
			value, err := time.ParseDuration(arguments[index])
			if err != nil || value <= 0 {
				return options, fmt.Errorf("--timeout 无效")
			}
			options.timeout = value
		case strings.HasPrefix(argument, "--timeout="):
			value, err := time.ParseDuration(strings.TrimPrefix(argument, "--timeout="))
			if err != nil || value <= 0 {
				return options, fmt.Errorf("--timeout 无效")
			}
			options.timeout = value
		case strings.HasPrefix(argument, "--"):
			return options, fmt.Errorf("未知参数: %s", argument)
		default:
			options.targets = append(options.targets, argument)
		}
	}
	return options, nil
}

func printOpenCodeAccountTestUsage(output io.Writer) {
	_, _ = fmt.Fprintln(output, "用法:")
	_, _ = fmt.Fprintln(output, "  aih opencode test [--mode relay|cli|both] [--model <model>] [--parallel N] [--timeout 90s] [账号...]")
	_, _ = fmt.Fprintln(output)
	_, _ = fmt.Fprintln(output, "对 opencode 账号做真实推理测试：relay 走本机 AIH 网关并钉选账号，cli 用隔离的临时 XDG 目录启动官方 opencode CLI。")
	_, _ = fmt.Fprintln(output, "未指定账号时测试全部 opencode 账号；多个账号与模式并发执行。")
}

func opencodeTestModes(mode string) []string {
	switch strings.ToLower(strings.TrimSpace(mode)) {
	case "both":
		return []string{"relay", "cli"}
	case "relay":
		return []string{"relay"}
	case "cli":
		return []string{"cli"}
	default:
		return nil
	}
}

func containsString(values []string, target string) bool {
	for _, value := range values {
		if value == target {
			return true
		}
	}
	return false
}

func opencodeTestAccounts(ctx context.Context, home string, targets []string) ([]accountcore.Account, map[string]string, error) {
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		return nil, nil, err
	}
	store, err := sqliteaccount.Open(ctx, sqliteaccount.OpenOptions{AIHomeDir: home, Catalog: catalog})
	if err != nil {
		return nil, nil, err
	}
	defer func() { _ = store.Close() }()
	all, err := store.ListStatusAccounts(ctx)
	if err != nil {
		return nil, nil, err
	}
	wanted := make(map[string]bool)
	for _, target := range targets {
		trimmed := strings.TrimSpace(target)
		if trimmed != "" {
			wanted[trimmed] = true
		}
	}
	accounts := make([]accountcore.Account, 0)
	labels := make(map[string]string)
	for _, account := range all {
		if account.ProviderID() != "opencode" || !account.Enabled() {
			continue
		}
		ref := account.Ref().String()
		id := strconv.FormatInt(account.CLIAccountID().Int64(), 10)
		if len(wanted) > 0 && !wanted[ref] && !wanted[id] && !wanted["opencode:"+id] && !wanted["opencode:"+ref] {
			continue
		}
		accounts = append(accounts, account)
		label := "#" + id
		if snapshot, snapErr := store.GetCredentialSnapshot(ctx, account.Ref()); snapErr == nil {
			if email := opencodeCredentialEmail(snapshot.Credential()); email != "" {
				label += " " + email
			}
		}
		labels[ref] = label
	}
	sort.Slice(accounts, func(left, right int) bool {
		return accounts[left].CLIAccountID().Int64() < accounts[right].CLIAccountID().Int64()
	})
	return accounts, labels, nil
}

type hostOpenCodeRecord struct {
	value    map[string]json.RawMessage
	expires  int64
	recordID string
	label    string
}

func loadHostOpenCodeCredentials(ctx context.Context, binary string) map[string]hostOpenCodeRecord {
	result := map[string]hostOpenCodeRecord{}
	command := exec.CommandContext(ctx, binary, "--standalone", "auth", "export", "opencode")
	command.Env = sanitizedHostEnv()
	output, err := command.Output()
	if err != nil {
		return result
	}
	var rows []struct {
		ID            string                     `json:"id"`
		IntegrationID string                     `json:"integrationID"`
		Label         string                     `json:"label"`
		Active        bool                       `json:"active"`
		Value         map[string]json.RawMessage `json:"value"`
	}
	if json.Unmarshal(output, &rows) != nil {
		return result
	}
	for _, row := range rows {
		if !strings.EqualFold(strings.TrimSpace(row.IntegrationID), "opencode") || row.Value == nil {
			continue
		}
		var accountID string
		var expires int64
		if metadata := row.Value["metadata"]; len(metadata) > 0 {
			var meta struct {
				AccountID string `json:"accountID"`
			}
			if json.Unmarshal(metadata, &meta) == nil {
				accountID = strings.TrimSpace(meta.AccountID)
			}
		}
		_ = json.Unmarshal(row.Value["expires"], &expires)
		if accountID == "" {
			continue
		}
		if existing, found := result[accountID]; found && existing.expires >= expires {
			continue
		}
		result[accountID] = hostOpenCodeRecord{value: row.Value, expires: expires, recordID: row.ID, label: row.Label}
	}
	return result
}

func sanitizedHostEnv() []string {
	base := os.Environ()
	kept := make([]string, 0, len(base))
	for _, entry := range base {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		switch name {
		case "HOME", "PATH", "TMPDIR", "SHELL", "LANG", "LC_ALL", "USER", "LOGNAME":
			kept = append(kept, entry)
		}
	}
	return kept
}

func opencodeCredentialEmail(credential accountapp.Credential) string {
	record, _, _, ok := opencodeCredentialRecord(credential)
	if !ok {
		return ""
	}
	var metadata struct {
		Email string `json:"email"`
	}
	if raw := record["metadata"]; len(raw) > 0 {
		_ = json.Unmarshal(raw, &metadata)
	}
	return strings.TrimSpace(metadata.Email)
}

func opencodeCredentialRecord(credential accountapp.Credential) (map[string]json.RawMessage, string, int64, bool) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != "opencode" {
		return nil, "", 0, false
	}
	var document struct {
		Auth map[string]json.RawMessage `json:"auth"`
	}
	if json.Unmarshal(native.Payload(), &document) != nil || document.Auth == nil {
		return nil, "", 0, false
	}
	raw, ok := document.Auth["opencode"]
	if !ok {
		return nil, "", 0, false
	}
	record := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &record) != nil {
		return nil, "", 0, false
	}
	var typ, access string
	var expires int64
	_ = json.Unmarshal(record["type"], &typ)
	_ = json.Unmarshal(record["access"], &access)
	_ = json.Unmarshal(record["expires"], &expires)
	if !strings.EqualFold(strings.TrimSpace(typ), "oauth") || strings.TrimSpace(access) == "" {
		return nil, "", 0, false
	}
	accountID := ""
	if metadata := record["metadata"]; len(metadata) > 0 {
		var meta struct {
			AccountID string `json:"accountID"`
		}
		if json.Unmarshal(metadata, &meta) == nil {
			accountID = strings.TrimSpace(meta.AccountID)
		}
	}
	return record, accountID, expires, true
}

func mustAccountRef(value string) accountcore.AccountRef {
	ref, _ := accountcore.ParseAccountRef(strings.TrimSpace(value))
	return ref
}

func testOpenCodeRelay(ctx context.Context, defaults aihcli.LocalGatewayDefaults, accountRef, model string) (bool, string) {
	payload := map[string]any{
		"model":  model,
		"stream": false,
		"messages": []map[string]any{
			{"role": "user", "content": "Reply with exactly: OPENCODE_OK"},
		},
		"max_tokens": 256,
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return false, err.Error()
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(defaults.BaseURL, "/")+"/v1/chat/completions", bytes.NewReader(encoded))
	if err != nil {
		return false, err.Error()
	}
	request.Header.Set("Authorization", "Bearer "+defaults.ClientKey)
	request.Header.Set("Content-Type", "application/json")
	request.Header.Set("X-Account-Ref", accountRef)
	client := &http.Client{Timeout: 120 * time.Second}
	response, err := client.Do(request)
	if err != nil {
		return false, "请求失败: " + err.Error()
	}
	defer func() { _ = response.Body.Close() }()
	body, _ := io.ReadAll(io.LimitReader(response.Body, 1<<20))
	if response.StatusCode < 200 || response.StatusCode >= 300 {
		return false, fmt.Sprintf("HTTP %d %s", response.StatusCode, compactErrorBody(body))
	}
	var decoded struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	content := ""
	if json.Unmarshal(body, &decoded) == nil && len(decoded.Choices) > 0 {
		content = strings.TrimSpace(decoded.Choices[0].Message.Content)
	}
	served := response.Header.Get("x-aih-server-account-ref")
	if strings.Contains(content, "OPENCODE_OK") {
		return true, "served=" + served
	}
	return false, fmt.Sprintf("响应缺少 OPENCODE_OK（served=%s content=%q）", served, content)
}

func compactErrorBody(body []byte) string {
	var failure struct {
		Type  string `json:"type"`
		Error struct {
			Type    string `json:"type"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if json.Unmarshal(body, &failure) == nil {
		if failure.Error.Type != "" {
			return failure.Error.Type + ": " + failure.Error.Message
		}
		if failure.Type != "" {
			return failure.Type
		}
	}
	text := strings.TrimSpace(string(body))
	if len(text) > 200 {
		text = text[:200]
	}
	return text
}

func testOpenCodeCLI(ctx context.Context, binary string, credential accountapp.Credential, hostCredentials map[string]hostOpenCodeRecord, model, proxyURL string) (bool, string) {
	record, accountID, expires, ok := opencodeCredentialRecord(credential)
	if !ok {
		return false, "非 OAuth 凭据，跳过 CLI 测试"
	}
	recordID := "cred_aih_" + accountID
	label := ""
	if host, found := hostCredentials[accountID]; found && (host.expires >= expires || expires == 0) {
		record = host.value
		if host.recordID != "" {
			recordID = host.recordID
		}
		label = host.label
	}
	root, err := os.MkdirTemp("", "aih-opencode-test-")
	if err != nil {
		return false, err.Error()
	}
	defer func() { _ = os.RemoveAll(root) }()
	for _, dir := range []string{
		filepath.Join(root, "data", "opencode"),
		filepath.Join(root, "state"),
		filepath.Join(root, "config", "opencode"),
	} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return false, err.Error()
		}
	}
	configDocument := map[string]any{"plugin": []any{}}
	configBytes, _ := json.Marshal(configDocument)
	if err := os.WriteFile(filepath.Join(root, "config", "opencode", "opencode.json"), configBytes, 0o600); err != nil {
		return false, err.Error()
	}
	row := []map[string]any{{
		"id":            recordID,
		"integrationID": "opencode",
		"label":         label,
		"active":        true,
		"value":         record,
	}}
	credentialBytes, err := json.Marshal(row)
	if err != nil {
		return false, err.Error()
	}
	credentialFile := filepath.Join(root, "credential.json")
	if err := os.WriteFile(credentialFile, credentialBytes, 0o600); err != nil {
		return false, err.Error()
	}
	environment := isolatedOpenCodeEnv(root, proxyURL)
	importCommand := exec.CommandContext(ctx, binary, "--standalone", "auth", "import", credentialFile)
	importCommand.Env = environment
	if output, err := importCommand.CombinedOutput(); err != nil {
		return false, "auth import 失败: " + compactProcessOutput(output, err)
	}
	runCommand := exec.CommandContext(ctx, binary, "run", "--standalone", "--model", model, "Reply with exactly: OPENCODE_OK")
	runCommand.Env = environment
	runCommand.Dir = root
	var stdout, stderr bytes.Buffer
	runCommand.Stdout = &stdout
	runCommand.Stderr = &stderr
	if err := runCommand.Run(); err != nil {
		return false, "opencode run 失败: " + compactProcessOutput(append(stdout.Bytes(), stderr.Bytes()...), err)
	}
	combined := stdout.String() + stderr.String()
	if strings.Contains(combined, "OPENCODE_OK") {
		return true, "cli 返回 OPENCODE_OK"
	}
	return false, "CLI 输出缺少 OPENCODE_OK: " + compactText(combined)
}

func isolatedOpenCodeEnv(root, proxyURL string) []string {
	base := os.Environ()
	kept := make([]string, 0, len(base)+6)
	for _, entry := range base {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		if strings.HasPrefix(name, "AIH_") || strings.HasPrefix(name, "OPENCODE_") ||
			name == "HOME" || name == "XDG_DATA_HOME" || name == "XDG_STATE_HOME" || name == "XDG_CONFIG_HOME" {
			continue
		}
		kept = append(kept, entry)
	}
	kept = append(kept,
		"HOME="+root,
		"XDG_DATA_HOME="+filepath.Join(root, "data"),
		"XDG_STATE_HOME="+filepath.Join(root, "state"),
		"XDG_CONFIG_HOME="+filepath.Join(root, "config"),
		"TERM=xterm-256color",
	)
	if proxyURL = strings.TrimSpace(proxyURL); proxyURL != "" {
		kept = append(kept,
			"HTTP_PROXY="+proxyURL,
			"HTTPS_PROXY="+proxyURL,
			"ALL_PROXY="+proxyURL,
			"http_proxy="+proxyURL,
			"https_proxy="+proxyURL,
			"all_proxy="+proxyURL,
		)
	}
	return kept
}

// loadOpenCodeAccountLanes 读取出口池运行态里账号绑定的本地车道代理，
// 让隔离 CLI 测试与真实 aih opencode 启动走同一条账号出口。
func loadOpenCodeAccountLanes(home string) map[string]string {
	if strings.TrimSpace(home) == "" {
		return nil
	}
	raw, err := os.ReadFile(filepath.Join(home, "run", "egress-pool", "state.json"))
	if err != nil {
		return nil
	}
	var state struct {
		Lanes map[string]string `json:"lanes"`
	}
	if json.Unmarshal(raw, &state) != nil {
		return nil
	}
	return state.Lanes
}

func compactProcessOutput(output []byte, err error) string {
	text := compactText(string(output))
	if strings.TrimSpace(text) == "" {
		return err.Error()
	}
	return err.Error() + ": " + text
}

func compactText(text string) string {
	text = strings.Join(strings.Fields(text), " ")
	if len(text) > 300 {
		text = text[:300]
	}
	return text
}
