package nativeaccount

import (
	"encoding/base64"
	"strings"

	accountcore "github.com/madou1217/ai_home/core/accounts"
)

func subjectIdentity(providerID string, native map[string]any) (accountcore.NativeIdentity, error) {
	credentials := object(native["credentials"])
	if credentials == nil {
		credentials = object(native["auth"])
	}
	if credentials == nil {
		credentials = native
	}
	if !hasSecret(credentials, "access_token", "accessToken", "refresh_token", "refreshToken") {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	subject, ok := consistentSubjects(credentials)
	if !ok || subject == "" {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	return accountcore.NewNativeSubjectIdentity(providerID, subject)
}

// doubaoIdentity 校验豆包多账号原生凭据：同时支持桌面端独立账号位（mode="desktop-profile"）
// 与官方 doubao-cli 扫码登录后导出的隔离会话（mode="cli-session" 或包含有效 session/subject）。
func doubaoIdentity(providerID string, native map[string]any) (accountcore.NativeIdentity, error) {
	if providerID != "doubao" || native == nil {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	record := object(native["session"])
	if record == nil {
		record = native
	}
	mode := strings.ToLower(strings.TrimSpace(text(record["mode"])))
	subject := firstText(record, "subject", "user_id", "userId", "uid", "profileId", "profile_id")
	if subject == "" {
		subject = firstText(native, "subject", "user_id", "userId", "uid", "profileId", "profile_id")
	}
	if !accountcore.ValidNativeSubject(subject) {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	switch mode {
	case "desktop-profile":
		// 独立桌面端账号位以受控 profileId/subject 作为稳定主体，凭据由隔离桌面实例自行维护。
		return accountcore.NewNativeSubjectIdentity(providerID, subject)
	default:
		// CLI 扫码登录态要求存在真实会话证据（keychainSnapshot、keychainItems、files 或 token 字段）。
		hasEvidence := hasSecret(record, "access_token", "accessToken", "session", "token")
		if !hasEvidence {
			if snap := object(record["keychainSnapshot"]); snap != nil && text(snap["databaseB64"]) != "" {
				hasEvidence = true
			}
		}
		if !hasEvidence {
			if items, ok := record["keychainItems"].([]any); ok && len(items) > 0 {
				hasEvidence = true
			}
		}
		if !hasEvidence {
			if files, ok := record["files"].(map[string]any); ok && len(files) > 0 {
				hasEvidence = true
			}
		}
		if !hasEvidence {
			return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
		}
		return accountcore.NewNativeSubjectIdentity(providerID, subject)
	}
}

func zcodeIdentity(providerID string, native map[string]any) (accountcore.NativeIdentity, error) {
	credentials := object(native["credentials"])
	if credentials == nil {
		credentials = native
	}
	if hasEncryptedValue(credentials) {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	// 区域决定 user_info 的键前缀：zai 写 oauth:zai:user_info，bigmodel 写
	// oauth:bigmodel:user_info；active_provider 缺失时再按键是否存在回退。
	userInfoRaw := ""
	activeRegion := strings.ToLower(strings.TrimSpace(text(credentials["oauth:active_provider"])))
	switch activeRegion {
	case "bigmodel":
		userInfoRaw = firstText(credentials, "oauth:bigmodel:user_info", "oauth:zai:user_info")
	default:
		userInfoRaw = firstText(credentials, "oauth:zai:user_info", "oauth:bigmodel:user_info")
	}
	var userInfo map[string]any
	if userInfoRaw != "" {
		if err := decodeStrictJSON([]byte(userInfoRaw), &userInfo); err != nil {
			return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
		}
	}
	direct, ok := consistentAlias(userInfo, "user_id", "userId")
	if !ok {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	values := []string{direct}
	// 只有 zcodejwttoken 的声明与 ZCode 用户 id 同一个 id 空间。z.ai 的
	// oauth:zai:access_token 里 user_id 是 z.ai 平台的数字账号（JSON number），
	// 与 ZCode 的 UUID 不是一回事 —— 拿它做一致性比对会把每个真实账号都判成无效。
	value, valid := tokenSubjectFromString(text(credentials["zcodejwttoken"]))
	if !valid {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	if value != "" {
		values = append(values, value)
	}
	filtered := []string{}
	for _, value := range values {
		if value != "" {
			filtered = append(filtered, value)
		}
	}
	tokenSubject, tokenOK := consistentStrings(filtered)
	if !tokenOK {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	subject := firstNonEmpty(direct, tokenSubject)
	if subject == "" || !hasSecret(credentials,
		"zcodejwttoken",
		"oauth:zai:access_token",
		"oauth:bigmodel:access_token",
		"oauth:zai_cn:access_token",
	) {
		return accountcore.NativeIdentity{}, ErrInvalidNativeArtifacts
	}
	return accountcore.NewNativeSubjectIdentity(providerID, subject)
}

func consistentSubjects(record map[string]any) (string, bool) {
	if record == nil {
		return "", false
	}
	values := []string{}
	aliases, ok := consistentAlias(record, "user_id", "userId", "uid", "sub", "subject")
	if !ok {
		return "", false
	}
	if aliases != "" {
		values = append(values, aliases)
	}
	for _, key := range []string{"access_token", "accessToken", "refresh_token", "refreshToken"} {
		if value := text(record[key]); value != "" {
			subject, valid := tokenSubjectFromString(value)
			if !valid {
				return "", false
			}
			if subject != "" {
				values = append(values, subject)
			}
		}
	}
	return consistentStrings(values)
}

func consistentAlias(record map[string]any, keys ...string) (string, bool) {
	var subject string
	for _, key := range keys {
		raw, exists := record[key]
		if !exists || raw == nil || raw == "" {
			continue
		}
		candidate, isString := raw.(string)
		if !isString {
			return "", false
		}
		if !validSubjectText(candidate) || (subject != "" && subject != candidate) {
			return "", false
		}
		subject = candidate
	}
	return subject, true
}

func consistentStrings(values []string) (string, bool) {
	selected := ""
	for _, value := range values {
		if selected != "" && selected != value {
			return "", false
		}
		selected = value
	}
	return selected, true
}

func tokenSubjectFromString(token string) (string, bool) {
	if token == "" || !strings.Contains(token, ".") {
		return "", true
	}
	claims := jwtClaims(token)
	if claims == nil {
		return "", false
	}
	return consistentAlias(claims, "user_id", "userId", "uid", "sub", "subject")
}

func jwtClaims(token string) map[string]any {
	if len(token) > maxArtifactBytes {
		return nil
	}
	parts := strings.Split(token, ".")
	if len(parts) != 3 || parts[0] == "" || parts[1] == "" || parts[2] == "" {
		return nil
	}
	for _, part := range parts {
		if strings.Trim(part, "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789_-") != "" {
			return nil
		}
	}
	decoded, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(decoded) == 0 || base64.RawURLEncoding.EncodeToString(decoded) != parts[1] {
		return nil
	}
	var claims map[string]any
	if err := decodeStrictJSON(decoded, &claims); err != nil || claims == nil {
		return nil
	}
	return claims
}

func validSubjectText(value string) bool { return accountcore.ValidNativeSubject(value) }

func hasSecret(record map[string]any, keys ...string) bool {
	for _, key := range keys {
		value := text(record[key])
		if value != "" && len(value) <= maxArtifactBytes {
			return true
		}
	}
	return false
}

func hasEncryptedValue(record map[string]any) bool {
	for _, value := range record {
		if strings.HasPrefix(text(value), "enc:") {
			return true
		}
	}
	return false
}
