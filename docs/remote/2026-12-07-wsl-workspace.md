# WSL2 ext4 权威工作区与 AWS FUSE 真机验收

2026-12-07（北京时间），Windows 11 上的 Debian 13 WSL2 原生 Connector 将 guest ext4 项目目录提供给 AWS ARM64 Linux。普通用户通过实验性 `aih workspace native --mount-only` 完成了双向读写、原子保存、文件和目录 fsync。AWS 收到了 WSL2 内核发出的带游标、原始掩码和 rename cookie 的文件事件。本次覆盖 P05 的 R04、R05、R08 和 R17 中的这些场景。

## WSLg 只读挂载与修复

在原基线 `4be6933ff`，同一份私有工作区和日志目录均位于 WSL2 的可写 ext4 根卷，`aih workspace storage` 仍报 `overlapping native filesystem mount alias in authority/state scope`，退出码为 1。该机的 `/proc/self/mountinfo` 包含两项同设备整卷挂载。

| 挂载 ID | 设备 | 源根 | 挂载点 | 挂载自身属性 | 超级块属性 |
|---|---|---|---|---|---|
| 80 | 8:48 | `/` | `/` | `rw` | `ext4,rw` |
| 82 | 8:48 | `/` | `/mnt/wslg/distro` | `ro` | `ext4,rw` |

`fe0005d70` 在挂载准入和运行时复核中区分挂载自身与超级块的读写属性。WSL2 的原生 ext4 根卷可与唯一、树外、同设备同源根的 WSLg 整卷只读视图共存。选中的根卷和日志卷仍须是同一可写挂载，嵌套或其他重叠别名继续触发拒绝。相同目录在修复后返回 `runtime=wsl2`、`backend=native-linux`、`filesystem=ext4`、`mountId=80`。把两个目录改为只读投影路径，实际返回 `native authority and journal require a writable filesystem mount`，退出码为 1。

## 设备和版本

| 角色 | 设备或进程 |
|---|---|
| 权威端 | Windows 11 上的 Debian 13，`6.6.87.2-microsoft-standard-WSL2`、x86_64、UID 1000。工作区与私有状态位于 guest 的 `/dev/sdd` ext4。 |
| 挂载与 Watch 客户端 | AWS Ubuntu，`7.0.0-1018-aws`、aarch64、UID 1000、真实 `/dev/fuse`。独立 AIH Server PID `2900735`，监听 loopback。 |
| 连接和权限 | 使用已登记 SSH 连接，WSL SSH 经 Windows 跳板，Mac 中转到 AWS loopback。Connector 携带 `--native --no-command --approval all`，服务端实际记录 `mountWrite=true`、`mountWatch=true`、`mountLeaseRequired=true`、`runCommand=false`。 |
| 运行标识 | Workspace `wc-fd169765a2d441cf8c`，Connector `cn-905fd3828d14a57c81`。 |

首次运行使用干净的 `4be6933ff` 加上目标修复文件（Git blob `4f935393e704b8562dd6603ecbee931493a1ccbf`）。WSL2 原生执行现有 `remotefs` 整包回归通过，Linux/amd64 `go vet` 通过。主线复验使用 `fe0005d705aa22188fc387f67f0b2ed8ca2019d4` 的完整构建输入，Go 1.27.4、`CGO_ENABLED=0`、`-buildvcs=false -trimpath -ldflags '-s -w'`。三份主线产物 SHA-256 如下。

| 二进制 | SHA-256 |
|---|---|
| Debian WSL2 `aih` | `4e13eebb167cc9283f0ca8e963430c5b8108b9fe28a57fc2336591e1ae2e2ab4` |
| AWS `aih` | `fe34f182949df571104802406432fc1c116a64e55398cc7ee730de50699cd811` |
| AWS `aih-server` | `687ec4656019aaeee66656c86a407ec16723eb1326323206a4395830c9b49c52` |

## 双端数据与变更通知

