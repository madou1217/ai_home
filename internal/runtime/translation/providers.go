package translation

import (
	"context"
	"encoding/json"
	"fmt"
	"net/url"
	"strings"
	"time"

	"github.com/madou1217/ai_home/internal/adapters/appstate"
	translationbundles "github.com/madou1217/ai_home/plugins"
)

const (
	providerConfigKeyPrefix = "translation:provider-config:"
	maxSecretFieldLength    = 4096
	maxPlainFieldLength     = 2048
)

// ProviderCapabilities 描述单一翻译服务商支持的操作与参数能力。
type ProviderCapabilities struct {
	Operations     []string `json:"operations"`
	Streaming      bool     `json:"streaming"`
	StreamOptional bool     `json:"streamOptional,omitempty"`
	Detection      bool     `json:"detection"`
	SourceAuto     bool     `json:"sourceAuto"`
	Glossary       bool     `json:"glossary"`
	Formality      bool     `json:"formality"`
}

// ProviderAuthSpec 描述鉴权需求。
type ProviderAuthSpec struct {
	Modes    []string `json:"modes"`
	Required bool     `json:"required"`
	Fields   []string `json:"fields"`
}

// ProviderFieldDef 描述配置表单的单个字段元数据。
type ProviderFieldDef struct {
	Label        string `json:"label"`
	Secret       bool   `json:"secret,omitempty"`
	Format       string `json:"format,omitempty"`
	Required     bool   `json:"required,omitempty"`
	DefaultValue string `json:"defaultValue,omitempty"`
	Placeholder  string `json:"placeholder,omitempty"`
}

// ProviderConfigSpec 描述配置模型与字段定义。
type ProviderConfigSpec struct {
	Fields           []string                    `json:"fields"`
	RouteField       string                      `json:"routeField,omitempty"`
	ModelSource      string                      `json:"modelSource"`
	DefaultModel     string                      `json:"defaultModel,omitempty"`
	FieldDefinitions map[string]ProviderFieldDef `json:"fieldDefinitions"`
}

// ProviderDescriptor 是内建翻译引擎的公开合同描述符。
type ProviderDescriptor struct {
	ConfigOwner       string               `json:"-"`
	ContractVersion   int                  `json:"contractVersion"`
	ID                string               `json:"id"`
	Label             string               `json:"label"`
	Capabilities      ProviderCapabilities `json:"capabilities"`
	Auth              ProviderAuthSpec     `json:"auth"`
	Config            ProviderConfigSpec   `json:"config"`
	ClientFreeAdapter string               `json:"clientFreeAdapter"`
	Metadata          map[string]string    `json:"metadata"`
}

// PublicProviderConfig 是脱敏后的服务商配置投影。
type PublicProviderConfig struct {
	Configured       bool              `json:"configured"`
	MissingFields    []string          `json:"missingFields"`
	SecretConfigured map[string]bool   `json:"secretConfigured"`
	Values           map[string]string `json:"values"`
}

// ProviderStatusView 是管理接口返回的单个服务商完整状态。
type ProviderStatusView struct {
	ContractVersion   int                  `json:"contractVersion"`
	ID                string               `json:"id"`
	Label             string               `json:"label"`
	Capabilities      ProviderCapabilities `json:"capabilities"`
	Auth              ProviderAuthSpec     `json:"auth"`
	Config            ProviderConfigSpec   `json:"config"`
	ClientFreeAdapter string               `json:"clientFreeAdapter"`
	Metadata          map[string]string    `json:"metadata"`
	Executable        bool                 `json:"executable"`
	OnDemand          bool                 `json:"onDemand,omitempty"`
	Configured        bool                 `json:"configured"`
	MissingFields     []string             `json:"missingFields"`
	SecretConfigured  map[string]bool      `json:"secretConfigured"`
	Values            map[string]string    `json:"values"`
}

// ConfigError 表示可映射为 HTTP 4xx/5xx 的业务错误。
type ConfigError struct {
	StatusCode int
	Code       string
	Detail     string
	Extra      map[string]any
}

func (err *ConfigError) Error() string {
	if err == nil {
		return ""
	}
	if err.Detail != "" {
		return err.Detail
	}
	return err.Code
}

