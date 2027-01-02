// Package authdb 只读 opencode v2 的共享凭据库。
//
// opencode ≥2 把登录态写进 $XDG_DATA_HOME/opencode/opencode.db 的 credential 表，
// 运行时也读同一份。AIH 只读取 CLI 自己写的行，不复制、不迁移凭据。
package authdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"os"
	"path/filepath"
	"time"

	_ "github.com/madou1217/ai_home/internal/adapters/sqlitemutex"
	_ "modernc.org/sqlite"
)

// ErrMissing 表示凭据库里没有可用的登录行。
var ErrMissing = errors.New("opencode 凭据库里没有可用的登录行")

// LatestEnvelope 返回 opencode 登录凭据的 native_auth_json envelope。
//
// since 非零时只接受该时间之后写过的行（登录作业用它排除旧行）；候选里取过期
// 时间最晚的一代。
func LatestEnvelope(ctx context.Context, configDir string, since time.Time) ([]byte, error) {
	path := filepath.Join(configDir, "opencode.db")
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, ErrMissing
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
		// 2s 容差：CLI 写入时间与本进程时钟可能有毫秒级偏差。
		query += " and time_updated >= ?"
		args = append(args, since.UnixMilli()-2000)
	}
	query += " order by json_extract(value, '$.expires') desc, time_updated desc limit 1"
	var raw string
	if err := db.QueryRowContext(ctx, query, args...).Scan(&raw); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, ErrMissing
		}
		return nil, fmt.Errorf("读取 opencode 凭据库失败: %w", err)
	}
	var value json.RawMessage
	if err := json.Unmarshal([]byte(raw), &value); err != nil || len(value) == 0 {
		return nil, ErrMissing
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
