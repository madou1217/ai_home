package clilogin

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/madou1217/ai_home/core/providers"
	doubaoprofileprobe "github.com/madou1217/ai_home/internal/adapters/doubao/profileprobe"
	doubaostorage "github.com/madou1217/ai_home/internal/adapters/providerstorage/doubao"
	"github.com/madou1217/ai_home/internal/runtime/mackeychain"
	"github.com/madou1217/ai_home/internal/runtime/providercli"
)

const (
	maxDoubaoSnapshotFileBytes    = 256 * 1024
	maxDoubaoLibraryFileBytes     = 64 * 1024
	maxDoubaoSnapshotTotalEntries = 64
)

// doubaoUserIDPattern 匹配 `doubao auth status` 输出中的用户标识（含 "用户 ID：917466646326147"）。
var doubaoUserIDPattern = regexp.MustCompile(`(?i)(?:user_?id|uid|用户\s*id|账号|用户)\s*[:=：]\s*([A-Za-z0-9_.@-]{3,128})`)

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
		{"Library", ".iphonems"},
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

// doubaoReadCredential 校验一次性登录目录里的 doubao-cli 已完成登录，无损导出隔离钥匙串整库快照、
// doubao-cli-pc-login 递归会话文件与 MSSDK 设备指纹，并封装成 nativeaccount 所需的 native_auth_json envelope。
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

	kcSvc := mackeychain.NewDefaultService()
	kcSnapshot, _ := kcSvc.ExportSnapshot(context.Background(), canonicalRoot)
	kcAccounts, _ := kcSvc.ListServiceAccounts(context.Background(), canonicalRoot, doubaostorage.SessionKeychainService)

	cliSupportRoot := filepath.Join(canonicalRoot, "Library", "Application Support", "doubao_cli")
	files := collectDoubaoLoginFiles(cliSupportRoot)
	libFiles := collectDoubaoLibraryFiles(filepath.Join(canonicalRoot, "Library"))
	if (kcSnapshot == nil || !kcSnapshot.IsValid()) && len(files) == 0 {
		return nil, ErrCredentialMissing
	}

	subject, displayName := extractDoubaoIdentity(statusOut, cliSupportRoot, kcAccounts)
	if subject == "" {
		subject = deriveDoubaoSessionSubject(statusOut, kcAccounts, files)
	}
	if subject == "" {
		return nil, ErrCredentialMissing
	}
	if doubaoprofileprobe.NeedsDisplayNameEnrichment(displayName, subject) {
		if probedName := doubaoprofileprobe.ProbeAccountName(context.Background(), canonicalRoot); probedName != "" {
			displayName = probedName
		}
	}
	if strings.TrimSpace(displayName) == "" {
		displayName = "豆包 " + subject
	}

	session := doubaostorage.SessionPayload{
		Mode:             "cli-session",
		Subject:          subject,
		DisplayName:      displayName,
		KeychainSnapshot: kcSnapshot,
		Files:            files,
		LibraryFiles:     libFiles,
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
	ctx, cancel := context.WithTimeout(context.Background(), 12*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, binaryPath, "auth", "status")
	env := baseEnvironment("")
	env["HOME"] = runtimeDir
	env["USERPROFILE"] = runtimeDir
	env["CFFIXED_USER_HOME"] = runtimeDir
	env["TMPDIR"] = filepath.Join(runtimeDir, "tmp") + string(filepath.Separator)
	for _, key := range []string{"DOUBAO_USER_ID", "DOUBAO_CLI_EVAL_UID", "DOUBAO_CLI_EVAL_SESSION_ID"} {
		delete(env, key)
	}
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

// collectDoubaoLoginFiles 递归收集 doubao-cli-pc-login（含 <uid>/session 与 <uid>/generation）
// 及 doubao-cli-pc-login-display 下的真实登录文件。
func collectDoubaoLoginFiles(cliSupportRoot string) map[string]string {
	result := make(map[string]string)
	for _, sub := range []string{"doubao-cli-pc-login", "doubao-cli-pc-login-display"} {
		collectDirRecursive(cliSupportRoot, filepath.Join(cliSupportRoot, sub), maxDoubaoSnapshotFileBytes, result)
	}
	return result
}

// collectDoubaoLibraryFiles 收集 ByteDance MSSDK 设备安全指纹（Library/.iphonems/...）。
func collectDoubaoLibraryFiles(libraryRoot string) map[string]string {
	result := make(map[string]string)
	collectDirRecursive(libraryRoot, filepath.Join(libraryRoot, ".iphonems"), maxDoubaoLibraryFileBytes, result)
	return result
}

func collectDirRecursive(baseRoot, startDir string, maxFileBytes int64, out map[string]string) {
	if _, err := os.Stat(startDir); err != nil {
		return
	}
	_ = filepath.WalkDir(startDir, func(full string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return nil
		}
		if len(out) >= maxDoubaoSnapshotTotalEntries {
			return fs.SkipAll
		}
		if d.Type()&os.ModeSymlink != 0 {
			if d.IsDir() {
				return filepath.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".lock") {
			return nil
		}
		info, statErr := d.Info()
		if statErr != nil || !info.Mode().IsRegular() || info.Size() <= 0 || info.Size() > maxFileBytes {
			return nil
		}
		raw, readErr := os.ReadFile(full)
		if readErr != nil || len(raw) == 0 {
			return nil
		}
		rel, relErr := filepath.Rel(baseRoot, full)
		if relErr != nil || strings.HasPrefix(rel, "..") {
			return nil
		}
		out[filepath.ToSlash(rel)] = base64.StdEncoding.EncodeToString(raw)
		return nil
	})
}

func extractDoubaoIdentity(statusOut, cliSupportRoot string, kcAccounts []string) (subject, displayName string) {
	// 1. 优先读取官方 doubao-cli-pc-login/account（实测格式：{"format":1,"user_id":"917466646326147"}）。
	if raw, err := os.ReadFile(filepath.Join(cliSupportRoot, "doubao-cli-pc-login", "account")); err == nil && len(raw) > 0 && len(raw) <= maxDoubaoSnapshotFileBytes {
		var doc map[string]any
		if json.Unmarshal(raw, &doc) == nil && doc != nil {
			for _, key := range []string{"user_id_str", "user_id", "userId", "uid"} {
				if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
					subject = strings.TrimSpace(val)
					break
				}
			}
		}
	}

	// 2. 解析 `doubao auth status` 输出（支持 JSON 或中文文本 "用户 ID：917466646326147"）。
	if len(statusOut) > 0 && strings.HasPrefix(statusOut, "{") {
		var doc map[string]any
		if json.Unmarshal([]byte(statusOut), &doc) == nil && doc != nil {
			if subject == "" {
				for _, key := range []string{"user_id_str", "user_id", "userId", "uid", "account_id", "id"} {
					if val, ok := doc[key].(string); ok && strings.TrimSpace(val) != "" {
						subject = strings.TrimSpace(val)
						break
					}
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

	// 3. 尝试从 doubao-cli-pc-login-display 下的 JSON 文件读取昵称/手机号。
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

	// 4. 兜底从钥匙串 account 元数据提取 UID（实测格式：doubao-cli-pc-login:uid:917466646326147）。
	if subject == "" {
		for _, acct := range kcAccounts {
			trimmed := strings.TrimSpace(acct)
			if trimmed == "" || strings.HasPrefix(trimmed, "device:") {
				continue
			}
			if idx := strings.LastIndex(trimmed, ":uid:"); idx >= 0 {
				if uid := strings.TrimSpace(trimmed[idx+len(":uid:"):]); uid != "" {
					subject = uid
					break
				}
			}
			subject = strings.ReplaceAll(trimmed, ":", "-")
			break
		}
	}
	if displayName == "" && subject != "" {
		displayName = "豆包 " + subject
	}
	return subject, displayName
}

func deriveDoubaoSessionSubject(statusOut string, kcAccounts []string, files map[string]string) string {
	h := sha256.New()
	wrote := false
	for _, acct := range kcAccounts {
		if !strings.HasPrefix(acct, "device:") && strings.TrimSpace(acct) != "" {
			h.Write([]byte(acct))
			h.Write([]byte{0})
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