var builtinDescriptors = releaseProviderDescriptors()

func releaseProviderDescriptors() []ProviderDescriptor {
	descriptors := []ProviderDescriptor{
		{
			ContractVersion: 1,
			ID:              "aih-gateway",
			Label:           "AIH Gateway",
			Capabilities: ProviderCapabilities{
				Operations: []string{"selection", "batch", "page", "replace"},
				Streaming:  true,
				Detection:  false,
				SourceAuto: true,
				Glossary:   true,
				Formality:  true,
			},
			Auth: ProviderAuthSpec{
				Modes:    []string{"managed"},
				Required: false,
				Fields:   []string{"model", "modelProvider"},
			},
			Config: ProviderConfigSpec{
				Fields:           []string{"model", "provider", "routes"},
				RouteField:       "routes",
				ModelSource:      "gateway",
				FieldDefinitions: map[string]ProviderFieldDef{},
			},
			ClientFreeAdapter: "aih-gateway",
			Metadata: map[string]string{
				"transport":         "local-gateway",
				"access":            "managed",
				"accessLabel":       "使用 AIH 账号池",
				"accessDescription": "由现有网关账号和模型目录提供翻译。",
			},
		},
	}
	// First-party descriptors come from the exact same package data that the
	// plugin returns at describe time. No third-party schema is hardcoded here.
	for _, id := range translationbundles.IDs() {
		raw, err := translationbundles.Read(id, "descriptor.json")
		var d ProviderDescriptor
		if err != nil || json.Unmarshal(raw, &d) != nil || d.ID != id || !ValidatePluginDescriptor(d) {
			panic("invalid release translation descriptor: " + id)
		}
		if d.Metadata == nil {
			d.Metadata = map[string]string{}
		}
		d.Metadata["pluginId"] = translationbundles.OwnerPrefix + id
		d.Metadata["bundled"] = "true"
		descriptors = append(descriptors, d)
	}
	return descriptors
}

func cloneDescriptor(src ProviderDescriptor) ProviderDescriptor {
	out := src
	out.Capabilities.Operations = append([]string(nil), src.Capabilities.Operations...)
	out.Auth.Modes = append([]string(nil), src.Auth.Modes...)
	out.Auth.Fields = append([]string(nil), src.Auth.Fields...)
	out.Config.Fields = append([]string(nil), src.Config.Fields...)
	out.Config.FieldDefinitions = make(map[string]ProviderFieldDef, len(src.Config.FieldDefinitions))
	for k, v := range src.Config.FieldDefinitions {
		out.Config.FieldDefinitions[k] = v
	}
	out.Metadata = make(map[string]string, len(src.Metadata))
	for k, v := range src.Metadata {
		out.Metadata[k] = v
	}
	return out
}

// BuiltinProviderDescriptors returns gateway and release plugin configuration schemas.
func BuiltinProviderDescriptors() []ProviderDescriptor {
	out := make([]ProviderDescriptor, 0, len(builtinDescriptors))
	for _, d := range builtinDescriptors {
		out = append(out, cloneDescriptor(d))
	}
	return out
}

// FindProviderDescriptor 按 ID 查找翻译服务商描述符。
func FindProviderDescriptor(id string) (ProviderDescriptor, bool) {
	normalized := NormalizeProviderID(id)
	for _, d := range builtinDescriptors {
		if d.ID == normalized {
			return cloneDescriptor(d), true
		}
	}
	return ProviderDescriptor{}, false
}

// CanExecuteProvider checks declared operation compatibility, not live plugin readiness.
func CanExecuteProvider(providerID string, operation string) bool {
	descriptor, ok := FindProviderDescriptor(providerID)
	if !ok {
		return false
	}
	if operation == "" {
		return true
	}
	op := strings.ToLower(strings.TrimSpace(operation))
	for _, supported := range descriptor.Capabilities.Operations {
		if supported == op {
			return true
		}
	}
	return false
}

