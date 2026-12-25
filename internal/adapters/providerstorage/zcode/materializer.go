package zcodestorage

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"

	"github.com/madou1217/ai_home/application/accountprojection"
	accountapp "github.com/madou1217/ai_home/application/accounts"
	accountcore "github.com/madou1217/ai_home/core/accounts"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/accounts/nativeaccount"
	"github.com/madou1217/ai_home/internal/adapters/accounts/zcodecred"
	"github.com/madou1217/ai_home/internal/adapters/providerstorage/providerroot"
)

var (
	// ErrUnsupportedCredential 表示凭据不是 ZCode 支持的 OAuth 或 API Key 形态。
	ErrUnsupportedCredential = errors.New("zcode projection requires native oauth or api key credential")
	// ErrIdentityMismatch 表示投影文件里的账号与当前账号不是同一身份，绝不能回写。
	ErrIdentityMismatch = errors.New("zcode projection identity mismatch")
)

// 文件位置由 Provider 合同的配置根展开；这里只声明 v2/ 下的文件名。
var (
	credentialsFile    = strings.Join(providerroot.ConfigPath(ProviderID, "v2", "credentials.json"), "/")
	configFile         = strings.Join(providerroot.ConfigPath(ProviderID, "v2", "config.json"), "/")
	providerConfigFile = strings.Join(providerroot.ConfigPath(ProviderID, "v2", "provider_config.json"), "/")
)

// 官方 CLI 内置 coding-plan account provider 的固定 ID（zcode-builtin.json）。
const (
	zcodeDefaultModelID        = "GLM-5.4"
	zcodeAPIKeyProviderID      = "aih-zcode-api-key"
	zcodeAPIKeyProviderName    = "ZCode API Key"
	zcodePersonalAPIKeyGroup   = "standard-personal"
	zcodeOAuthProviderIDPrefix = "account:"
	zcodeAuthSourceOAuth       = "oauth"
	zcodeAuthSourceKeySuffix   = ":auth-source"
	zcodeIdentityKeySuffix     = ":identity"
)

var (
	// 客户端 personal provider 的协议与默认模型以 Provider 合同为唯一事实源
	// （core/providers 的 APIKeyClientProfile）；这里只缓存内置合同查询结果。
	builtinDefinitionOnce sync.Once
	builtinDefinition     providers.Definition
	builtinDefinitionErr  error
)

// Materializer 把 ZCode 凭据写成 CLI 读取的 credentials.json/config.json/provider_config.json。
type Materializer struct{}

// ProviderID 返回 ZCode 规范 Provider ID。
func (Materializer) ProviderID() string { return ProviderID }

// Materialize 只写缺失的凭据：客户端持有 refresh_token 时会原地续期同一份文件，
// 磁盘那份（非空）必须保留，退出后由 Capture 追平账号库。同时补齐官方 CLI
// 0.18.x 读取的 provider_config.json 与 coding-plan account provider 身份键。
func (Materializer) Materialize(
	_ context.Context,
	request accountprojection.Request,
	_ accountprojection.Policy,
	root string,
) ([]accountprojection.ArtifactWrite, error) {
	if request.ProviderID != ProviderID || root == "" {
		return nil, accountprojection.ErrInvalidProjectionRequest
	}
	switch credential := request.Credential.(type) {
	case *accountcore.NativeCredential:
		if credential == nil || credential.ProviderID() != ProviderID {
			return nil, ErrUnsupportedCredential
		}
		return materializeOAuth(credential, root)
	case *accountcore.StaticAPIKeyAuth:
		if credential == nil || credential.ProviderID() != ProviderID {
			return nil, ErrUnsupportedCredential
		}
		return materializeAPIKey(credential, root)
	default:
		return nil, ErrUnsupportedCredential
	}
}

