package authdb

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// SyncRefreshedOAuth 把 Go 侧刷新的同账号令牌回写到官方 CLI 共享凭据库的
// 最新一行，避免 CLI 之后拿旧 refresh token 刷新失败。只更新同一
// metadata.accountID 的行，不创建、不删除、不改其它账号。
func SyncRefreshedOAuth(
	ctx context.Context,
	configDir string,
	accountID string,
	access string,
	refresh string,
	expires int64,
) error {
	accountID = strings.TrimSpace(accountID)
	access = strings.TrimSpace(access)
	if strings.TrimSpace(configDir) == "" || accountID == "" || access == "" {
		return nil
	}
	path := filepath.Join(configDir, "opencode.db")
	if _, err := os.Stat(path); err != nil {
		return nil
	}
	uri := (&url.URL{Scheme: "file", Path: path}).String() + "?mode=rw&_pragma=query_only(0)&_pragma=busy_timeout(3000)"
	db, err := sql.Open("sqlite", uri)
	if err != nil {
		return err
	}
	defer db.Close()
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer func() { _ = tx.Rollback() }()
	rows, err := tx.QueryContext(ctx, "select id, value from credential where integration_id='opencode'")
	if err != nil {
		return err
	}
	type candidate struct {
		id      string
		expires int64
		value   map[string]json.RawMessage
	}
	best := candidate{}
	for rows.Next() {
		var id, raw string
		if err := rows.Scan(&id, &raw); err != nil {
			continue
		}
		var value map[string]json.RawMessage
		if json.Unmarshal([]byte(raw), &value) != nil {
			continue
		}
		var metadata struct {
			AccountID string `json:"accountID"`
		}
		if rawMeta := value["metadata"]; len(rawMeta) > 0 {
			_ = json.Unmarshal(rawMeta, &metadata)
		}
		if strings.TrimSpace(metadata.AccountID) != accountID {
			continue
		}
		var rowExpires int64
		_ = json.Unmarshal(value["expires"], &rowExpires)
		if best.id == "" || rowExpires > best.expires {
			best = candidate{id: id, expires: rowExpires, value: value}
		}
	}
	if err := rows.Close(); err != nil {
		return err
	}
	if best.id == "" {
		return nil
	}
	if refresh != "" {
		best.value["refresh"], _ = json.Marshal(strings.TrimSpace(refresh))
	}
	best.value["access"], _ = json.Marshal(access)
	if expires > 0 {
		best.value["expires"], _ = json.Marshal(expires)
	}
	encoded, err := json.Marshal(best.value)
	if err != nil {
		return err
	}
	if _, err := tx.ExecContext(
		ctx,
		"update credential set value=?, time_updated=? where id=?",
		string(encoded),
		time.Now().UnixMilli(),
		best.id,
	); err != nil {
		return err
	}
	return tx.Commit()
}
