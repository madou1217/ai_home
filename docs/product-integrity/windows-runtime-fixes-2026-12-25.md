# Windows 运行时修复：客户端入口、TUN、乱码（2026-12-25 真机）

主机：`Windows - MeaDeo`（Windows 11，aih 1.0.0 win32-x64）。本文记录三类问题
的真实根因、修复与真机证据。

## 1. WebUI 客户端入口（Desktop / CLI）

修复前 `GET /v1/management/webui/app-entries` 只识别到 claude/codex/kimi/qoder 等；
WorkBuddy 已安装却完全没有入口，CodeBuddy/OpenCode 的 CLI 被判未安装。

根因与修复：

- CodeBuddy / CodeBuddy CN / WorkBuddy / WorkBuddy CN 合同缺少
  `desktopClient.windows`，Desktop 能力恒为 false；已补 Windows 平台声明。
- Windows 安装路径里的 `{localAppData}` / `{programFiles}` 占位符未展开，
  带占位符的 InstallPaths 永远 stat 不到；已在 app-entries 探测中展开。
- 安装目录名与产品名不一致（`WorkBuddy`、`ai.opencode.desktop`）或自定义目录时，
  固定路径/PATH 都会漏；已复用 Toolkit 的 native 卸载注册表探测兜底（不拉起
  PowerShell），并校验 GUI 子系统 PE，避免把 console CLI 当桌面端。
- CLI 候选缺 Windows npm/pnpm/WindowsApps/scoop/choco 目录与 `.cmd/.bat`；
  OpenCode Desktop 随包 `resources\opencode-cli.exe` 已纳入 CLI 识别。
- **探测顺序回归**：桌面注册表兜底耗尽了与 CLI 共用的 150ms 预算，导致后面的
  CLI 探测被跳过（真机表现为 codebuddy/opencode CLI 从 true 变 false）。已改为
  CLI 先探测，并给桌面注册表独立的 2s 预算。

真机验证（部署本次构建后）：

```
workbuddy:   cap desktop=True  entry desktop=False（未安装，给安装提示）
workbuddycn: cap desktop=True  entry desktop=True （C:\Program Files\WorkBuddy\WorkBuddy.exe）
codebuddy:   cap desktop=True cli=True  entry cli=True
codebuddycn: cap desktop=True cli=True  entry cli=True
opencode:    cap desktop=True cli=True  entry cli=True（随包 opencode v2.4.2）
zcode/kiro:  未安装，入口为安装提示
budgetExceeded=
```

PE 校验：`WorkBuddy.exe` / `Qoder.exe` Subsystem=2（GUI）；
`%LOCALAPPDATA%\codebuddy\bin\codebuddy.exe` Subsystem=3（console），不会被误判。

## 2. Clash Verge 无法启动 TUN

真机根因：**Clash Verge 的 `cores` 目录缺少 `wintun.dll`**，mihomo 报
`Start TUN listening error: configure tun interface: The system cannot find the file specified.`。
这与 AIH 无关：AIH 不使用 wintun，`aihnetguard.sys` 已 removed/disabled，WinDivert
也没有驱动服务在跑；AIH 的 LocalSystem 服务当时处于 Stopped。

修复：把 Tailscale 自带的官方 WireGuard 签名 `wintun.dll`（0.14.1，签名 Valid）
复制到：

- `C:\ProgramData\clash-verge-service\cores\wintun.dll`
- `C:\Program Files\Clash Verge\wintun.dll`

真机自测（隔离 mihomo，auto-route=false，独立 device，未改动用户配置）：
`[TUN] Tun adapter listening at: AIH-TUN-TEST(...)`，适配器状态 Up；测试进程退出后
适配器自动消失。用户下次在 Clash Verge 打开 TUN 即可。

## 3. Windows 乱码

现象：Clash Verge 日志里的 `🚀/✅` 被读成 `馃懁/鉁?`。直接原因：日志本身是 UTF-8，
诊断脚本用 Windows PowerShell 5.1 默认 ANSI/GBK 读取；不是文件损坏。

产品修复：新增 `internal/wintext` 统一编码边界：

- PowerShell 捕获输出前统一设置
  `[Console]::OutputEncoding=[Text.UTF8Encoding]::new($false)` 与 `$OutputEncoding`；
  真机原始字节验证：无前置 `D6 D0 CE C4`（GBK），有前置 `E4 B8 AD E6 96 87`（UTF-8）。
- 子进程输出按字节收集后解码：UTF-8 BOM → UTF-16LE BOM → UTF-8（容忍截断）→
  GB18030；hostexec、SSH 执行器、作业日志、workspace connector 共用。
- `aih` 与 `aih-server` 启动统一 `SetConsoleOutputCP/CP(65001)`。
- 安装计划（PowerShell / cmd）都加 UTF-8 前置 / `chcp 65001`。

已知边界：第三方安装器若强行写死 GBK 且输出被截断，流式日志块仍可能短暂出现
替换符；最终完整输出会按 GB18030 恢复。
