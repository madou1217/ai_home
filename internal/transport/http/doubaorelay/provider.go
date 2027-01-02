// Package doubaorelay 实现豆包（Doubao）的网关推理通道，基于账号隔离投影下的官方 doubao-cli
// (`doubao -p - --output-format stream-json`)，把流式事件实时转译为标准 OpenAI SSE 响应。
//
// 设计与隔离原则：
//   - 实现 relaycore.Provider + relaycore.UpstreamExecutor，100% 复用 relaycore 的账号路由、
//     并发控制、运行态记账（健康/限流/鉴权失效）、跨协议桥接（OpenAI Chat / Anthropic Messages /
//     OpenAI Responses / Gemini）与模型用量账本；
//   - 复用 doubaostorage.Materializer + 代际隔离 macOS 钥匙串，零系统弹窗、零宿主污染；
//   - 仅接管具备真实 doubao-cli 会话证据的账号，纯桌面端占位账号 fail-closed 拒绝承接。
package doubaorelay

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

// ProviderID 是本通道服务的规范 Provider 标识。
const ProviderID = doubaostorage.ProviderID

const (
	// virtualEndpoint 供 relaycore 构造上游 http.Request；实际由 UpstreamExecutor 本地执行。
	virtualEndpoint  = "http://doubao-cli.local/v1/chat/completions"
	sessionAuthToken = "doubao-cli-session"
)

// Options 描述豆包透传通道的宿主依赖。
type Options struct {
	AIHomeDir   string
	HostHomeDir string
}

// Provider 是豆包在 relaycore 上的上游执行器。
type Provider struct {
	relaycore.BaseProvider
	aiHomeDir    string
	hostHomeDir  string
	accountRef   string
	modelID      string
	credential   *accountcore.NativeCredential
	payload      doubaostorage.SessionPayload
	materializer doubaostorage.Materializer
	resolved     bool
}

var (
	_ relaycore.Provider         = (*Provider)(nil)
	_ relaycore.UpstreamExecutor = (*Provider)(nil)
)

// NewProvider 创建豆包透传通道根实例。
func NewProvider(options Options) *Provider {
	hostHome := strings.TrimSpace(options.HostHomeDir)
	if hostHome == "" {
		hostHome = mackeychain.RealOSHomeDir()
	}
	return &Provider{
		BaseProvider: relaycore.NewBaseProvider(ProviderID, virtualEndpoint),
		aiHomeDir:    strings.TrimSpace(options.AIHomeDir),
		hostHomeDir:  hostHome,
	}
}

// Resolve 按账号与凭据构造本次请求专属的豆包执行变体。
func (provider *Provider) Resolve(input relaycore.ResolveInput) (relaycore.Provider, bool) {
	if !strings.EqualFold(strings.TrimSpace(input.ProviderID), ProviderID) {
		return nil, false
	}
	variant := &Provider{
		BaseProvider: relaycore.NewBaseProvider(ProviderID, virtualEndpoint),
		aiHomeDir:    provider.aiHomeDir,
		hostHomeDir:  provider.hostHomeDir,
		accountRef:   strings.TrimSpace(input.AccountRef),
		modelID:      strings.TrimSpace(input.ModelID.String()),
	}
	native, ok := input.Credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != ProviderID {
		return variant, true
	}
	payload, err := doubaostorage.ParseSessionPayload(native.Payload())
	if err != nil {
		return variant, true
	}
	if !HasCLISessionEvidence(payload, variant.projectionDir(payload)) {
		return variant, true
	}
	variant.credential = native
	variant.payload = payload
	variant.resolved = true
	return variant, true
}

// Endpoint 返回虚拟上游地址；未解析出可用 CLI 会话时 fail-closed 返回 false。
func (provider *Provider) Endpoint() (string, bool) {
	if provider == nil || !provider.resolved {
		return "", false
	}
	return virtualEndpoint, true
}

// AccessToken 验证豆包原生凭据具备可用 CLI 会话，并返回内部占位令牌供 relaycore 流程推进。
func (provider *Provider) AccessToken(credential accountapp.Credential) (string, error) {
	if credential == nil {
		if provider != nil && provider.resolved {
			return sessionAuthToken, nil
		}
		return "", relaycore.ErrUnsupportedCredential
	}
	if !SupportsCredential(credential, provider.aiHomeDir) {
		return "", relaycore.ErrUnsupportedCredential
	}
	return sessionAuthToken, nil
}

