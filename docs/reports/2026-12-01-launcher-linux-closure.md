# Linux Porcelain 托盘与发行运行环境闭环验收

日期：2026-12-01。最终冻结源码验收提交：`624d1fd7b01a56f49812f3a362c0e0d262edf1d7`。

## 结论

Ubuntu 24.04 的 **linux-x64 与 linux-arm64 原生任务均完成并通过**。两种架构都执行了生产 C/GTK 程序、生产 Go 安装前置入口、真实渲染器就绪/升级/失败回退，以及双显示输出和 100%／200%／300% 缩放下的托盘交互。

本轮发现并修复了一个实际发行问题：Ubuntu 24.04 在默认用户命名空间限制下，没有启用 Bubblewrap 所需的受限 AppArmor profile。旧行为在 WebKit 启动阶段崩溃，`ldd` 检查无法发现这个问题。生产安装器现在会在停止现有服务前验证沙箱；需要补配时，通过正常管理员授权启用 Ubuntu 自带的受限 profile，并以普通用户身份复验。

公开执行记录：[launcher-acceptance run 46491187438](https://github.com/madou1217/ai_home/actions/runs/46491187438)。任务 `Native desktop linux-x64`（job `142103904437`）、`Native desktop linux-arm64`（job `142103904392`）的最终状态均为 `success`，生产构建、沙箱前置、生命周期和 GTK 托盘矩阵步骤全部成功。对应证据包名称是 `launcher-acceptance-linux-x64` 和 `launcher-acceptance-linux-arm64`。

## 最新最终候选：879aaac2 图标修复后的 Linux 门禁

最终候选源码为 `879aaac2d1c069ca61208253dd1d4375a874176f`。GitHub launcher-acceptance run `46495421567` 的 linux-x64 job `142118900898` 与 linux-arm64 job `142118901058` 均已完成成功；两 job 的生产 native build、沙箱前置、生命周期、真实 GTK 托盘验收和证据保存步骤全部通过。

| 原生目标 | runner 架构 | 生产 GTK 可执行文件 SHA-256 | 构建输入记录
| --- | --- | --- | --- |
| linux-x64 | x86_64 | `a106804d1f50e97aa472781b2ba473fabaf2284d55e0aba390e44479596b73f2` | `ci-879a-linux-x64/aih-launch-ui.launcher.json`
| linux-arm64 | aarch64 | `0eb7e9b1fdac75be715e2263ce64a824e2964dc7f3b466a2ddda97bdaa1657e4` | `ci-879a-linux-arm64/aih-launch-ui.launcher.json`

两个产物的 `source.txt` 均逐字等于上述 879aaac2 SHA。每个架构均在两个 DUMMY 输出、四角锚点、100%／200%／300% 三档 GDK_SCALE 下通过，包含真实外点焦点转移、激活失焦、重复切换、Escape、Tab/Enter 退出和控制 socket 清理。300% 卡片几何为 `780x552`。

本轮还复核了 300% 截图：搜索图标与退出图标均为清晰的自包含 Cairo 线性图形，未出现依赖系统 icon theme 时的缺图占位；x64 和 arm64 两架构的 monitor-0/1 PNG 均已目检。证据路径为：

- `.test-artifacts/launcher-integration/ci-879a-linux-x64/tray-scale-3-monitor-0.png`
- `.test-artifacts/launcher-integration/ci-879a-linux-x64/tray-scale-3-monitor-1.png`
- `.test-artifacts/launcher-integration/ci-879a-linux-arm64/tray-scale-3-monitor-0.png`
- `.test-artifacts/launcher-integration/ci-879a-linux-arm64/tray-scale-3-monitor-1.png`

879aaac2 同时包含 macOS Swift 编译阶段超时上限修正与 Linux tray 图标修正，因此旧 624d run 仅作为历史记录保留，不与本节产物混用。

## 1. 精确产物与环境

两份 `source.txt` 均为上述完整提交 SHA。`runner.json` 分别记录 `linux/x64` 和 `linux/arm64`，GTK 驱动记录的机器架构分别为 `x86_64` 和 `aarch64`。本节的产物清单、日志、JSON 和截图均从最终 run 下载并重新核对；较早 `26336046` 的成功记录只保留为历史，`21671fe0` 的已取代流水线不作为最终验收证据。

| 原生目标 | 生产 GTK 可执行文件 SHA-256 |
| --- | --- |
| linux-x64 | `b8b9edfd67e46a173934832195a86649f7ee3ede722cf0bca46812cf97a332a6` |
| linux-arm64 | `4fa080950093d0e8ec6445361a3d0a704e991a00b3b2ca2119e116f3f715a6be` |

本轮构建输入指纹由 `aih-launch-ui.launcher.json` 记录：

| 原生目标 | 构建输入 SHA-256 |
| --- | --- |
| linux-x64 | `a38db250454ea447e3c69a988b3ab3272c06d54d79867d944d228f436f5dbb18` |
| linux-arm64 | `f1419c75a6335f3885fe99c0a57362838ed8fab642cb79ff59ce04aed81487c3` |

GTK 可执行文件字节与较早候选一致；构建输入指纹已随合并后的打包脚本更新。最终提交和门禁结果均取自本轮新执行的记录。

两种架构均使用 Ubuntu 24.04 运行库：AppArmor `4.0.1really4.0.1-0ubuntu0.24.04.9`、Bubblewrap `0.9.0-1ubuntu0.3`、WebKitGTK `2.52.6-0ubuntu0.24.04.2`、xdg-dbus-proxy `0.1.5-1ubuntu0.2`。对应架构的程序在原生 runner 中编译和执行。

本地下载证据根目录：

- `.test-artifacts/launcher-integration/ci-624d-linux-x64/`
- `.test-artifacts/launcher-integration/ci-624d-linux-arm64/`

两架构核对摘要位于 `.test-artifacts/launcher-integration/ci-624d-linux-summary.json`。

这些目录包含日志、校验清单、JSON 和托盘截图；它们按仓库约定保持在忽略的证据目录。公开流水线的证据保留期由 workflow 设置为 14 天。

## 2. Ubuntu 24.04 首次补配：失败证据、生产修复、复验

首次启动的完整 stderr 为 `bwrap: setting up uid map: Permission denied`，随后 WebKit 报告 `Failed to fully launch dbus-proxy` 并以信号退出。内核审计记录明确指出：`bwrap` 被 `unprivileged_userns` profile 拒绝 `setpcap` 能力及 `uid_map` 写入。Bubblewrap 和 xdg-dbus-proxy 已安装，问题属于沙箱的系统前置配置。

流水线先记录原始失败，再调用生产入口，随后再次启动同一个 SHA-256 的 GTK 程序：

| 验证项 | x64 配置前 → 后 | ARM64 配置前 → 后 |
| --- | --- | --- |
| 普通用户 Bubblewrap 探针退出码 | `1 → 0` | `1 → 0` |
| 真实 WebKit `renderer-ready` | `false → true` | `false → true` |
| `apparmor_restrict_unprivileged_userns` | `1 → 1` | `1 → 1` |
| `WEBKIT_DISABLE_SANDBOX_THIS_IS_DANGEROUS` | 未设置 → 未设置 | 未设置 → 未设置 |
| 最终沙箱验证身份 | 普通用户 UID 1001 | 普通用户 UID 1001 |

`natural_exit_code: null` 表示探针观察到就绪时进程仍然存活；之后由验收驱动清理其独立进程组。

### 生产行为

实现集中在 `internal/runtime/distributioninstall/launcher_sandbox_linux.go`，由 `Install` 在运行库检查后、创建本次安装事务和停止服务前调用。CI 的 `scripts/package/linux-launcher-sandbox/main.go` 直接调用同一个 `EnsureLauncherSandbox` 入口。

- 已能运行的普通用户沙箱立即通过，不修改现有配置。
- 自动补配限于已启用相关限制的 Ubuntu 环境；使用发行版 `apparmor-profiles` 包中的 `bwrap-userns-restrict`。
- 系统工具和 profile 必须由 root 所有且不可由普通用户写入；目标 profile 路径必须精确列在该包的文件清单中，并通过包内容校验。
- 保留其他 profile 的合法本地修改；发现目标 profile 自定义内容或已加载的冲突 profile 时返回可操作错误。
- 新文件用 `noclobber` 创建，加载使用 `apparmor_parser --add`，不替换已有 profile。
- 最后再次以原普通用户身份运行 Bubblewrap。通过 sudo 执行的安装使用明确的调用用户身份；没有可确认的普通用户身份时，不使用 root 的成功结果冒充桌面用户验证。

此 profile 允许 Bubblewrap 创建沙箱，并对其子进程应用受限配置。实现保持系统用户命名空间限制和 WebKit 沙箱开启。

安装入口只接受包含经过完整性校验的预编译 Launcher 的完整发行包。没有 `DISPLAY` 和 `WAYLAND_DISPLAY` 时，保留原有 headless 安装语义，不拉起桌面依赖配置。以后从图形会话执行正常 `aih install` 会进行补配；单纯后台启动不会自动申请管理员权限。

相关证据：`sandbox-before/linux-startup-diagnostics.json`、`sandbox-before/renderer-direct.log`、`sandbox-setup.log`、`sandbox-after/linux-startup-diagnostics.json`、`sandbox-after/renderer-direct.json`。

## 3. 真实生命周期验收

两种架构的 `lifecycle.log` 均包含：

```text
PASS: native readiness, lower/equal rejection, revision upgrade, crash rollback, stable release precedence
```

该驱动运行真实 Go CLI、真实预编译 GTK/WebKit helper 和隔离的发行包清单，依次验证首次就绪、同版本拒绝、较低版本拒绝、较高 revision 接管、合法哈希但提前退出的候选失败后恢复前实例，以及正式版优先于预发布版。此次补配之后，原先阻塞的完整渲染器流程成功通过。

## 4. 原生 GTK 托盘：双显示输出、DPI、焦点和退出

使用独立 Xorg dummy 会话、Openbox 和私有 DBus，创建两个 1920×1080 输出，右侧输出为主屏。RandR 与 GTK 的 `Gdk.Display.get_monitors()` 均确认两个显示器；仅设置一个未被 GTK 识别的虚拟 monitor 不计为双屏通过。

| 场景 | linux-x64 | linux-arm64 |
| --- | --- | --- |
| 2 输出 × 4 角落 × 3 缩放档的定位与边界 | 24/24 PASS | 24/24 PASS |
| 每次定位后的 Escape 关闭 | PASS | PASS |
| 点击精确识别的外部原生窗口后关闭 | 三档 PASS | 三档 PASS |
| 激活外部应用后关闭，包括打开保护期内转移焦点 | 三档 PASS | 三档 PASS |
| 重复触发托盘的切换行为 | 三档 PASS | 三档 PASS |
| Tab、Return 激活退出，并退出进程、移除 socket | 三档 PASS | 三档 PASS |

实际托盘窗口尺寸为：100% 时 260×184，200% 时 520×368，300% 时 780×552。100%／200%／300% 三档记录到的外部应用获得焦点时间，x64 分别为 79.8／74.5／75.0 ms，ARM64 分别为 82.7／83.4／85.1 ms，全部处于 250 ms 的打开保护区间内；随后托盘仍按预期关闭。

驱动通过生产 StatusNotifier 的真实 DBus 接口打开托盘，通过 X11 输入系统执行点击和按键，并在操作前验证目标 PID、窗口标题及窗口层级。每档结果在 `tray-scale-1.json`、`tray-scale-2.json`、`tray-scale-3.json`，截图在 `tray-scale-<scale>-monitor-<index>.png`。已查看 ARM64 200% 的实际截图，中文标签、图标、分隔线和圆角均正常。

这里的双屏是被 OS/GTK 识别的虚拟显示输出，缩放是实际 `GDK_SCALE` 渲染；此证据不等同于物理显示器热插拔或混合比例 Wayland 验收。

## 5. Ubuntu 26.04 本地桌面与幂等验证

这一组证据与 Ubuntu 24.04 的首次补配分开记录。

此前在 Ubuntu 26.04 GNOME 桌面，通过虚拟机鼠标设备实际点开托盘并点击独立的外部 GTK 探针，确认托盘变为 `IsUnMapped`、外部窗口获得焦点、既有 daemon/GTK 进程保持存活。早期一次被测试会话交互提示遮挡的尝试未计为通过；完成目标桌面确认后的实际输入结果才计入验收。

该桌面还执行过独立 Xorg 双输出、三档缩放和焦点/键盘验收。对应 GTK 可执行文件 SHA-256 为 `3b906d6b5eb9b12ffd2a1697ffd8c377739f63a39c6afbe8953d062aad46758f`。

生产沙箱前置入口的最终可执行文件 SHA-256 为 `47410e028ff3f0f23e88bc3dad5e999e1c863c66d0f31f170c326d0027b3cb47`。在 Ubuntu 26.04 以普通用户 UID 1000 连续执行两次，均退出 0；两次都走已有可用沙箱的幂等路径。现有 profile 的前后 SHA-256 同为 `d61facde27707b9c47ffe47921b7273e788784484cb5530eb819e6daac1f1990`，系统限制保持 `1`。

对应证据：

- `.test-artifacts/launcher-integration/production-sandbox-idempotence.json`
- `.test-artifacts/launcher-porcelain/vm/ubuntu-tray-outside-closure.log`
- `.test-artifacts/launcher-porcelain/vm/ubuntu-tray-gate.log`
- `.test-artifacts/launcher-porcelain/vm/linux-tray-closure/`

## 6. 重现入口

在可丢弃的 Ubuntu 图形验收环境中，使用仓库 workflow 所列依赖：

```sh
node scripts/package/launcher-native.js linux-x64
python3 scripts/package/launcher-acceptance/linux/diagnose.py bin/native/linux-x64/aih-launch-ui .test-artifacts/launcher-ci/sandbox-before
CGO_ENABLED=0 go run ./scripts/package/linux-launcher-sandbox
python3 scripts/package/launcher-acceptance/linux/diagnose.py bin/native/linux-x64/aih-launch-ui .test-artifacts/launcher-ci/sandbox-after
CGO_ENABLED=0 go build -trimpath -o /tmp/aih-launcher-check ./cmd/aih
xvfb-run -a -s '-screen 0 1920x1080x24' dbus-run-session -- python3 scripts/package/verify-launcher-linux.py --cli /tmp/aih-launcher-check --native bin/native/linux-x64/aih-launch-ui --arch x64
bash scripts/package/launcher-acceptance/linux/run.sh bin/native/linux-x64/aih-launch-ui .test-artifacts/launcher-ci
```

ARM64 使用原生 ARM64 运行环境，并将目标与 `--arch` 改为 `linux-arm64` 和 `arm64`。验收驱动只在自身创建并明确指定的独立显示会话中发送输入，测试结束清理自身进程，不更改用户桌面显示设置。

## 7. 最终合入门禁与已有 Linux 回归

最终提交的 [Provider 合同流水线 46491199816](https://github.com/madou1217/ai_home/actions/runs/46491199816) 已成功，job `142103949425` 的 manifest 生成校验、lint 自检、Provider 根目录 lint 三步均通过。合入前发现的根目录字面量统一改为已有 `providerroot` 查询，实际目录与合同数据保持一致。证据位于 `.test-artifacts/launcher-integration/ci-624d-provider/`。

合并远端代码后，实际 Linux 包回归发现 DSH 运行文件所有者检查使用了错误的类型断言：`os.FileInfo.Sys()` 返回 `*syscall.Stat_t`，旧代码断言为另一个包定义的 `*unix.Stat_t`，因而拒绝合法文件。修复只增加必要 import 并纠正这一类型，保留普通文件、权限、大小、root 或当前用户所有者、真实路径等检查。

同一组既有 `remoteworkspace` 回归在原生 Linux x86_64、普通用户 UID 1000 下复验，结果从 3/4 通过变为 4/4 通过：会话 checkpoint 转移、会话 ID 校验、完整运行组件摘要绑定、缺失或符号链接组件拒绝。实际执行的测试二进制 SHA-256 为 `110d245321233d2c36bdae8fb3916e9e4e639d147f67abd6b07a25da899e8e05`。这组结果记录既有包回归，与上文 GTK 托盘和 daemon 的验收分别计数。

对应证据：`.test-artifacts/launcher-integration/dsh-stat-closure/linux-existing-tests.log`、`linux-existing-tests.json` 和 `stat-type.patch`；修复前失败记录保留在 `.test-artifacts/launcher-integration/remoteworkspace-providerlint/linux-existing-tests.log`。
