package webuiappentriesapi

import (
	"context"
	"debug/pe"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"

	"github.com/madou1217/ai_home/core/harnesses"
	"github.com/madou1217/ai_home/core/providers"
	"github.com/madou1217/ai_home/internal/adapters/hostapps"
	"github.com/madou1217/ai_home/internal/runtime/appinstall"
	toolkitapps "github.com/madou1217/ai_home/internal/runtime/toolkit/apps"
)

const (
	// entriesCacheTTL 与 Node 的 app-entries 检测器一致：30 秒内复用同一份探测结果，
	// 让 WebUI 反复渲染时不必每次都扫盘。
	entriesCacheTTL = 30 * time.Second
	// providerProbeBudget 是单个 Provider 的探测预算。stat / LookPath 正常都在毫秒级，
	// 预算只用于兜住挂起的网络盘或异常 PATH：超时后停止继续探测，把已确认的结果返回，
	// 并在 budgetExceededProviders 里点名，避免整个请求被一个 Provider 拖住。
	providerProbeBudget = 150 * time.Millisecond
	// desktopProbeBudget 只用于 Windows 卸载注册表兜底：本地注册表读取不会像
	// 网络盘那样挂起，但比 stat 慢，不能和 CLI 的 150ms 预算共用，否则会先耗尽
	// 预算、把后面的 CLI 探测（Toolkit 落点）全部跳过。
	desktopProbeBudget = 2 * time.Second

	// 平台键使用 Provider 合同里的取值（不是 runtime.GOOS 的 darwin/win32）。
	platformMacOS   = "macos"
	platformWindows = "windows"
	platformLinux   = "linux"
)

// ProviderCatalog 是探测所需的 Provider 合同来源（生产由 providers.Catalog 实现）。
//
// 只依赖 List：探测按合同的展示顺序遍历，不按 ID 反查。
type ProviderCatalog interface {
	List() []providers.Definition
}

// snapshot 是一次完整探测的结果，probedAt 同时是缓存起点。
//
// 存进缓存后不再修改任何 map，因此并发请求可以共享同一份快照直接序列化。
type snapshot struct {
	entries        map[string]entryView
	capabilities   map[string]capabilityView
	probedAt       time.Time
	budgetExceeded []string
}

// detector 是进程级探测单例：持有 30 秒缓存，并负责把合同翻译成宿主机事实。
type detector struct {
	catalog     ProviderCatalog
	hostHomeDir string
	aiHomeDir   string
	lookPath    func(string) (string, error)
	searchDirs  []string
	now         func() time.Time
	platform    string
	accounts    HostAccounts
	scanner     *hostapps.Scanner
	pluginApps  appinstall.RefreshingReader
	// builtinCLIProviders 限定 Toolkit 安装器事实只用于内置 Provider，
	// 避免同名 PATH 可执行文件影响第三方/测试用 Provider 合同。
	builtinCLIProviders map[string]bool

	mu     sync.Mutex
	cached *snapshot
}

func newDetector(dependencies Dependencies, catalog ProviderCatalog) *detector {
	lookPath := dependencies.LookPath
	if lookPath == nil {
		lookPath = exec.LookPath
	}
	now := dependencies.Now
	if now == nil {
		now = time.Now
	}
	hostHomeDir := strings.TrimSpace(dependencies.HostHomeDir)
	platform := resolvePlatformKey(runtime.GOOS)
	scanner := dependencies.Scanner
	if scanner == nil {
		scanner = hostapps.NewScanner(runtime.GOOS)
	}
	if scanner.Platform == "" {
		scanner.Platform = runtime.GOOS
	}
	if len(scanner.EnvRules) == 0 {
		scanner.EnvRules = desktopEnvRules(catalog)
	}
	builtinCLI := make(map[string]bool, 16)
	for _, definition := range providers.BuiltinManifest().Providers {
		if definition.CLI != nil {
			builtinCLI[strings.ToLower(strings.TrimSpace(definition.ID))] = true
		}
	}
	return &detector{
		catalog:             catalog,
		hostHomeDir:         hostHomeDir,
		aiHomeDir:           strings.TrimSpace(dependencies.AIHomeDir),
		lookPath:            lookPath,
		searchDirs:          defaultSearchDirs(hostHomeDir, platform),
		now:                 now,
		platform:            platform,
		accounts:            dependencies.Accounts,
		scanner:             scanner,
		pluginApps:          dependencies.PluginApps,
		builtinCLIProviders: builtinCLI,
	}
}

