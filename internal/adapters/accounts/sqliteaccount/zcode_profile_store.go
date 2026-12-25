package sqliteaccount

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/zcodecred"
)

// CompareAndSwapZcodeUserInfo 按 updated_at compare-and-swap 写入 zcode bigmodel 的 user_info。
//
// 只更新原生凭据信封里的 oauth:bigmodel:user_info，其他凭据字段原样保留；若原值是
// enc:v1 密文则继续加密写回，不把明文身份落库。提交后立即重新解析 account_identities，
// 让身份补全（手机号/邮箱）马上反映到账号读模型。
func (store *Store) CompareAndSwapZcodeUserInfo(
	ctx context.Context,
	accountRef accountcore.AccountRef,
	expectedUpdatedAt time.Time,
	userInfo map[string]any,
) (bool, error) {
	if store == nil || store.db == nil || ctx == nil || !accountRef.IsValid() || userInfo == nil {
		return false, accountapp.ErrInvalidCredentialReplacement
	}
	expectedMS := expectedUpdatedAt.UTC().UnixMilli()
	store.routingWrites.Lock()
	defer store.routingWrites.Unlock()
	transaction, err := store.db.BeginTx(ctx, nil)
	if err != nil {
		return false, fmt.Errorf("开始 zcode 身份写回事务失败: %w", err)
	}
	defer func() { _ = transaction.Rollback() }()

	var providerID, document string
	var updatedAtMS int64
	err = transaction.QueryRowContext(ctx, `SELECT a.provider_id, c.credential_json, c.updated_at_ms
		  FROM account_credentials AS c
		  INNER JOIN accounts AS a ON a.account_ref = c.account_ref
		 WHERE c.account_ref = ?
		 LIMIT 1`, accountRef.String()).Scan(&providerID, &document, &updatedAtMS)
	if errors.Is(err, sql.ErrNoRows) {
		return false, accountapp.ErrCredentialNotFound
	}
	if err != nil {
		return false, fmt.Errorf("读取 zcode 凭据失败: %w", err)
	}
	if providerID != "zcode" {
		return false, accountapp.ErrInvalidCredentialReplacement
	}
	if updatedAtMS != expectedMS {
		return false, accountapp.ErrCredentialConflict
	}

	var root map[string]json.RawMessage
	if err := json.Unmarshal([]byte(document), &root); err != nil {
		return false, fmt.Errorf("zcode 凭据信封无效: %w", err)
	}
	rawNative, exists := root["native_auth_json"]
	if !exists {
		return false, fmt.Errorf("zcode 凭据缺少原生信封")
	}
	var native map[string]json.RawMessage
	if err := json.Unmarshal(rawNative, &native); err != nil {
		return false, fmt.Errorf("zcode 原生信封无效: %w", err)
	}
	var credentials map[string]json.RawMessage
	if err := json.Unmarshal(native["credentials"], &credentials); err != nil || credentials == nil {
		return false, fmt.Errorf("zcode 凭据结构无效")
	}
	encrypted := false
	if rawUserInfo, exists := credentials["oauth:bigmodel:user_info"]; exists {
		var current string
		if json.Unmarshal(rawUserInfo, &current) == nil {
			encrypted = zcodecred.IsEncrypted(current)
		}
	}
	encodedUserInfo, err := json.Marshal(userInfo)
	if err != nil {
		return false, fmt.Errorf("编码 zcode user_info 失败: %w", err)
	}
	stored := string(encodedUserInfo)
	if encrypted {
		sealed, sealErr := zcodecred.EncryptValue(stored, currentZcodeSecret())
		if sealErr != nil {
			return false, fmt.Errorf("加密 zcode user_info 失败: %w", sealErr)
		}
		stored = sealed
	}
	rawStored, err := json.Marshal(stored)
	if err != nil {
		return false, fmt.Errorf("编码 zcode user_info 字段失败: %w", err)
	}
	credentials["oauth:bigmodel:user_info"] = rawStored
	encodedCredentials, err := json.Marshal(credentials)
	if err != nil {
		return false, fmt.Errorf("编码 zcode 凭据字段失败: %w", err)
	}
	native["credentials"] = encodedCredentials
	encodedNative, err := json.Marshal(native)
	if err != nil {
		return false, fmt.Errorf("编码 zcode 原生信封失败: %w", err)
	}
	root["native_auth_json"] = encodedNative
	nextDocument, err := json.Marshal(root)
	if err != nil {
		return false, fmt.Errorf("编码 zcode 凭据文档失败: %w", err)
	}

	nextUpdatedAtMS := time.Now().UTC().UnixMilli()
	if nextUpdatedAtMS <= updatedAtMS {
		nextUpdatedAtMS = updatedAtMS + 1
	}
	result, err := transaction.ExecContext(ctx,
		`UPDATE account_credentials
		    SET credential_json = ?, updated_at_ms = ?
		  WHERE account_ref = ? AND updated_at_ms = ?`,
		string(nextDocument), nextUpdatedAtMS, accountRef.String(), updatedAtMS,
	)
	if isConstraintError(err) {
		return false, accountapp.ErrCredentialConflict
	}
	if err != nil {
		return false, fmt.Errorf("写回 zcode 凭据失败: %w", err)
	}
	affected, err := result.RowsAffected()
	if err != nil {
		return false, fmt.Errorf("读取 zcode 凭据写回结果失败: %w", err)
	}
	if affected != 1 {
		return false, accountapp.ErrCredentialConflict
	}
	if err := transaction.Commit(); err != nil {
		return false, fmt.Errorf("提交 zcode 身份写回事务失败: %w", err)
	}
	_ = store.RefreshAccountIdentity(context.WithoutCancel(ctx), accountRef.String())
	return true, nil
}
