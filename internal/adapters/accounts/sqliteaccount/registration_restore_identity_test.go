package sqliteaccount

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"strings"
	"testing"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
)

func zcodeBigModelTestCredential(t *testing.T) accountapp.Credential {
	t.Helper()
	header := base64.RawURLEncoding.EncodeToString([]byte(`{"alg":"HS512","typ":"JWT"}`))
	payload := base64.RawURLEncoding.EncodeToString([]byte(
		`{"user_id":"23701694489963901","sub":"23701694489963901","iat":1700000000}`,
	))
	jwt := header + "." + payload + ".signature"
	userInfo := `{"id":"23701694489963901","username":"MeaDeo","displayName":"MeaDeo","user_id":"23701694489963901","email":"ma****17@126.com","rawProfile":{"email":"ma****17@126.com","name":"MeaDeo"}}`
	native, err := json.Marshal(map[string]any{
		"credentials": map[string]any{
			"oauth:active_provider":       "bigmodel",
			"oauth:bigmodel:access_token": "bigmodel-access-token",
			"oauth:bigmodel:user_info":    userInfo,
			"zcodejwttoken":               jwt,
		},
	})
	if err != nil {
		t.Fatalf("marshal native auth error = %v", err)
	}
	envelope, err := json.Marshal(map[string]json.RawMessage{"native_auth_json": native})
	if err != nil {
		t.Fatalf("marshal envelope error = %v", err)
	}
	credential, _, err := nativeaccount.NewDecoder().Decode("zcode", envelope)
	if err != nil {
		t.Fatalf("Decode(zcode) error = %v", err)
	}
	return credential
}

func readAccountIdentityRow(t *testing.T, store *Store, accountRef string) (email, phone, nickname, displayName string) {
	t.Helper()
	err := store.db.QueryRowContext(context.Background(),
		`SELECT email, phone, nickname, display_name FROM account_identities WHERE account_ref = ?`,
		accountRef,
	).Scan(&email, &phone, &nickname, &displayName)
	if err != nil {
		t.Fatalf("读取 account_identities(%s) error = %v", accountRef, err)
	}
	return email, phone, nickname, displayName
}

func TestRegisterNewRestoresTombstonedZcodeIdentityAndRefreshesIdentity(t *testing.T) {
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

	now := time.UnixMilli(1_798_108_800_000).UTC()
	registrar, err := accountapp.NewRegistrar(catalog, store, func() time.Time { return now })
	if err != nil {
		t.Fatalf("NewRegistrar() error = %v", err)
	}
	credential := zcodeBigModelTestCredential(t)

	first, err := registrar.Register(ctx, credential, nil)
	if err != nil {
		t.Fatalf("首次注册 error = %v", err)
	}

	if err := store.DeleteAccount(ctx, first.Ref()); err != nil {
		t.Fatalf("DeleteAccount() error = %v", err)
	}
	if tombstoned, err := store.IsAccountTombstoned(ctx, first.Ref().String()); err != nil || !tombstoned {
		t.Fatalf("删除后墓碑 = (%v, %v), want true", tombstoned, err)
	}

	// 显式重新登录/导入必须能恢复曾被删除的同一身份（旧实现卡在 guard_tombstoned_account_insert）。
	restored, err := registrar.Register(ctx, credential, nil)
	if err != nil {
		t.Fatalf("显式重新注册恢复失败: %v", err)
	}
	if restored.Ref() != first.Ref() {
		t.Fatalf("恢复账号 ref = %s, want %s", restored.Ref(), first.Ref())
	}
	if tombstoned, err := store.IsAccountTombstoned(ctx, restored.Ref().String()); err != nil || tombstoned {
		t.Fatalf("恢复后墓碑 = (%v, %v), want false", tombstoned, err)
	}
	if _, err := store.GetByRef(ctx, restored.Ref()); err != nil {
		t.Fatalf("恢复后的账号不可读: %v", err)
	}
	email, _, nickname, displayName := readAccountIdentityRow(t, store, restored.Ref().String())
	if email != "ma****17@126.com" || nickname != "MeaDeo" || displayName != "MeaDeo" {
		t.Fatalf("恢复后身份 = (%q, %q, %q), want (ma****17@126.com, MeaDeo, MeaDeo)", email, nickname, displayName)
	}

	// 触发器仍必须拦住绕过显式注册路径的直接 SQL 写入（自动扫描/脚本不能复活已删账号）。
	if err := store.DeleteAccount(ctx, restored.Ref()); err != nil {
		t.Fatalf("再次 DeleteAccount() error = %v", err)
	}
	_, err = store.db.ExecContext(ctx,
		`INSERT INTO accounts (account_ref, provider_id, cli_account_id, enabled, created_at_ms, updated_at_ms)
		 VALUES (?, 'zcode', 99, 1, 1, 1)`,
		restored.Ref().String(),
	)
	if err == nil || !strings.Contains(err.Error(), "account_tombstoned") {
		t.Fatalf("直接 INSERT 墓碑账号 err = %v, want account_tombstoned", err)
	}
}
