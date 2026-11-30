# Windows 原生桌面发行验收记录

日期：2026-12-01。最终候选：`879aaac2d1c069ca61208253dd1d4375a874176f`。四档 DPI 组件与三档完整 helper 验收的基线为 `26336046a09d8dbbdb5564ddd562430e5d063d6f`；最终合并后的完整 helper 另行构建，追加 200% 实际端到端验收，并在最终提交上完成 Windows X64、ARM64 原生 CI。本报告按产物身份分别记录结果。

证据根目录：`.test-artifacts/launcher-porcelain/vm/`。原始截图、日志及本地执行工具保存在该忽略目录。各架构 CI 的最终运行编号和结论由总验收报告关联。

## 平台与产物身份

实际来宾平台为 Windows 10 build 19044，操作系统和运行进程均为原生 X64。交互 RDP 会话包含两块 Windows 实际枚举的虚拟监视器，每块 1920×1080；虚拟桌面边界为 X=-1920、Y=0、3840×1080，覆盖负坐标副屏。这里的双屏结果来自 RDP 虚拟监视器。

| 产物或源码 | SHA-256 |
| --- | --- |
| 生产 `LauncherTrayPopover.cs` | `b022b739b8d141ca68205a2073b07cdd322706074a8c7c395302320d8b7bb949` |
| 候选 Windows `Program.cs` | `1d2919682743b5182b12d7027d672dbd06f5d149f14fdecf4634b5397cb69d86` |
| 三档端到端基线 X64 helper | `93f0fa2c0be69d3bc103a2bdb7c591abc35ad5150696a88efbd823d9851c5d69` |
| 最终合并 X64 helper，追加 200% 完整验收 | `5e230ccf169493637af2f414c7d2baec179ad9e4dfdad5b467bbfb9fbe82c705` |
| 最终 Windows X64 原生 CI helper | `06f2cd7d890c032d17ea3b296a273b01b25ef2d62bf234bb6206f1e6253f1025` |
| 最终 Windows ARM64 原生 CI helper | `80e6647475bcd78abc9366e8780c41c60be890bcecdfc9b37ab25ac7f1be3af5` |
| Windows X64 启动宿主 | `cdf73b2d57d34b83af03df085741cff3156412b7f857242d967aeabba9b21ca9` |
| 四档 DPI 原生组件验收驱动 | `317f04b3b8b0c91b5fc66bdd92be73e3f5acad5ce2ca2da190cbb25f6dbf45d6` |
| 完整 helper 端到端验收驱动 | `fc5048fee0ffc3fb4748288bd31e9a4e9e7d6792cf0a8cc1aa7a5e6933a0e3e9` |
| 隔离桌面原生验收驱动 | `40ec11bcc4fe3e2169bb97c4d911e0a71d42d059316becac9c02425e14a65b0c` |

实际运行的 X64 helper 与启动宿主均经 PE 头核验为 Windows GUI 子系统。启动后没有这两个程序的控制台窗口。最终合并 X64 helper 的源指纹与二进制摘要再次通过 native manifest 校验；最终提交上的 X64、ARM64 CI 分别保存各自构建的产物摘要，均已实际原生运行通过。

身份与构建证据：`guest-runtime-executable-identity.log`、`windows-final-merged-pe.json`、`windows-final-integrated-win32-x64.log`、`windows-final-merged-win32-x64.log` 和 `windows-native-ci-46495421567/{win32-x64,win32-arm64}/`。

Windows 11 build 26300 X64 正式宿主的安装产物与 manifest 已更新为最终 `5e230ccf…` 候选，旧 `93f0fa2c…` 产物已备份并核验。安装后完整 helper 协议退出码为 0，实际收到 ready 事件；常驻任务保持 Ready，helper 与启动宿主进程均为 0，未重新启动常驻任务。证据：`host-final-merged-recovery.log`（`PASS_INSTALLED_VERIFIED_FINAL_MERGED_CANDIDATE`）和 `host-final-merged-protocol.log`（`PASS_INSTALLED_PROTOCOL_AND_PAUSED_STATE`）。首次安装操作的失败日志 `host-final-merged-install.log` 同样保留，后续恢复核验记录最终成功状态。

## 四档 DPI、双屏真实组件验收

每轮直接运行生产卡片源码，实际创建 WinForms 窗口，在确认当前输入桌面、前台 HWND、窗口归属及鼠标命中后发送真实 Windows 输入，以 `CopyFromScreen` 获取桌面截图。DPI 同时读取 `GetDpiForWindow` 和 WinForms `DeviceDpi`，两者必须一致。

