package authdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"net/url"
	"os"
	"path/filepath"
	"strings"
)

// FreshestAccessForAccount 只读共享 opencode.db，返回官方 CLI 最近一次为
// 同一上游账号（metadata.accountID）写入的 access token 与过期时间。
//
// 这是同账号同步，不跨账号读取或写入凭据：AIH 的账号凭据可能落后于 CLI
// 自己刷新后的 active 行，relay 直接使用旧 token 会得到 401。
func FreshestAccessForAccount(
	ctx context.Context,
	configDir string,
	accountID string,
) (string, int64, bool) {
	accountID = strings.TrimSpace(accountID)
	if strings.TrimSpace(configDir) == "" || accountID == "" {
		return "", 0, false
	}
	path := filepath.Join(configDir, "opencode.db")
	if _, err := os.Stat(path); err != nil {
		return "", 0, false
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String() +
		"?mode=ro&_pragma=query_only(1)&_pragma=busy_timeout(3000)"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return "", 0, false
	}
	defer db.Close()
	rows, err := db.QueryContext(ctx, "select value from credential where integration_id='opencode'")
	if err != nil {
		return "", 0, false
	}
	defer rows.Close()
	bestToken := ""
	var bestExpires int64
	for rows.Next() {
		var raw string
		if err := rows.Scan(&raw); err != nil {
			continue
		}
		var value struct {
			Type     string `json:"type"`
			Access   string `json:"access"`
			Expires  int64  `json:"expires"`
			Metadata struct {
				AccountID string `json:"accountID"`
			} `json:"metadata"`
		}
		if json.Unmarshal([]byte(raw), &value) != nil {
			continue
		}
		if !strings.EqualFold(strings.TrimSpace(value.Type), "oauth") ||
			strings.TrimSpace(value.Metadata.AccountID) != accountID ||
			strings.TrimSpace(value.Access) == "" {
			continue
		}
		if bestToken == "" || value.Expires > bestExpires {
			bestToken = strings.TrimSpace(value.Access)
			bestExpires = value.Expires
		}
	}
	if err := rows.Err(); err != nil && !errors.Is(err, sql.ErrNoRows) {
		return "", 0, false
	}
	return bestToken, bestExpires, bestToken != ""
}