// desktopEnvRules 从 Provider 合同派生 macOS 环境变量反读规则。
//
// 只收录同时声明 UserDataEnvKey 与 macOS PathIncludes 的桌面客户端：没有
// PathIncludes 就无法确认可执行文件归属，宁可漏判也不猜。
func desktopEnvRules(catalog ProviderCatalog) []hostapps.EnvRule {
	rules := make([]hostapps.EnvRule, 0, 4)
	for _, definition := range catalog.List() {
		if definition.CLI == nil || definition.CLI.DesktopClient == nil {
			continue
		}
		client := definition.CLI.DesktopClient
		envKey := strings.TrimSpace(client.UserDataEnvKey)
		if envKey == "" || client.MacOS == nil || len(client.MacOS.PathIncludes) == 0 {
			continue
		}
		rules = append(rules, hostapps.EnvRule{
			EnvKey:       envKey,
			PathIncludes: append([]string(nil), client.MacOS.PathIncludes...),
		})
	}
	return rules
}

// detect 返回当前快照；refresh 为 true 时跳过缓存重新探测。
//
// 第二个返回值表示本次是否直接命中了缓存，供响应里的 cached 字段使用。
func (detector *detector) detect(refresh bool) (snapshot, bool) {
	detector.mu.Lock()
	defer detector.mu.Unlock()
	now := detector.now()
	if !refresh && detector.cached != nil && now.Sub(detector.cached.probedAt) < entriesCacheTTL {
		return *detector.cached, true
	}
	entries, capabilities, budgetExceeded := detector.probe()
	detector.cached = &snapshot{
		entries:        entries,
		capabilities:   capabilities,
		probedAt:       detector.now(),
		budgetExceeded: budgetExceeded,
	}
	return *detector.cached, false
}

