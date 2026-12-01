# AI Home Launch — Porcelain 托盘验收闭环

日期：2026-12-01（Asia/Shanghai）。本报告汇总失焦关闭、高 DPI、多屏、Windows 来宾桌面、原生架构执行、正式宿主安装与临时环境恢复的证据，并取代同日早期报告中的待验收状态。

合并后的 main 提交：`532556e7a7c454d4cda4e86a2a10a1b43c87fa04`。原生 launcher 源码与构建输入在冻结提交 `879aaac2d1c069ca61208253dd1d4375a874176f` 上完成验收；主线增量与 launcher 构建输入无交集。Windows x64/ARM64、Linux x64/ARM64、Intel Mac 均在 PR native jobs 完成并登记；同一冻结源码的 Apple Silicon Mac 在独立原生 workflow job `142138686488` 完整通过。PR 自身的 ARM job `142139947582` 因 runner 排队被取消，未混入通过统计。

## 1. 交互和显示验收

| 平台 | 实际运行环境 | 显示与缩放 | 实际结果 |
| --- | --- | --- | --- |
| Windows x64 | Windows 10 build 19044，已登录的原生交互桌面 | 两个 1920×1080 RDP 输出，副屏 X=-1920；100/125/150/200% | 四档托盘矩阵全部通过，实际 HWND DPI 与 WinForms DPI 一致 |
| Windows 完整程序 | 同一来宾中的真实 Explorer 通知图标、宿主和完整 helper | 100/150/200%；最终合并候选再执行 200% | 打开、搜索、空结果、清空恢复、Esc、托盘退出与父子进程结束通过 |
| macOS ARM64 | 当前用户的真实 WindowServer 与原生 helper | 原物理屏 1x 加临时 2x 虚拟屏，负坐标副屏，两屏四角 | 失焦、外点、Esc、重复触发、打开主窗口及显示拓扑变化通过 |
| Linux x64 | Ubuntu GNOME 的实际托盘与独立 Xorg/GTK 会话 | 两个 OS/GTK 实际枚举的输出；100/200/300%，两屏四角共 24 个位置 | 真实焦点、外点、键盘打开/退出和 socket 清理通过 |

Porcelain 卡片保持 260×184 逻辑像素与 13 像素圆角。Windows 四档实际尺寸分别为 260×184、325×230、390×276、520×368；macOS 2x 实屏图为 520×368；Linux 三档为 260×184、520×368、780×552。

Windows 组件验收使用真实 `SendInput`、窗口归属与命中检查、`GetDpiForWindow` 和桌面抓屏。每档有十张实屏 PNG。完整程序验收从真实 Explorer 托盘进入实际 Launcher，并通过 UIAutomation 确认输入值和空结果状态。

完整 Launcher 的 200% 正常尺寸为 1255×936，空结果尺寸为 1304×788；清空查询后恢复原位置和尺寸。最终合并候选再次通过此完整链路，搜索、结果列表、详情和底部操作完整可见。用户通过卡片退出后，helper 与宿主均结束，连续观察十秒没有同路径进程自动复活。

macOS 副屏没有用户菜单栏，因此副屏定位使用与生产相同的 `present(anchor:screen:)` 入口；真实托盘点击在用户现有菜单栏完成。临时虚拟屏已移除。

## 2. 实际发现和修复的问题

### Windows

- 使用目标 HWND 的实际 DPI，先确定窗口所在显示器，再绝对重算布局，避免累计缩放。
- 补齐前台获取失败、早期/晚期失焦、非激活窗口外点、工作区与显示参数变化时的收起。可见期鼠标监听不消费其他程序的输入，隐藏后释放。
- 加入重复点击保护，避免同一次托盘点击导致关闭后立即重新打开。
- 修复实际复现的 WinForms 字体释放崩溃：同 DPI 复用字体，切换时先解除控件引用，退出时先销毁控件。
- 高倍率下按工作区完整缩放 Launcher；真实输入与清空查询复验了动态布局不会累积放大。

### macOS

- 补齐窗口焦点、其他应用激活、Space、会话和屏幕变化监听，并完整清理。
- 修复完整 helper 的通用 Escape 处理提前消费托盘按键，改为优先收起托盘。
- 将复杂颜色表达式拆分为明确类型，修复 Intel Swift 编译错误。
- 合并主线新增翻译界面后，Intel 完整 Swift 构建实际触及五分钟时限。只将此编译步骤的上限调整为十分钟，并保留外部取消和原错误链，给失败增加明确的编译阶段标识。最终结果以完成后的原生构建、协议和 AppKit 门禁为准。

### Linux

- Ubuntu 24.04 的实际 WebKit 失败来自 Bubblewrap 的用户命名空间限制。生产安装器在停止现有服务前检查沙箱，需要补配时使用发行版提供的受限 AppArmor profile，然后以普通桌面用户复验。
- 保留系统命名空间限制和 WebKit 沙箱；不覆盖管理员自定义 profile，不以 root 的成功结果冒充桌面用户结果。
- 300% 实屏图暴露系统图标主题缺失：退出图标成了占位图，搜索图标也不清晰。两枚图标改为 GTK/Cairo 原生矢量路径，使用 16 逻辑像素和既有样式颜色；布局、按钮动作、焦点处理保持一致。最终实图与矩阵结果由 Linux 专项报告登记。

## 3. 正式 Windows 宿主安装

最终交付的 Windows x64 helper：

