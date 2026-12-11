package pluginhost

import (
	"context"
	"encoding/json"
	"strings"

	"github.com/madou1217/ai_home/internal/pluginerr"
)

// RuntimeInstanceConfig 是设置表单所需的配置投影。
type RuntimeInstanceConfig struct {
	PluginID      string          `json:"pluginId"`
	InstanceID    string          `json:"instanceId"`
	Version       string          `json:"version"`
	Enabled       bool            `json:"enabled"`
	ConfigSchema  json.RawMessage `json:"configSchema"`
	Configuration json.RawMessage `json:"configuration"`
	Permissions   json.RawMessage `json:"permissions,omitempty"`
}

// RuntimeInstanceConfig 读取实例当前配置与已安装清单的 configSchema。
// 只读控制状态；写入仍走现有 instance enable CAS。
func (s *Service) RuntimeInstanceConfig(ctx context.Context, pluginID, instanceID string) (RuntimeInstanceConfig, error) {
	if s == nil || s.preparer == nil {
		return RuntimeInstanceConfig{}, pluginerr.New(CodeRuntimeUnavailable, "插件控制面不可用")
	}
	pluginID = strings.TrimSpace(pluginID)
	instanceID = strings.TrimSpace(instanceID)
	if pluginID == "" {
		return RuntimeInstanceConfig{}, pluginerr.New(CodePluginIDRequired, "")
	}
	if instanceID == "" {
		instanceID = pluginID
	}
	doc, err := s.preparer.loadStateDoc(ctx)
	if err != nil {
		return RuntimeInstanceConfig{}, err
	}
	instance := findInstanceRecord(doc.instances, instanceID)
	if instance == nil && instanceID != pluginID {
		// 运行态实例 ID 是插件自己的账号 ID（如 primary），配置属于插件实例
		// （如 desktop-commander.multi）；找不到账号级记录时回落到插件实例。
		instance = findInstanceRecord(doc.instances, pluginID)
	}
	version := ""
	if instance != nil {
		if stringField(instance, "pluginId") != pluginID {
			return RuntimeInstanceConfig{}, pluginerr.New("app_instance_contribution_unknown", "配置实例不属于当前插件")
		}
		instanceID = stringField(instance, "instanceId")
		version = stringField(instance, "version")
	}
	target, err := selectInstalledMap(doc.installedMaps, pluginID, version)
	if err != nil {
		return RuntimeInstanceConfig{}, err
	}
	manifest, _ := target["manifest"].(map[string]any)
	configSchema, _ := json.Marshal(manifest["configSchema"])
	permissions, _ := json.Marshal(manifest["permissions"])
	configuration := json.RawMessage(`{}`)
	if instance != nil {
		if raw, marshalErr := json.Marshal(instance["configuration"]); marshalErr == nil {
			configuration = raw
		}
	}
	if len(configSchema) == 0 || string(configSchema) == "null" {
		configSchema = json.RawMessage(`{}`)
	}
	if len(permissions) == 0 || string(permissions) == "null" {
		permissions = nil
	}
	return RuntimeInstanceConfig{
		PluginID:      pluginID,
		InstanceID:    instanceID,
		Version:       stringField(target, "version"),
		Enabled:       instance != nil && truthyField(instance, "enabled"),
		ConfigSchema:  configSchema,
		Configuration: configuration,
		Permissions:   permissions,
	}, nil
}

func truthyField(value map[string]any, key string) bool {
	flag, _ := value[key].(bool)
	return flag
}
