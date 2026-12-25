package providers

import (
	"strings"
	"sync"
)

// Catalog 是只读 Provider 注册表，负责查询身份和声明式能力。
//
// 它不执行认证刷新、协议转换或会话读取；这些行为属于 Integration Adapter。
type Catalog struct {
	mu      sync.RWMutex
	ordered []Definition
	byID    map[string]int
	// dynamic 是插件 Provider（provider.descriptor）注册的合同外条目。
	// 内置合同仍然只读；动态条目整体替换，ID 不允许与内置冲突。
	dynamicOrdered []Definition
	dynamicByID    map[string]int
}

// NewCatalog 从已校验合同构建只读 Provider 注册表。
func NewCatalog(manifest Manifest) (*Catalog, error) {
	if err := ValidateManifest(manifest); err != nil {
		return nil, err
	}
	definitions := cloneDefinitions(manifest.Providers)
	for _, definition := range definitions {
		if err := validateModelPrefix(definition); err != nil {
			return nil, err
		}
	}
	byID := make(map[string]int, len(definitions))
	for index, definition := range definitions {
		byID[definition.ID] = index
	}
	return &Catalog{ordered: definitions, byID: byID, dynamicByID: map[string]int{}}, nil
}

// ReplaceDynamic 用插件宿主当前接受的 Provider 定义替换动态集合。
//
// 动态 Provider 不参与内置合同校验；调用方（pluginhost）已经完成描述符校验。
// 与内置 Provider 同 ID 的条目被忽略，避免插件覆盖内置能力。
func (catalog *Catalog) ReplaceDynamic(definitions []Definition) {
	if catalog == nil {
		return
	}
	dynamicOrdered := make([]Definition, 0, len(definitions))
	dynamicByID := make(map[string]int, len(definitions))
	for _, definition := range definitions {
		id := strings.ToLower(strings.TrimSpace(definition.ID))
		if id == "" || definition.ID != id {
			continue
		}
		if _, builtin := catalog.byID[id]; builtin {
			continue
		}
		if _, duplicate := dynamicByID[id]; duplicate {
			continue
		}
		definition.ID = id
		dynamicByID[id] = len(dynamicOrdered)
		dynamicOrdered = append(dynamicOrdered, cloneDefinition(definition))
	}
	catalog.mu.Lock()
	catalog.dynamicOrdered = dynamicOrdered
	catalog.dynamicByID = dynamicByID
	catalog.mu.Unlock()
}

// List 返回按产品展示顺序排列的防御性副本。
func (catalog *Catalog) List() []Definition {
	if catalog == nil {
		return nil
	}
	catalog.mu.RLock()
	builtin := cloneDefinitions(catalog.ordered)
	dynamic := cloneDefinitions(catalog.dynamicOrdered)
	catalog.mu.RUnlock()
	return append(builtin, dynamic...)
}

// Get 根据大小写不敏感的 Provider ID 返回防御性副本。
func (catalog *Catalog) Get(id string) (Definition, bool) {
	if catalog == nil {
		return Definition{}, false
	}
	key := strings.ToLower(strings.TrimSpace(id))
	catalog.mu.RLock()
	defer catalog.mu.RUnlock()
	if index, found := catalog.byID[key]; found {
		return cloneDefinition(catalog.ordered[index]), true
	}
	if index, found := catalog.dynamicByID[key]; found {
		return cloneDefinition(catalog.dynamicOrdered[index]), true
	}
	return Definition{}, false
}

// CanonicalID 返回规范 Provider ID，不复制包含切片和指针的完整定义。
//
// 账号征召等热路径只需要验证身份时应使用该方法，避免为每一行深复制 Provider 合同。
func (catalog *Catalog) CanonicalID(id string) (string, bool) {
	if catalog == nil {
		return "", false
	}
	key := strings.ToLower(strings.TrimSpace(id))
	catalog.mu.RLock()
	defer catalog.mu.RUnlock()
	if index, found := catalog.byID[key]; found {
		return catalog.ordered[index].ID, true
	}
	if index, found := catalog.dynamicByID[key]; found {
		return catalog.dynamicOrdered[index].ID, true
	}
	return "", false
}

// Contains 判断规范化后的 Provider ID 是否已经注册，不复制完整定义。
func (catalog *Catalog) Contains(id string) bool {
	_, found := catalog.CanonicalID(id)
	return found
}

// Supports 判断 Provider 是否声明了指定能力。
func (catalog *Catalog) Supports(id string, capability Capability) bool {
	definition, ok := catalog.Get(id)
	if !ok {
		return false
	}
	for _, candidate := range definition.Capabilities {
		if candidate == capability {
			return true
		}
	}
	return false
}

// cloneDefinitions 隔离调用方对切片字段的修改。
func cloneDefinitions(definitions []Definition) []Definition {
	cloned := make([]Definition, 0, len(definitions))
	for _, definition := range definitions {
		cloned = append(cloned, cloneDefinition(definition))
	}
	return cloned
}

