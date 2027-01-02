package aihserver

import (
	"context"
	"encoding/json"
	"path/filepath"
	"strings"
	"time"

	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/opencode/authdb"
	"github.com/madou1217/ai_home/internal/adapters/opencode/clientidentity"
	"github.com/madou1217/ai_home/internal/transport/http/opencoderelay"
	"github.com/madou1217/ai_home/internal/transport/http/relaycore"
)

// newOpenCodeRelayProvider 构造带自动指纹与同账号 CLI 凭据同步的 opencode
// 透传通道。版本号自动探测本机官方 CLI；CLI 共享凭据库里若已有同账号、
// 更新一代的 access token，则优先使用它，避免 AIH 旧副本 401。
func newOpenCodeRelayProvider(build relayBuildContext) relaycore.Provider {
	var tokenResolver func(accountapp.Credential) (string, bool)
	if configDir := strings.TrimSpace(build.HostHomeDir); configDir != "" {
		dataDir := filepath.Join(configDir, ".local", "share", "opencode")
		tokenResolver = func(credential accountapp.Credential) (string, bool) {
			native, ok := credential.(*accountcore.NativeCredential)
			if !ok || native == nil {
				return "", false
			}
			accountID, credentialExpires, found := opencodeCredentialAccount(native)
			if !found {
				return "", false
			}
			ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
			defer cancel()
			token, rowExpires, ok := authdb.FreshestAccessForAccount(ctx, dataDir, accountID)
			if !ok || strings.TrimSpace(token) == "" {
				return "", false
			}
			if credentialExpires > 0 && rowExpires > 0 && rowExpires < credentialExpires {
				return "", false
			}
			return token, true
		}
	}
	return opencoderelay.NewProviderWithOptions(opencoderelay.Options{
		Version:       clientidentity.Detect(),
		TokenResolver: tokenResolver,
	})
}

func opencodeCredentialAccount(native *accountcore.NativeCredential) (string, int64, bool) {
	if native == nil {
		return "", 0, false
	}
	var document struct {
		Auth map[string]struct {
			Type     string `json:"type"`
			Access   string `json:"access"`
			Expires  int64  `json:"expires"`
			Metadata struct {
				AccountID string `json:"accountID"`
			} `json:"metadata"`
		} `json:"auth"`
	}
	if json.Unmarshal(native.Payload(), &document) != nil {
		return "", 0, false
	}
	record, ok := document.Auth["opencode"]
	if !ok || !strings.EqualFold(strings.TrimSpace(record.Type), "oauth") {
		return "", 0, false
	}
	accountID := strings.TrimSpace(record.Metadata.AccountID)
	if accountID == "" {
		return "", 0, false
	}
	return accountID, record.Expires, true
}