// probe 遍历 Provider 合同，逐个探测桌面 App 与 CLI 入口。
//
// 只做存在性 / 可执行性判断（LookPath + stat），绝不启动进程或打开 App。
// 没有 CLI 合同的 Provider 与 Node 一致：整体跳过，不产生条目。
func (detector *detector) probe() (map[string]entryView, map[string]capabilityView, []string) {
	entries := make(map[string]entryView)
	capabilities := make(map[string]capabilityView)
	budgetExceeded := make([]string, 0)

	for _, definition := range detector.catalog.List() {
		if definition.CLI == nil {
			continue
		}
		cliBudget := newProbeBudget(detector.now, providerProbeBudget)
		platformConfig := desktopPlatformFor(definition.CLI.DesktopClient, detector.platform)
		binaryName := strings.TrimSpace(definition.CLI.BinaryName)
		if binaryName == "" {
			// 与 Node 一致：没有显式 BinaryName 时按 Provider ID 找同名可执行文件。
			binaryName = definition.ID
		}
		// CLI 先探测：Windows 的桌面注册表兜底会消耗更长预算，不能让它把
		// 后面的 Toolkit CLI 落点判定一起跳过。
		cli := false
		if definition.Clients.CLI && binaryName != "" {
			cli = detector.findExecutable([]string{binaryName}, cliBudget)
			// 与 Toolkit / WebUI 启动共用同一份「CLI 在哪里」事实：ZCode CLI 是
			// Desktop bundle 内的 node 脚本（zcode.cjs）或 ~/.local/bin/zcode 包装器，
			// 不能只用 binaryName 在 PATH/固定目录里找裸可执行文件。
			if !cli && !cliBudget.over() {
				cli = detector.toolkitCLIInstalled(definition.ID)
			}
		}
		desktopBudget := newProbeBudget(detector.now, desktopProbeBudget)
		desktop := false
		if definition.Clients.Desktop && platformConfig != nil {
			cliBinary := ""
			if definition.Clients.CLI {
				cliBinary = binaryName
			}
			desktop = detector.desktopInstalled(definition.ID, platformConfig, cliBinary, desktopBudget)
		}
		entries[definition.ID] = entryView{Desktop: desktop, CLI: cli}

		label := strings.TrimSpace(definition.Presentation.Label)
		if label == "" {
			label = definition.ID
		}
		capabilities[definition.ID] = capabilityView{
			Desktop:              definition.Clients.Desktop && platformConfig != nil,
			CLI:                  definition.Clients.CLI && binaryName != "",
			Label:                label,
			ExternalHarness:      false,
			CrossProviderHarness: harnesses.SupportsCrossProvider(definition.ID),
		}
		if cliBudget.exhausted || desktopBudget.exhausted {
			budgetExceeded = append(budgetExceeded, definition.ID)
		}
	}
	// 外部 harness 不是 Provider：只声明「能作为 CLI 打开」与自身能力，桌面恒为 false。
	for _, harness := range harnesses.List() {
		budget := newProbeBudget(detector.now, providerProbeBudget)
		cli := harness.BinaryName != "" && detector.findExecutable([]string{harness.BinaryName}, budget)
		entries[harness.ID] = entryView{Desktop: false, CLI: cli}
		capabilities[harness.ID] = capabilityView{
			Desktop:              false,
			CLI:                  harness.BinaryName != "",
			Label:                harness.Label,
			ExternalHarness:      true,
			CrossProviderHarness: harness.SupportsCrossProvider,
			InteractiveKind:      harness.InteractiveKind,
			ManagedAppID:         harness.ManagedAppID,
		}
		if budget.exhausted {
			budgetExceeded = append(budgetExceeded, harness.ID)
		}
	}
	detector.mergePluginApps(entries, capabilities)
	return entries, capabilities, budgetExceeded
}

// mergePluginApps 把插件声明的 app.install 状态并入入口事实。
//
// 只读缓存，绝不在这里等待插件 RPC：缓存未就绪时触发一次后台刷新，本次仍按
// 未安装返回；下一轮轮询（30 秒缓存）会看到新状态。
func (detector *detector) mergePluginApps(entries map[string]entryView, capabilities map[string]capabilityView) {
	source := detector.pluginApps
	if source == nil {
		return
	}
	// 总是触发一次后台刷新：Refresh 内部有 TTL 与单飞，插件代次切换也能被发现；
	// 本次探测只读缓存，不等待插件 RPC。
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		_ = source.Refresh(ctx)
	}()
	apps := source.Apps()
	statuses := source.Snapshot()
	if len(apps) == 0 {
		return
	}
	known := make(map[string]bool, 32)
	for _, definition := range detector.catalog.List() {
		known[definition.ID] = true
	}
	for _, app := range apps {
		if app.Provider == "" || !known[app.Provider] || !app.SupportsPlatform(appinstall.CurrentPlatform()) {
			continue
		}
		accountKind := app.AccountKind()
		if accountKind != "desktop" && accountKind != "cli" {
			// IDE 等独立产品默认不进入账号入口，不能把安装状态算到 Desktop 上。
			continue
		}
		entry := entries[app.Provider]
		capability := capabilities[app.Provider]
		if capability.Label == "" {
			capability.Label = app.Name
		}
		status := statuses[app.AppID]
		if accountKind == "cli" {
			capability.CLI = true
			entry.CLI = entry.CLI || status.Installed
		} else {
			capability.Desktop = true
			entry.Desktop = entry.Desktop || status.Installed
		}
		entries[app.Provider] = entry
		capabilities[app.Provider] = capability
	}
}

