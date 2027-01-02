// Package modelcatalog 通过官方 doubao-cli (`doubao model list --json`) 为豆包账号发现实时模型目录。
//
// 隔离与多账号纪律：
//   - 复用 doubaostorage.Materializer 把账号的隔离钥匙串快照、doubao-cli-pc-login 会话
//     与 Library/.iphonems 指纹幂等物化到账号投影目录（首次会下载官方资源，后续复用投影
//     目录约 1 秒内完成）；
//   - 通过进程内互斥锁串行化调用，避免多账号并发刷新时争用官方 CLI 的本地共享服务套接字；
//   - 同时把上游声明的中文/英文模型展示名与推理强度阶梯登记到 ModelFactsRegistrar。
package modelcatalog

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/application/modelmetadata"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/inference"
	doubaoprofileprobe "github.com/madou1217/ai_home/internal/adapters/doubao/profileprobe"
	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

// ProviderID 是本模型目录源服务的规范 Provider ID。
const ProviderID = doubaostorage.ProviderID

const defaultProbeTimeout = 45 * time.Second

var (
	// ErrInvalidRequest 表示上下文或凭据参数缺失。
	ErrInvalidRequest = errors.New("豆包模型目录请求无效")
	// ErrUnsupportedCredential 表示凭据不属于豆包原生账号。
	ErrUnsupportedCredential = errors.New("豆包模型目录凭据类型不受支持")
	// ErrBinaryUnavailable 表示本机未安装官方 doubao-cli。
	ErrBinaryUnavailable = errors.New("未找到官方 doubao CLI，无法刷新豆包模型目录")
	// ErrDiscoveryFailed 表示官方 doubao model list 执行失败或输出无法解析。
	ErrDiscoveryFailed = errors.New("刷新豆包模型目录失败")
)

// cliServiceMu 串行化本进程内对官方 doubao-cli 的目录探测调用，
// 防止多账号同时争用官方 CLI 的本地共享服务套接字（/tmp/dcli-<uid>）。
var cliServiceMu sync.Mutex

// CommandRunner 抽象官方 CLI 执行（便于测试替换，遵循 DIP）。
type CommandRunner interface {
	Run(ctx context.Context, binaryPath string, args []string, env []string) (stdout, stderr string, err error)
}

type execCommandRunner struct{}

func (execCommandRunner) Run(ctx context.Context, binaryPath string, args []string, env []string) (string, string, error) {
	cmd := exec.CommandContext(ctx, binaryPath, args...)
	cmd.Env = env
	var outBuf, errBuf bytes.Buffer
	cmd.Stdout = &outBuf
	cmd.Stderr = &errBuf
	err := cmd.Run()
	return outBuf.String(), errBuf.String(), err
}

// ProfileUpdater 抽象豆包真实账号名持久化端口（DIP），由 sqliteaccount.Store 实现。
type ProfileUpdater interface {
	UpdateDoubaoDisplayName(ctx context.Context, accountRef accountcore.AccountRef, displayName string) (bool, error)
}

// Source 是豆包账号的模型目录发现适配器。
type Source struct {
	aiHomeDir      string
	hostHomeDir    string
	runner         CommandRunner
	materializer   doubaostorage.Materializer
	facts          modelmetadata.ModelFactsRegistrar
	profileUpdater ProfileUpdater
}

var _ accountapp.ProviderModelDiscoverer = (*Source)(nil)

// New 创建豆包模型目录发现源；aiHomeDir 可为空（测试或无持久化目录场景自动退回一次性临时目录）。
func New(aiHomeDir string) *Source {
	return &Source{
		aiHomeDir:   strings.TrimSpace(aiHomeDir),
		hostHomeDir: mackeychain.RealOSHomeDir(),
		runner:      execCommandRunner{},
	}
}

// ProviderID 返回 doubao。
func (*Source) ProviderID() string { return ProviderID }

// WithModelFacts 注入运行时能力注册表，用于同步模型展示名与推理强度阶梯。
func (source *Source) WithModelFacts(registrar modelmetadata.ModelFactsRegistrar) *Source {
	if source != nil {
		source.facts = registrar
	}
	return source
}

// WithProfileUpdater 注入真实账号名回写端口，在刷新模型目录时顺带补全尚为占位名的豆包账号展示名。
func (source *Source) WithProfileUpdater(updater ProfileUpdater) *Source {
	if source != nil {
		source.profileUpdater = updater
	}
	return source
}