func materializeOAuth(credential *accountcore.NativeCredential, root string) ([]accountprojection.ArtifactWrite, error) {
	credentialsRaw, config, err := splitPayload(credential.Payload())
	if err != nil || len(credentialsRaw) == 0 {
		return nil, ErrUnsupportedCredential
	}
	payloadCredentials, err := decodeJSONObject(credentialsRaw)
	if err != nil || len(payloadCredentials) == 0 {
		return nil, ErrUnsupportedCredential
	}
	secret := ResolveHostSecret()
	region := zcodeOAuthRegion(payloadCredentials, secret)
	providerID := zcodeOAuthProviderID(region)
	// CLI 的 account-provider identity 用官方凭据里的用户/账号标识（与 zcode
	// login 写入的值同源）；只有凭据没有可用字段时才退回本地身份种子。
	identity := zcodeIdentityFromCredentials(payloadCredentials, secret, region)
	if identity == "" {
		identity = strings.TrimSpace(credential.IdentitySeed())
	}
	if identity == "" {
		return nil, ErrUnsupportedCredential
	}
	identityKey := "account-provider:" + providerID + zcodeIdentityKeySuffix
	authSourceKey := "account-provider:" + providerID + zcodeAuthSourceKeySuffix

	writes := make([]accountprojection.ArtifactWrite, 0, 3)
	credentialsPath := filepath.Join(root, credentialsFile)
	existing, found := readJSONDocument(credentialsPath)
	existingObject, existingErr := decodeJSONObject(existing)
	switch {
	case found && existingErr == nil && len(existingObject) > 0:
		// 保留客户端原地续期后的 token 与已写入的身份键；只补缺失/错误的值。
		if ensureOAuthAccountProviderKeys(existingObject, identityKey, authSourceKey, identity) {
			encoded, marshalErr := json.Marshal(existingObject)
			if marshalErr != nil {
				return nil, marshalErr
			}
			writes = append(writes, accountprojection.ArtifactWrite{
				Path: credentialsPath,
				Data: encoded,
				Mode: 0o600,
			})
		}
	default:
		ensureOAuthAccountProviderKeys(payloadCredentials, identityKey, authSourceKey, identity)
		encoded, marshalErr := json.Marshal(payloadCredentials)
		if marshalErr != nil {
			return nil, marshalErr
		}
		writes = append(writes, accountprojection.ArtifactWrite{
			Path: credentialsPath,
			Data: encoded,
			Mode: 0o600,
		})
	}
	if len(config) > 0 {
		if _, found := readJSONDocument(filepath.Join(root, configFile)); !found {
			writes = append(writes, accountprojection.ArtifactWrite{
				Path: filepath.Join(root, configFile),
				Data: config,
				Mode: 0o600,
			})
		}
	}
	if write, needed, buildErr := ensureOAuthProviderConfig(root, providerID); buildErr != nil {
		return nil, buildErr
	} else if needed {
		writes = append(writes, write)
	}
	return writes, nil
}

func materializeAPIKey(credential *accountcore.StaticAPIKeyAuth, root string) ([]accountprojection.ArtifactWrite, error) {
	apiKey := strings.TrimSpace(credential.APIKey())
	if apiKey == "" {
		return nil, ErrUnsupportedCredential
	}
	definition, err := zcodeDefinition()
	if err != nil {
		return nil, err
	}
	if definition.APIKeyClientProfile == nil {
		return nil, ErrUnsupportedCredential
	}
	selection, err := definition.ResolveAPIKeyClientProfile(
		credential.Protocol(),
		credential.ModelIDs(),
		strings.TrimSpace(credential.BaseURL()),
	)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupportedCredential, err)
	}
	baseURL := strings.TrimSpace(credential.BaseURL())
	if baseURL == "" {
		baseURL = strings.TrimSpace(selection.Protocol.DefaultBaseURL)
	}
	write, needed, err := ensureAPIKeyProviderConfig(
		root,
		apiKey,
		baseURL,
		selection.Protocol.ID,
		selection.Models,
	)
	if err != nil {
		return nil, err
	}
	if !needed {
		return nil, nil
	}
	return []accountprojection.ArtifactWrite{write}, nil
}