// cloneDefinition 深复制 Provider 定义中的所有可变切片和指针字段。
func cloneDefinition(source Definition) Definition {
	target := source
	target.Capabilities = append([]Capability(nil), source.Capabilities...)
	target.AuthOptions = append([]AuthOption(nil), source.AuthOptions...)
	target.SessionSync.Events = append([]string(nil), source.SessionSync.Events...)
	target.SessionSync.Hook = cloneHookFormat(source.SessionSync.Hook)
	if source.CLI != nil {
		cli := *source.CLI
		cli.LoginArgs = append([]string(nil), source.CLI.LoginArgs...)
		cli.EnvKeys = append([]string(nil), source.CLI.EnvKeys...)
		cli.DesktopClient = cloneDesktopClient(source.CLI.DesktopClient)
		target.CLI = &cli
	}
	if source.NativeBoundary != nil {
		native := *source.NativeBoundary
		if source.NativeBoundary.Runtime != nil {
			runtime := *source.NativeBoundary.Runtime
			runtime.Env = make(map[string]string, len(source.NativeBoundary.Runtime.Env))
			for key, value := range source.NativeBoundary.Runtime.Env {
				runtime.Env[key] = value
			}
			native.Runtime = &runtime
		}
		native.Config.EnvHomeKeys = append([]string(nil), source.NativeBoundary.Config.EnvHomeKeys...)
		native.Config.UserSettings = append([]string(nil), source.NativeBoundary.Config.UserSettings...)
		native.Config.ProjectSettings = append([]string(nil), source.NativeBoundary.Config.ProjectSettings...)
		native.Config.CLIFlags = append([]string(nil), source.NativeBoundary.Config.CLIFlags...)
		native.Sessions.Flags = append([]string(nil), source.NativeBoundary.Sessions.Flags...)
		native.Sessions.Resume = cloneSessionCommand(source.NativeBoundary.Sessions.Resume)
		native.Sessions.Fork = cloneSessionCommand(source.NativeBoundary.Sessions.Fork)
		native.MCP.Commands = append([]string(nil), source.NativeBoundary.MCP.Commands...)
		native.MCP.ConfigFiles = append([]string(nil), source.NativeBoundary.MCP.ConfigFiles...)
		native.Hooks.Files = append([]string(nil), source.NativeBoundary.Hooks.Files...)
		native.Permissions.Flags = append([]string(nil), source.NativeBoundary.Permissions.Flags...)
		native.Permissions.Modes = append([]string(nil), source.NativeBoundary.Permissions.Modes...)
		target.NativeBoundary = &native
	}
	if source.ModelPrefix != nil {
		prefix := *source.ModelPrefix
		prefix.Aliases = append([]string(nil), source.ModelPrefix.Aliases...)
		target.ModelPrefix = &prefix
	}
	if source.APIKeyClientProfile != nil {
		profile := *source.APIKeyClientProfile
		profile.Protocols = append([]APIKeyClientProtocol(nil), source.APIKeyClientProfile.Protocols...)
		profile.DefaultModels = append([]string(nil), source.APIKeyClientProfile.DefaultModels...)
		target.APIKeyClientProfile = &profile
	}
	return target
}

// cloneHookFormat 深复制 SessionSync 里的 Hook 格式，避免调用方改到合同缓存。
func cloneHookFormat(source *HookFormat) *HookFormat {
	if source == nil {
		return nil
	}
	target := *source
	target.Target = append([]string(nil), source.Target...)
	if len(source.EventMatchers) > 0 {
		target.EventMatchers = make(map[string]string, len(source.EventMatchers))
		for event, matcher := range source.EventMatchers {
			target.EventMatchers[event] = matcher
		}
	}
	if source.FeatureFlag != nil {
		flag := *source.FeatureFlag
		target.FeatureFlag = &flag
	}
	return &target
}

// cloneDesktopClient 深复制桌面客户端平台配置。
func cloneDesktopClient(source *DesktopClient) *DesktopClient {
	if source == nil {
		return nil
	}
	target := *source
	if source.ReloadsHostAuth != nil {
		value := *source.ReloadsHostAuth
		target.ReloadsHostAuth = &value
	}
	target.MacOS = cloneDesktopPlatform(source.MacOS)
	target.Windows = cloneDesktopPlatform(source.Windows)
	target.Linux = cloneDesktopPlatform(source.Linux)
	return &target
}

// cloneDesktopPlatform 深复制单个平台的路径和进程名切片。
func cloneDesktopPlatform(source *DesktopPlatform) *DesktopPlatform {
	if source == nil {
		return nil
	}
	target := *source
	target.ProcessNames = append([]string(nil), source.ProcessNames...)
	target.ExecNames = append([]string(nil), source.ExecNames...)
	target.PathIncludes = append([]string(nil), source.PathIncludes...)
	target.InstallPaths = append([]string(nil), source.InstallPaths...)
	return &target
}

func cloneSessionCommand(source *NativeSessionCommand) *NativeSessionCommand {
	if source == nil {
		return nil
	}
	return &NativeSessionCommand{
		WithID:    append([]string(nil), source.WithID...),
		WithoutID: append([]string(nil), source.WithoutID...),
	}
}
