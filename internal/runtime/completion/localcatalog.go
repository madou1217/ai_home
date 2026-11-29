package completion

// 本文件补齐「命令树里有位置、但取值来自本机状态」的候选来源：
// client-keys、backup 目标、failure-policy 规则。全部只读本机文件/DB，
// 不发网络请求，TAB 失败时按空列表退化。

import (
	"context"
	"database/sql"
	"encoding/json"
	"sort"
	"strconv"
	"strings"

	"github.com/madou1217/ai_home/internal/runtime/remotebackup"
	"github.com/madou1217/ai_home/internal/runtime/shellsetup"
	"github.com/madou1217/ai_home/internal/runtime/upstreamfailurepolicy"
)

// listClientKeys 读取本地 client_api_keys（aih client-keys 的离线存储）。
func listClientKeys(aiHome string) []namedChoice {
	choices := make([]namedChoice, 0, 8)
	withReadDB(aiHome, func(database *sql.DB) {
		rows, err := database.Query(
			"SELECT key_id, name, enabled, revoked_at_ms FROM client_api_keys ORDER BY created_at_ms DESC")
		if err != nil {
			return
		}
		defer func() { _ = rows.Close() }()
		for rows.Next() {
			var keyID, name string
			var enabled bool
			var revokedAt int64
			if scanErr := rows.Scan(&keyID, &name, &enabled, &revokedAt); scanErr != nil {
				continue
			}
			keyID = strings.TrimSpace(keyID)
			if keyID == "" || revokedAt != 0 {
				continue
			}
			description := strings.TrimSpace(name)
			if !enabled {
				description = strings.TrimSpace(description + " · 已停用")
			}
			if description == "" {
				description = "client key"
			}
			choices = append(choices, namedChoice{Value: keyID, Description: description})
		}
	})
	return choices
}

// listBackupTargets 读取 <aiHome>/backup/config.json 的目标 ID。
func listBackupTargets(aiHome string) []namedChoice {
	config, err := remotebackup.ReadBackupConfig(aiHome)
	if err != nil {
		return nil
	}
	choices := make([]namedChoice, 0, len(config.Targets))
	for _, target := range config.Targets {
		id := strings.TrimSpace(target.ID)
		if id == "" {
			continue
		}
		description := ""
		if target.Host != "" {
			description = target.Username + "@" + target.Host
			if target.RemoteDir != "" {
				description += ":" + target.RemoteDir
			}
		}
		if !target.Enabled {
			description = strings.TrimSpace(description + " · 已暂停")
		}
		choices = append(choices, namedChoice{Value: id, Description: description})
	}
	return choices
}

// listFailureSignals 读取合并全局覆盖后的失败语义规则 ID。
func listFailureSignals(aiHome string) []namedChoice {
	// Load 只读 config:server；缺失/非法时 Effective 仍返回内置契约。
	_ = upstreamfailurepolicy.Load(context.Background(), aiHome)
	document := upstreamfailurepolicy.Effective()
	if document == nil {
		return nil
	}
	choices := make([]namedChoice, 0, len(document.Signals))
	for _, signal := range document.Signals {
		id := strings.TrimSpace(signal.ID)
		if id == "" {
			continue
		}
		parts := make([]string, 0, 3)
		if signal.Provider != "" {
			parts = append(parts, signal.Provider)
		}
		if len(signal.Statuses) > 0 {
			parts = append(parts, "HTTP "+strconv.Itoa(signal.Statuses[0]))
		}
		if signal.ErrorType != "" {
			parts = append(parts, signal.ErrorType)
		}
		if signal.Semantic != "" {
			parts = append(parts, signal.Semantic)
		}
		description := strings.Join(parts, " · ")
		if signal.Shadowed {
			description = strings.TrimSpace(description + " · 已被覆盖")
		}
		choices = append(choices, namedChoice{Value: id, Description: description})
	}
	return choices
}

