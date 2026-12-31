package backupaccounts

import (
	"bytes"
	"encoding/json"
	"errors"

	"github.com/madou1217/ai_home/internal/adapters/accounts/portableaccount"
)

// DecodeImportDocument accepts both canonical string environments and the
// scalar metadata in public v1 exports. Native credentials remain authoritative;
// only known Codex flat OAuth fields are promoted to a native artifact envelope.
func DecodeImportDocument(raw []byte) (Request, error) {
	var wire struct {
		CompatibilityProjection bool   `json:"compatibilityProjection"`
		Kind                    string `json:"kind"`
		Version                 int    `json:"version"`
		Accounts                []struct {
			Provider     string                     `json:"provider"`
			AccountRef   string                     `json:"accountRef"`
			CLIAccountID string                     `json:"cliAccountId"`
			Status       string                     `json:"status"`
			Env          map[string]json.RawMessage `json:"env"`
			NativeAuth   json.RawMessage            `json:"nativeAuth"`
		} `json:"accounts"`
	}
	if err := json.Unmarshal(raw, &wire); err != nil {
		return Request{}, errors.New("invalid_account_document")
	}
	result := Request{CompatibilityProjection: wire.CompatibilityProjection, Kind: wire.Kind, Version: wire.Version}
	for _, source := range wire.Accounts {
		entry := portableaccount.AihAccountsImportEntry{Provider: source.Provider, AccountRef: source.AccountRef, CLIAccountID: source.CLIAccountID, Status: source.Status, NativeAuth: source.NativeAuth, Env: map[string]string{}}
		for key, encoded := range source.Env {
			value := bytes.TrimSpace(encoded)
			if bytes.Equal(value, []byte("null")) {
				continue
			}
			var text string
			if json.Unmarshal(value, &text) == nil {
				entry.Env[key] = text
				continue
			}
			if len(value) > 0 && (value[0] == '{' || value[0] == '[') {
				return Request{}, errors.New("invalid_account_environment")
			}
			// JSON syntax and scalar types have already been validated above; retain
			// number lexemes rather than losing integer precision through float64.
			entry.Env[key] = string(value)
		}
		native := bytes.TrimSpace(entry.NativeAuth)
		if source.Provider == "codex" && (len(native) == 0 || bytes.Equal(native, []byte("{}")) || bytes.Equal(native, []byte("null"))) {
			if _, access := source.Env["access_token"]; access || len(source.Env["id_token"]) > 0 || len(source.Env["refresh_token"]) > 0 {
				entry.NativeAuth, _ = json.Marshal(source.Env)
			} else if key := entry.Env["api_key"]; key != "" {
				entry.Env["OPENAI_API_KEY"] = key
				if base := entry.Env["base_url"]; base != "" {
					entry.Env["OPENAI_BASE_URL"] = base
				}
			}
		}
		result.Accounts = append(result.Accounts, entry)
	}
	return result, nil
}
