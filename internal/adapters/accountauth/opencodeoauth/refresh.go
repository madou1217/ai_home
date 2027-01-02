package opencodeoauth

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"strings"
	"time"

	"github.com/madou1217/ai_home/application/accountcredentials"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
)

// ExpiresAt 返回 OpenCode OAuth 凭据的 access token 到期时间；静态 API Key 不刷新。
func (provider *Provider) ExpiresAt(credential accountapp.Credential) (time.Time, bool) {
	record, ok := parseOpenCodeOAuthRecord(credential)
	if !ok {
		return time.Time{}, false
	}
	if record.expires <= 0 {
		return time.Time{}, true
	}
	return time.UnixMilli(record.expires), true
}

// Refresh 使用官方 Console 的 refresh_token 交换新令牌，并保留账号身份元数据。
//
// 与官方 CLI 的 refresh 实现同源：POST {server}/auth/device/token，
// {"grant_type":"refresh_token","refresh_token":...,"client_id":"opencode-cli"}。
func (provider *Provider) Refresh(
	ctx context.Context,
	credential accountapp.Credential,
) (accountapp.Credential, error) {
	record, ok := parseOpenCodeOAuthRecord(credential)
	if !ok || strings.TrimSpace(record.refreshToken) == "" {
		return nil, accountcredentials.ErrCredentialNotRefreshable
	}
	server := strings.TrimSpace(record.server)
	if server == "" {
		server = defaultServer
	}
	response, err := postJSON(ctx, provider.client, strings.TrimSuffix(server, "/")+deviceTokenPath, map[string]any{
		"grant_type":    "refresh_token",
		"refresh_token": record.refreshToken,
		"client_id":     clientID,
	})
	if err != nil {
		return nil, errors.Join(accountcredentials.ErrRefreshUnavailable, err)
	}
	defer response.close()
	if response.status >= 500 || response.status == 429 || response.status == 408 {
		return nil, accountcredentials.ErrRefreshUnavailable
	}
	if response.status >= 400 {
		return nil, classifyRefreshFailure(response)
	}
	var payload deviceTokenPayload
	if err := decodePayload(response, &payload); err != nil {
		return nil, accountcredentials.ErrRefreshUnavailable
	}
	if !validSecret(payload.AccessToken) || payload.ExpiresIn <= 0 {
		return nil, accountcredentials.ErrRefreshRejected
	}
	nextRefresh := payload.RefreshToken
	if !validSecret(nextRefresh) {
		nextRefresh = record.refreshToken
	}
	updated := make(map[string]json.RawMessage, len(record.raw)+3)
	for key, value := range record.raw {
		updated[key] = value
	}
	updated["access"], _ = json.Marshal(payload.AccessToken)
	updated["refresh"], _ = json.Marshal(nextRefresh)
	updated["expires"], _ = json.Marshal(provider.clock().UTC().Add(time.Duration(payload.ExpiresIn) * time.Second).UnixMilli())
	encodedRecord, err := json.Marshal(updated)
	if err != nil {
		return nil, accountcredentials.ErrRefreshRejected
	}
	payloadDocument, err := json.Marshal(map[string]json.RawMessage{
		"auth": mustJSON(map[string]json.RawMessage{"opencode": encodedRecord}),
	})
	if err != nil {
		return nil, accountcredentials.ErrRefreshRejected
	}
	envelope, err := json.Marshal(map[string]json.RawMessage{"native_auth_json": payloadDocument})
	if err != nil {
		return nil, accountcredentials.ErrRefreshRejected
	}
	refreshed, _, err := nativeaccount.NewDecoder().Decode("opencode", envelope)
	if err != nil {
		return nil, accountcredentials.ErrRefreshRejected
	}
	return refreshed, nil
}

func mustJSON(value any) json.RawMessage {
	encoded, err := json.Marshal(value)
	if err != nil {
		return json.RawMessage("{}")
	}
	return encoded
}

func classifyRefreshFailure(response *httpResponse) error {
	raw, _ := io.ReadAll(io.LimitReader(response.body, maxBodyBytes))
	var failure deviceError
	if json.Unmarshal(raw, &failure) == nil {
		code := strings.ToLower(strings.TrimSpace(failure.Error))
		if failure.Error == "" {
			code = strings.ToLower(strings.TrimSpace(failure.ErrorDescription))
		}
		if strings.Contains(code, "invalid_grant") || strings.Contains(code, "revoked") ||
			response.status == 401 || response.status == 403 {
			return accountcredentials.ErrReauthenticationRequired
		}
	}
	if response.status == 401 || response.status == 403 {
		return accountcredentials.ErrReauthenticationRequired
	}
	return accountcredentials.ErrRefreshRejected
}

type opencodeOAuthRecord struct {
	raw          map[string]json.RawMessage
	access       string
	refreshToken string
	expires      int64
	server       string
}

func parseOpenCodeOAuthRecord(credential accountapp.Credential) (opencodeOAuthRecord, bool) {
	native, ok := credential.(*accountcore.NativeCredential)
	if !ok || native == nil || native.ProviderID() != providerID {
		return opencodeOAuthRecord{}, false
	}
	var document struct {
		Auth map[string]json.RawMessage `json:"auth"`
	}
	if json.Unmarshal(native.Payload(), &document) != nil || document.Auth == nil {
		return opencodeOAuthRecord{}, false
	}
	raw, ok := document.Auth["opencode"]
	if !ok {
		return opencodeOAuthRecord{}, false
	}
	fields := map[string]json.RawMessage{}
	if json.Unmarshal(raw, &fields) != nil {
		return opencodeOAuthRecord{}, false
	}
	var typ, access, refresh string
	var expires int64
	if json.Unmarshal(fields["type"], &typ) != nil || !strings.EqualFold(strings.TrimSpace(typ), "oauth") {
		return opencodeOAuthRecord{}, false
	}
	_ = json.Unmarshal(fields["access"], &access)
	_ = json.Unmarshal(fields["refresh"], &refresh)
	_ = json.Unmarshal(fields["expires"], &expires)
	server := ""
	if metadata := fields["metadata"]; len(metadata) > 0 {
		var meta struct {
			Server string `json:"server"`
		}
		if json.Unmarshal(metadata, &meta) == nil {
			server = strings.TrimSpace(meta.Server)
		}
	}
	return opencodeOAuthRecord{
		raw:          fields,
		access:       strings.TrimSpace(access),
		refreshToken: strings.TrimSpace(refresh),
		expires:      expires,
		server:       server,
	}, true
}