// listFailurePolicyKinds 返回可覆盖的失败分类（契约策略表的 kind）。
func listFailurePolicyKinds(aiHome string) []string {
	_ = upstreamfailurepolicy.Load(context.Background(), aiHome)
	document := upstreamfailurepolicy.Effective()
	if document == nil {
		return nil
	}
	kinds := make([]string, 0, len(document.Policies))
	seen := make(map[string]bool, len(document.Policies))
	for _, policy := range document.Policies {
		kind := strings.TrimSpace(policy.Kind)
		if kind == "" || seen[kind] {
			continue
		}
		seen[kind] = true
		kinds = append(kinds, kind)
	}
	sort.Strings(kinds)
	return kinds
}

// listLearnedCorrections 返回已学习的拼写纠正（aih shell typo forget 的取值）。
func listLearnedCorrections(aiHome string) []namedChoice {
	corrections := shellsetup.NewCorrectionsStore(aiHome).List()
	choices := make([]namedChoice, 0, len(corrections))
	for _, correction := range corrections {
		typo := strings.TrimSpace(correction.Typo)
		if typo == "" {
			continue
		}
		choices = append(choices, namedChoice{
			Value:       typo,
			Description: strings.Join(correction.Argv, " "),
		})
	}
	return choices
}

// listNativePlugins 读取托管原生插件的 id。
func listNativePlugins(aiHome string) []namedChoice {
	return listManagedResources(aiHome, "native-plugin")
}

// listSkills 读取托管的原生 skill id。
func listSkills(aiHome string) []namedChoice {
	return listManagedResources(aiHome, "skill")
}

// listManagedResources 读取 app_kv 的 native-resources.managed.v1。
// 与 aih native plugin list / aih skill list 同源；removed=true 的资源不参与补全。
func listManagedResources(aiHome, kind string) []namedChoice {
	choices := make([]namedChoice, 0, 8)
	withReadDB(aiHome, func(database *sql.DB) {
		var raw string
		if err := database.QueryRow(
			"SELECT value FROM app_kv WHERE key = ?", "native-resources.managed.v1").Scan(&raw); err != nil {
			return
		}
		var state struct {
			Resources []struct {
				ID      string `json:"id"`
				Kind    string `json:"kind"`
				Host    string `json:"host"`
				Version string `json:"version"`
				Enabled bool   `json:"enabled"`
				Removed bool   `json:"removed"`
			} `json:"resources"`
		}
		if err := json.Unmarshal([]byte(raw), &state); err != nil {
			return
		}
		for _, resource := range state.Resources {
			id := strings.TrimSpace(resource.ID)
			if id == "" || resource.Removed || strings.TrimSpace(resource.Kind) != kind {
				continue
			}
			parts := make([]string, 0, 3)
			if resource.Host != "" {
				parts = append(parts, resource.Host)
			}
			if resource.Version != "" {
				parts = append(parts, resource.Version)
			}
			parts = append(parts, map[bool]string{true: "enabled", false: "disabled"}[resource.Enabled])
			choices = append(choices, namedChoice{Value: id, Description: strings.Join(parts, " · ")})
		}
	})
	return choices
}

// aihPluginControlState 是 plugins.control.v1 里补全需要的只读投影。
type aihPluginControlState struct {
	Installed []struct {
		PluginID string `json:"pluginId"`
		Version  string `json:"version"`
		Manifest struct {
			Contributes []struct {
				ID         string `json:"id"`
				Capability string `json:"capability"`
			} `json:"contributes"`
		} `json:"manifest"`
	} `json:"installed"`
	Instances []struct {
		InstanceID string `json:"instanceId"`
		PluginID   string `json:"pluginId"`
		Version    string `json:"version"`
		Enabled    bool   `json:"enabled"`
	} `json:"instances"`
}

