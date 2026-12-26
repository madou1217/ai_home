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

## 4. TUN 回环的自动修复守护（netcompat）

`wintun.dll` 修好后仍会遇到第二类故障：mihomo 的 DIRECT/DNS 流量被自己的 TUN
重新捕获（`reject loopback connection`），表现为打开 TUN 后整机断网、需要
`netsh winsock reset` + 重启。这条不能靠用户手工维护，已做成 `internal/runtime/netcompat`
常驻守护（仅 Windows，`cmd/aih-server` 启动时拉起）：

- **检测**：Clash core 日志目录 ACL 只允许 SYSTEM/Administrators，用户会话的 server
  读不到日志，因此主判据改为「TUN 已启用 + Meta Tunnel 适配器不在 Up + 真实 HTTP
  探测连续失败两次」；日志标记只在可读时作为提前发现。
- **修复**（允许改 Clash 配置）：在 `profiles/Script.js` 注入带标记的 TUN 覆盖块
  （`interface-name`、IP DNS、mixed 栈、strict-route、proxy server 域名走 fake-ip 过滤）；
  显式 Enable 被禁用的 Wintun 适配器（禁用状态下整机 DNS 全部失败，核心重启不会恢复）；
  重启 Clash Verge；仍不通则 Enable+重启物理网卡。修复失败时只记录 failed 状态，
  **不关闭 TUN、不改用户的代理开关**（用户 2026-12-26 明确：不降级、只报告失败）。
  全程不重启系统。
- **状态契约**：`run/netcompat/windows-tun.json` + `GET/POST /v1/management/webui/netcompat[/repair]`，
  WebUI 出口池页用一行紧凑状态（标签、说明、网卡、上次检查、上次修复、立即修复），
  不使用大块提示卡。自动修复成功后保留 `lastAction=repaired` 供用户回看。

真机踩到并修复的两个 bug：

1. 用 `cmd /c start "" "<exe>"` 启动 Clash Verge 时，cmd 不按 CommandLineToArgvW
   解析引号，Go 的转义让 `start` 永久挂住，状态停在“正在重启 Clash”。改为直接
   `Start()` GUI 并 `Release()`，不等待。
2. 被禁用的适配器上 `Restart-NetAdapter` 会阻塞；所有 PowerShell 步骤加 20s 超时，
   重启物理网卡前先 `Enable-NetAdapter`。

真机验证（远程把 Clash 适配器设为 Disabled 后完全不干预）：约 40s 检测到异常，
约 1 分钟状态 `repaired`，适配器 Up，baidu/google 均 200，`lastAction=repaired`；
随后保持 `healthy`。日志：
`TUN adapter state: Clash:Disabled` → `Clash Verge launched` → `已自动修复 TUN`。

失败分支真机验证：把 `profiles/Script.js` 设为只读后触发修复，状态为 `failed`、
`lastAction=failed`、消息「写入 Clash TUN 配置失败；未改动 TUN 设置」；
`enable_tun_mode`/`enable_system_proxy` 均保持原值，网络与 TUN 适配器不受影响；
恢复可写后手动修复回到 `repaired`。

稳定期校验（2026-12-26 追加）：修复探测通过后再观察 10 秒（每 2.5 秒确认适配器
在线并刷新状态），期间掉线视为本次修复不稳定，自动升级为重启物理网卡；第二轮
稳定期仍不过才记 `failed`。真机验证时阶段 1 恰好被后续掉线打断，日志出现
`TUN adapter dropped during stabilization`，随即升级并在约 70 秒后以
「重启物理网卡后恢复」回到 `repaired`，状态稳定 `healthy`、baidu/google 200。

物理网卡重启重试（2026-12-26 追加）：`Restart-NetAdapter` 在真机偶发以退出码 1
失败，现失败后隔 2 秒重试一次，日志区分 `retrying` / `after retry`。真机验证两轮
都失败（`exit status 1`），随后的健康等待与稳定期仍通过，修复以「重启物理网卡后
恢复」完成。已确认原因：计划任务 `com.meadeo.ai_home` 以普通权限运行（XML 无
`RunLevel Highest`），`Enable/Restart-NetAdapter` 需要管理员权限，因此该升级步骤
在默认安装下实际是 no-op；真正恢复来自 Clash 核心重启 + 稳定期校验。

提权（2026-12-26 追加）：`aih server autostart install` 现在用 `schtasks /Create ... /RL HIGHEST`
注册（失败时退回普通注册再回落启动文件夹），服务进程因此带管理员令牌，
`Enable/Restart-NetAdapter` 真正生效。真机验证：维修窗口内不再出现
`restart adapter ... failed`，且重启物理网卡时 SSH 连接被断开（链路真实重启），
修复在约 15 秒内进入稳定期。

网卡选择（同日修复）：服务提权后默认路由可能先经 Wintun，且 Wi-Fi 与有线同时在线的
机器上 `Get-NetRoute` 对象没有 `ifMetric` 属性，原排序等于枚举顺序，曾把 TUN 错绑到
`WLAN 2`。现按 `RouteMetric + Get-NetIPInterface.InterfaceMetric` 取最小者并排除隧道类
适配器；真机选择结果回到 `以太网`（组合度量 25 < Wi-Fi 30）。

## 5. 双击安装默认提权（2026-12-26）

发行包安装器此前要求用户自己“以管理员身份运行”，否则注册的计划任务退回普通权限，
netcompat 的网卡 Enable/Restart 会静默失败。现在 `aih install` 在 Windows 上检测令牌：
非提权时用 `ShellExecuteExW(verb=runas)` 以同一可执行文件和参数重新启动自己并等待
退出码；用户取消 UAC 时明确报「安装需要管理员权限，UAC 确认被取消」。