// DiscoverModels 通过隔离投影运行 `doubao model list --json` 并返回账号当前可用模型清单。
func (source *Source) DiscoverModels(
	ctx context.Context,
	credential accountapp.Credential,
) ([]string, error) {
	if source == nil || ctx == nil || credential == nil {
		return nil, ErrInvalidRequest
	}
	if credential.ProviderID() != ProviderID {
		return nil, ErrUnsupportedCredential
	}
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != ProviderID {
		return nil, ErrUnsupportedCredential
	}
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	payload, _ := doubaostorage.ParseSessionPayload(native.Payload())
	rootDir, cleanup, err := source.resolveWorkDir(ctx, payload)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDiscoveryFailed, err)
	}
	if cleanup != nil {
		defer cleanup()
	}

	// 桌面端独立账号位（尚未执行 doubao-cli 扫码登录）如果没有本地 CLI 登录态，
	// 直接返回空清单而不报错，避免模型页与账号页出现误导性红字告警。
	if strings.EqualFold(strings.TrimSpace(payload.Mode), "desktop-profile") &&
		!hasDoubaoCLISessionEvidence(payload, rootDir) {
		return []string{}, nil
	}

	if err := source.materializeProfile(ctx, native, rootDir); err != nil {
		return nil, fmt.Errorf("%w: 准备豆包隔离目录失败: %v", ErrDiscoveryFailed, err)
	}

	binaryPath, err := providercli.ResolveBinary(ProviderID, "doubao")
	if err != nil || strings.TrimSpace(binaryPath) == "" {
		return nil, ErrBinaryUnavailable
	}

	probeCtx, cancel := withBoundedTimeout(ctx, defaultProbeTimeout)
	defer cancel()

	runner := source.runner
	if runner == nil {
		runner = execCommandRunner{}
	}

	cliServiceMu.Lock()
	stdout, stderr, runErr := runner.Run(probeCtx, binaryPath, []string{"model", "list", "--json"}, isolatedDoubaoEnv(rootDir))
	cliServiceMu.Unlock()

	entries, parseErr := parseModelListJSON(stdout)
	if parseErr != nil {
		detail := strings.TrimSpace(firstNonEmptyText(stderr, stdout))
		if len(detail) > 200 {
			detail = detail[:200]
		}
		if runErr != nil && detail != "" {
			return nil, fmt.Errorf("%w: %s", ErrDiscoveryFailed, detail)
		}
		if runErr != nil {
			return nil, fmt.Errorf("%w: %v", ErrDiscoveryFailed, runErr)
		}
		return nil, fmt.Errorf("%w: %v", ErrDiscoveryFailed, parseErr)
	}

	models := make([]string, 0, len(entries))
	facts := make([]modelmetadata.ModelFacts, 0, len(entries))
	seen := make(map[string]struct{}, len(entries))
	for _, entry := range entries {
		id := strings.TrimSpace(entry.ID)
		if id == "" {
			continue
		}
		if _, dup := seen[id]; dup {
			continue
		}
		seen[id] = struct{}{}
		models = append(models, id)

		fact := modelmetadata.ModelFacts{
			ModelID:     id,
			DisplayName: strings.TrimSpace(entry.Name),
		}
		if efforts := parseReasoningEfforts(entry.Efforts); len(efforts) > 0 {
			fact.ReasoningEfforts = efforts
		}
		if fact.DisplayName != "" || len(fact.ReasoningEfforts) > 0 {
			facts = append(facts, fact)
		}
	}

	if source.facts != nil && len(facts) > 0 {
		_ = source.facts.MergeModelFacts(ProviderID, facts)
		if accountFacts, ok := source.facts.(modelmetadata.AccountModelFactsRegistrar); ok {
			_ = accountFacts.MergeAccountModelFacts(ctx, ProviderID, facts)
		}
	}

	// 若账号展示名仍为空或回退占位名（如 "豆包 <uid>"），趁当前隔离运行时已预热顺带补全真实账号名。
	if source.profileUpdater != nil && doubaoprofileprobe.NeedsDisplayNameEnrichment(payload.DisplayName, payload.Subject) {
		if accountRef, ok := modelmetadata.AccountScope(ctx); ok && accountRef.IsValid() {
			cliServiceMu.Lock()
			probedName := doubaoprofileprobe.ProbeAccountName(probeCtx, rootDir)
			cliServiceMu.Unlock()
			if probedName != "" {
				_, _ = source.profileUpdater.UpdateDoubaoDisplayName(ctx, accountRef, probedName)
			}
		}
	}
	return models, nil
}

func (source *Source) resolveWorkDir(ctx context.Context, payload doubaostorage.SessionPayload) (string, func(), error) {
	if source.aiHomeDir != "" {
		if accountRef, ok := modelmetadata.AccountScope(ctx); ok {
			dir := filepath.Join(source.aiHomeDir, "run", "auth-projections", ProviderID, accountRef.String())
			if err := os.MkdirAll(dir, 0o700); err == nil {
				return canonicalPath(dir), nil, nil
			}
		}
		if subject := strings.TrimSpace(payload.Subject); subject != "" {
			sum := sha256.Sum256([]byte(subject))
			dir := filepath.Join(source.aiHomeDir, "run", "doubao-model-cache", hex.EncodeToString(sum[:8]))
			if err := os.MkdirAll(dir, 0o700); err == nil {
				return canonicalPath(dir), nil, nil
			}
		}
	}
	tmp, err := os.MkdirTemp("", "aih-doubao-models-")
	if err != nil {
		return "", nil, err
	}
	return canonicalPath(tmp), func() { _ = os.RemoveAll(tmp) }, nil
}