| 实际操作 | 两端独立核验 |
|---|---|
| AWS 首次读 WSL2 的 `seed.txt`，随后 WSL2 就地修改并 fsync，同一挂载重新读取 | 读到的 SHA-256 从 `1d71979b36b04d3489124f510a62baa082d601afc532da2dccd3067faaf01e5c` 更新为 `211ba50da0de16d6c81a9a90245c3b1b4f33e35fc1ff253a79b28f9665a44a45`。 |
| WSL2 写临时文件并重命名为 `来自WSL.bin`，另创建并删除一个文件 | 两端 9,483 字节，SHA-256 `456d11f15ba23da21d885899cc68b2413b15f19818c15c5568fcae3555b820cd`。AWS 重新查找临时名与已删文件，均已消失。 |
| AWS 通过真实 FUSE 连续三次写临时文件、文件 fsync、`os.replace` 和父目录 fsync | WSL2 本地独立读取 `来自AWS.bin`，4,887 字节与第 3 次生成的每个字节一致，SHA-256 `8816361a08f889e808849f9d7d5bff85c87f698f66a076278292260317cc2d4f`。 |
| AWS 订阅 `linux-inotify-mutation-v1` 并从游标 9 再次请求 | generation `817f93b0-2db3-49c2-ae87-e69fdd8280c8` 实收连续事件 1–36。游标 9 的重放返回 10、11、12，rename 两端 cookie 均为 4165，随后是 remove。 |

以 `SIGTERM` 停止本次 WSL2 Connector PID 700，使用主线二进制与已有私有状态重新连接，PID 变为 735。原 Workspace 与 Connector ID 保持一致，Server 看到 Session 从 `ss-e4515d3f8bcb78a4c79f5dfdb1fce6ca` 变为 `ss-64cd98cd25055162aacd7d93c6d50281`。原 AWS 进程 2901960 保持 FD 3 打开，前后各读取 40 字节并得到相同 SHA-256。原 Watch 进程 2901011 收到 `generation_changed`，新 generation `e71cdc53-c7a9-4afe-91ff-f8011d55cebe` 从 0 开始，随后收到 WSL2 新建文件的 create/write 序列 1–3。

首次将 AWS 挂载点放在 `/var/tmp` 时，宿主的 `fusermount3` AppArmor 配置拒绝了挂载。使用该配置允许的 `/tmp` 私有空目录后挂载成功。实测期间 SSH 转发也曾退出，读路径返回 `ENOTCONN`。恢复同一对 loopback 端点后，原挂载再次读到 `after-reconnect.txt`，与 WSL2 的 SHA-256 `2ac858ea50a9dbe29f8bf64d18d4f769098c45c511addcf872b80380dfdf3c54` 一致。

北京时间 00:36:54 至 00:37:51，三端均使用上述主线产物复验。AWS 进程 2902954 新挂载后读到 WSL2 的 40 字节标记，随后在挂载中新建 38 字节的 `main-from-aws.txt`，执行文件及目录 fsync。AWS 回读和 WSL2 独立校验均为 `3b8fb714ac4034acfda23379fb6de9387e795477c4b0a7f1a97e7d2c6b5157c1`。从新 generation 的游标 3 启动主线 Watch 进程 2902955，收到此文件连续的 create/write 事件 4–7。

验收结束时，独立 Server 的 `workspace ls` 显示本次 Workspace 为 `revoked`。两个 AWS 挂载点都已卸载，WSL2 Connector、AWS Watch、挂载进程和 Server 均已退出。已删除两端本次创建的项目、登记和服务状态目录，并关闭本次的 SSH 转发。

## 复验入口与适用范围

1. 在 WSL2 原生文件系统准备两个同卷的私有目录。在登记前执行 `aih workspace storage --root "$PROJECT" --state-dir "$STATE"`，并用 `findmnt -T "$PROJECT"` 核对卷类型与挂载点。
2. 将两端连接到本次独立 Server，运行 `aih workspace enroll --native` 完成登记。WSL2 使用 `aih workspace connect --native --no-command --approval all`，带上本次项目、私有状态目录与一次性登记码。
3. 在 AWS 自有空目录运行 `aih workspace native --server "$PROFILE" --workspace-id "$ID" --mount-only --mount "$MOUNT" --ack-experimental`。另开 `aih workspace watch --server "$PROFILE" --workspace-id "$ID" --require-source linux-inotify-mutation-v1`。两端分别读写原生路径和挂载路径，独立计算 SHA-256。

