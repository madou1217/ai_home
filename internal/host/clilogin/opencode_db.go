package clilogin

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/opencode/authdb"
)

// opencode v2 把登录态写进 opencode.db 的 credential 表（运行时也读同一份），
// 不再写 auth.json。登录产物按 CLI 自己的库读，AIH 不复制、不迁移。

// openCodeCredential 读取库里最新的 opencode 登录态；db 不存在时回落 auth.json（v1）。
func openCodeCredential(configDir string) ([]byte, error) {
	envelope, err := authdb.LatestEnvelope(context.Background(), configDir, time.Time{})
	if err == nil {
		return envelope, nil
	}
	if !errors.Is(err, authdb.ErrMissing) {
		return nil, err
	}
	return jsonFieldCredential("auth")(configDir)
}

// openCodeCredentialSince 只认登录开始之后写完的凭据行（或本次新写的 auth.json）。
func openCodeCredentialSince(configDir string, since time.Time) ([]byte, error) {
	envelope, err := authdb.LatestEnvelope(context.Background(), configDir, since)
	if err == nil {
		return envelope, nil
	}
	if !errors.Is(err, authdb.ErrMissing) {
		return nil, err
	}
	path := filepath.Join(configDir, "auth.json")
	if info, statErr := os.Stat(path); statErr == nil && info.ModTime().Add(2*time.Second).After(since) {
		return jsonFieldCredential("auth")(configDir)
	}
	return nil, ErrCredentialMissing
}