| 缩放 | 两屏实际 DPI | 卡片实际像素尺寸 | 任务退出码 | 完整矩阵 |
| --- | --- | --- | --- | --- |
| 100% | 96 | 260×184 | 0 | PASS |
| 125% | 120 | 325×230 | 0 | PASS |
| 150% | 144 | 390×276 | 0 | PASS |
| 200% | 192 | 520×368 | 0 | PASS |

每个显示器均通过以下场景：

- 打开后早期与正常时机的外部点击关闭。
- 点击不激活的外部窗口后关闭卡片，且目标实际收到该次点击。
- Esc 关闭；上下方向键和 Tab 导航；Enter 与 Space 操作回调恰好发生一次。
- 四角定位保持在实际工作区内，包括负坐标副屏。
- 重复打开/关闭、取消延迟显示、真实前台维持与截图。

四轮均包含 `PASS_COMPLETE_NATIVE_INTERACTIVE`，没有字体绘制异常。每轮保存 10 张实屏 PNG，共 40 张。

证据：`windows-tray-closure/tray-acceptance-guest-dual-{100,125,150,200}/acceptance.log` 及同目录 PNG。

## 完整生产 helper 端到端验收

下列三轮使用同一 X64 helper `93f0fa2c…` 和同一端到端驱动。入口是 Explorer 的真实通知图标，输入前确认目标窗口与生产进程身份；退出通过卡片中的退出操作完成。

| 缩放 | 实际 DPI | 正常 Launcher 尺寸 | 空结果尺寸 | 清空查询后 | 结果 |
| --- | --- | --- | --- | --- | --- |
| 100% | 96 | 744×556 | 652×394 | 原位置、原尺寸 | PASS |
| 150% | 144 | 1116×832 | 978×590 | 原位置、原尺寸 | PASS |
| 200% | 192 | 1255×936 | 1304×788 | 原位置、原尺寸 | PASS |

三轮均通过：

- 静默启动；真实托盘右键打开；Esc、外部点击、再次右键关闭。
- 从卡片打开实际 Launcher，窗口边界位于目标显示器工作区内。
- 搜索框、结果内容、详情和底部操作完整可见。200% 实屏截图另经独立目视复核。
- 实际输入查询 `aihzzzznomatchyyyy`，UIAutomation 读取到相同查询值，进入空结果状态。
- 实际清空查询，窗口恢复初始位置和尺寸；重复布局没有累计缩放。
- 关闭 Launcher 后再次打开托盘，执行退出；对应 helper 与启动宿主均退出，连续观察 10 秒没有同路径进程重新启动。
- 随后的独立任务和进程快照确认任务已结束、结果为 0，生产测试进程为空。

每轮包含 `PASS_COMPLETE_PRODUCTION_HELPER_E2E`，保存 4 张实屏 PNG、完整日志、最终进程快照和宿主结束日志，共 12 张 PNG。

证据：`windows-tray-closure/full-helper-e2e-{100,150,200}/` 内的 `acceptance.log`、`final-state.json`、`host-final.log` 和 PNG。

## 最终合并候选的 200% 追加验收

最终 X64 候选 `5e230ccf…` 在 Windows 10 原生 X64、双屏、实际 192 DPI 下完成同一真实端到端链路。此前单轮预检再次确认两屏均为 `GetDpiForWindow=DeviceDpi=192`，并通过完整原生组件矩阵。

| 最终候选场景 | 实际结果 |
| --- | --- |
| 托盘右键、Esc、外部点击、重复右键 | PASS |
| 打开实际 Launcher | 1255×936，完整位于 1920×1000 工作区内 |
| 真实查询进入空结果 | 1304×788，搜索及底部操作完整可见 |
| 实际清空查询 | 恢复原始 1255×936 及原位置，无累计缩放 |
| 真实托盘退出 | helper 与启动宿主退出，10 秒不复活 |
| 独立任务与进程快照 | 任务结果 0，测试 helper 与宿主进程为空 |

产物 manifest、运行前校验及最终快照均对应 `5e230ccf169493637af2f414c7d2baec179ad9e4dfdad5b467bbfb9fbe82c705`。完整日志含 `PASS_COMPLETE_PRODUCTION_HELPER_E2E`，4 张新的实际截图已经回收并目视复核。原基线三档证据保留。

证据：`windows-tray-closure/full-helper-e2e-merged-200/`、`windows-tray-closure/tray-preflight-merged-200/` 和 `windows-tray-closure-merged-200.zip`。

## 隔离桌面验收工具的实际验证

工具路径：`scripts/package/launcher-acceptance/windows/`。可选参数 `--isolated-desktop` 在当前已登录用户的 `WinSta0` 内创建临时桌面，使用同一用户 token 启动本工具的子进程。实际验收仍采用原生窗口、真实前台、键鼠输入和屏幕截图。

