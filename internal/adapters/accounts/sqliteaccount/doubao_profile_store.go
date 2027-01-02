package sqliteaccount

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
)

// UpdateDoubaoDisplayName 更新豆包原生凭据信封中的 session.displayName，并同步刷新 account_identities。
//
// 只更新展示名字段，不触碰 subject、keychainSnapshot、files、libraryFiles 或 credential_ref，
// 保证账号路由标识（account_ref）与隔离会话快照 100% 稳定。若展示名已一致则幂等返回 false。
func (store *Store) UpdateDoubaoDisplayName(
	ctx context.Context,
	accountRef accountcore.AccountRef,
	displayName string,
) (bool, error) {
	name := strings.TrimSpace(displayName)
	if store == nil || store.db == nil || ctx == nil || !accountRef.IsValid() || name == "" {
		return false, accountapp.ErrInvalidCredentialReplacement
	}
	store.routingWrites.Lock()
	defer store.routingWrites.Unlock()

	tx, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开始豆包展示名更新事务失败: %w", err)
	}
	defer func() { _ = tx.Rollback() }()

	var providerID, document string
	var updatedAtMS int64
	err = tx.QueryRowContext(ctx, `SELECT a.provider_id, c.credential_json, c.updated_at_ms
		  FROM account_credentials AS c
		  INNER JOIN accounts AS a ON a.account_ref = c.account_ref
		 WHERE c.account_ref = ?
		 LIMIT 1`, accountRef.String()).Scan(&providerID, &document, &updatedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, accountapp.ErrCredentialNotFound
	}
	if err != nil {
		return false, fmt.Errorf("读取豆包凭据失败: %w", err)
	}
	if providerID != "doubao" {
		return false, accountapp.ErrInvalidCredentialReplacement
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(document), &root); err != nil {
		return false, fmt.Errorf("豆包凭据信封无效: %w", err)
	}
	rawNative, exists := root["native_auth_json"]
	if !exists {
		return false, fmt.Errorf("豆包凭据缺少原生信封")
	}
	var native map[string]json.RawMessage
	if err := json.Unmarshal(rawNative, &native); err != nil {
		return false, fmt.Errorf("豆包原生信封无效: %w", err)
	}

	target := native
	hasSession := false
	if rawSession, ok := native["session"]; ok && len(rawSession) > 0 {
		var session map[string]json.RawMessage
		if json.Unmarshal(rawSession, &session) == nil && session != nil {
			target = session
			hasSession = true
		}
	}

	if existingRaw, ok := target["displayName"]; ok {
		var existing string
		if json.Unmarshal(existingRaw, &existing) == nil && strings.TrimSpace(existing) == name {
			return false, nil
		}
	}
	encodedName, err := json.Marshal(name)
	if err != nil {
		return false, fmt.Errorf("编码豆包展示名失败: %w", err)
	}
	target["displayName"] = encodedName

	if hasSession {
		encodedSession, err := json.Marshal(target)
		if err != nil {
			return false, fmt.Errorf("编码豆包会话字段失败: %w", err)
		}
		native["session"] = encodedSession
	}
	encodedNative, err := json.Marshal(native)
	if err != nil {
		return false, fmt.Errorf("编码豆包原生信封失败: %w", err)
	}
	root["native_auth_json"] = encodedNative
	nextDocument, err := json.Marshal(root)
	if err != nil {
		return false, fmt.Errorf("编码豆包凭据文档失败: %w", err)
	}

	nextUpdatedAtMS := time.Now().UTC().UnixMilli()
	if nextUpdatedAtMS <= updatedAtMS {
		nextUpdatedAtMS = updatedAtMS + 1
	}
	result, err := tx.ExecContext(ctx,
		`UPDATE account_credentials
		    SET credential_json = ?, updated_at_ms = ?
		  WHERE account_ref = ? AND updated_at_ms = ?`,
		string(nextDocument), nextUpdatedAtMS, accountRef.String(), updatedAtMS,
	)
	if isConstraintError(err) {
		return false, accountapp.ErrCredentialConflict
	}
	if err != nil {
		return false, fmt.Errorf("写回豆包凭据失败: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("读取豆包凭据写回结果失败: %w", err)
	}
	if affected != 1 {
		return false, accountapp.ErrCredentialConflict
	}
	if err := tx.Commit(); err != nil {
		return false, fmt.Errorf("提交豆包展示名更新事务失败: %w", err)
	}
	_ = store.RefreshAccountIdentity(context.WithoutCancel(ctx), accountRef.String())
	return true, nil
}
