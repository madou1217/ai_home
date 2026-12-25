package providers

import (
	"errors"
	"strings"
)

var (
	// ErrAPIKeyClientProfileUnsupported 表示该 Provider 的 API Key 账号没有客户端
	// personal provider 配置项，却被要求写入协议或模型。
	ErrAPIKeyClientProfileUnsupported = errors.New("provider 不支持 API Key 客户端模型配置")
	// ErrAPIKeyClientProtocolUnsupported 表示所选线协议不在 Provider 合同的声明内。
	ErrAPIKeyClientProtocolUnsupported = errors.New("不支持的 API Key 客户端协议")
	// ErrAPIKeyClientBaseURLRequired 表示该协议没有默认接入点，账号必须显式填写 Base URL。
	ErrAPIKeyClientBaseURLRequired = errors.New("该协议必须提供 Base URL")
)

// APIKeyClientProfile 声明 API Key 账号在官方原生客户端里作为自定义 personal
// provider 时可配置的事实：支持的线协议与默认模型。
//
// nil 表示该 Provider 的 API Key 账号没有这类配置项。协议与默认模型的唯一
// 事实源在这里：表单选项、创建/编辑校验与投影写入都查同一份合同，不在 UI、
// HTTP 处理器和 Provider 适配器里各写一份名单。
type APIKeyClientProfile struct {
	// DefaultProtocol 是账号未显式选择协议时使用的协议 ID，必须出现在 Protocols 中。
	DefaultProtocol string `json:"defaultProtocol"`
	// Protocols 是客户端 personal provider 支持写入的线协议。
	Protocols []APIKeyClientProtocol `json:"protocols"`
	// DefaultModels 是账号未指定模型列表时写入的模型 ID。
	DefaultModels []string `json:"defaultModels"`
}

// APIKeyClientProtocol 是一条客户端 personal provider 线协议事实。
type APIKeyClientProtocol struct {
	// ID 是客户端配置里的协议字面量（例如 anthropic-messages）。
	ID string `json:"id"`
	// Label 是表单展示名称。
	Label string `json:"label"`
	// DefaultBaseURL 是选择该协议且账号未填地址时使用的默认接入点；
	// 为空表示该协议必须显式提供 Base URL。
	DefaultBaseURL string `json:"defaultBaseUrl,omitempty"`
}

// LookupProtocol 按 ID 查协议；空 ID 回落到 DefaultProtocol。
func (profile *APIKeyClientProfile) LookupProtocol(id string) (APIKeyClientProtocol, bool) {
	if profile == nil {
		return APIKeyClientProtocol{}, false
	}
	key := strings.ToLower(strings.TrimSpace(id))
	if key == "" {
		key = strings.ToLower(strings.TrimSpace(profile.DefaultProtocol))
	}
	for _, protocol := range profile.Protocols {
		if strings.ToLower(strings.TrimSpace(protocol.ID)) == key {
			return protocol, true
		}
	}
	return APIKeyClientProtocol{}, false
}

// ModelsOrDefault 返回去重后的模型列表；为空时使用合同默认模型。
func (profile *APIKeyClientProfile) ModelsOrDefault(models []string) []string {
	normalized := normalizeClientModelIDs(models)
	if len(normalized) > 0 {
		return normalized
	}
	if profile == nil {
		return nil
	}
	return append([]string(nil), profile.DefaultModels...)
}

// APIKeyClientSelection 是校验、归一化后的客户端 personal provider 选择。
type APIKeyClientSelection struct {
	Protocol APIKeyClientProtocol
	Models   []string
}

// ResolveAPIKeyClientProfile 校验 API Key 账号的协议/模型选择并归一化。
//
// baseURL 只参与「该协议是否允许留空」的判定：留给账号凭据保存，调用方需要
// 生效地址时用 Protocol.DefaultBaseURL 回落。Provider 没有声明 profile 时，
// 显式传入协议或模型会被拒绝，避免静默丢弃用户输入。
func (definition Definition) ResolveAPIKeyClientProfile(
	protocol string,
	models []string,
	baseURL string,
) (APIKeyClientSelection, error) {
	profile := definition.APIKeyClientProfile
	normalizedModels := normalizeClientModelIDs(models)
	if profile == nil {
		if strings.TrimSpace(protocol) != "" || len(normalizedModels) > 0 {
			return APIKeyClientSelection{}, ErrAPIKeyClientProfileUnsupported
		}
		return APIKeyClientSelection{}, nil
	}
	chosen, found := profile.LookupProtocol(protocol)
	if !found {
		return APIKeyClientSelection{}, ErrAPIKeyClientProtocolUnsupported
	}
	if len(normalizedModels) == 0 {
		normalizedModels = append([]string(nil), profile.DefaultModels...)
	}
	if strings.TrimSpace(baseURL) == "" && strings.TrimSpace(chosen.DefaultBaseURL) == "" {
		return APIKeyClientSelection{}, ErrAPIKeyClientBaseURLRequired
	}
	return APIKeyClientSelection{Protocol: chosen, Models: normalizedModels}, nil
}

// normalizeClientModelIDs 去空白、去重并保持声明顺序。
func normalizeClientModelIDs(models []string) []string {
	if len(models) == 0 {
		return nil
	}
	normalized := make([]string, 0, len(models))
	seen := make(map[string]struct{}, len(models))
	for _, model := range models {
		trimmed := strings.TrimSpace(model)
		if trimmed == "" {
			continue
		}
		if _, duplicate := seen[trimmed]; duplicate {
			continue
		}
		seen[trimmed] = struct{}{}
		normalized = append(normalized, trimmed)
	}
	return normalized
}