func (source *Source) materializeProfile(ctx context.Context, credential *accountcore.NativeCredential, rootDir string) error {
	req := accountprojection.Request{
		ProviderID:  ProviderID,
		HostHomeDir: source.hostHomeDir,
		Credential:  credential,
	}
	writes, err := source.materializer.Materialize(ctx, req, doubaostorage.Policy(), rootDir)
	if err != nil {
		return err
	}
	for _, item := range writes {
		if strings.TrimSpace(item.Path) == "" {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(item.Path), 0o700); err != nil {
			return err
		}
		mode := item.Mode
		if mode == 0 {
			mode = 0o600
		}
		if err := os.WriteFile(item.Path, item.Data, mode); err != nil {
			return err
		}
	}
	return nil
}

func hasDoubaoCLISessionEvidence(payload doubaostorage.SessionPayload, rootDir string) bool {
	if payload.KeychainSnapshot != nil && payload.KeychainSnapshot.IsValid() {
		return true
	}
	if len(payload.KeychainItems) > 0 || len(payload.Files) > 0 {
		return true
	}
	accountFile := filepath.Join(rootDir, "Library", "Application Support", "doubao_cli", "doubao-cli-pc-login", "account")
	if info, err := os.Stat(accountFile); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
		return true
	}
	return false
}

func isolatedDoubaoEnv(rootDir string) []string {
	stripped := map[string]struct{}{
		"HOME":                      {},
		"USERPROFILE":               {},
		"CFFIXED_USER_HOME":         {},
		"TMPDIR":                    {},
		"DOUBAO_USER_ID":            {},
		"DOUBAO_CLI_EVAL_UID":       {},
		"DOUBAO_CLI_EVAL_SESSION_ID": {},
	}
	base := os.Environ()
	out := make([]string, 0, len(base)+4)
	for _, kv := range base {
		k, _, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		if _, skip := stripped[k]; skip {
			continue
		}
		out = append(out, kv)
	}
	tmpDir := filepath.Join(rootDir, "tmp") + string(filepath.Separator)
	_ = os.MkdirAll(filepath.Join(rootDir, "tmp"), 0o700)
	out = append(out,
		"HOME="+rootDir,
		"USERPROFILE="+rootDir,
		"CFFIXED_USER_HOME="+rootDir,
		"TMPDIR="+tmpDir,
	)
	return out
}

type cliModelListEnvelope struct {
	Type    string `json:"type"`
	Subtype string `json:"subtype"`
	IsError bool   `json:"is_error"`
	Result  struct {
		Type   string          `json:"type"`
		Models []cliModelEntry `json:"models"`
	} `json:"result"`
}

type cliModelEntry struct {
	ID            string   `json:"id"`
	Name          string   `json:"name"`
	IsDefault     bool     `json:"is_default"`
	Efforts       []string `json:"efforts"`
	DefaultEffort string   `json:"default_effort"`
}

func parseModelListJSON(stdout string) ([]cliModelEntry, error) {
	lines := strings.Split(stdout, "\n")
	for i := len(lines) - 1; i >= 0; i-- {
		line := strings.TrimSpace(lines[i])
		if !strings.HasPrefix(line, "{") || !strings.HasSuffix(line, "}") {
			continue
		}
		var env cliModelListEnvelope
		if err := json.Unmarshal([]byte(line), &env); err != nil {
			continue
		}
		if env.Type == "result" && env.Result.Type == "model_list" {
			if env.IsError {
				return nil, errors.New("doubao model list returned error result")
			}
			return env.Result.Models, nil
		}
	}
	return nil, errors.New("未在 doubao model list --json 输出中找到 model_list 结果")
}

func parseReasoningEfforts(raw []string) []inference.ReasoningEffort {
	if len(raw) == 0 {
		return nil
	}
	out := make([]inference.ReasoningEffort, 0, len(raw))
	seen := make(map[inference.ReasoningEffort]struct{}, len(raw))
	for _, item := range raw {
		effort := inference.ReasoningEffort(strings.ToLower(strings.TrimSpace(item)))
		if !effort.IsValid() {
			continue
		}
		if _, dup := seen[effort]; dup {
			continue
		}
		seen[effort] = struct{}{}
		out = append(out, effort)
	}
	return out
}

func withBoundedTimeout(ctx context.Context, limit time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := ctx.Deadline(); ok && time.Until(deadline) <= limit {
		return ctx, func() {}
	}
	return context.WithTimeout(ctx, limit)
}

func canonicalPath(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func firstNonEmptyText(values ...string) string {
	for _, v := range values {
		if trimmed := strings.TrimSpace(v); trimmed != "" {
			return trimmed
		}
	}
	return ""
}