// running 返回本次扫描到的运行中账号。
//
// 不在 30 秒缓存里：运行态是用户可见的即时状态（打开/关闭后马上要变），进程扫描
// HTTP 层短暂合并并发读取，显式刷新跳过已完成快照，复用在途探测。
func (detector *detector) running(ctx context.Context) (hostapps.Running, error) {
	empty := hostapps.Running{
		DesktopPIDs: map[string][]int{},
		CLIPIDs:     map[string][]int{},
	}
	if detector.accounts == nil || detector.scanner == nil || detector.aiHomeDir == "" {
		return empty, nil
	}
	var accounts []hostapps.Account
	var aliases map[string]string
	var err error
	if source, ok := detector.accounts.(interface {
		AccountSnapshot(context.Context) ([]hostapps.Account, map[string]string, error)
	}); ok {
		accounts, aliases, err = source.AccountSnapshot(ctx)
	} else {
		accounts, err = detector.accounts.ListAccounts(ctx)
		if err == nil {
			aliases, err = detector.accounts.ListCLIAliases(ctx)
		}
	}
	if err != nil {
		return empty, err
	}
	desktopProviders := make(map[string]bool, 16)
	for _, definition := range detector.catalog.List() {
		desktopProviders[definition.ID] = definition.Clients.Desktop
	}
	for index := range accounts {
		accounts[index].Desktop = desktopProviders[strings.ToLower(accounts[index].Provider)]
	}
	return detector.scanner.ScanRunning(ctx, accounts, detector.aiHomeDir, aliases)
}

// unfilledFields 列出当前依赖下仍然没有可信来源的键；每次返回新切片。
func (detector *detector) unfilledFields() []string {
	if detector.accounts != nil && detector.scanner != nil && detector.aiHomeDir != "" {
		return []string{}
	}
	return []string{
		"runningAccounts",
		"runningAccountPids",
		"runningCliAccounts",
		"runningCliAccountPids",
	}
}

// desktopInstalled 按平台解析桌面客户端是否已安装。
//
// macOS 以 manifest 的 installPaths（.app bundle）为准，与 Node 相同：bundle 存在即视为
// 已安装，不再要求内部可执行文件可见。Windows 先查 manifest 安装路径与常见安装根目录，
// 再回落到 PATH 与卸载注册表。Linux 只有 PATH 一种入口。
func (detector *detector) desktopInstalled(
	provider string,
	platformConfig *providers.DesktopPlatform,
	cliBinaryName string,
	budget *probeBudget,
) bool {
	desktopExecNames := excludeCLICollidingExecNames(platformConfig.ExecNames, cliBinaryName)
	switch detector.platform {
	case platformMacOS:
		return detector.macOSBundleExists(platformConfig, budget)
	case platformWindows:
		for _, candidate := range windowsDesktopCandidates(platformConfig, detector.hostHomeDir) {
			if budget.over() {
				return false
			}
			// 安装路径候选要求 GUI 子系统 PE：Windows 文件名不区分大小写，
			// CodeBuddy 家族的 console CLI 可能与桌面端共用同名可执行文件，
			// 不能把 CLI 当成桌面端。
			if windowsGUIExecutable(candidate) {
				return true
			}
		}
		// MSIX 执行别名（ChatGPT.exe 等）由 PATH 解析；别名不是普通 PE，
		// 因此这条路不再做 GUI 子系统校验。排除与 CLI 同名的条目（如 Codex.exe、
		// Claude.exe、CodeBuddy.exe），避免把命令行入口误判成已安装桌面端。
		if detector.findExecutable(desktopExecNames, budget) {
			return true
		}
		if budget.over() {
			return false
		}
		// 安装目录名与产品名不一致（Antigravity IDE / ai.opencode.desktop）或装在
		// 自定义目录时，只有卸载注册表能给出真实落点。只读注册表，不拉起 PowerShell。
		record := toolkitapps.FindRegisteredWindowsDesktopClient(
			context.Background(),
			provider,
			platformConfig,
			toolkitapps.Options{
				HostHomeDir: detector.hostHomeDir,
				Platform:    detector.platform,
			},
		)
		return record != nil && windowsGUIExecutable(record.ExecutablePath)
	}
	return detector.findExecutable(desktopExecNames, budget)
}

