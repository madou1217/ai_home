# Windows WebUI 客户端入口探测（2026-12-25 真机）

目的：解释并修复「Windows 上很多 Provider 没有 WebUI 打开 CLI / Desktop 入口」。
事实源：`Windows - MeaDeo`（Windows 11，aih 1.0.0 win32-x64）真实
`GET /v1/management/webui/app-entries?refresh=1` 与安装目录/卸载注册表实测。

## 真机结论（修复前）

- `serverRuntime=false`（Windows 是桌面宿主），但 WebUI 的 Desktop 按钮只对
  `capabilities.<provider>.desktop=true` 的 Provider 渲染。
- 已安装却被判成「没有 Desktop」：
  - **WorkBuddy CN**：`C:\Program Files\WorkBuddy\WorkBuddy.exe` 存在，
    卸载注册表 `WorkBuddy 5.12.3`，DisplayIcon 指向同一个 GUI exe；
    但 Provider 合同没有 `desktopClient.windows`，能力直接为 false，
    账号行既没有「打开 Desktop」也没有「安装 Desktop」。
  - 同理 CodeBuddy / CodeBuddy CN / WorkBuddy AI：合同只声明 macOS。
- 已卸载但残留注册表/目录的 Antigravity、opencode、ZCode 被判 false 是正确的。
- CLI 侧：`node`/`npm` 不在服务进程 PATH；npm/pnpm 安装的 CLI 入口是
  `%APPDATA%\npm\*.cmd`、`%LOCALAPPDATA%\pnpm\*.CMD`，而探测只补 `.exe`，
  一旦服务 PATH 精简就会漏判。

## 根因

1. `desktopClient.windows` 同时承担「Toolkit 能否安装」与「WebUI 能否探测/打开」；
   CodeBuddy 家族因为没有官方免交互 Windows 安装源而完全不声明，导致已安装的
   桌面端也失去打开入口。
2. `webuiappentriesapi.windowsDesktopCandidates` 把合同 `installPaths` 里的
   `{localAppData}` / `{programFiles}` 占位符原样交给 `os.Stat`，带占位符的
   Windows 安装路径永远匹配不到。
3. Windows 探测只看固定路径与 PATH，没有复用 Toolkit 的卸载注册表发现；
   安装目录名与产品名不一致（`Antigravity IDE`、`ai.opencode.desktop`、
   `WorkBuddy`）或用户自定义安装目录时无法识别。
4. CLI 固定候选目录只有 `~/.local/bin`，Windows 的 npm/pnpm/WindowsApps/
   scoop/choco 目录与 `.cmd`/`.bat` 后缀都没覆盖；另外 OpenCode Desktop 在
   Windows 把 CLI 随桌面端分发为 `resources\opencode-cli.exe`，独立 `opencode`
   命令不存在时会被误判为未安装（真机实测该 exe 可运行 `opencode v2.4.2`）。

## 本次改动

- `core/providers/builtins.go`：CodeBuddy / CodeBuddy CN / WorkBuddy /
  WorkBuddy CN 补 `DesktopClient.Windows`（客户端名、进程/可执行名、候选安装
  路径、卸载注册表产品名）。WorkBuddy CN 的 `C:\Program Files\WorkBuddy\
  WorkBuddy.exe` 是本次真机验证路径；其余为按官方默认落点与安装提示声明的候选。
- `internal/transport/http/webuiappentriesapi/detector.go`：
  - 展开 Windows 安装路径占位符；
  - 安装路径候选与注册表命中都要求 **GUI 子系统 PE**，避免把同目录 console
    CLI（CodeBuddy 家族 `codebuddy.exe`）当成桌面端；
  - 固定路径/PATH 都失败时，用 Toolkit 的 native 卸载注册表探测兜底
    （只读注册表，不拉起 PowerShell，避免计划任务上下文挂起）；
  - Windows CLI 候选补 `%APPDATA%\npm`、`%LOCALAPPDATA%\pnpm`、
    `%LOCALAPPDATA%\Microsoft\WindowsApps`、scoop/choco 目录与
    `.cmd`/`.bat` 后缀。
- `internal/runtime/toolkit/apps/desktop_detect_registry.go`：导出
  `FindRegisteredWindowsDesktopClient`，与 Toolkit 安装探测共用同一份注册表事实。
- `internal/runtime/toolkit/apps/catalog_installers.go`：OpenCode CLI 识别
  `opencode-cli` 并补 `%LOCALAPPDATA%\Programs\ai.opencode.desktop\resources`
  候选目录（桌面端随包 CLI）。

## 验证

- Windows 真机 PE 头：`C:\Program Files\WorkBuddy\WorkBuddy.exe` 与
  `Qoder.exe` / `Qoder IDE.exe` 的 Subsystem=2（GUI）；
  `%LOCALAPPDATA%\codebuddy\bin\codebuddy.exe` Subsystem=3（console），
  GUI 校验会拒绝把它当桌面端。
- 卸载注册表：`WorkBuddy 5.12.3` 的 DisplayIcon 指向上述 GUI exe。
- 桌面端随包 CLI：`%LOCALAPPDATA%\Programs\ai.opencode.desktop\resources\
  opencode-cli.exe --version` 返回 `opencode v2.4.2`，`--help` 是完整 CLI 入口。
- Go：`go build ./...`、windows/linux 交叉编译受影响包、
  `core/providers` / `webuiappentriesapi` / `aihserver` 测试通过；
  `internal/runtime/toolkit/apps` 的 `TestAppInstallJobManagerLifecycleAndRetries`
  在本次改动前的 HEAD worktree 上同样失败（既有问题，与本改动无关）。

## 已知边界

- Windows 机器上的 aih 是 1.0.0 发行包；新探测器要随下一次 Windows 发行包
  安装后才生效。本次只在源码/合同层验证，未替换真机服务。
- CodeBuddy 家族 Windows 仍依赖官方浏览器下载页安装（Toolkit 人工提示）；
  本改动只负责「已安装可发现、可打开」，不新增自动安装源。