| 场景 | 实际结果 | 恢复与退出 |
| --- | --- | --- |
| Windows 10 X64、双屏、96 DPI 正常执行 | 子进程在本轮唯一桌面完成原生矩阵，退出码 0 | 恢复原线程桌面和输入桌面，父进程退出码 0 |
| 实际 96 DPI，故意要求 97 DPI | 子进程准确报告 DPI 失配并退出 1；父进程拒绝成功 | 仍恢复原线程桌面和输入桌面，父进程退出码 1，无残留进程 |

正常轮的子日志包含与父进程生成值相同的唯一桌面名，以及 `PASS_COMPLETE_NATIVE_INTERACTIVE`；父日志包含 `PASS_CHILD_NATIVE_MATRIX`、`RESTORED_THREAD_DEFAULT`、`RESTORED_INPUT_DEFAULT` 和 `PASS_COMPLETE_ISOLATED_DESKTOP`。成功判断同时要求本轮桌面身份、完整成功标记和实际退出码。

受控失败轮保留真实失败结果，仍包含两个恢复标记，没有 `FAIL_CLEANUP`，没有把失败写成通过。生产 helper 与启动宿主在两轮中始终保持退出。

证据：`windows-tray-closure/isolated-desktop-success/` 与 `windows-tray-closure/isolated-desktop-failure-cleanup/`。正常轮保存 10 张实屏 PNG；受控失败轮保存 1 张失败现场 PNG。首版工具在切换输入桌面之前的失败诊断另存于 `windows-tray-closure/isolated-desktop-sta-failure/`，不计为通过结果。

## 最终提交上的 Windows 原生 CI

[验收运行 46495421567](https://github.com/madou1217/ai_home/actions/runs/46495421567) 的两个 Windows 作业均完成并成功。下载后的 `source.txt` 均为最终提交 `879aaac2d1c069ca61208253dd1d4375a874176f`，完整 helper 协议退出码均为 0。

| 原生平台 | 系统与进程架构 | 实际桌面 | 实际 DPI / 屏幕 | 结果 |
| --- | --- | --- | --- | --- |
| [Windows X64](https://github.com/madou1217/ai_home/actions/runs/46495421567/job/142118900803) | Windows build 26100，OS=X64、进程=X64 | Default | 96 DPI，1024×768 单屏 | 完整 helper 协议及原生卡片矩阵 PASS |
| [Windows ARM64](https://github.com/madou1217/ai_home/actions/runs/46495421567/job/142118900774) | Windows build 26200，OS=Arm64、进程=Arm64 | 本轮独立创建的交互桌面 | 96 DPI，1024×768 单屏 | 完整 helper 协议及原生卡片矩阵 PASS |

两种架构均实际操作卡片窗口并保存 5 张实屏截图，日志包含 `PASS_COMPLETE_NATIVE_INTERACTIVE`。ARM64 父子日志的唯一桌面身份一致，父日志另含 `CHILD_EXIT 0`、`PASS_CHILD_NATIVE_MATRIX`、`RESTORED_THREAD_DEFAULT`、`RESTORED_INPUT_DEFAULT` 和 `PASS_COMPLETE_ISOLATED_DESKTOP`，没有失败或清理失败标记。

证据：`windows-native-ci-46495421567/{win32-x64,win32-arm64}/` 内的 `source.txt`、`runner.json`、`protocol-exit.json`、`aih-translation.exe.launcher.json`、`windows/acceptance.log` 与 PNG；ARM64 另含 `windows/isolated-desktop.log`。逐项核验结果保存在 `windows-native-ci-46495421567/verification.json`。

这些 CI 结果对应完整 helper 启动协议和生产卡片组件的真实原生运行；Explorer 托盘入口及宿主主动退出的完整链路证据见前述 Windows 来宾端到端记录。

## 证据包摘要

以下归档均已从执行环境取回，并核验传输前后 SHA-256 一致。

| 相对证据文件 | SHA-256 |
| --- | --- |
| `windows-tray-closure-component.zip` | `0a92c0593f63cc314481aad48c9608e76687838368074f80257d24f4caff5256` |
| `windows-tray-closure-e2e.zip` | `b0f22ce4b40311459b09b7626ce851fafab5f7368895fef878eb4963080b6497` |
| `windows-isolated-desktop-evidence.zip` | `b075d7b677e200027ec1e486e6fbb3f5a1bcc92ed81b7da43a2caf7ef8a49cf9` |
| `windows-tray-closure-merged-200.zip` | `885f72ca87e2b3425a601576c7fc475be0bd81fb65903b64ecf60e144088ec76` |