func excludeCLICollidingExecNames(execNames []string, cliBinaryName string) []string {
	cliBase := strings.TrimSuffix(strings.ToLower(strings.TrimSpace(cliBinaryName)), ".exe")
	if cliBase == "" {
		return execNames
	}
	filtered := make([]string, 0, len(execNames))
	for _, rawName := range execNames {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		if strings.TrimSuffix(strings.ToLower(name), ".exe") == cliBase {
			continue
		}
		filtered = append(filtered, name)
	}
	return filtered
}

// macOSBundleExists 展开 {hostHomeDir} 占位符后检查 bundle 是否存在。
func (detector *detector) macOSBundleExists(platformConfig *providers.DesktopPlatform, budget *probeBudget) bool {
	for _, rawPath := range platformConfig.InstallPaths {
		if budget.over() {
			return false
		}
		candidate := strings.TrimSpace(strings.ReplaceAll(rawPath, "{hostHomeDir}", detector.hostHomeDir))
		if candidate == "" {
			continue
		}
		if pathExists(candidate) {
			return true
		}
	}
	return false
}

// toolkitCLIInstalled 用 Toolkit 的安装器路径事实补充探测（例如 ZCode 随
// Desktop 分发的 glm/zcode.cjs 与 ~/.local/bin/zcode 包装器）。
func (detector *detector) toolkitCLIInstalled(provider string) bool {
	normalized := strings.ToLower(strings.TrimSpace(provider))
	if !detector.builtinCLIProviders[normalized] {
		return false
	}
	path := toolkitapps.ResolveProviderCLIPath(normalized, toolkitapps.Options{
		HostHomeDir: detector.hostHomeDir,
		Platform:    detector.platform,
		// 不让 Toolkit 走真实宿主 PATH；安装器声明的目录与 ~/.local/bin 已由
		// CollectPathEntries 覆盖，避免绕过 detector 的 LookPath 测试边界。
		Env: map[string]string{"PATH": "", "Path": ""},
	})
	return strings.TrimSpace(path) != ""
}

// findExecutable 依次尝试 PATH（LookPath）与固定安装落点目录。
//
// 固定目录只覆盖安装器写死的落点，不遍历全盘：LookPath 已经负责 PATH 语义
// （含可执行位判断），固定目录补的是后台 Server 继承的最小 PATH 缺失的
// $HOME/.local/bin 与 Homebrew 前缀。
func (detector *detector) findExecutable(names []string, budget *probeBudget) bool {
	for _, rawName := range names {
		name := strings.TrimSpace(rawName)
		if name == "" {
			continue
		}
		if budget.over() {
			return false
		}
		if _, err := detector.lookPath(name); err == nil {
			return true
		}
		for _, directory := range detector.searchDirs {
			if budget.over() {
				return false
			}
			for _, candidateName := range executableNameVariants(name, detector.platform) {
				if isExecutableFile(filepath.Join(directory, candidateName), detector.platform) {
					return true
				}
			}
		}
	}
	return false
}

// probeBudget 是单个 Provider 的探测预算；耗尽后固定为 true，调用方停止继续 stat。
type probeBudget struct {
	now       func() time.Time
	deadline  time.Time
	exhausted bool
}

func newProbeBudget(now func() time.Time, budget time.Duration) *probeBudget {
	return &probeBudget{now: now, deadline: now().Add(budget)}
}

func (budget *probeBudget) over() bool {
	if budget.exhausted {
		return true
	}
	if budget.now().After(budget.deadline) {
		budget.exhausted = true
	}
	return budget.exhausted
}