- SHA-256：`5e230ccf169493637af2f414c7d2baec179ad9e4dfdad5b467bbfb9fbe82c705`。
- 构建输入 SHA-256：`2b47ed3461824f4a89e01287e93657382b547174cf33952fd1467994b719d57b`。
- 该产物已通过来宾完整 200% 回归，并已安装到用户指定的正式目录。
- 宿主和 helper 均为 Windows GUI 子系统。安装后的真实协议进程退出码为 0，收到且仅收到一个 ready 事件。
- 旧 helper 已按 SHA-256 核对并备份；正式任务配置没有更改。安装结束后任务为 Ready、驻留进程数为 0，尊重用户主动退出的状态。

清单更新曾因文件替换接口的空备份路径失败。检查确认新可执行文件、旧版本备份和暂存新清单均完整后，以精确摘要为前提、具名备份完成清单替换，再复验清单/程序一致性及协议。原失败记录保留，完成记录分别为 `host-final-merged-recovery.log` 与 `host-final-merged-protocol.log`。

实机交付产物与 CI 产物分别记录，不混用二进制摘要。Windows CI checkout 的换行形式会改变原始构建输入字节，CI 自身的输入指纹、二进制摘要与 source commit 均独立保存。

## 4. 原生架构门禁

本轮已完成并登记 Windows x64/ARM64、Linux x64/ARM64 与 Intel Mac 的原生结果；Apple Silicon Mac job 仍在等待原生 runner。门禁在各自的原生操作系统和架构运行生产二进制的协议检查与实际 UI 验收，记录提交、OS/进程架构、真实窗口、输入、截图和产物清单。六架构总结果只在最后一个 job 完成后更新。

Windows ARM64 的运行器曾有账户提示窗口遮住原测试目标。验收工具现在可以在当前已登录用户的 WinSta0 内创建临时交互桌面，以同一 token 运行原有真实矩阵，再恢复原桌面。它不修改账户、ACL、锁屏状态或其他应用的窗口。

该工具已在 Windows 来宾验证正常路径与受控失败：真实 96 DPI 时故意要求 97 DPI，子进程和父进程准确返回失败，同时仍恢复原线程和输入桌面、清理自有进程。成功还必须同时匹配本轮唯一桌面名、完整矩阵标记和实际退出码。

macOS 门禁同时记录 `uname`、编译进程架构与 `sysctl.proc_translated`，检查 OS/进程架构一致且没有 Rosetta 翻译。

正式发行工作流依赖六架构验收。仅修改验收报告的提交不会重复启动原生矩阵。

## 5. 集成与已有回归

工作在独立 Git worktree 内集成，保留远端 V15 剪贴板、翻译资源与有序传输变化。自动合并曾无提示地产生四个重复 Windows 方法；独立检查后精确去重，保留已验收的完整 Windows 入口源码。

原生构建输入递归覆盖 Swift、C# 与 XAML，并包含构建脚本和 targets 定义。构建开始、完成和写 manifest 前核对输入一致性，旧产物不能冒充修改后的源码。

合并后出现的 Provider 根目录校验问题用已有配置接口做等价修复；manifest、lint 自检和 Provider 合同校验通过。既有 Linux 回归另发现 `os.FileInfo.Sys()` 的类型断言错误，修复保留原有权限和属主策略；同一普通用户执行的四项既有回归全部通过。具体记录见 Linux 专项报告。

## 6. SSH 与临时环境恢复

此前被拒绝的调用止于 ChatGPT 的调用前审查，尚未到达 SSH 或远端设备。按具体目标逐项核对、先保存备份后执行的清理已经成功。[Desktop Commander 对该错误来源的说明](https://desktopcommander.app/help/troubleshooting/tool-call-blocked-by-safety-checks)与实际调用记录一致。

最终恢复结果：

- 先前两项托盘探针任务，以及本轮四项指定的验收任务，都已确认不存在；实际存在的任务在删除前导出并核对 XML 备份。
- 最后追加回归重新建立的两项临时任务，也已再次备份并删除；正式任务配置保持一致且已停止。
- 唯一临时 RDP 入站规则已移除。默认规则与 NLA 均和验收前基线一致，宿主防火墙未修改。
- 自有 FreeRDP、独立 Xorg/Openbox 会话已退出；原 Linux daemon/GTK 与当前 macOS 生产 Server 保持运行。

相关完成记录：`guest-final-tasks-cleanup.log`、`rdp-final-integration-cleanup.log`、`final-integration-display-cleanup.log`。实机证据相对根目录为 `.test-artifacts/launcher-porcelain/vm/`，集成门禁证据位于 `.test-artifacts/launcher-integration/`。

## 7. 详细证据与范围

- [Windows 原生桌面与完整程序验收](2026-12-01-launcher-windows-code-closure.md)
- [macOS 原生桌面与架构验收](2026-12-01-launcher-macos-closure.md)
- [Linux 托盘、沙箱、生命周期与架构验收](2026-12-01-launcher-linux-closure.md)

这些多屏验收包含 RDP 和虚拟显示输出，均由实际操作系统枚举并参与窗口布局。其结果不等于物理显示器插拔或所有 Wayland compositor 的混合缩放认证。原生进程执行、真实输入和实屏截图，与构建产物摘要分别留有证据。

本报告记录桌面实现与发行验收，不将 ad-hoc 签名称为 Developer ID 公证，也不声称创建了公共发行 tag。
