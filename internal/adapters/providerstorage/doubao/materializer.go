package doubaostorage

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
)

// ErrUnsupportedCredential 表示传入凭据不是豆包支持的原生凭据类型。
var ErrUnsupportedCredential = errors.New("doubao projection requires native credential")

// SessionPayload 是保存在 native_auth_json 中的豆包账号会话描述。
type SessionPayload struct {
	Mode          string                            `json:"mode"`
	Subject       string                            `json:"subject"`
	DisplayName   string                            `json:"displayName,omitempty"`
	KeychainItems []mackeychain.GenericPasswordItem `json:"keychainItems,omitempty"`
	// Files 保存相对 <profileDir>/Library/Application Support/doubao_cli 的 base64 文件快照
	// （如 doubao-cli-pc-login/device 等），便于官方 CLI 登录态在重建投影后无损恢复。
	Files map[string]string `json:"files,omitempty"`
}

// Materializer 负责为豆包账号准备隔离运行目录、macOS 独立解锁钥匙串以及 CLI 会话物化。
type Materializer struct {
	Keychain *mackeychain.Service
}

// ProviderID 返回豆包规范 Provider ID。
func (Materializer) ProviderID() string { return ProviderID }

func (m Materializer) keychain() *mackeychain.Service {
	if m.Keychain != nil {
		return m.Keychain
	}
	return mackeychain.NewDefaultService()
}

// Materialize 为每个豆包账号确保私有 tmp / Application Support 目录与独立解锁钥匙串就绪，
// 并在账号携带 doubao-cli 扫码登录快照时幂等物化文件与钥匙串项。
func (m Materializer) Materialize(
	ctx context.Context,
	request accountprojection.Request,
	_ accountprojection.Policy,
	root string,
) ([]accountprojection.ArtifactWrite, error) {
	if request.ProviderID != ProviderID || strings.TrimSpace(root) == "" {
		return nil, accountprojection.ErrInvalidProjectionRequest
	}
	for _, rel := range [][]string{
		{"tmp"},
		{"Library", "Application Support", "Doubao"},
		{"Library", "Application Support", "doubao_cli"},
		{"electron-user-data"},
	} {
		if err := os.MkdirAll(filepath.Join(append([]string{root}, rel...)...), 0o700); err != nil {
			return nil, err
		}
	}
	// 无论桌面端还是官方 CLI，先确保该账号的独立 macOS 钥匙串存在并已解锁，
	// 彻底消除 "keychain not found" 提示。
	if _, err := m.keychain().EnsureIsolated(ctx, root, request.HostHomeDir); err != nil {
		return nil, err
	}

	if request.Credential == nil {
		return nil, nil
	}
	native, ok := request.Credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != ProviderID {
		return nil, ErrUnsupportedCredential
	}
	payload, err := parseSessionPayload(native.Payload())
	if err != nil {
		return nil, nil
	}

	writes := make([]accountprojection.ArtifactWrite, 0, len(payload.Files)+1)
	sessionFile := filepath.Join(append([]string{root}, providerroot.NativePath(ProviderID, "session.json")...)...)
	if _, statErr := os.Stat(sessionFile); errors.Is(statErr, fs.ErrNotExist) {
		summary := map[string]any{
			"mode":        payload.Mode,
			"subject":     payload.Subject,
			"displayName": payload.DisplayName,
		}
		if encoded, marshalErr := json.MarshalIndent(summary, "", "  "); marshalErr == nil {
			writes = append(writes, accountprojection.ArtifactWrite{
				Path: sessionFile,
				Data: encoded,
				Mode: 0o600,
			})
		}
	}

	cliSupportRoot := filepath.Join(root, "Library", "Application Support", "doubao_cli")
	for relPath, b64 := range payload.Files {
		cleanRel, safe := sanitizeRelativeFile(relPath)
		if !safe || strings.TrimSpace(b64) == "" {
			continue
		}
		targetPath := filepath.Join(cliSupportRoot, cleanRel)
		// 磁盘上已有该账号运行产生的最新文件时不覆盖，避免回退用户在会话里的新登录态。
		if _, statErr := os.Stat(targetPath); statErr == nil {
			continue
		}
		decoded, decErr := base64.StdEncoding.DecodeString(b64)
		if decErr != nil {
			continue
		}
		writes = append(writes, accountprojection.ArtifactWrite{
			Path: targetPath,
			Data: decoded,
			Mode: 0o600,
		})
	}

	if len(payload.KeychainItems) > 0 {
		// 仅在该账号隔离钥匙串尚未包含任何 doubao-cli 会话项时导入初始登录快照，
		// 避免覆盖账号后续自行刷新的最新设备/会话密钥。
		existing, _ := m.keychain().ExportServiceItems(ctx, root, SessionKeychainService)
		if len(existing) == 0 {
			if err := m.keychain().ImportServiceItems(ctx, root, payload.KeychainItems); err != nil {
				return nil, err
			}
		}
	}
	return writes, nil
}

// Capture 保持只读回落（豆包凭据由账号独立投影与隔离钥匙串自行演进，不在退出时静默覆写账号库）。
func (Materializer) Capture(
	_ context.Context,
	request accountprojection.Request,
	_ accountprojection.Policy,
	root string,
) (accountapp.Credential, bool, error) {
	if request.ProviderID != ProviderID || strings.TrimSpace(root) == "" {
		return nil, false, accountprojection.ErrInvalidProjectionRequest
	}
	return nil, false, nil
}

// ShouldAdopt 豆包会话由各账号投影与独立钥匙串就地维护，不做跨代覆盖。
func (Materializer) ShouldAdopt(accountapp.Credential, accountapp.Credential) bool {
	return false
}

func parseSessionPayload(raw []byte) (SessionPayload, error) {
	var wrapper struct {
		Session *SessionPayload `json:"session"`
	}
	if err := json.Unmarshal(raw, &wrapper); err == nil && wrapper.Session != nil && strings.TrimSpace(wrapper.Session.Subject) != "" {
		return *wrapper.Session, nil
	}
	var direct SessionPayload
	if err := json.Unmarshal(raw, &direct); err != nil {
		return SessionPayload{}, err
	}
	return direct, nil
}

func sanitizeRelativeFile(rel string) (string, bool) {
	trimmed := strings.TrimSpace(rel)
	if trimmed == "" || filepath.IsAbs(trimmed) || strings.ContainsRune(trimmed, '\x00') {
		return "", false
	}
	cleaned := filepath.Clean(filepath.FromSlash(trimmed))
	if cleaned == "." || cleaned == ".." || strings.HasPrefix(cleaned, ".."+string(filepath.Separator)) {
		return "", false
	}
	return cleaned, true
}