本地原始记录在 `.test-artifacts/r01-r18-resume-wsl/`。构建清单、两次挂载尝试、各端文件哈希、原始 Watch 事件、游标重放和重连回执可分别核对。本轮覆盖 WSL2 作为权威端、AWS 作为 FUSE 客户端的实验性文件路径。WSL2 作为 Agent 宿主、远程命令与 PTY、各 Harness 原生 watcher、生产部署和长期稳定性仍需单独验收。

## Windows Job Object 与 WSL2 原生命令、PTY

使用 WebUI 已登记的 `Windows - MeaDeo`，在 Windows 11 Build 26300 的私有 NTFS 目录和 Debian 13 WSL2 的私有 ext4 目录各运行一套临时产品实例。WSL2 初始为 Stopped，通过普通 `wsl.exe -d Debian` 启动。两边均使用 `9aa538ae77bf1b25e121df789edb03ca086436d2` 的完整构建，Go 1.27.4。命令逐条核对并批准，下面三项分别使用正式管理 RPC 或 `aih workspace pty`。本节原始记录位于 `.test-artifacts/r01-r18-resume-wsl/command-pty/`。

| 场景 | 实机结果 | 证据 |
| --- | --- | --- |
| Windows 长命令与输出续读 | `workspace.start_job` 的一次性审批放行向回环地址发送 ping 的命令。首次 watch 取得标记及输出，共 2767 字节。另一连接从该游标续读至 3796，没有丢失标记。`workspace.interrupt_job` 返回 `interrupted`，最终 watch 仍为 `interrupted` | `windows-approval-pending.json`、`windows-watch-before-reconnect.json`、`windows-watch-resumed.json`、`windows-final-watch.json` |
| Windows 原生进程族与句柄 | 仅读打开本任务的命名 Job Object，内核报告 PowerShell PID 50496、conhost PID 35448、PING PID 5268，进程分别持有 554、100、84 个句柄。停止后按原 PID 和创建时间复核，三者均已退出。重新查询同一 Job 名得到 Windows 错误 2 | `windows-family-active.json`、`windows-family-ended.json`、`windows-processes-released.json` |
| WSL2 独立 PTY 的输入与恢复 | `open-owned` 启动临时项目中的 Python 命令，回执 `isolated=true`。应用报告 `/workspace` 和 `isatty=True`。以先前 checkpoint 从新 CLI 连接恢复，输入序号 1 收到程序的 `E05-ACK normal-window-input`，输出游标从 31 前进至 81，窗口改为 104×32。两次观察到同一对 bwrap PID 1208、1209、Python PID 1210 和 sleep PID 1211。四者各有 3 个 PTY 描述符。`cancel-owned` 返回 `termination_confirmed`，原 PID 与启动 tick 全部消失，私有 `pty-scratch` 从 1 变为 0 | `guest-read-first-window.json`、`guest-input.json`、`guest-resize.json`、`guest-read-reconnected.json`、`guest-family-before-reconnect.json`、`guest-family-after-reconnect.json`、`guest-cancel.json`、`guest-processes-released.json`、`guest-physical.json` |
| WSL2 非交互结构化命令 | 普通 WSL 启动器位于 `/init.scope`。提交 `pwd` 得到 HTTP 403，提示缺少委托的 cgroup v2 子树。将同一私有 Connector 放入独立 `systemd-run --user --collect --property=Delegate=yes` 瞬态单元后，原 Workspace 和 Connector ID 不变。再次提交相同命令触发独立审批。执行返回 HTTP 200，stdout 为 `/workspace` 加 LF，退出码 0 | `guest-structured-before-delegation.json`、`guest-delegated-user-unit.json`、`guest-structured-pending.json`、`guest-structured-go.json` |

### Windows 到 WSL2 的 DrvFS 预检

