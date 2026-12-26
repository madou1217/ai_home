package clilogin

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "modernc.org/sqlite"
)

// opencode v2 把登录态写进 opencode.db 的 credential 表（运行时也读同一份），
// 不再写 auth.json。登录产物就按 CLI 自己的库读，AIH 不复制、不迁移。
//
// 读取必须限定在"本次登录期间写完"的行：库里可能已有其它账号/旧代副本，
// 把旧行当成这次登录的产物会注册错账号。

// openCodeCredential 读取库里最新一行的 opencode 登录态；db 不存在时回落 auth.json（v1）。
func openCodeCredential(configDir string) ([]byte, error) {
	envelope, err := openCodeCredentialRow(configDir, time.Time{})
	if err == nil {
		return envelope, nil
	}
	if !errors.Is(err, ErrCredentialMissing) {
		return nil, err
	}
	return jsonFieldCredential("auth")(configDir)
}

// openCodeCredentialSince 只认登录开始之后写完的凭据行（或本次新写的 auth.json）。
func openCodeCredentialSince(configDir string, since time.Time) ([]byte, error) {
	envelope, err := openCodeCredentialRow(configDir, since)
	if err == nil {
		return envelope, nil
	}
	if !errors.Is(err, ErrCredentialMissing) {
		return nil, err
	}
	path := filepath.Join(configDir, "auth.json")
	if info, statErr := os.Stat(path); statErr == nil && info.ModTime().Add(2*time.Second).After(since) {
		return jsonFieldCredential("auth")(configDir)
	}
	return nil, ErrCredentialMissing
}

// openCodeCredentialRow 从 opencode.db 取一条凭据行并包成 nativeaccount envelope。
func openCodeCredentialRow(configDir string, since time.Time) ([]byte, error) {
	path := filepath.Join(configDir, "opencode.db")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrCredentialMissing
		}
		return nil, err
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String() +
		"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return nil, err
	}
	defer db.Close()

	query := "select value from credential where integration_id='opencode'"
	args := []any{}
	if !since.IsZero() {
		query += " and time_updated >= ?"
		args = append(args, since.UnixMilli()-2000)
	}
	query += " order by time_updated desc limit 1"
	var raw string
	if err := db.QueryRow(query, args...).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrCredentialMissing
		}
		return nil, fmt.Errorf("读取 opencode 凭据库失败: %w", err)
	}
	var value json.RawMessage
	if err := json.Unmarshal([]byte(raw), &value); err != nil || len(value) == 0 {
		return nil, ErrCredentialMissing
	}
	auth, err := json.Marshal(map[string]json.RawMessage{"opencode": value})
	if err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]json.RawMessage{"auth": auth})
	if err != nil {
		return nil, err
	}
	return json.Marshal(map[string]json.RawMessage{"native_auth_json": payload})
}