func descriptorFields(descriptor ProviderDescriptor) []string {
	out := make([]string, 0, len(descriptor.Config.Fields))
	for _, name := range descriptor.Config.Fields {
		if _, ok := descriptor.Config.FieldDefinitions[name]; ok {
			out = append(out, name)
		}
	}
	return out
}

// ReadProviderConfig 从 app-state.db 读取服务商运行时配置，缺失字段用默认值补齐。
func ReadProviderConfig(
	ctx context.Context,
	databasePath string,
	descriptor ProviderDescriptor,
) (map[string]string, error) {
	var raw string
	if path := strings.TrimSpace(databasePath); path != "" && len(descriptorFields(descriptor)) > 0 {
		var err error
		raw, _, err = appstate.ReadKV(ctx, path, providerConfigKey(descriptor))
		if err != nil {
			return nil, err
		}
	}
	return decodeProviderConfig(descriptor, raw), nil
}

func decodeProviderConfig(descriptor ProviderDescriptor, raw string) map[string]string {
	fields := descriptorFields(descriptor)
	var stored map[string]any
	if raw != "" && json.Unmarshal([]byte(raw), &stored) != nil {
		stored = nil
	}
	config := make(map[string]string, len(fields))
	for _, name := range fields {
		def := descriptor.Config.FieldDefinitions[name]
		val := def.DefaultValue
		if rawVal, exists := stored[name]; exists && rawVal != nil {
			if text, ok := rawVal.(string); ok {
				if trimmed := strings.TrimSpace(text); trimmed != "" {
					val = trimmed
				}
			}
		}
		config[name] = strings.TrimSpace(val)
	}
	return config
}

// ProjectPublicProviderConfig 把含密钥的内部配置投影为脱敏公开视图。
func ProjectPublicProviderConfig(
	descriptor ProviderDescriptor,
	config map[string]string,
) PublicProviderConfig {
	fields := descriptorFields(descriptor)
	missingFields := make([]string, 0)
	secretConfigured := make(map[string]bool)
	values := make(map[string]string)
	for _, name := range fields {
		def := descriptor.Config.FieldDefinitions[name]
		val := strings.TrimSpace(config[name])
		if def.Required && val == "" {
			missingFields = append(missingFields, name)
		}
		if def.Secret {
			secretConfigured[name] = val != ""
		} else {
			values[name] = val
		}
	}
	return PublicProviderConfig{
		Configured:       len(missingFields) == 0,
		MissingFields:    missingFields,
		SecretConfigured: secretConfigured,
		Values:           values,
	}
}