// zcodeDefinition 返回内置 ZCode 合同，作为协议/默认模型的唯一事实源。
func zcodeDefinition() (providers.Definition, error) {
	builtinDefinitionOnce.Do(func() {
		catalog, err := providers.NewCatalog(providers.BuiltinManifest())
		if err != nil {
			builtinDefinitionErr = err
			return
		}
		definition, found := catalog.Get(ProviderID)
		if !found {
			builtinDefinitionErr = ErrUnsupportedCredential
			return
		}
		builtinDefinition = definition
	})
	return builtinDefinition, builtinDefinitionErr
}

// Capture 读取 CLI 落盘的凭据（可能是 enc:v1 / enc:v2:env）并重建账号凭据。
func (Materializer) Capture(
	_ context.Context,
	request accountprojection.Request,
	_ accountprojection.Policy,
	root string,
) (accountapp.Credential, bool, error) {
	if request.ProviderID != ProviderID || root == "" {
		return nil, false, accountprojection.ErrInvalidProjectionRequest
	}
	if _, static := request.Credential.(*accountcore.StaticAPIKeyAuth); static {
		return nil, false, nil
	}
	raw, found := readJSONDocument(filepath.Join(root, credentialsFile))
	if !found {
		return nil, false, nil
	}
	secret := ResolveHostSecret()
	credentials, err := decryptDocument(raw, secret)
	if err != nil || isEmptyObject(credentials) {
		return nil, false, nil
	}
	payload := map[string]json.RawMessage{"credentials": credentials}
	if config, found := readJSONDocument(filepath.Join(root, configFile)); found {
		payload["config"] = config
	}
	encoded, err := json.Marshal(payload)
	if err != nil {
		return nil, false, err
	}
	envelope, err := json.Marshal(map[string]json.RawMessage{"native_auth_json": encoded})
	if err != nil {
		return nil, false, err
	}
	next, _, err := nativeaccount.NewDecoder().Decode(ProviderID, envelope)
	if err != nil {
		return nil, false, err
	}
	nextNative, ok := next.(*accountcore.NativeCredential)
	if !ok || nextNative == nil {
		return nil, false, ErrUnsupportedCredential
	}
	if current, ok := request.Credential.(*accountcore.NativeCredential); ok && current != nil {
		if current.IdentitySeed() != nextNative.IdentitySeed() {
			return nil, false, ErrIdentityMismatch
		}
	}
	return nextNative, true, nil
}

// ShouldAdopt 只在代际更新时回写；无法比较时保留账号库。
func (Materializer) ShouldAdopt(current accountapp.Credential, next accountapp.Credential) bool {
	currentNative, currentOK := current.(*accountcore.NativeCredential)
	nextNative, nextOK := next.(*accountcore.NativeCredential)
	if !currentOK || !nextOK || currentNative == nil || nextNative == nil {
		return false
	}
	newer, ordered := nextNative.NewerThan(currentNative)
	return ordered && newer
}

// splitPayload 从 native_auth_json 里取出 credentials/config。
func splitPayload(payload []byte) (json.RawMessage, json.RawMessage, error) {
	if len(payload) == 0 {
		return nil, nil, ErrUnsupportedCredential
	}
	var document struct {
		Credentials json.RawMessage `json:"credentials"`
		Config      json.RawMessage `json:"config"`
	}
	if err := json.Unmarshal(payload, &document); err != nil {
		return nil, nil, err
	}
	return document.Credentials, document.Config, nil
}

