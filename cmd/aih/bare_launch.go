package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/serverconfig"
	"github.com/madou1217/ai_home/internal/adapters/appstate"
	"github.com/madou1217/ai_home/internal/host/aihcli"
	"github.com/madou1217/ai_home/internal/runtime/freelimit"
	"github.com/madou1217/ai_home/internal/runtime/launchselection"
	"github.com/madou1217/ai_home/internal/runtime/projectedhome"
)

// errBareLaunchPreviewed 表示裸启动预演已打印，命令应以 0 退出且不启动会话。
var errBareLaunchPreviewed = errors.New("bare launch previewed")

// resolveBareLaunchArgs 把 "aih <provider>" 解析成 "aih <provider> <账号编号>"。
//
// 所有 Provider 的裸启动都走账号模式，不再静默进入网关账号池；网关模式必须
// 显式使用 `aih <provider> pool` 或 `relay`。选号口径借用 relay 调度：
// 健康优先 → 余量优先 → 最少最近使用（状态落在 run/launch-selection.json 并加锁，
// 保证并发启动不会命中同一个账号）。
func resolveBareLaunchArgs(args []string) ([]string, bool, error) {
	if len(args) == 0 || !launchProviders[args[0]] {
		return nil, false, nil
	}
	provider := args[0]
	rest := args[1:]
	if !bareLaunchNeedsSelection(rest) {
		return nil, false, nil
	}
	model := launchModelFromArgs(rest)
	if previewBareLaunchRequested(rest) {
		return nil, true, runBareLaunchPreview(provider, model)
	}
	candidate, found, err := pickHealthyAccount(provider, model)
	if err != nil {
		if errors.Is(err, launchselection.ErrNoHealthyAccount) {
			_, _ = fmt.Fprintf(os.Stderr, "[aih] %s 没有健康账号：全部候选都在账号/模型 429、额度耗尽、不可调度或凭据无法用于 CLI 启动状态，未启动会话\n", provider)
			return nil, true, err
		}
		return nil, false, nil
	}
	if !found {
		return nil, false, nil
	}
	remaining := "未知"
	if candidate.RemainingPct != nil {
		remaining = fmt.Sprintf("%.1f%%", *candidate.RemainingPct)
	}
	chosenProvider := strings.TrimSpace(candidate.Provider)
	if chosenProvider == "" {
		chosenProvider = provider
	}
	if model != "" {
		_, _ = fmt.Fprintf(os.Stderr, "[aih] 未指定账号，按健康度选用 %s #%s（剩余 %s，模型 %s）\n", chosenProvider, candidate.DisplayID, remaining, model)
	} else {
		_, _ = fmt.Fprintf(os.Stderr, "[aih] 未指定账号，按健康度选用 %s #%s（剩余 %s）\n", chosenProvider, candidate.DisplayID, remaining)
	}
	return append([]string{chosenProvider, candidate.DisplayID}, rest...), true, nil
}

// bareLaunchNeedsSelection 判断无账号启动是否应走健康选号。
// 管理动作、桌面端、显式账号和统一 resume/fork 动词都保持原语义。
func bareLaunchNeedsSelection(rest []string) bool {
	if len(rest) == 0 {
		return true
	}
	first := strings.ToLower(strings.TrimSpace(rest[0]))
	if first == "" || isNumericAccountToken(first) || strings.HasPrefix(first, "acct_") {
		return false
	}
	if strings.HasPrefix(first, "acc_") {
		return false
	}
	switch first {
	case "pool", "relay", "resume", "fork", "ls", "list", "usage", "stats", "--usage",
		"sessions", "ss", "login", "detect", "home", "version", "install", "update",
		"auto-switch", "set-default", "unset-default", "history-scope", "delete", "deleteall", "delete-all",
		"export", "import", "default", "effort", "policy", "model", "gateway-auth", "takeover",
		"mobile", "set-mobile", "unset-mobile", "session",
		"terminal-icon", "terminal-icons", "models", "help", "--help", "-h",
		"--version", "-v", "--desktop", "--restart-client", "--force-quit-client", "--fresh", "--new":
		return false
	}
	for _, argument := range rest {
		text := strings.ToLower(strings.TrimSpace(argument))
		if text == "--" {
			// `--` 之后是原生参数逃生门，后续 token 不再参与 aih 动作判定。
			break
		}
		switch text {
		case "--desktop", "--restart-client", "--force-quit-client", "--help", "-h", "--version", "-v":
			return false
		}
	}
	return true
}

// previewBareLaunchRequested 判断是否只预演自动选号：--dry-run / --preview 均不启动会话。
func previewBareLaunchRequested(arguments []string) bool {
	for _, argument := range arguments {
		switch strings.ToLower(strings.TrimSpace(argument)) {
		case "--dry-run", "--preview", "--preview-selection":
			return true
		}
	}
	return false
}

func runBareLaunchPreview(provider, model string) error {
	ranked, err := rankLaunchAccounts(provider, model)
	if err != nil {
		return err
	}
	writeBareLaunchPreview(os.Stdout, provider, model, ranked)
	return errBareLaunchPreviewed
}