// WriteProviderConfig 校验并持久化单个翻译引擎的配置字段到 app-state.db。
func WriteProviderConfig(
	ctx context.Context,
	databasePath string,
	descriptor ProviderDescriptor,
	patchRaw map[string]any,
	now time.Time,
) (PublicProviderConfig, error) {
	if patchRaw == nil {
		return PublicProviderConfig{}, &ConfigError{
			StatusCode: 400,
			Code:       "translation_provider_config_invalid",
			Detail:     "请检查翻译引擎的配置字段",
		}
	}
	if strings.TrimSpace(databasePath) == "" {
		return PublicProviderConfig{}, &ConfigError{
			StatusCode: 503,
			Code:       "translation_home_dir_unavailable",
			Detail:     "数据目录不可用",
		}
	}

	next, err := ReadProviderConfig(ctx, databasePath, descriptor)
	if err != nil {
		return PublicProviderConfig{}, err
	}
	allowed := make(map[string]ProviderFieldDef)
	for _, name := range descriptorFields(descriptor) {
		allowed[name] = descriptor.Config.FieldDefinitions[name]
	}

	for name, rawValue := range patchRaw {
		def, exists := allowed[name]
		if !exists {
			return PublicProviderConfig{}, &ConfigError{
				StatusCode: 400,
				Code:       "translation_provider_config_field_invalid",
				Detail:     "请检查翻译引擎的配置字段",
			}
		}
		text, ok := rawValue.(string)
		if !ok {
			return PublicProviderConfig{}, &ConfigError{
				StatusCode: 400,
				Code:       "translation_provider_config_field_invalid",
				Detail:     "请检查翻译引擎的配置字段",
			}
		}
		trimmed := strings.TrimSpace(text)
		maxLen := maxPlainFieldLength
		if def.Secret {
			maxLen = maxSecretFieldLength
		}
		if len([]rune(trimmed)) > maxLen {
			return PublicProviderConfig{}, &ConfigError{
				StatusCode: 400,
				Code:       "translation_provider_config_field_invalid",
				Detail:     "请检查翻译引擎的配置字段",
			}
		}
		if trimmed != "" && def.Format == "url" {
			parsed, parseErr := url.Parse(trimmed)
			if parseErr != nil ||
				(parsed.Scheme != "http" && parsed.Scheme != "https") ||
				parsed.Host == "" ||
				parsed.User != nil ||
				parsed.RawQuery != "" ||
				parsed.Fragment != "" {
				return PublicProviderConfig{}, &ConfigError{
					StatusCode: 400,
					Code:       "translation_provider_endpoint_invalid",
					Detail:     "请检查翻译引擎的配置字段",
				}
			}
		}
		if trimmed == "" {
			next[name] = def.DefaultValue
		} else {
			next[name] = trimmed
		}
	}

	payload, err := json.Marshal(next)
	if err != nil {
		return PublicProviderConfig{}, fmt.Errorf("编码翻译引擎配置失败: %w", err)
	}
	updatedMS := now.UnixMilli()
	if updatedMS <= 0 {
		updatedMS = time.Now().UnixMilli()
	}
	if err := appstate.WriteKV(ctx, databasePath, providerConfigKey(descriptor), string(payload), updatedMS); err != nil {
		return PublicProviderConfig{}, &ConfigError{
			StatusCode: 500,
			Code:       "translation_provider_config_write_failed",
			Detail:     "保存翻译引擎配置失败",
		}
	}
	cleanup, cancel := context.WithTimeout(ctx, time.Second)
	_ = BumpTranslationCacheGeneration(cleanup, databasePath)
	cancel()
	return ProjectPublicProviderConfig(descriptor, next), nil
}

// ListProviderStatuses 返回全部内建服务商及其当前公开配置状态。
func ListProviderStatuses(ctx context.Context, databasePath string) ([]ProviderStatusView, error) {
	return (PluginSnapshot{}).Statuses(ctx, databasePath)
}

func listProviderStatuses(ctx context.Context, databasePath string, descriptors []ProviderDescriptor) ([]ProviderStatusView, error) {
	// Read one consistent set of owner-scoped keys per request. Never cache
	// credentials or the execution status across generations.
	var values map[string]string
	if path := strings.TrimSpace(databasePath); path != "" {
		keys := make([]string, 0, len(descriptors))
		for _, d := range descriptors {
			if len(descriptorFields(d)) > 0 {
				keys = append(keys, providerConfigKey(d))
			}
		}
		var err error
		values, err = appstate.ReadKVBatch(ctx, path, keys)
		if err != nil {
			return nil, err
		}
	}
	views := make([]ProviderStatusView, 0, len(descriptors))
	for _, descriptor := range descriptors {
		cfg := decodeProviderConfig(descriptor, values[providerConfigKey(descriptor)])
		pub := ProjectPublicProviderConfig(descriptor, cfg)
		views = append(views, ProviderStatusView{
			ContractVersion:   descriptor.ContractVersion,
			ID:                descriptor.ID,
			Label:             descriptor.Label,
			Capabilities:      descriptor.Capabilities,
			Auth:              descriptor.Auth,
			Config:            descriptor.Config,
			ClientFreeAdapter: descriptor.ClientFreeAdapter,
			Metadata:          descriptor.Metadata,
			Executable:        true,
			Configured:        pub.Configured,
			MissingFields:     pub.MissingFields,
			SecretConfigured:  pub.SecretConfigured,
			Values:            pub.Values,
		})
	}
	return views, nil
}

// A plugin cannot inherit another plugin's credentials by claiming its provider ID.
func providerConfigKey(d ProviderDescriptor) string {
	if d.ConfigOwner == "" {
		return providerConfigKeyPrefix + d.ID
	}
	return providerConfigKeyPrefix + "plugin:" + cacheDigest([]string{d.ConfigOwner, d.ID})
}