同一私有 NTFS 卷的两个目录经过 `wslpath` 和 `realpath` 得到一致的规范路径。原版 `workspace wsl inspect --distribution Debian --root <工作区> --state-dir <状态目录> --json` 仍退出 1，报告两个目录不在同一 DrvFS 挂载。原因是 GNU `stat -f -c %T` 在该发行版将 9p 显示为 `v9fs`。两个目录的实际内核文件系统标识均为 `1021997`，设备号均为 69，`findmnt` 均报告挂载 ID 131、类型 `9p`、挂载点 `/mnt/c` 和 `aname=drvfs`。

修复按内核文件系统标识、挂载类型、DrvFS attach 名、挂载 ID 和设备号核对两个规范路径。候选 CLI 在同一对目录返回 `drvfsVerified=true`、`workspaceBindProbe=true`、`workspaceFilesystem=9p`。该 Debian 的 Windows 互操作处于开启状态，`executionBoundaryReady=false`。正式尝试 `workspace connect --native --isolated-pty --wsl-distribution Debian` 仍退出 1，明确报告该互操作设置阻止 RemoteExec。上面的 PTY 和 `pwd` 使用 Debian 内的原生 Connector。Windows→WSL ConPTY 桥在符合独立发行版条件的环境仍待执行。见 `windows-wsl-inspect.json`、`windows-drvfs-kernel.json`、`candidate-drvfs-inspect.json` 和 `candidate-drvfs-interop-denied.json`。

### Windows 普通 WebTerminal 关闭后的服务存活

在隔离 Windows Server 的正式 WebTerminal 中，原版 `cmd.exe` 能接收输入，关闭输出流后可用原 session key 接回，窗口尺寸调整、两次应用回显和显式关闭均成功。关闭返回 200，旧终端接入返回 404，随后隔离 Server PID 41280 也已退出，两处监听消失。该次 Windows 事件日志中没有可归属于此进程的异常记录。普通终端的显式关闭和输出读完后的收尾都会关闭同一 ConPTY，原 Windows 适配器将两次关闭均交给了同一个伪控制台句柄。见 `windows-conpty-independent.json`、`windows-conpty-server-diagnostic.json`。

适配器现在对同一会话只关闭一次，并将窗口尺寸调整与关闭串行执行。实机使用同一候选 Server 并行打开 A、B 两个普通 `cmd.exe` 终端。A 接回后再次收到正确回显，关闭 A 后 B 仍能输入并取得自己的标记。关闭 B 后，在同一服务上新开 C、读到第三个标记并关闭。三次关闭均返回 200，各旧终端再接入均返回 404。五次服务检查均为 200，服务 PID 21680 和启动时间保持一致。A、B 运行时观测到的两组 `cmd`、`conhost` 原进程在这两次关闭后均已退出，C 的 PID 27812、35404 也在关闭后退出。Server SHA-256 为 `7146db5625d73b58f45f6f182c3d02abc57b4015ba5cdb21b4a0f4398c1ba2f3`。见 `windows-conpty-candidate.json`。

macOS 下 `pty`、`terminalsession`、`webuiterminalapi` 三个包的既有检查通过。面向 Windows 的 `go vet` 在原版和候选均报告 `native_windows.go:253` 的既有 `unsafe.Pointer` 诊断。见 `conpty-package-checks.json`。

单独在 Windows 原生入口尝试 `workspace connect --native --isolated-pty`，产品确认 NTFS 可用后退出 1，提示 Windows 需要显式指定 `--wsl-distribution`。Windows 的普通 WebTerminal 与 WSL2 原生受管 PTY 分别完成了上述验收。该机 WSL 2.6.3 只登记了 Debian；当前用户的 Debian 应用包和受检 WSL 安装目录没有可复用的空白发行镜像。实验结束时，两个私有 Workspace 已撤销，Windows 的专用监听和进程、WSL2 临时用户单元和两个私有目录均已清理。Debian 随后自然回到 Stopped。见 `windows-native-owned-pty-gate.json`、`wsl-private-distro-inventory.json`、`guest-cleanup.json` 和 `windows-cleanup.json`。
