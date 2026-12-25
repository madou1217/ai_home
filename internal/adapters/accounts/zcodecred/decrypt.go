// Package zcodecred 解密 ZCode 客户端写入的凭据封装。
//
// 官方 3.18+ / 4.x 使用 enc:v2（`enc:v2:<source>:<fingerprint>:<nonce>.<tag>.<ciphertext>`），
// 兼容旧 enc:v1（`enc:v1:<nonce>.<tag>.<ciphertext>`）：AES-256-GCM，key = sha256(secret)。
// secret 优先取 ZCODE_CREDENTIAL_SECRET，否则按平台/家目录/用户名派生（旧版派生规则）。
// v2 密文带 sha256(key) 前 12 字节的 hex 指纹；source=env 可直接用 secret 解密，
// source=os 的随机密钥存放在操作系统凭据库，当前 Go 侧无法直接读取。
package zcodecred

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"strings"
)

const (
	// EnvelopePrefix 是旧版加密值的固定前缀。
	EnvelopePrefix = "enc:v1:"
	// SystemPrefix 是官方 3.18+ 的加密值前缀。
	SystemPrefix = "enc:v2:"
	// SecretEnv 是显式密钥环境变量。
	SecretEnv = "ZCODE_CREDENTIAL_SECRET"
	// FallbackSecretPrefix 是本机派生密钥的前缀。
	FallbackSecretPrefix = "zcode-credential-fallback"
)

// ErrInvalidEnvelope 表示密文格式或认证标签无效。
var ErrInvalidEnvelope = errors.New("zcode 凭据密文无效")

// IsEncrypted 判断值是否带加密前缀。
func IsEncrypted(value string) bool {
	return strings.HasPrefix(value, "enc:")
}

// ResolveSecret 返回解密密钥：显式环境变量优先，否则按平台/家目录/用户名派生。
func ResolveSecret(explicit, platform, homeDir, username string) string {
	if value := strings.TrimSpace(explicit); value != "" {
		return value
	}
	if strings.TrimSpace(username) == "" {
		username = "unknown"
	}
	return FallbackSecretPrefix + ":" + platform + ":" + homeDir + ":" + username
}

// DecryptValue 解密 enc:v1 / enc:v2:env 值；非加密值原样返回。
// 未知 enc: 前缀或无法解密的 v2:os 返回 false，调用方不得当作明文继续。
func DecryptValue(value, secret string) (string, bool) {
	if strings.HasPrefix(value, SystemPrefix) {
		return decryptV2Value(value, secret)
	}
	if strings.HasPrefix(value, EnvelopePrefix) {
		return decryptSealed(value[len(EnvelopePrefix):], sha256.Sum256([]byte(secret)))
	}
	if IsEncrypted(value) {
		return "", false
	}
	return value, true
}

// decryptV2Value 校验 v2 指纹后用 secret 派生的 key 解开 env 来源密文。
func decryptV2Value(value, secret string) (string, bool) {
	rest := strings.TrimPrefix(value, SystemPrefix)
	parts := strings.SplitN(rest, ":", 3)
	if len(parts) != 3 || parts[0] != "env" || len(parts[1]) != 24 || parts[2] == "" {
		return "", false
	}
	if !isLowerHex(parts[1]) {
		return "", false
	}
	key := sha256.Sum256([]byte(secret))
	fingerprint := sha256.Sum256(key[:])
	if hex.EncodeToString(fingerprint[:12]) != parts[1] {
		return "", false
	}
	return decryptSealed(parts[2], key)
}

func isLowerHex(value string) bool {
	for _, char := range value {
		switch {
		case char >= '0' && char <= '9':
		case char >= 'a' && char <= 'f':
		default:
			return false
		}
	}
	return true
}

// decryptSealed 解开 iv.tag.ciphertext（base64url）并用给定 key 验证 GCM 标签。
func decryptSealed(payload string, key [32]byte) (string, bool) {
	parts := strings.Split(payload, ".")
	if len(parts) != 3 {
		return "", false
	}
	nonce, err := base64.RawURLEncoding.DecodeString(parts[0])
	if err != nil || len(nonce) != 12 {
		return "", false
	}
	tag, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil || len(tag) != 16 {
		return "", false
	}
	ciphertext, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return "", false
	}
	block, err := aes.NewCipher(key[:])
	if err != nil {
		return "", false
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return "", false
	}
	combined := append(append([]byte(nil), ciphertext...), tag...)
	plaintext, err := gcm.Open(nil, nonce, combined, nil)
	if err != nil {
		return "", false
	}
	return string(plaintext), true
}
