// Package authstore 让 opencode v2 的共享凭据库跟随本次启动的 AIH 账号。
//
// opencode ≥2 把 OAuth 凭据存在 opencode.db 的 credential 表。本包只做两件事：
//   - 以只读方式在库里按 metadata.accountID 认领"属于该账号"的那一行；
//   - 调用 CLI 自己的 auth switch 把该行设为 active。
//
// 它不 import、不 logout、不写任何凭据：凭据库的写入方只有官方 CLI 自己
// （opencode auth login）。AIH 侧不复制、不迁移 token；库里没有该账号的行时
// 明确失败并提示用官方 CLI 登录，而不是替用户造一行。
package authstore

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// ErrUnsupportedCredential 表示 AIH 凭据不是 opencode 的 OAuth 形状（没有可认领的身份）。
var ErrUnsupportedCredential = errors.New("opencode 凭据不是 OAuth 形状，无法认领 CLI 凭据行")

// ErrRowMissing 表示 CLI 凭据库里没有该账号的凭据行。
var ErrRowMissing = errors.New("opencode CLI 凭据库里没有该账号的登录凭据")

const (
	integrationID = "opencode"
	commandLimit  = 30 * time.Second
)

// Snapshot 只承载"认领身份"所需的事实；token 一律不出本包，也不参与写入。
type Snapshot struct {
	AccountID string
	Email     string
}

// SnapshotFromCredential 解析 AIH 的 native_auth_json 凭据（{"auth":{"opencode":…}}）。
func SnapshotFromCredential(payload []byte) (Snapshot, error) {
	var document struct {
		Auth map[string]json.RawMessage `json:"auth"`
	}
	if err := json.Unmarshal(payload, &document); err != nil || document.Auth == nil {
		return Snapshot{}, ErrUnsupportedCredential
	}
	raw, found := document.Auth[integrationID]
	if !found {
		return Snapshot{}, ErrUnsupportedCredential
	}
	var value struct {
		Type     string `json:"type"`
		Metadata struct {
			AccountID string `json:"accountID"`
			Email     string `json:"email"`
		} `json:"metadata"`
	}
	if err := json.Unmarshal(raw, &value); err != nil {
		return Snapshot{}, ErrUnsupportedCredential
	}
	if !strings.EqualFold(strings.TrimSpace(value.Type), "oauth") || value.Metadata.AccountID == "" {
		return Snapshot{}, ErrUnsupportedCredential
	}
	return Snapshot{AccountID: value.Metadata.AccountID, Email: value.Metadata.Email}, nil
}

// Runner 执行 opencode 的 auth 子命令；Binary 是已解析的可执行文件。
type Runner struct {
	Binary  string
	Env     []string
	Timeout time.Duration
}

// EnsureActive 认领该账号在 CLI 凭据库里的行，并把它设为 active，返回凭据行 ID。
//
// 只读 + switch，不写凭据：同一账号在库里留下多代副本时取过期时间最晚的一代。
// 库里没有该账号的行时返回 ErrRowMissing，由调用方提示用户用官方 CLI 登录。
func (runner Runner) EnsureActive(ctx context.Context, snapshot Snapshot) (string, error) {
	binary := strings.TrimSpace(runner.Binary)
	if binary == "" {
		return "", fmt.Errorf("opencode CLI 未找到，无法切换账号")
	}
	if strings.TrimSpace(snapshot.AccountID) == "" {
		return "", ErrUnsupportedCredential
	}
	rows, err := runner.export(ctx, binary)
	if err != nil {
		return "", err
	}
	row, found := freshestRow(rowsForAccount(rows, snapshot.AccountID))
	if !found {
		return "", ErrRowMissing
	}
	if row.Active {
		return row.ID, nil
	}
	if _, err := runner.run(ctx, binary, "--standalone", "auth", "switch", integrationID, row.ID); err != nil {
		return "", fmt.Errorf("切换 opencode 账号失败: %w", err)
	}
	return row.ID, nil
}

type credentialRow struct {
	ID     string `json:"id"`
	Active bool   `json:"active"`
	Value  struct {
		Expires  int64 `json:"expires"`
		Metadata struct {
			AccountID string `json:"accountID"`
		} `json:"metadata"`
	} `json:"value"`
}

// rowsForAccount 返回 metadata.accountID 匹配的凭据行。
func rowsForAccount(rows []credentialRow, accountID string) []credentialRow {
	accountID = strings.TrimSpace(accountID)
	matched := make([]credentialRow, 0, len(rows))
	for _, row := range rows {
		if strings.TrimSpace(row.Value.Metadata.AccountID) == accountID {
			matched = append(matched, row)
		}
	}
	return matched
}

// freshestRow 选过期时间最晚的一行：同一账号可能在库里留下多代副本，
// 只有最新一代的 token 还能用。
func freshestRow(rows []credentialRow) (credentialRow, bool) {
	var best credentialRow
	found := false
	for _, row := range rows {
		if !found || row.Value.Expires > best.Value.Expires {
			best = row
			found = true
		}
	}
	return best, found
}

func (runner Runner) export(ctx context.Context, binary string) ([]credentialRow, error) {
	output, err := runner.run(ctx, binary, "--standalone", "auth", "export", integrationID)
	if err != nil {
		return nil, fmt.Errorf("读取 opencode 凭据库失败: %w", err)
	}
	rows := make([]credentialRow, 0, 4)
	if len(bytes.TrimSpace(output)) == 0 {
		return rows, nil
	}
	if err := json.Unmarshal(output, &rows); err != nil {
		return nil, fmt.Errorf("解析 opencode 凭据库失败: %w", err)
	}
	return rows, nil
}

// run 执行一次 auth 命令；环境只保留宿主基础变量，避免继承本次会话的投影/出口。
func (runner Runner) run(ctx context.Context, binary string, args ...string) ([]byte, error) {
	timeout := runner.Timeout
	if timeout <= 0 {
		timeout = commandLimit
	}
	commandCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	command := exec.CommandContext(commandCtx, binary, args...)
	command.Env = sanitizedEnv(runner.Env)
	var stdout, stderr bytes.Buffer
	command.Stdout = &stdout
	command.Stderr = &stderr
	if err := command.Run(); err != nil {
		reason := strings.TrimSpace(stderr.String())
		if reason == "" {
			reason = err.Error()
		}
		return nil, errors.New(reason)
	}
	return stdout.Bytes(), nil
}

// sanitizedEnv 去掉会改变 CLI 身份与配置的变量，只留下执行命令所需的宿主基础环境。
func sanitizedEnv(base []string) []string {
	if len(base) == 0 {
		base = os.Environ()
	}
	kept := make([]string, 0, len(base))
	for _, entry := range base {
		name, _, found := strings.Cut(entry, "=")
		if !found {
			continue
		}
		switch {
		case name == "HOME", name == "PATH", name == "TMPDIR", name == "SHELL",
			name == "LANG", name == "LC_ALL", name == "USER", name == "LOGNAME":
			kept = append(kept, entry)
		}
	}
	return kept
}
