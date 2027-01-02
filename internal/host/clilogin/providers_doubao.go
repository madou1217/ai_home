package clilogin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const maxDoubaoSnapshotFileBytes = 256 * 1024

var doubaoUserIDPattern = regexp.MustCompile(`(?i)(?:user_?id|uid|账号|用户)\s*[:=：]\s*([A-Za-z0-9_.@-]{3,128})`)

func init() {
	providerSpecs["doubao"] = providerSpec{
		layout:         doubaoLoginLayout,
		readCredential: doubaoReadCredential,
	}
}

// doubaoLoginLayout 为官方 doubao-cli 准备一次性伪 HOME + CFFIXED_USER_HOME +
// 独立解锁 macOS 钥匙串，彻底避免 "keychain not found" 弹窗与宿主数据污染。
func doubaoLoginLayout(_ *providers.Catalog, hostHomeDir, runtimeDir string) (string, map[string]string, error) {
	for _, rel := range [][]string{
		{"tmp"},
		{"Library", "Application Support", "doubao_cli"},
		{".doubao"},
	} {
		if err := os.MkdirAll(filepath.Join(append([]string{runtimeDir}, rel...)...), 0o700); err != nil {
			return "", nil, err
		}
	}
	canonicalRoot := runtimeDir
	if resolved, err := filepath.EvalSymlinks(runtimeDir); err == nil && strings.TrimSpace(resolved) != "" {
		canonicalRoot = filepath.Clean(resolved)
	}
	if _, err := mackeychain.NewDefaultService().EnsureIsolated(context.Background(), canonicalRoot, hostHomeDir); err != nil {
		return "", nil, err
	}
	env := baseEnvironment(hostHomeDir)
	env["HOME"] = canonicalRoot
	env["USERPROFILE"] = canonicalRoot
	env["CFFIXED_USER_HOME"] = canonicalRoot
	env["TMPDIR"] = filepath.Join(canonicalRoot, "tmp") + string(filepath.Separator)
	for _, key := range []string{"DOUBAO_USER_ID", "DOUBAO_CLI_EVAL_UID", "DOUBAO_CLI_EVAL_SESSION_ID"} {
		delete(env, key)
	}
	return canonicalRoot, env, nil
}

// doubaoReadCredential 校验一次性登录目录里的 doubao-cli 已完成登录，导出隔离钥匙串项与
// doubao-cli-pc-login 文件快照，并封装成 nativeaccount 所需的 native_auth_json envelope。
func doubaoReadCredential(runtimeDir string) ([]byte, error) {
	canonicalRoot := runtimeDir
	if resolved, err := filepath.EvalSymlinks(runtimeDir); err == nil && strings.TrimSpace(resolved) != "" {
		canonicalRoot = filepath.Clean(resolved)
	}
	// 先通过 `doubao auth status` 验证登录确实成功，防止取消/未扫码时仅靠设备注册文件误建账号。
	statusOut, statusOK := probeDoubaoAuthStatus(canonicalRoot)
	if !statusOK {
		return nil, ErrCredentialMissing
	}

	kcItems, _ := mackeychain.NewDefaultService().ExportServiceItems(
		context.Background(),
		canonicalRoot,
		doubaostorage.SessionKeychainService,
	)
	cliSupportRoot := filepath.Join(canonicalRoot, "Library", "Application Support", "doubao_cli")
	files := collectDoubaoLoginFiles(cliSupportRoot)
	if len(kcItems) == 0 && len(files) == 0 {
		return nil, ErrCredentialMissing
	}

	subject, displayName := extractDoubaoIdentity(statusOut, cliSupportRoot, kcItems)
	if subject == "" {
		// 若上游 auth status 输出未携带明文 UID，则基于会话项或文件集合生成稳定指纹。
		subject = deriveDoubaoSessionSubject(statusOut, kcItems, files)
	}
	if subject == "" {
		return nil, ErrCredentialMissing
	}

	session := doubaostorage.SessionPayload{
		Mode:          "cli-session",
		Subject:       subject,
		DisplayName:   displayName,
		KeychainItems: kcItems,
		Files:         files,
	}
	inner, err := json.Marshal(map[string]any{"session": session})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]json.RawMessage{"native_auth_json": inner})
}

func probeDoubaoAuthStatus(runtimeDir string) (string, bool) {
	binaryPath, err := providercli.ResolveBinary("doubao", "doubao")
	if err != nil || strings.TrimSpace(binaryPath) == "" {
		return "", false
	}
	ctx, cancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, "auth", "status")
	env := baseEnvironment("")
	env["HOME"] = runtimeDir
	env["USERPROFILE"] = runtimeDir
	env["CFFIXED_USER_HOME"] = runtimeDir
	env["TMPDIR"] = filepath.Join(runtimeDir, "tmp") + string(filepath.Separator)
	cmd.Env = environmentList(env)
	var buf bytes.Buffer
	cmd.Stdout = &buf
	cmd.Stderr = &buf
	runErr := cmd.Run()
	output := strings.TrimSpace(buf.String())
	lower := strings.ToLower(output)
	if strings.Contains(lower, "login_required") || strings.Contains(lower, "auth_unavailable") || strings.Contains(output, "当前未登录") {
		return output, false
	}
	if runErr != nil && output == "" {
		return "", false
	}
	return output, runErr == nil
}