// resolvePlatformKey 把 runtime.GOOS 归一到 Provider 合同的平台键。
func resolvePlatformKey(goos string) string {
	switch strings.ToLower(strings.TrimSpace(goos)) {
	case "darwin":
		return platformMacOS
	case "windows":
		return platformWindows
	default:
		return platformLinux
	}
}

// defaultSearchDirs 是 LookPath 之外的固定候选目录。
func defaultSearchDirs(hostHomeDir string, platform string) []string {
	directories := make([]string, 0, 8)
	if hostHomeDir != "" {
		directories = append(directories, filepath.Join(hostHomeDir, ".local", "bin"))
	}
	if platform == platformWindows {
		// Windows 服务/后台进程的 PATH 常只有系统目录：用户级包管理器与 MSIX
		// 执行别名必须显式补上，否则已安装的 CLI/桌面入口全部探测不到。
		if appData := readEnvVar("APPDATA"); appData != "" {
			directories = append(directories, filepath.Join(appData, "npm"))
		}
		if localAppData := readEnvVar("LOCALAPPDATA"); localAppData != "" {
			directories = append(directories,
				filepath.Join(localAppData, "pnpm"),
				filepath.Join(localAppData, "Microsoft", "WindowsApps"),
			)
		}
		if userProfile := readEnvVar("USERPROFILE"); userProfile != "" {
			directories = append(directories, filepath.Join(userProfile, "scoop", "shims"))
		}
		if programData := readEnvVar("ProgramData"); programData != "" {
			directories = append(directories, filepath.Join(programData, "chocolatey", "bin"))
		}
	} else {
		directories = append(directories, "/usr/local/bin", "/opt/homebrew/bin")
	}
	return directories
}

// desktopPlatformFor 取当前平台对应的桌面客户端声明；未声明时返回 nil。
func desktopPlatformFor(client *providers.DesktopClient, platform string) *providers.DesktopPlatform {
	if client == nil {
		return nil
	}
	switch platform {
	case platformMacOS:
		return client.MacOS
	case platformWindows:
		return client.Windows
	case platformLinux:
		return client.Linux
	}
	return nil
}

// windowsDesktopCandidates 组合 manifest installPaths 与常见安装目录。
func windowsDesktopCandidates(platformConfig *providers.DesktopPlatform, hostHomeDir string) []string {
	clientName := strings.TrimSpace(platformConfig.ClientName)
	execNames := trimmedList(platformConfig.ExecNames)
	candidates := make([]string, 0, len(platformConfig.InstallPaths)+6)
	for _, rawPath := range trimmedList(platformConfig.InstallPaths) {
		candidates = append(candidates, expandWindowsDesktopPath(rawPath, hostHomeDir))
	}
	roots := make([]string, 0, 3)
	if clientName != "" {
		if localAppData := readEnvVar("LOCALAPPDATA"); localAppData != "" {
			roots = append(roots, filepath.Join(localAppData, "Programs", clientName))
		}
		if programFiles := readEnvVar("ProgramFiles"); programFiles != "" {
			roots = append(roots, filepath.Join(programFiles, clientName))
		}
		if programFilesX86 := readEnvVar("ProgramFiles(x86)"); programFilesX86 != "" {
			roots = append(roots, filepath.Join(programFilesX86, clientName))
		}
	}
	for _, root := range roots {
		for _, execName := range execNames {
			candidates = append(candidates, filepath.Join(root, execName))
		}
	}
	return candidates
}