// decryptDocument 逐字段解密 enc:v1 / enc:v2:env 值；非对象或非法 JSON 报错。
func decryptDocument(raw json.RawMessage, secret string) (json.RawMessage, error) {
	document, err := decodeJSONObject(raw)
	if err != nil || document == nil {
		return nil, ErrUnsupportedCredential
	}
	for key, value := range document {
		text, ok := value.(string)
		if !ok || !zcodecred.IsEncrypted(text) {
			continue
		}
		if plain, decrypted := zcodecred.DecryptValue(text, secret); decrypted {
			document[key] = plain
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return nil, err
	}
	return encoded, nil
}

func decodeJSONObject(raw []byte) (map[string]any, error) {
	if len(raw) == 0 {
		return nil, ErrUnsupportedCredential
	}
	var object map[string]any
	if err := json.Unmarshal(raw, &object); err != nil || object == nil {
		return nil, ErrUnsupportedCredential
	}
	return object, nil
}

// ensureOAuthAccountProviderKeys 补齐官方 CLI standalone account provider 的
// identity / auth-source 键；已有非空 identity 与 auth-source=oauth 保持原值。
func ensureOAuthAccountProviderKeys(credentials map[string]any, identityKey, authSourceKey, identity string) bool {
	changed := false
	if strings.TrimSpace(stringValue(credentials[identityKey])) == "" {
		credentials[identityKey] = identity
		changed = true
	}
	if strings.TrimSpace(stringValue(credentials[authSourceKey])) != zcodeAuthSourceOAuth {
		credentials[authSourceKey] = zcodeAuthSourceOAuth
		changed = true
	}
	return changed
}

func zcodeOAuthRegion(credentials map[string]any, secret string) string {
	active := strings.ToLower(strings.TrimSpace(credentialPlainText(credentials["oauth:active_provider"], secret)))
	if active == "zai" || active == "bigmodel" {
		return active
	}
	if _, found := credentials["oauth:bigmodel:access_token"]; found {
		return "bigmodel"
	}
	if _, found := credentials["oauth:bigmodel:user_info"]; found {
		return "bigmodel"
	}
	return "zai"
}

func zcodeOAuthProviderID(region string) string {
	if region == "bigmodel" {
		return zcodeOAuthProviderIDPrefix + "bigmodel-individual-coding-plan"
	}
	return zcodeOAuthProviderIDPrefix + "zai-individual-coding-plan"
}

func zcodeIdentityFromCredentials(credentials map[string]any, secret string, region string) string {
	keys := []string{"oauth:zai:user_info", "oauth:bigmodel:user_info"}
	if region == "bigmodel" {
		keys = []string{"oauth:bigmodel:user_info", "oauth:zai:user_info"}
	}
	for _, key := range keys {
		raw := credentialPlainText(credentials[key], secret)
		if raw == "" {
			continue
		}
		var profile map[string]any
		if json.Unmarshal([]byte(raw), &profile) != nil {
			continue
		}
		for _, field := range []string{"user_id", "userId", "customerNumber", "id"} {
			if value, ok := profile[field].(string); ok && strings.TrimSpace(value) != "" {
				return strings.TrimSpace(value)
			}
		}
	}
	return ""
}

func credentialPlainText(value any, secret string) string {
	text, ok := value.(string)
	if !ok || strings.TrimSpace(text) == "" {
		return ""
	}
	if zcodecred.IsEncrypted(text) {
		plain, decrypted := zcodecred.DecryptValue(text, secret)
		if !decrypted {
			return ""
		}
		return plain
	}
	return text
}

func ensureOAuthProviderConfig(root string, providerID string) (accountprojection.ArtifactWrite, bool, error) {
	path := filepath.Join(root, providerConfigFile)
	existingRaw, found := readJSONDocument(path)
	document, existingErr := decodeJSONObject(existingRaw)
	if found && existingErr == nil && hasDefaultModelSelection(document) {
		return accountprojection.ArtifactWrite{}, false, nil
	}
	if existingErr != nil || document == nil {
		document = map[string]any{}
	}
	if _, hasVersion := document["schemaVersion"]; !hasVersion {
		document["schemaVersion"] = 1
	}
	config := nestedObject(document, "config")
	if config == nil {
		config = map[string]any{}
		document["config"] = config
	}
	rules := nestedObject(config, "providerConfigRules")
	if rules == nil {
		rules = map[string]any{"providerRules": []any{}}
		config["providerConfigRules"] = rules
	}
	if _, found := rules["providerRules"]; !found {
		rules["providerRules"] = []any{}
	}
	modelRules := nestedObject(config, "modelConfigRules")
	if modelRules == nil {
		modelRules = map[string]any{"providerModelRules": []any{}, "manualProviderModelRules": []any{}}
		config["modelConfigRules"] = modelRules
	}
	if _, found := modelRules["providerModelRules"]; !found {
		modelRules["providerModelRules"] = []any{}
	}
	if _, found := modelRules["manualProviderModelRules"]; !found {
		modelRules["manualProviderModelRules"] = []any{}
	}
	config["defaultModelSelection"] = map[string]any{
		"providerId": providerID,
		"modelId":    zcodeDefaultModelID,
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return accountprojection.ArtifactWrite{}, false, err
	}
	return accountprojection.ArtifactWrite{Path: path, Data: encoded, Mode: 0o600}, true, nil
}

func ensureAPIKeyProviderConfig(
	root string,
	apiKey string,
	baseURL string,
	protocol string,
	modelIDs []string,
) (accountprojection.ArtifactWrite, bool, error) {
	path := filepath.Join(root, providerConfigFile)
	existingRaw, found := readJSONDocument(path)
	document, existingErr := decodeJSONObject(existingRaw)
	if existingErr != nil || document == nil {
		document = map[string]any{}
	}
	if _, hasVersion := document["schemaVersion"]; !hasVersion {
		document["schemaVersion"] = 1
	}
	config := nestedObject(document, "config")
	if config == nil {
		config = map[string]any{}
		document["config"] = config
	}
	rules := nestedObject(config, "providerConfigRules")
	if rules == nil {
		rules = map[string]any{}
		config["providerConfigRules"] = rules
	}
	existingRules, _ := rules["providerRules"].([]any)
	providerRules := make([]any, 0, len(existingRules)+1)
	for _, entry := range existingRules {
		entryObject, ok := entry.(map[string]any)
		if ok && strings.TrimSpace(stringValue(entryObject["providerId"])) == zcodeAPIKeyProviderID {
			continue
		}
		providerRules = append(providerRules, entry)
	}
	models := make([]any, 0, len(modelIDs))
	for _, model := range modelIDs {
		if trimmed := strings.TrimSpace(model); trimmed != "" {
			models = append(models, trimmed)
		}
	}
	providerRules = append(providerRules, map[string]any{
		"providerId":   zcodeAPIKeyProviderID,
		"providerName": zcodeAPIKeyProviderName,
		"config": map[string]any{
			"group":            zcodePersonalAPIKeyGroup,
			"access":           map[string]any{"type": "api-key", "apiKey": apiKey},
			"api":              map[string]any{"type": protocol, "baseUrl": baseURL},
			"personalModelIds": models,
		},
	})
	rules["providerRules"] = providerRules
	modelRules := nestedObject(config, "modelConfigRules")
	if modelRules == nil {
		modelRules = map[string]any{"providerModelRules": []any{}, "manualProviderModelRules": []any{}}
		config["modelConfigRules"] = modelRules
	}
	if _, found := modelRules["providerModelRules"]; !found {
		modelRules["providerModelRules"] = []any{}
	}
	if _, found := modelRules["manualProviderModelRules"]; !found {
		modelRules["manualProviderModelRules"] = []any{}
	}
	defaultModelID := zcodeDefaultModelID
	if len(modelIDs) > 0 && strings.TrimSpace(modelIDs[0]) != "" {
		defaultModelID = strings.TrimSpace(modelIDs[0])
	}
	defaultSelection := nestedObject(config, "defaultModelSelection")
	selectionProviderID := ""
	selectionModelID := ""
	if defaultSelection != nil {
		selectionProviderID = strings.TrimSpace(stringValue(defaultSelection["providerId"]))
		selectionModelID = strings.TrimSpace(stringValue(defaultSelection["modelId"]))
	}
	// 默认模型必须落在本次写入的 personalModelIds 内；旧默认值（例如 GLM-5.4）
	// 在被用户替换出模型列表后会让 CLI 选到不存在的模型，因此跟随列表首项。
	if selectionProviderID != zcodeAPIKeyProviderID || !containsModelID(modelIDs, selectionModelID) {
		config["defaultModelSelection"] = map[string]any{
			"providerId": zcodeAPIKeyProviderID,
			"modelId":    defaultModelID,
		}
	}
	encoded, err := json.Marshal(document)
	if err != nil {
		return accountprojection.ArtifactWrite{}, false, err
	}
	if found && jsonDocumentsEqual(existingRaw, encoded) {
		return accountprojection.ArtifactWrite{}, false, nil
	}
	return accountprojection.ArtifactWrite{Path: path, Data: encoded, Mode: 0o600}, true, nil
}

// containsModelID 判断模型 ID 是否在列表内（精确匹配，模型 ID 大小写敏感）。
func containsModelID(modelIDs []string, modelID string) bool {
	if strings.TrimSpace(modelID) == "" {
		return false
	}
	for _, candidate := range modelIDs {
		if strings.TrimSpace(candidate) == modelID {
			return true
		}
	}
	return false
}

func hasDefaultModelSelection(document map[string]any) bool {
	config := nestedObject(document, "config")
	if config == nil {
		return false
	}
	selection := nestedObject(config, "defaultModelSelection")
	if selection == nil {
		return false
	}
	return strings.TrimSpace(stringValue(selection["providerId"])) != "" &&
		strings.TrimSpace(stringValue(selection["modelId"])) != ""
}

func nestedObject(parent map[string]any, key string) map[string]any {
	if parent == nil {
		return nil
	}
	value, ok := parent[key].(map[string]any)
	if !ok {
		return nil
	}
	return value
}

func stringValue(value any) string {
	text, _ := value.(string)
	return text
}

func jsonDocumentsEqual(left []byte, right []byte) bool {
	var leftDocument any
	var rightDocument any
	if json.Unmarshal(left, &leftDocument) != nil || json.Unmarshal(right, &rightDocument) != nil {
		return false
	}
	leftEncoded, leftErr := json.Marshal(leftDocument)
	rightEncoded, rightErr := json.Marshal(rightDocument)
	return leftErr == nil && rightErr == nil && string(leftEncoded) == string(rightEncoded)
}

// readJSONDocument 读取 JSON；缺失或损坏按不存在处理。
func readJSONDocument(path string) (json.RawMessage, bool) {
	raw, err := os.ReadFile(path)
	if errors.Is(err, fs.ErrNotExist) || err != nil || len(raw) == 0 || len(raw) > 1024*1024 {
		return nil, false
	}
	if !json.Valid(raw) {
		return nil, false
	}
	return json.RawMessage(raw), true
}

func isEmptyObject(document json.RawMessage) bool {
	var object map[string]any
	if err := json.Unmarshal(document, &object); err != nil {
		return true
	}
	return len(object) == 0
}

// ResolveHostSecret 按宿主环境派生 ZCode 凭据密钥（CLI 与 Capture 共用）。
func ResolveHostSecret() string {
	home, _ := os.UserHomeDir()
	if injected := os.Getenv("AIH_HOST_HOME"); injected != "" {
		home = injected
	}
	username := os.Getenv("USER")
	if username == "" {
		username = os.Getenv("USERNAME")
	}
	platform := runtime.GOOS
	if platform == "windows" {
		platform = "win32"
	}
	return zcodecred.ResolveSecret(os.Getenv(zcodecred.SecretEnv), platform, home, username)
}