func collectDoubaoLoginFiles(cliSupportRoot string) map[string]string {
	result := make(map[string]string)
	for _, sub := range []string{"doubao-cli-pc-login", "doubao-cli-pc-login-display"} {
		dir := filepath.Join(cliSupportRoot, sub)
		entries, err := os.ReadDir(dir)
		if err != nil {
			continue
		}
		for _, entry := range entries {
			if entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
				continue
			}
			full := filepath.Join(dir, entry.Name())
			info, statErr := entry.Info()
			if statErr != nil || info.Size() <= 0 || info.Size() > maxDoubaoSnapshotFileBytes {
				continue
			}
			raw, readErr := os.ReadFile(full)
			if readErr != nil || len(raw) == 0 {
				continue
			}
			rel := filepath.ToSlash(filepath.Join(sub, entry.Name()))
			result[rel] = base64.StdEncoding.EncodeToString(raw)
		}
	}
	return result
}

func extractDoubaoIdentity(statusOut, cliSupportRoot string, kcItems []mackeychain.GenericPasswordItem) (subject, displayName string) {
	// 优先尝试解析 JSON 格式的 auth status 或 display 文件。
	if len(statusOut) > 0 && strings.HasPrefix(statusOut, "{") {
		var doc map[string]any
		if json.Unmarshal([]byte(statusOut), &doc) == nil && doc != nil {
			for _, key := range []string{"user_id_str", "user_id", "userId", "uid", "account_id", "id"} {
				if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
					subject = strings.TrimSpace(val)
					break
				}
			}
			for _, key := range []string{"nickname", "name", "display_name", "displayName", "mobile", "email"} {
				if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
					displayName = strings.TrimSpace(val)
					break
				}
			}
		}
	}
	if subject == "" {
		if match := doubaoUserIDPattern.FindStringSubmatch(statusOut); len(match) == 2 {
			subject = strings.TrimSpace(match[1])
		}
	}
	// 尝试从 doubao-cli-pc-login-display 下的 JSON 文件读取用户展示信息。
	displayDir := filepath.Join(cliSupportRoot, "doubao-cli-pc-login-display")
	if entries, err := os.ReadDir(displayDir); err == nil {
		for _, entry := range entries {
			if entry.IsDir() {
				continue
			}
			raw, readErr := os.ReadFile(filepath.Join(displayDir, entry.Name()))
			if readErr != nil || len(raw) == 0 || len(raw) > maxDoubaoSnapshotFileBytes {
				continue
			}
			var doc map[string]any
			if json.Unmarshal(raw, &doc) != nil || doc == nil {
				continue
			}
			if subject == "" {
				for _, key := range []string{"user_id_str", "user_id", "userId", "uid"} {
					if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
						subject = strings.TrimSpace(val)
						break
					}
				}
			}
			if displayName == "" {
				for _, key := range []string{"nickname", "name", "display_name", "displayName", "mobile"} {
					if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
						displayName = strings.TrimSpace(val)
						break
					}
				}
			}
		}
	}
	// 兜底检查非 device 的 keychain account 名（如 session:<uid>）。
	if subject == "" {
		for _, item := range kcItems {
			acct := strings.TrimSpace(item.Account)
			if acct != "" && !strings.HasPrefix(acct, "device:") {
				cleaned := strings.ReplaceAll(acct, ":", "-")
				subject = cleaned
				break
			}
		}
	}
	if displayName == "" && subject != "" {
		displayName = "豆包账号 " + subject
	}
	return subject, displayName
}

func deriveDoubaoSessionSubject(statusOut string, kcItems []mackeychain.GenericPasswordItem, files map[string]string) string {
	h := sha256.New()
	wrote := false
	for _, item := range kcItems {
		if !strings.HasPrefix(item.Account, "device:") && item.Secret != "" {
			h.Write([]byte(item.Account))
			h.Write([]byte{0})
			h.Write([]byte(item.Secret))
			wrote = true
		}
	}
	if !wrote && strings.TrimSpace(statusOut) != "" {
		h.Write([]byte(strings.TrimSpace(statusOut)))
		wrote = true
	}
	if !wrote {
		for k, v := range files {
			h.Write([]byte(k))
			h.Write([]byte{0})
			h.Write([]byte(v))
			wrote = true
		}
	}
	if !wrote {
		return ""
	}
	return "cli-" + hex.EncodeToString(h.Sum(nil))[:16]
}

// Keep errors import used if needed in future checks.
var _ = errors.Is