func rankLaunchAccounts(provider, model string) ([]launchselection.RankedCandidate, error) {
	if strings.TrimSpace(provider) == "" {
		return nil, errors.New("自动选号预演缺少 provider")
	}
	aiHomeDir := bareLaunchHomeDir()
	key := resolveManagementKey(aiHomeDir)
	if aiHomeDir == "" || key == "" {
		return nil, errors.New("自动选号预演需要本机 Server 配置与管理密钥（AIH_SERVER_MANAGEMENT_KEY）")
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	eligibility, closeEligibility := launchCredentialEligibility()
	defer closeEligibility()
	return launchselection.Rank(ctx, launchselection.Options{
		AIHomeDir:     aiHomeDir,
		BaseURL:       resolveServerBaseURL(),
		ManagementKey: key,
		Provider:      provider,
		Providers:     launchselection.ProviderPool(provider),
		Model:         model,
		Eligibility:   eligibility,
	})
}

func launchCandidateLabel(candidate launchselection.Candidate) string {
	name := strings.TrimSpace(candidate.DisplayName)
	if name == "" {
		name = strings.TrimSpace(candidate.Email)
	}
	label := "#" + strings.TrimSpace(candidate.DisplayID)
	if provider := strings.TrimSpace(candidate.Provider); provider != "" {
		label = provider + " " + label
	}
	if name != "" {
		label += " " + name
	}
	return label
}

func writeBareLaunchPreview(out io.Writer, provider, model string, ranked []launchselection.RankedCandidate) {
	pool := launchselection.ProviderPool(provider)
	poolLabel := strings.Join(pool, ", ")
	if poolLabel == "" {
		poolLabel = provider
	}
	_, _ = fmt.Fprintf(out, "\n[aih] %s 自动选号预演（账号池: %s；不启动会话，不写入选择记录）\n", provider, poolLabel)
	if model != "" {
		_, _ = fmt.Fprintf(out, "模型: %s（该模型 429/受限的账号概率为 0）\n", model)
	} else {
		_, _ = fmt.Fprintln(out, "模型: 未指定（模型级 429 仅降级）")
	}
	if len(ranked) == 0 {
		_, _ = fmt.Fprintln(out, "没有候选账号。")
		return
	}
	_, _ = fmt.Fprintln(out, "  概率     账号                               剩余       状态 / 降级原因")
	selected := -1
	for index, item := range ranked {
		marker := " "
		if item.Selected {
			marker = "*"
			selected = index
		}
		remaining := "未知"
		if item.Candidate.RemainingPct != nil {
			remaining = fmt.Sprintf("%.1f%%", *item.Candidate.RemainingPct)
		}
		reasons := strings.Join(item.Reasons, "；")
		_, _ = fmt.Fprintf(
			out,
			"%s %5.1f%%  %-34s %-9s  %s\n",
			marker,
			item.Probability*100,
			launchCandidateLabel(item.Candidate),
			remaining,
			reasons,
		)
	}
	if selected >= 0 {
		chosen := ranked[selected]
		remaining := "未知"
		if chosen.Candidate.RemainingPct != nil {
			remaining = fmt.Sprintf("%.1f%%", *chosen.Candidate.RemainingPct)
		}
		_, _ = fmt.Fprintf(out, "[aih] 会选择: %s（剩余 %s）\n", launchCandidateLabel(chosen.Candidate), remaining)
	} else {
		_, _ = fmt.Fprintln(out, "[aih] 当前没有可自动选择的账号：全部候选概率为 0。")
	}
}

// launchModelFromArgs 取出显式 --model（支持 --model value / --model=value），
// 供账号-模型 429 过滤；没有显式模型时由 launchselection 保守避开任意模型冷却。
func launchModelFromArgs(arguments []string) string {
	for index := 0; index < len(arguments); index++ {
		argument := strings.TrimSpace(arguments[index])
		if argument == "--model" && index+1 < len(arguments) {
			return strings.TrimSpace(arguments[index+1])
		}
		if strings.HasPrefix(argument, "--model=") {
			return strings.TrimSpace(strings.TrimPrefix(argument, "--model="))
		}
	}
	return ""
}

// ensureManagementKeyEnv 与旧入口的动作命令保持同一套密钥注入：
// 显式环境变量优先；否则从 config:server 读取并放入当前进程环境。
func ensureManagementKeyEnv() {
	if strings.TrimSpace(os.Getenv("AIH_SERVER_MANAGEMENT_KEY")) != "" {
		return
	}
	home := bareLaunchHomeDir()
	if home == "" {
		return
	}
	if key := resolveManagementKey(home); key != "" {
		_ = os.Setenv("AIH_SERVER_MANAGEMENT_KEY", key)
	}
}

// pickHealthyAccount 是裸启动与 resume 共用的选号口径：健康优先、余量最高、
// 其次最久未用。挑不到（无 server/无密钥/无可用候选）时返回 false，调用方
// 各自保留原有兜底，不因选号失败阻断启动。
func pickHealthyAccount(provider, model string) (launchselection.Candidate, bool, error) {
	return pickHealthyAccountInPool(provider, model, launchselection.ProviderPool(provider))
}

func pickHealthyAccountInPool(provider, model string, pool []string) (launchselection.Candidate, bool, error) {
	if strings.TrimSpace(provider) == "" {
		return launchselection.Candidate{}, false, nil
	}
	aiHomeDir := bareLaunchHomeDir()
	key := resolveManagementKey(aiHomeDir)
	if aiHomeDir == "" || key == "" {
		return launchselection.Candidate{}, false, nil
	}
	ctx, cancel := context.WithTimeout(context.Background(), 6*time.Second)
	defer cancel()
	eligibility, closeEligibility := launchCredentialEligibility()
	defer closeEligibility()
	candidate, found, err := launchselection.Pick(ctx, launchselection.Options{
		AIHomeDir:     aiHomeDir,
		BaseURL:       resolveServerBaseURL(),
		ManagementKey: key,
		Provider:      provider,
		Providers:     pool,
		Model:         model,
		Eligibility:   eligibility,
	})
	if err != nil {
		return launchselection.Candidate{}, false, err
	}
	if !found {
		return launchselection.Candidate{}, false, nil
	}
	return candidate, true, nil
}

// launchCredentialEligibility 返回裸启动选号的"凭据可启动"判定。
//
// 健康选号只看到服务端路由事实（启停、额度、429），看不到凭据形状：历史残留账号
// （例如 native_auth_json 里只嵌了别的上游条目）会健康胜出，然后在规划阶段以
// 「凭据类型不受支持」失败。这里用启动策略本身做一次只读预判，让选号提前排除它们。
// 账号库打不开时退回 nil 判定（fail open），保持原有选号语义。
func launchCredentialEligibility() (launchselection.Eligibility, func()) {
	aiHomeDir := bareLaunchHomeDir()
	if aiHomeDir == "" {
		return nil, func() {}
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	checker, err := aihcli.NewLaunchCredentialChecker(ctx, aiHomeDir)
	if err != nil {
		return nil, func() {}
	}
	return func(candidate launchselection.Candidate) (bool, string) {
		home := bareLaunchHomeDir()
		// OpenCode free-limit 按会话亲和键（session id）计算，账号仍可用于新会话；
		// 不能把旧会话的 free-limit 当成账号级不可用，否则会错误跳过健康账号。
		if !strings.EqualFold(strings.TrimSpace(candidate.Provider), "opencode") {
			if until, _, limited := freelimit.Lookup(home, candidate.Provider, candidate.AccountRef, time.Now()); limited {
				return false, fmt.Sprintf("免费额度已用尽（约 %s 恢复）", until.Format("15:04"))
			}
		}
		probeCtx, probeCancel := context.WithTimeout(context.Background(), 2*time.Second)
		defer probeCancel()
		if !checker.Supports(probeCtx, candidate.Provider, candidate.AccountRef) {
			return false, "凭据类型无法用于该 CLI 启动（概率 0）"
		}
		return true, ""
	}, func() { _ = checker.Close() }
}

// pickHealthyAccountDisplayID 返回单个 Provider 口径下最该用的账号别名。
// resume 的账号列表按请求的 Provider 过滤，因此这里不能跨站返回别站编号。
func pickHealthyAccountDisplayID(provider string) (string, bool) {
	candidate, found, err := pickHealthyAccountInPool(provider, "", []string{strings.TrimSpace(provider)})
	if err != nil || !found {
		return "", false
	}
	return candidate.DisplayID, true
}

// bareLaunchHomeDir 与 CLI 其它部分保持同一口径：AIH_HOME_DIR 优先，否则从投影 HOME 或宿主 HOME 推导。
func bareLaunchHomeDir() string {
	dir, err := projectedhome.ResolveAIHome(os.LookupEnv, os.UserHomeDir)
	if err != nil {
		return ""
	}
	return dir
}

// resolveServerBaseURL 与服务端默认监听保持一致，可用环境变量覆盖。
func resolveServerBaseURL() string {
	if value := strings.TrimSpace(os.Getenv("AIH_SERVER_BASE_URL")); value != "" {
		return value
	}
	return serverconfig.BaseURL(serverconfig.DefaultHost, serverconfig.DefaultPort, "")
}

// resolveManagementKey 先看环境变量，再读 aih.db 的 config:server（与 Node 入口同源）。
func resolveManagementKey(aiHomeDir string) string {
	if value := strings.TrimSpace(os.Getenv("AIH_SERVER_MANAGEMENT_KEY")); value != "" {
		return value
	}
	if aiHomeDir == "" {
		return ""
	}
	databasePath, err := appstate.DatabasePath(aiHomeDir)
	if err != nil {
		return ""
	}
	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()
	raw, found, err := appstate.ReadKV(ctx, databasePath, appstate.KeyServerConfig)
	if err != nil || !found {
		return ""
	}
	var config struct {
		ManagementKey string `json:"managementKey"`
	}
	if json.Unmarshal([]byte(raw), &config) != nil {
		return ""
	}
	return strings.TrimSpace(config.ManagementKey)
}