真机踩到的关键点：**UAC 子进程不继承调用方环境**，PATH/AIH_NODE_BIN 丢失后安装校验
报 `autostart_node_unavailable`（已启用插件需要 node）并停在“恢复后台服务”阶段。
修复：提权前把当前环境（PATH、AIH_HOME_DIR/HOST_HOME/PACKAGE_ROOT/EXECUTABLE/NODE_BIN）
写进 `%TEMP%\aih-elevated-install-<pid>.cmd`，用 runas 执行该脚本，安装完整性校验通过。

真机验证（`schtasks /rl limited` 模拟双击，UAC 点“是”）：
日志 `[aih] 安装需要管理员权限，正在请求 UAC 确认…` → `install_exit=0`，
服务立即 ready；新注册任务 `RunLevel=HighestAvailable`，server 哈希与包内一致，
netcompat 状态 healthy。

## 6. 发行包安装端到端验证（2026-12-26 最终版）

- 安装期 node 发现：双击环境里 nvm 符号链接可能失效，PATH 解析不到 node 会让安装
  校验 `autostart_node_unavailable` 失败。`distributioninstall` 在 PATH 之外补探
  `NVM_HOME`/`%LOCALAPPDATA%\nvm`/`%APPDATA%\nvm` 各版本目录、`Program Files\nodejs`、
  Volta、scoop，找到后固定给服务。
- 提权子进程输出：UAC 子进程控制台不可见，提权脚本把输出与退出码写入
  `%TEMP%\aih-elevated-install.log`；UAC 被取消时父进程明确报
  「安装需要管理员权限，UAC 确认被取消」，旧服务保持运行。
- 真机结果（release 5，`schtasks /rl limited` 模拟双击）：UAC 确认后
  `install_exit=0`，pkg 切换到 `1.0.0-win32-x64-44432930`，旧版本与旧安装备份自动清理，
  任务 `RunLevel=HighestAvailable`，server/CLI 哈希与 manifest 一致，`/ui/` 200，
  netcompat healthy；UAC 取消的那次失败没有影响运行中的旧服务。

## 7. 安装成功/失败钩子（2026-12-26）

- **成功钩子**：安装完成后的回收只保留当前版本（`--keep-backup` 才保留相邻版本与备份），
  旧 pkg 目录、旧安装事务备份按策略删除，安装器输出「已清理 N 份历史发行文件」。
- **失败钩子**：回滚并验证旧版本恢复后，删除本次事务目录和新版本解包目录；若新版本
  CLI 正从该目录运行（Windows 不允许删除自身），先把目录改名进 `pkg/.trash-*` 并把
  时间戳拨旧，下次安装的 GC 立即回收。早于事务记录的失败同样清理新解包目录。
- **回滚启动环境**：恢复旧服务时优先用计划任务自带环境启动（`schtasks /Run`），避免
  继承安装进程里已损坏的 `AIH_NODE_BIN`；WMI 兜底启动前显式清除安装期覆盖变量。
  恢复失败重试一次，整体超时 90s → 180s。
- 真机注入验证：`AIH_NODE_BIN=C:\nonexistent\node.exe` 强制安装失败 →
  `install_exit=1`，原版本与数据恢复、服务 `ready`，失败事务目录被删，新目录进回收区；
  随后一次成功安装 `install_exit=0`，回收区被清理，`pkg/` 只剩当前版本。

## 8. Windows 安装全程静默（2026-12-26）

用户硬性要求：Windows 上所有终端必须静默，安装/提权过程中不得出现任何控制台窗口，
唯一的系统提示只允许 UAC。

- 单文件安装器改为 GUI 子系统（`-H=windowsgui`）：双击不创建控制台；无控制台时
  自身与 CLI 输出写入 `%TEMP%\aih-install.log`，CLI 子进程 `HideWindow`。
- UAC 提权改用 `wscript` 隐藏启动 cmd 包装脚本（`WshShell.Run(...,0,True)`），
  提权后不再出现控制台窗口；子进程输出与退出码写 `%TEMP%\aih-elevated-install.log`。
- autostart 与安装器的服务管理命令（schtasks/powershell）统一 `HideWindow`。
- 解包目录被运行中的服务占用无法删除时，自动解包到同版本备用目录（十六进制后缀），
  安装提交后由 GC 回收。
- 真机验证（wscript 隐藏启动安装器、普通权限任务、UAC 点「是」）：
  `install_exit=0`，`pkg/` 只剩 `1.0.0-win32-x64-1ca9d94c`，server/CLI 哈希与
  manifest 一致，任务 `HighestAvailable`，`/ui/` 200、netcompat healthy；
  旧版本清理「3 份历史发行文件（释放 295 MB）」，全程无控制台窗口。

## 9. netcompat 状态行按需显示修复入口（2026-12-26）

状态行只在 `detected` / `failed` 时显示「立即修复」；`healthy`、`repaired`、`repairing`
不再提供多余入口。真机验证（Windows Edge + CDP）：
- healthy：`TUN 正常 … 上次修复 X 前`，无按钮；
- 故障注入（Script.js 只读 + 禁用 Clash 适配器）：`检测到网络异常 … 上次修复失败`，
  按钮出现；
- 点击后按钮变「正在修复…」，约 20 秒后 `已自动修复 TUN … 上次修复 刚刚`，按钮消失，
  下一轮回到 `TUN 正常`。