// SupportsCredential 校验领域凭据能否由豆包 CLI 透传通道安全承载（供传输策略与 AccessToken 共用）。
func SupportsCredential(credential accountapp.Credential, aiHomeDir string) bool {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != ProviderID {
		return false
	}
	payload, err := doubaostorage.ParseSessionPayload(native.Payload())
	if err != nil {
		return false
	}
	if HasCLISessionEvidence(payload, "") {
		return true
	}
	if strings.TrimSpace(aiHomeDir) != "" && strings.TrimSpace(payload.Subject) != "" {
		// 兼容已物化但快照较轻的桌面/CLI 共存账号。
		if matches, _ := filepath.Glob(filepath.Join(aiHomeDir, "run", "auth-projections", ProviderID, "acct_*", "Library", "Application Support", "doubao_cli", "doubao-cli-pc-login", "account")); len(matches) > 0 && !strings.EqualFold(strings.TrimSpace(payload.Mode), "desktop-profile") {
			return true
		}
	}
	return false
}

// HasCLISessionEvidence 判断豆包账号是否具备官方 doubao-cli 会话凭据。
func HasCLISessionEvidence(payload doubaostorage.SessionPayload, rootDir string) bool {
	if payload.KeychainSnapshot != nil && payload.KeychainSnapshot.IsValid() {
		return true
	}
	if len(payload.KeychainItems) > 0 || len(payload.Files) > 0 {
		return true
	}
	if strings.TrimSpace(rootDir) != "" {
		accountFile := filepath.Join(rootDir, "Library", "Application Support", "doubao_cli", "doubao-cli-pc-login", "account")
		if info, err := os.Stat(accountFile); err == nil && info.Mode().IsRegular() && info.Size() > 0 {
			return true
		}
	}
	return false
}

func (provider *Provider) projectionDir(payload doubaostorage.SessionPayload) string {
	if provider == nil || provider.aiHomeDir == "" {
		return ""
	}
	if provider.accountRef != "" {
		return filepath.Join(provider.aiHomeDir, "run", "auth-projections", ProviderID, provider.accountRef)
	}
	if subj := strings.TrimSpace(payload.Subject); subj != "" {
		sum := sha256.Sum256([]byte(subj))
		return filepath.Join(provider.aiHomeDir, "run", "doubao-model-cache", hex.EncodeToString(sum[:8]))
	}
	return ""
}

func (provider *Provider) prepareProjection(ctx context.Context) (string, func(), error) {
	if dir := provider.projectionDir(provider.payload); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err == nil {
			canonical := canonicalPath(dir)
			if err := provider.materialize(ctx, canonical); err != nil {
				return "", nil, err
			}
			return canonical, nil, nil
		}
	}
	tmp, err := os.MkdirTemp("", "aih-doubao-relay-")
	if err != nil {
		return "", nil, err
	}
	canonical := canonicalPath(tmp)
	if err := provider.materialize(ctx, canonical); err != nil {
		_ = os.RemoveAll(tmp)
		return "", nil, err
	}
	return canonical, func() { _ = os.RemoveAll(tmp) }, nil
}

func (provider *Provider) materialize(ctx context.Context, rootDir string) error {
	req := accountprojection.Request{
		ProviderID:  ProviderID,
		HostHomeDir: provider.hostHomeDir,
		Credential:  provider.credential,
	}
	writes, err := provider.materializer.Materialize(ctx, req, doubaostorage.Policy(), rootDir)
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

func canonicalPath(dir string) string {
	if resolved, err := filepath.EvalSymlinks(dir); err == nil && strings.TrimSpace(resolved) != "" {
		return filepath.Clean(resolved)
	}
	return filepath.Clean(dir)
}

func jsonErrorResponse(statusCode int, errType, code, message string) *http.Response {
	body, _ := json.Marshal(map[string]any{
		"error": map[string]any{
			"message": message,
			"type":    errType,
			"code":    code,
		},
	})
	header := make(http.Header)
	header.Set("Content-Type", "application/json; charset=utf-8")
	return &http.Response{
		StatusCode:    statusCode,
		Status:        http.StatusText(statusCode),
		Header:        header,
		Body:          newBytesReadCloser(body),
		ContentLength: int64(len(body)),
	}
}
