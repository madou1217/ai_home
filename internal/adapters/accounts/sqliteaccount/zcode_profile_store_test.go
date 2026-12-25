package sqliteaccount

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/zcodecred"
)

func readRawZcodeCredential(t *testing.T, store *Store, ref string) map[string]any {
	t.Helper()
	var document string
	err := store.db.QueryRowContext(context.Background(),
		`SELECT credential_json FROM account_credentials WHERE account_ref = ?`, ref,
	).Scan(&document)
	if err != nil {
		t.Fatalf("读取原始凭据失败: %v", err)
	}
	var decoded map[string]any
	if err := json.Unmarshal([]byte(document), &decoded); err != nil {
		t.Fatalf("解析原始凭据失败: %v", err)
	}
	return decoded
}

func zcodeUserInfoFromRaw(t *testing.T, raw map[string]any) string {
	t.Helper()
	native, _ := raw["native_auth_json"].(map[string]any)
	credentials, _ := native["credentials"].(map[string]any)
	value, _ := credentials["oauth:bigmodel:user_info"].(string)
	if value == "" {
		t.Fatalf("凭据缺少 user_info: %#v", credentials)
	}
	return value
}

func encryptRawZcodeUserInfo(t *testing.T, store *Store, ref string) {
	t.Helper()
	raw := readRawZcodeCredential(t, store, ref)
	plaintext := zcodeUserInfoFromRaw(t, raw)
	sealed, err := zcodecred.EncryptValue(plaintext, currentZcodeSecret())
	if err != nil {
		t.Fatalf("加密 user_info 失败: %v", err)
	}
	native := raw["native_auth_json"].(map[string]any)
	credentials := native["credentials"].(map[string]any)
	credentials["oauth:bigmodel:user_info"] = sealed
	encoded, err := json.Marshal(raw)
	if err != nil {
		t.Fatalf("编码凭据失败: %v", err)
	}
	if _, err := store.db.ExecContext(context.Background(),
		`UPDATE account_credentials SET credential_json = ? WHERE account_ref = ?`,
		string(encoded), ref,
	); err != nil {
		t.Fatalf("写入加密凭据失败: %v", err)
	}
}

func TestCompareAndSwapZcodeUserInfoUpdatesIdentityAndPreservesEncryption(t *testing.T) {
	ctx := context.Background()
	catalog, err := providers.NewCatalog(providers.BuiltinManifest())
	if err != nil {
		t.Fatalf("NewCatalog() error = %v", err)
	}
	store, err := Open(ctx, OpenOptions{AIHomeDir: t.TempDir(), Catalog: catalog})
	if err != nil {
		t.Fatalf("Open() error = %v", err)
	}
	defer store.Close()
	registrar, err := accountapp.NewRegistrar(catalog, store, func() time.Time {
		return time.UnixMilli(1_798_108_800_000).UTC()
	})
	if err != nil {
		t.Fatalf("NewRegistrar() error = %v", err)
	}
	account, err := registrar.Register(ctx, zcodeBigModelTestCredential(t), nil)
	if err != nil {
		t.Fatalf("注册 zcode 账号失败: %v", err)
	}
	ref := account.Ref().String()

	snapshot, err := store.GetCredentialSnapshot(ctx, account.Ref())
	if err != nil {
		t.Fatalf("读取凭据快照失败: %v", err)
	}
	merged := map[string]any{
		"id":          "23701694489963901",
		"username":    "MeaDeo",
		"displayName": "MeaDeo",
		"user_id":     "23701694489963901",
		"email":       "ma****17@126.com",
		"rawProfile": map[string]any{
			"email":                 "ma****17@126.com",
			"name":                  "MeaDeo",
			"phoneNumber":           "185****5206",
			"zcodeProfileFetchedAt": int64(1_798_108_900_000),
			"user_id":               "23701694489963901",
		},
	}
	ok, err := store.CompareAndSwapZcodeUserInfo(ctx, account.Ref(), snapshot.UpdatedAt(), merged)
	if err != nil || !ok {
		t.Fatalf("CompareAndSwapZcodeUserInfo() = (%v, %v), want (true, nil)", ok, err)
	}
	email, phone, nickname, displayName := readAccountIdentityRow(t, store, ref)
	if email != "ma****17@126.com" || phone != "185****5206" || nickname != "MeaDeo" || displayName != "MeaDeo" {
		t.Fatalf("补全后身份 = (%q, %q, %q, %q)", email, phone, nickname, displayName)
	}

	// 过期版本必须拒绝（CAS）。
	stale := snapshot
	if ok, err := store.CompareAndSwapZcodeUserInfo(ctx, account.Ref(), stale.UpdatedAt(), merged); ok || !errors.Is(err, accountapp.ErrCredentialConflict) {
		t.Fatalf("过期版本 CAS = (%v, %v), want conflict", ok, err)
	}

	// 原 user_info 是 enc:v1 密文时，写回必须继续加密。
	encryptRawZcodeUserInfo(t, store, ref)
	rawBefore := readRawZcodeCredential(t, store, ref)
	if value := zcodeUserInfoFromRaw(t, rawBefore); !strings.HasPrefix(value, zcodecred.EnvelopePrefix) {
		t.Fatalf("准备阶段 user_info 不是密文: %q", value)
	}
	snapshot, err = store.GetCredentialSnapshot(ctx, account.Ref())
	if err != nil {
		t.Fatalf("读取加密后凭据快照失败: %v", err)
	}
	merged["rawProfile"].(map[string]any)["phoneNumber"] = "131****1636"
	ok, err = store.CompareAndSwapZcodeUserInfo(ctx, account.Ref(), snapshot.UpdatedAt(), merged)
	if err != nil || !ok {
		t.Fatalf("加密场景 CompareAndSwapZcodeUserInfo() = (%v, %v), want (true, nil)", ok, err)
	}
	rawAfter := readRawZcodeCredential(t, store, ref)
	stored := zcodeUserInfoFromRaw(t, rawAfter)
	if !strings.HasPrefix(stored, zcodecred.EnvelopePrefix) {
		t.Fatalf("写回后 user_info 退化成明文: %q", stored)
	}
	plaintext, valid := zcodecred.DecryptValue(stored, currentZcodeSecret())
	if !valid || !strings.Contains(plaintext, "131****1636") {
		t.Fatalf("写回密文无法解密或缺少新手机号: valid=%v plaintext=%q", valid, plaintext)
	}
	if _, phone, _, _ := readAccountIdentityRow(t, store, ref); phone != "131****1636" {
		t.Fatalf("加密写回后 phone = %q, want 131****1636", phone)
	}
}