// readAIHPluginControlState 只读复刻 pluginhost 的控制状态视图：
// 候选来自已安装版本与实例；插件宿主没启动也能补全。
func readAIHPluginControlState(aiHome string) aihPluginControlState {
	var state aihPluginControlState
	withReadDB(aiHome, func(database *sql.DB) {
		var raw string
		if err := database.QueryRow(
			"SELECT value FROM app_kv WHERE key = ?", "plugins.control.v1").Scan(&raw); err != nil {
			return
		}
		_ = json.Unmarshal([]byte(raw), &state)
	})
	return state
}

// listAIHPluginIDs 返回已安装插件 ID，按启用实例/版本排序描述。
func listAIHPluginIDs(aiHome string) []namedChoice {
	state := readAIHPluginControlState(aiHome)
	versions := make(map[string][]string)
	enabled := make(map[string]bool)
	for _, item := range state.Installed {
		id := strings.TrimSpace(item.PluginID)
		if id == "" {
			continue
		}
		version := strings.TrimSpace(item.Version)
		if version != "" {
			versions[id] = append(versions[id], version)
		} else {
			versions[id] = versions[id]
		}
	}
	for _, instance := range state.Instances {
		id := strings.TrimSpace(instance.PluginID)
		if id == "" {
			continue
		}
		if instance.Enabled {
			enabled[id] = true
		}
	}
	choices := make([]namedChoice, 0, len(versions))
	for id, list := range versions {
		sort.Strings(list)
		parts := make([]string, 0, 3)
		if len(list) > 0 {
			parts = append(parts, "v"+list[len(list)-1])
		}
		if enabled[id] {
			parts = append(parts, "enabled")
		} else {
			parts = append(parts, "installed")
		}
		choices = append(choices, namedChoice{Value: id, Description: strings.Join(parts, " · ")})
	}
	sort.Slice(choices, func(left, right int) bool { return choices[left].Value < choices[right].Value })
	return choices
}

// listAIHPluginInstances 返回实例 ID（disable 的取值）。
func listAIHPluginInstances(aiHome string) []namedChoice {
	state := readAIHPluginControlState(aiHome)
	choices := make([]namedChoice, 0, len(state.Instances))
	for _, instance := range state.Instances {
		id := strings.TrimSpace(instance.InstanceID)
		if id == "" {
			continue
		}
		parts := make([]string, 0, 3)
		if pluginID := strings.TrimSpace(instance.PluginID); pluginID != "" {
			parts = append(parts, pluginID)
		}
		if version := strings.TrimSpace(instance.Version); version != "" {
			parts = append(parts, "v"+version)
		}
		parts = append(parts, map[bool]string{true: "enabled", false: "disabled"}[instance.Enabled])
		choices = append(choices, namedChoice{Value: id, Description: strings.Join(parts, " · ")})
	}
	sort.Slice(choices, func(left, right int) bool { return choices[left].Value < choices[right].Value })
	return choices
}

// listAIHPluginContributions 返回所有已安装版本声明的 contributionId（call 的取值）。
func listAIHPluginContributions(aiHome string) []namedChoice {
	state := readAIHPluginControlState(aiHome)
	seen := make(map[string]struct{})
	choices := make([]namedChoice, 0, 64)
	for _, item := range state.Installed {
		pluginID := strings.TrimSpace(item.PluginID)
		version := strings.TrimSpace(item.Version)
		for _, contribution := range item.Manifest.Contributes {
			id := strings.TrimSpace(contribution.ID)
			if id == "" {
				continue
			}
			if _, exists := seen[id]; exists {
				continue
			}
			seen[id] = struct{}{}
			parts := make([]string, 0, 3)
			if capability := strings.TrimSpace(contribution.Capability); capability != "" {
				parts = append(parts, capability)
			}
			if pluginID != "" {
				parts = append(parts, pluginID)
			}
			if version != "" {
				parts = append(parts, "v"+version)
			}
			choices = append(choices, namedChoice{Value: id, Description: strings.Join(parts, " · ")})
		}
	}
	sort.Slice(choices, func(left, right int) bool { return choices[left].Value < choices[right].Value })
	return choices
}