// expandWindowsDesktopPath 展开合同 installPaths 里的 Windows 占位符。
//
// 之前这里把 `{localAppData}` 原样交给 os.Stat，带占位符的安装路径永远匹配不到，
// 已安装的桌面端只因路径写在 InstallPaths 里就被判成未安装。
func expandWindowsDesktopPath(raw string, hostHomeDir string) string {
	value := strings.TrimSpace(raw)
	if value == "" {
		return ""
	}
	localAppData := readEnvVar("LOCALAPPDATA")
	if localAppData == "" && hostHomeDir != "" {
		localAppData = filepath.Join(hostHomeDir, "AppData", "Local")
	}
	appData := readEnvVar("APPDATA")
	if appData == "" && hostHomeDir != "" {
		appData = filepath.Join(hostHomeDir, "AppData", "Roaming")
	}
	programFiles := readEnvVar("ProgramFiles")
	if programFiles == "" {
		programFiles = `C:\Program Files`
	}
	programFilesX86 := readEnvVar("ProgramFiles(x86)")
	if programFilesX86 == "" {
		programFilesX86 = `C:\Program Files (x86)`
	}
	replacer := strings.NewReplacer(
		"{hostHomeDir}", hostHomeDir,
		"{localAppData}", localAppData,
		"{appData}", appData,
		"{programFiles}", programFiles,
		"{programFilesX86}", programFilesX86,
	)
	return strings.TrimSpace(replacer.Replace(value))
}

// executableNameVariants 在 Windows 上补 .exe / .cmd / .bat 候选；其它平台原样返回。
// npm/pnpm 在 Windows 上生成的入口是 .cmd（不是原生 .exe），只补 .exe 会漏判。
func executableNameVariants(name string, platform string) []string {
	if platform != platformWindows || strings.Contains(name, ".") {
		return []string{name}
	}
	return []string{name + ".exe", name + ".cmd", name + ".bat", name}
}

// windowsGUIExecutable 判断候选是否为 GUI 子系统 PE。
//
// 桌面端入口必须是 GUI 程序；console CLI（CodeBuddy 家族同名可执行文件的风险）
// 与 0 字节 MSIX 执行别名都不能算桌面端。读不到 PE 头时保守返回 false。
func windowsGUIExecutable(candidate string) bool {
	if !pathExists(candidate) {
		return false
	}
	file, err := pe.Open(candidate)
	if err != nil {
		return false
	}
	defer func() { _ = file.Close() }()
	switch header := file.OptionalHeader.(type) {
	case *pe.OptionalHeader64:
		return header.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	case *pe.OptionalHeader32:
		return header.Subsystem == pe.IMAGE_SUBSYSTEM_WINDOWS_GUI
	}
	return false
}

// isExecutableFile 要求候选是文件且具备可执行位（Windows 不区分可执行位）。
func isExecutableFile(candidate string, platform string) bool {
	info, err := os.Stat(candidate)
	if err != nil || info.IsDir() {
		return false
	}
	if platform == platformWindows {
		return true
	}
	return info.Mode().Perm()&0o111 != 0
}

func pathExists(candidate string) bool {
	if candidate == "" {
		return false
	}
	_, err := os.Stat(candidate)
	return err == nil
}

// readEnvVar 按大小写不敏感读取环境变量：Windows 上 os.Environ 保留存储大小写
// （如 PROGRAMFILES），直接精确匹配会漏读安装目录。
func readEnvVar(key string) string {
	if value, found := os.LookupEnv(key); found && value != "" {
		return value
	}
	lower := strings.ToLower(key)
	for _, entry := range os.Environ() {
		name, value, ok := strings.Cut(entry, "=")
		if ok && strings.ToLower(name) == lower {
			return value
		}
	}
	return ""
}

func trimmedList(values []string) []string {
	trimmed := make([]string, 0, len(values))
	for _, value := range values {
		if text := strings.TrimSpace(value); text != "" {
			trimmed = append(trimmed, text)
		}
	}
	return trimmed
}

// isDesktopHost 与 Node 的判定同义：macOS / Windows 恒为桌面宿主；
// Linux 取决于是否有图形会话信号。
func isDesktopHost(platform string) bool {
	switch platform {
	case platformMacOS, platformWindows:
		return true
	case platformLinux:
		return strings.TrimSpace(os.Getenv("DISPLAY")) != "" ||
			strings.TrimSpace(os.Getenv("WAYLAND_DISPLAY")) != ""
	}
	return false
}
